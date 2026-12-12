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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Swastik221/Exit/backend/internal/alerting"
	"github.com/Swastik221/Exit/backend/internal/coingecko"
	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/jupiter"
	"github.com/Swastik221/Exit/backend/internal/market"
	"github.com/Swastik221/Exit/backend/internal/monitor"
	"github.com/Swastik221/Exit/backend/internal/push"
	"github.com/Swastik221/Exit/backend/internal/solana"
	"github.com/Swastik221/Exit/backend/internal/store"
)

// ---- fakes -------------------------------------------------------------------

type fakeChain struct {
	mu       sync.Mutex // read by background sell confirmation
	holdings []solana.TokenHolding
	sent     []string
	status   solana.SignatureStatus
	sendErr  error
	tx       solana.TxDetails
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
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status, nil
}
func (f *fakeChain) Transaction(context.Context, string) (solana.TxDetails, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tx, nil
}

// set changes what the chain reports, safely against background confirmation.
func (f *fakeChain) set(status solana.SignatureStatus, tx solana.TxDetails) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.tx = status, tx
}

// fakePools serves two pools for any mint (token is base in P1, quote in P2).
type fakePools struct{}

func (fakePools) Mode() coingecko.Mode { return "test" }
func (fakePools) TokenPools(_ context.Context, mint string) ([]coingecko.Pool, error) {
	return []coingecko.Pool{
		{Address: "P1", DEX: "raydium", BaseMint: mint, QuoteMint: sol, BasePriceUSD: 1.5, QuotePriceUSD: 60, ReserveUSD: 1000,
			VolumeUSD24h: 10, Txns: map[string]coingecko.TxnCounts{"h1": {Buys: 2, Sells: 5}}},
		{Address: "P2", DEX: "orca", BaseMint: sol, QuoteMint: mint, BasePriceUSD: 60, QuotePriceUSD: 1.4, ReserveUSD: 3000,
			VolumeUSD24h: 20, Txns: map[string]coingecko.TxnCounts{"h1": {Buys: 1, Sells: 1}}},
	}, nil
}

// signingSwap builds a real v0-shaped transaction with the user as fee payer.
type signingSwap struct {
	msg    []byte
	prices map[string]jupiter.Price
}

func (s *signingSwap) Quote(_ context.Context, r jupiter.QuoteRequest) (jupiter.Quote, error) {
	return jupiter.Quote{InputMint: r.InputMint, OutputMint: r.OutputMint, InAmount: r.Amount, OutAmount: "9",
		OtherAmountThreshold: "8", SlippageBps: r.SlippageBps}, nil
}
func (s *signingSwap) Prices(context.Context, ...string) (map[string]jupiter.Price, error) {
	return s.prices, nil // nil by default: assessment must degrade gracefully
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
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	clock := func() time.Time { return h.now }
	engine := monitor.New(st, market.NewIngestor(fakePools{}, time.Nanosecond, clock),
		&alerting.Service{Store: st, Notifier: h.notifier, Log: log},
		monitor.Config{Skip: func(m string) bool { return m == DemoMint }, DisableEngineAlerts: true,
			Position: func(_ context.Context, _, mint string, price float64) (float64, bool) {
				return DemoPositionUSD(mint, price)
			}}, log, clock)
	h.srv = New(Options{
		Store: st, Swap: h.swap, Chain: h.chain, Notifier: h.notifier,
		Intel: engine, MarketMode: "test",
		DefaultExitMint: sol, DefaultSlippageBps: 300,
		ConfirmEvery: time.Millisecond,
		DemoEnabled:  true, DemoSteps: []DemoStep{
			{LPRemaining: 0.85, Buys: 5, Sells: 40},  // -15% => elevated
			{LPRemaining: 0.70, Buys: 2, Sells: 90},  // -30% => significant
			{LPRemaining: 0.30, Buys: 0, Sells: 150}, // -70% => critical
		},
		Logger: log,
		Now:    clock,
	})
	return h
}

// ---- tests -------------------------------------------------------------------

func TestV1DeviceAndHealthModes(t *testing.T) {
	h := newV1(t)
	if rec, out := h.do(t, "POST", "/v1/device", map[string]any{"pubkey": h.wallet, "fcmToken": "t"}); rec.Code != 204 {
		t.Fatalf("device = %d %v", rec.Code, out)
	}
	_, out := h.do(t, "GET", "/healthz", nil)
	if out["push"] != "test" || out["market"] != "test" || out["demo"] != true || out["engine"] != true {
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
	// Legacy market block (M2 contract) is still filled, now from the engine.
	m := out["market"].(map[string]any)
	if m["liquidityUsd"].(float64) != 4000 || m["topPoolDex"] != "orca" || m["sells1h"].(float64) != 6 || m["poolCount"].(float64) != 2 {
		t.Fatalf("market aggregate = %v", m)
	}
	// M3 intelligence block.
	in := out["intelligence"].(map[string]any)
	cls := in["classification"].(map[string]any)
	if in["freshness"].(map[string]any)["status"] != "fresh" || cls["status"] != "normal" || in["iceThickness"] == nil {
		t.Fatalf("intelligence = %v", in)
	}
	exit := in["exit"].(map[string]any)
	if exit["safeExitUsd"] == nil || len(exit["estimates"].([]any)) != 4 {
		t.Fatalf("exit = %v", exit)
	}
	if len(cls["explanation"].([]any)) == 0 {
		t.Fatal("classification must explain itself")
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

	h.srv.WaitForBackground() // background confirmation gave up: nothing on chain yet
	h.chain.set(solana.SignatureStatus{Found: true, ConfirmationStatus: "confirmed"}, solana.TxDetails{})
	if _, st := h.do(t, "GET", "/v1/sell/"+sig, nil); st["status"] != "confirmed" {
		t.Fatalf("status = %v", st)
	}
	h.chain.set(solana.SignatureStatus{Found: true, ConfirmationStatus: "finalized"}, solana.TxDetails{})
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

func TestV1DemoStartRunsThroughEngineWithLabelledAlerts(t *testing.T) {
	h := newV1(t)
	h.do(t, "POST", "/v1/device", map[string]any{"wallet": h.wallet, "pushToken": "tok", "platform": "android"})

	for run := 0; run < 2; run++ { // repeatable: a second run resets the scenario
		h.notifier.msgs = nil
		rec, out := h.do(t, "POST", "/v1/demo/start", map[string]any{"wallet": h.wallet})
		if rec.Code != 202 || out["mint"] != DemoMint || out["pushMode"] != "test" {
			t.Fatalf("demo = %d %v", rec.Code, out)
		}
		h.srv.WaitForBackground()

		levels := []string{}
		for _, m := range h.notifier.msgs {
			levels = append(levels, m.Level)
			if m.Mint != DemoMint || !strings.HasPrefix(m.Title, "[Demo] The ice is cracking under $") || m.Extra["watchId"] == "" || m.Extra["thicknessAfter"] == "" {
				t.Fatalf("push not labelled: %+v", m)
			}
		}
		// One trigger type: the watch's liquidity_drop rule fires once, on the
		// second poll below the threshold (-30% then -70% => one critical alert).
		if strings.Join(levels, ",") != "critical" {
			t.Fatalf("run %d escalation = %v", run, levels)
		}
	}

	_, detail := h.do(t, "GET", "/v1/token/"+DemoMint+"?wallet="+h.wallet, nil)
	in := detail["intelligence"].(map[string]any)
	if detail["demo"] != true || in["demo"] != true || in["classification"].(map[string]any)["status"] != "critical" {
		t.Fatalf("demo detail = %v", detail)
	}
	if liq := in["liquidity"].(map[string]any)["usd"].(float64); liq > 60_000 {
		t.Fatalf("demo liquidity should reflect the pull: %v", liq)
	}
	for _, a := range detail["alerts"].([]any) {
		al := a.(map[string]any)
		if !strings.HasPrefix(al["reason"].(string), "[Demo] Liquidity down") || al["source"] != "demo" || al["measurements"] == nil {
			t.Fatalf("demo alert not labelled or missing measurements: %v", al)
		}
	}
}

func TestV1DemoDisabled(t *testing.T) {
	h := newHarness(t) // Phase 1 harness: demo disabled by default
	if rec, _ := h.do(t, "POST", "/v1/demo/start", map[string]any{"wallet": wallet}); rec.Code != 403 {
		t.Fatalf("expected 403, got %d", rec.Code)
	}
}
