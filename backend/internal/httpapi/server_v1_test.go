package httpapi

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/Swastik221/Exit/backend/internal/coingecko"
	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/jupiter"
	"github.com/Swastik221/Exit/backend/internal/push"
	"github.com/Swastik221/Exit/backend/internal/solana"
	"github.com/Swastik221/Exit/backend/internal/store"
)

// ---- fakes -------------------------------------------------------------------

type fakeChain struct {
	holdings []solana.TokenHolding
	sent     []string
	status   solana.SignatureStatus
	sendErr  error
}

func (f *fakeChain) TokenHoldings(context.Context, string) ([]solana.TokenHolding, error) {
	return f.holdings, nil
}
func (f *fakeChain) SendTransaction(_ context.Context, tx string) (string, error) {
	if f.sendErr != nil {
		return "", f.sendErr
	}
	f.sent = append(f.sent, tx)
	return "", nil
}
func (f *fakeChain) SignatureStatus(context.Context, string) (solana.SignatureStatus, error) {
	return f.status, nil
}

type fakeMarket struct{ pools []coingecko.Pool }

func (f fakeMarket) Configured() bool { return true }
func (f fakeMarket) TokenPools(context.Context, string) ([]coingecko.Pool, error) {
	return f.pools, nil
}

// signingSwap builds a real v0-shaped transaction with the user as fee payer.
type signingSwap struct{ msg []byte }

func (s *signingSwap) Quote(_ context.Context, r jupiter.QuoteRequest) (jupiter.Quote, error) {
	return jupiter.Quote{InputMint: r.InputMint, OutputMint: r.OutputMint, InAmount: r.Amount, OutAmount: "9",
		OtherAmountThreshold: "8", SlippageBps: r.SlippageBps}, nil
}
func (s *signingSwap) BuildSwapTransaction(_ context.Context, _ jupiter.Quote, user string) (jupiter.SwapTransaction, error) {
	pub, _ := solana.DecodePublicKey(user)
	s.msg = append([]byte{0x80, 1, 0, 1, 2}, pub...)
	s.msg = append(s.msg, bytes.Repeat([]byte{3}, 32)...)
	s.msg = append(s.msg, bytes.Repeat([]byte{9}, 32)...)
	s.msg = append(s.msg, 0, 0)
	tx := append(append([]byte{1}, make([]byte, 64)...), s.msg...)
	return jupiter.SwapTransaction{TransactionBase64: base64.StdEncoding.EncodeToString(tx), LastValidBlockHeight: 100}, nil
}

type recNotifier struct{ msgs []push.Message }

func (r *recNotifier) Mode() string { return "test" }
func (r *recNotifier) Send(_ context.Context, _ string, m push.Message) error {
	r.msgs = append(r.msgs, m)
	return nil
}

type v1Harness struct {
	*harness
	chain    *fakeChain
	swap     *signingSwap
	notifier *recNotifier
	pub      ed25519.PublicKey
	priv     ed25519.PrivateKey
	wallet   string
}

func newV1(t *testing.T) *v1Harness {
	t.Helper()
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	pub, priv, _ := ed25519.GenerateKey(nil)
	h := &v1Harness{
		harness:  &harness{store: st, now: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)},
		chain:    &fakeChain{},
		swap:     &signingSwap{},
		notifier: &recNotifier{},
		pub:      pub, priv: priv, wallet: solana.EncodeBase58(pub),
	}
	h.srv = New(Options{
		Store: st, Swap: h.swap, Chain: h.chain, Notifier: h.notifier,
		Market: fakeMarket{pools: []coingecko.Pool{
			{Address: "P1", DEX: "raydium", PriceUSD: 1.5, ReserveUSD: 1000, Buys1h: 2, Sells1h: 5},
			{Address: "P2", DEX: "orca", PriceUSD: 1.4, ReserveUSD: 3000, Buys1h: 1, Sells1h: 1, PriceChange1h: -4},
		}},
		DefaultExitMint: sol, DefaultSlippageBps: 300,
		DemoEnabled: true, DemoSteps: []DemoStep{{0, domain.RiskHigh, "[Demo] a"}, {0, domain.RiskCritical, "[Demo] b"}},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:    func() time.Time { return h.now },
	})
	return h
}

// ---- tests -------------------------------------------------------------------

func TestV1DeviceAndHealthModes(t *testing.T) {
	h := newV1(t)
	if rec, out := h.do(t, "POST", "/v1/device", map[string]any{"wallet": h.wallet, "pushToken": "t", "platform": "android"}); rec.Code != 200 || out["wallet"] != h.wallet {
		t.Fatalf("device = %d %v", rec.Code, out)
	}
	_, out := h.do(t, "GET", "/healthz", nil)
	if out["push"] != "test" || out["market"] != "configured" || out["demo"] != true {
		t.Fatalf("health = %v", out)
	}
}

func TestV1WatchLifecycleAndOwnership(t *testing.T) {
	h := newV1(t)
	rec, w := h.do(t, "POST", "/v1/watch", map[string]any{"wallet": h.wallet, "mint": mint})
	if rec.Code != 201 || w["id"] == nil {
		t.Fatalf("create = %d %v", rec.Code, w)
	}
	if rec, _ := h.do(t, "POST", "/v1/watch", map[string]any{"wallet": h.wallet, "mint": mint}); rec.Code != 200 {
		t.Fatalf("idempotent create should be 200, got %d", rec.Code)
	}
	id := fmt.Sprint(int64(w["id"].(float64)))

	_, list := h.do(t, "GET", "/v1/wallet/"+h.wallet+"/watches", nil)
	if items := list["items"].([]any); len(items) != 1 {
		t.Fatalf("watches = %v", list)
	}
	if rec, _ := h.do(t, "DELETE", "/v1/watch/"+id, nil); rec.Code != 400 {
		t.Fatalf("delete without wallet should be 400, got %d", rec.Code)
	}
	if rec, _ := h.do(t, "DELETE", "/v1/watch/"+id+"?wallet="+other, nil); rec.Code != 404 {
		t.Fatalf("delete by other wallet should be 404, got %d", rec.Code)
	}
	if rec, _ := h.do(t, "DELETE", "/v1/watch/"+id+"?wallet="+h.wallet, nil); rec.Code != 204 {
		t.Fatalf("delete = %d", rec.Code)
	}
	if rec, _ := h.do(t, "DELETE", "/v1/watch/abc?wallet="+h.wallet, nil); rec.Code != 400 {
		t.Fatalf("bad id should be 400, got %d", rec.Code)
	}
}

func TestV1HoldingsMarksWatchedTokens(t *testing.T) {
	h := newV1(t)
	h.chain.holdings = []solana.TokenHolding{
		{Mint: mint, Amount: "1500000", Decimals: 6, UIAmount: "1.5", TokenProgram: solana.TokenProgram},
		{Mint: sol, Amount: "7", Decimals: 9, UIAmount: "0.000000007", TokenProgram: solana.TokenProgram},
	}
	h.store.UpsertToken(context.Background(), domain.TokenMeta{Mint: mint, Symbol: "USDC"})
	h.do(t, "POST", "/v1/watch", map[string]any{"wallet": h.wallet, "mint": mint})

	rec, out := h.do(t, "GET", "/v1/wallet/"+h.wallet+"/holdings", nil)
	items := out["items"].([]any)
	first := items[0].(map[string]any)
	if rec.Code != 200 || len(items) != 2 || first["symbol"] != "USDC" || first["watchId"] == nil {
		t.Fatalf("holdings = %d %v", rec.Code, out)
	}
	if items[1].(map[string]any)["watchId"] != nil {
		t.Fatal("unwatched holding must not carry a watchId")
	}
}

func TestV1TokenDetail(t *testing.T) {
	h := newV1(t)
	h.do(t, "POST", "/v1/watch", map[string]any{"wallet": h.wallet, "mint": mint})
	h.store.InsertAlert(context.Background(), mint, domain.RiskHigh, "liquidity fell")

	rec, out := h.do(t, "GET", "/v1/token/"+mint+"?wallet="+h.wallet, nil)
	if rec.Code != 200 || out["marketStatus"] != "ok" || out["watch"] == nil || out["risk"] == nil {
		t.Fatalf("detail = %d %v", rec.Code, out)
	}
	m := out["market"].(map[string]any)
	if m["liquidityUsd"].(float64) != 4000 || m["topPoolDex"] != "orca" || m["sells1h"].(float64) != 6 {
		t.Fatalf("market aggregate = %v", m)
	}
	if _, out := h.do(t, "GET", "/v1/token/"+sol, nil); out["watch"] != nil || out["risk"] != nil {
		t.Fatalf("unwatched token = %v", out)
	}
	if rec, _ := h.do(t, "GET", "/v1/token/nope", nil); rec.Code != 400 {
		t.Fatalf("bad mint = %d", rec.Code)
	}
}

func (h *v1Harness) quoteAndBuild(t *testing.T) (quoteID string, unsigned []byte) {
	t.Helper()
	_, q := h.do(t, "POST", "/v1/sell/quote", map[string]any{"wallet": h.wallet, "inputMint": mint, "amount": "1000"})
	quoteID = q["quoteId"].(string)
	rec, tx := h.do(t, "POST", "/v1/sell/transaction", map[string]any{"wallet": h.wallet, "quoteId": quoteID})
	if rec.Code != 200 {
		t.Fatalf("build = %d %v", rec.Code, tx)
	}
	unsigned, _ = base64.StdEncoding.DecodeString(tx["transactionBase64"].(string))
	return quoteID, unsigned
}

func (h *v1Harness) sign(unsigned []byte, key ed25519.PrivateKey) string {
	signed := append([]byte(nil), unsigned...)
	copy(signed[1:65], ed25519.Sign(key, unsigned[65:]))
	return base64.StdEncoding.EncodeToString(signed)
}

func TestV1SellSubmitAndStatus(t *testing.T) {
	h := newV1(t)
	quoteID, unsigned := h.quoteAndBuild(t)
	signedB64 := h.sign(unsigned, h.priv)

	rec, sell := h.do(t, "POST", "/v1/sell/submit", map[string]any{"wallet": h.wallet, "quoteId": quoteID, "signedTransactionBase64": signedB64})
	if rec.Code != 202 || sell["status"] != "submitted" || len(h.chain.sent) != 1 || h.chain.sent[0] != signedB64 {
		t.Fatalf("submit = %d %v sent=%d", rec.Code, sell, len(h.chain.sent))
	}
	sig := sell["signature"].(string)
	if rec, _ := h.do(t, "POST", "/v1/sell/submit", map[string]any{"wallet": h.wallet, "quoteId": quoteID, "signedTransactionBase64": signedB64}); rec.Code != 410 {
		t.Fatalf("resubmit should be 410, got %d", rec.Code)
	}

	h.chain.status = solana.SignatureStatus{Found: true, ConfirmationStatus: "confirmed"}
	if _, st := h.do(t, "GET", "/v1/sell/"+sig, nil); st["status"] != "confirmed" {
		t.Fatalf("status = %v", st)
	}
	h.chain.status = solana.SignatureStatus{Found: true, ConfirmationStatus: "finalized"}
	if _, st := h.do(t, "GET", "/v1/sell/"+sig, nil); st["status"] != "finalized" {
		t.Fatalf("status = %v", st)
	}
	if rec, _ := h.do(t, "GET", "/v1/sell/"+solana.EncodeBase58(bytes.Repeat([]byte{1}, 64)), nil); rec.Code != 404 {
		t.Fatalf("unknown sig should be 404, got %d", rec.Code)
	}
	if rec, _ := h.do(t, "GET", "/v1/sell/notasig", nil); rec.Code != 400 {
		t.Fatalf("bad sig should be 400, got %d", rec.Code)
	}
}

func TestV1SellSubmitRejectsTamperingAndWrongSigner(t *testing.T) {
	h := newV1(t)

	// Wrong signer.
	quoteID, unsigned := h.quoteAndBuild(t)
	_, otherPriv, _ := ed25519.GenerateKey(nil)
	rec, out := h.do(t, "POST", "/v1/sell/submit", map[string]any{"wallet": h.wallet, "quoteId": quoteID, "signedTransactionBase64": h.sign(unsigned, otherPriv)})
	if rec.Code != 422 || errCode(out) != CodeTransactionRejected {
		t.Fatalf("wrong signer = %d %v", rec.Code, out)
	}

	// Tampered message, validly signed by the user (e.g. a modified route).
	quoteID, unsigned = h.quoteAndBuild(t)
	tampered := append([]byte(nil), unsigned...)
	tampered[len(tampered)-40] ^= 0xff
	rec, out = h.do(t, "POST", "/v1/sell/submit", map[string]any{"wallet": h.wallet, "quoteId": quoteID, "signedTransactionBase64": h.sign(tampered, h.priv)})
	if rec.Code != 422 || errCode(out) != CodeTransactionRejected {
		t.Fatalf("tampered = %d %v", rec.Code, out)
	}

	// Unknown quote / wrong wallet / garbage.
	if rec, _ := h.do(t, "POST", "/v1/sell/submit", map[string]any{"wallet": h.wallet, "quoteId": "nope", "signedTransactionBase64": "AAAA"}); rec.Code != 410 {
		t.Fatalf("unknown quote = %d", rec.Code)
	}
	if rec, _ := h.do(t, "POST", "/v1/sell/submit", map[string]any{"wallet": h.wallet, "quoteId": "x", "signedTransactionBase64": "%%%"}); rec.Code != 400 {
		t.Fatalf("bad base64 = %d", rec.Code)
	}
	if len(h.chain.sent) != 0 {
		t.Fatal("nothing invalid may be broadcast")
	}

	// RPC failure surfaces as upstream error and records nothing.
	quoteID, unsigned = h.quoteAndBuild(t)
	h.chain.sendErr = errors.New("blockhash not found")
	if rec, out := h.do(t, "POST", "/v1/sell/submit", map[string]any{"wallet": h.wallet, "quoteId": quoteID, "signedTransactionBase64": h.sign(unsigned, h.priv)}); rec.Code != 502 || errCode(out) != CodeUpstreamFailure {
		t.Fatalf("rpc failure = %d %v", rec.Code, out)
	}
}

func TestV1DemoStartRaisesLabelledAlertsAndPushes(t *testing.T) {
	h := newV1(t)
	h.do(t, "POST", "/v1/device", map[string]any{"wallet": h.wallet, "pushToken": "tok", "platform": "android"})

	rec, out := h.do(t, "POST", "/v1/demo/start", map[string]any{"wallet": h.wallet})
	if rec.Code != 202 || out["mint"] != DemoMint || out["pushMode"] != "test" {
		t.Fatalf("demo = %d %v", rec.Code, out)
	}
	h.srv.WaitForBackground()

	if len(h.notifier.msgs) != 2 || h.notifier.msgs[1].Level != "critical" || h.notifier.msgs[0].Mint != DemoMint {
		t.Fatalf("pushes = %+v", h.notifier.msgs)
	}
	_, detail := h.do(t, "GET", "/v1/token/"+DemoMint+"?wallet="+h.wallet, nil)
	if detail["demo"] != true || detail["symbol"] != "DEMO" || len(detail["alerts"].([]any)) != 2 {
		t.Fatalf("demo detail = %v", detail)
	}
	if detail["market"].(map[string]any)["liquidityUsd"].(float64) >= 10000 {
		t.Fatalf("demo market should reflect critical state: %v", detail["market"])
	}
	for _, a := range detail["alerts"].([]any) {
		if r := a.(map[string]any)["reason"].(string); r[:6] != "[Demo]" {
			t.Fatalf("demo alert not labelled: %q", r)
		}
	}
}

func TestV1DemoDisabled(t *testing.T) {
	h := newHarness(t) // Phase 1 harness: demo disabled by default
	if rec, _ := h.do(t, "POST", "/v1/demo/start", map[string]any{"wallet": wallet}); rec.Code != 403 {
		t.Fatalf("expected 403, got %d", rec.Code)
	}
}
