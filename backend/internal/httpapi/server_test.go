package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/jupiter"
	"github.com/Swastik221/Exit/backend/internal/store"
)

const (
	wallet = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM"
	other  = "4Nd1mBQtrMJVYVfKf2PJy9NZUZdTAsp7D4xWLs4gDB4T"
	mint   = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
	sol    = "So11111111111111111111111111111111111111112"
)

type fakeSwap struct {
	prices   map[string]jupiter.Price
	quoteErr error
	// Re-quote behaviour (M5): when set, quotes after the first use these values.
	quoteCalls  int
	freshOut    string
	freshImpact string
	builtFor    string
	buildCall   int
}

func (f *fakeSwap) Quote(_ context.Context, r jupiter.QuoteRequest) (jupiter.Quote, error) {
	if f.quoteErr != nil {
		return jupiter.Quote{}, f.quoteErr
	}
	f.quoteCalls++
	out, impact := "42", "0.1"
	if f.quoteCalls > 1 && f.freshOut != "" {
		out = f.freshOut
	}
	if f.quoteCalls > 1 && f.freshImpact != "" {
		impact = f.freshImpact
	}
	return jupiter.Quote{InputMint: r.InputMint, OutputMint: r.OutputMint, InAmount: r.Amount, OutAmount: out,
		OtherAmountThreshold: "40", SlippageBps: r.SlippageBps, PriceImpactPct: impact}, nil
}

func (f *fakeSwap) Prices(context.Context, ...string) (map[string]jupiter.Price, error) {
	return f.prices, nil // nil by default: assessment reports prices_unavailable
}

func (f *fakeSwap) BuildSwapTransaction(_ context.Context, _ jupiter.Quote, user string) (jupiter.SwapTransaction, error) {
	f.buildCall++
	f.builtFor = user
	return jupiter.SwapTransaction{TransactionBase64: "AQID", LastValidBlockHeight: 7}, nil
}

type harness struct {
	srv   *Server
	store *store.Store
	swap  *fakeSwap
	now   time.Time
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := &harness{store: st, swap: &fakeSwap{}, now: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	h.srv = New(Options{
		Store: st, Swap: h.swap, DefaultExitMint: sol, DefaultSlippageBps: 300, QuoteTTL: 30 * time.Second,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:    func() time.Time { return h.now },
	})
	return h
}

func (h *harness) do(t *testing.T, method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	rec := httptest.NewRecorder()
	h.srv.ServeHTTP(rec, httptest.NewRequest(method, path, &buf))
	var out map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("response is not JSON: %s", rec.Body.String())
		}
	}
	return rec, out
}

func errCode(out map[string]any) string {
	e, _ := out["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func TestHealth(t *testing.T) {
	h := newHarness(t)
	rec, out := h.do(t, "GET", "/healthz", nil)
	if rec.Code != 200 || out["status"] != "ok" || out["database"] != "ok" {
		t.Fatalf("health = %d %v", rec.Code, out)
	}
	if rec.Header().Get("X-Request-ID") == "" {
		t.Fatal("missing X-Request-ID")
	}
}

func TestUnknownRouteUsesErrorEnvelope(t *testing.T) {
	rec, out := newHarness(t).do(t, "GET", "/nope", nil)
	if rec.Code != 404 || errCode(out) != CodeNotFound {
		t.Fatalf("got %d %v", rec.Code, out)
	}
}

func TestRegisterDeviceValidation(t *testing.T) {
	h := newHarness(t)
	cases := []map[string]any{
		{"wallet": "bad", "pushToken": "t", "platform": "android"},
		{"wallet": wallet, "pushToken": "", "platform": "android"},
		{"wallet": wallet, "pushToken": "t", "platform": "windows"},
		{"wallet": wallet, "pushToken": "t", "platform": "android", "privateKey": "x"}, // unknown field rejected
	}
	for i, c := range cases {
		if rec, out := h.do(t, "POST", "/v1/devices", c); rec.Code != 400 || errCode(out) != CodeInvalidRequest {
			t.Errorf("case %d: got %d %v", i, rec.Code, out)
		}
	}
	rec, out := h.do(t, "POST", "/v1/devices", map[string]any{"wallet": wallet, "pushToken": "tok", "platform": "android"})
	if rec.Code != 204 {
		t.Fatalf("register = %d %v", rec.Code, out)
	}
	// Build spec names; conflicting aliases are refused.
	if rec, _ := h.do(t, "POST", "/v1/device", map[string]any{"pubkey": wallet, "fcmToken": "tok2"}); rec.Code != 204 {
		t.Fatalf("spec register = %d", rec.Code)
	}
	if rec, _ := h.do(t, "POST", "/v1/device", map[string]any{"pubkey": wallet, "fcmToken": "a", "pushToken": "b"}); rec.Code != 400 {
		t.Fatalf("conflicting token aliases = %d", rec.Code)
	}
	if devs, _ := h.store.DevicesForWallet(context.Background(), wallet); len(devs) != 2 {
		t.Fatalf("devices = %v", devs)
	}
}

func TestWatchlistAndAlerts(t *testing.T) {
	h := newHarness(t)
	base := "/v1/wallets/" + wallet

	if rec, _ := h.do(t, "POST", base+"/watchlist", map[string]any{"mint": mint}); rec.Code != 201 {
		t.Fatalf("add = %d", rec.Code)
	}
	rec, out := h.do(t, "GET", base+"/watchlist", nil)
	if items := out["items"].([]any); rec.Code != 200 || len(items) != 1 {
		t.Fatalf("list = %d %v", rec.Code, out)
	}

	if _, err := h.store.InsertAlert(context.Background(), mint, domain.RiskCritical, "liquidity removed"); err != nil {
		t.Fatal(err)
	}
	_, out = h.do(t, "GET", base+"/alerts?limit=10", nil)
	if items := out["items"].([]any); len(items) != 1 {
		t.Fatalf("alerts = %v", out)
	}
	if rec, _ := h.do(t, "GET", base+"/alerts?limit=0", nil); rec.Code != 400 {
		t.Fatalf("limit=0 should be 400, got %d", rec.Code)
	}

	if rec, _ := h.do(t, "DELETE", base+"/watchlist/"+mint, nil); rec.Code != 204 {
		t.Fatalf("delete = %d", rec.Code)
	}
	if rec, out := h.do(t, "DELETE", base+"/watchlist/"+mint, nil); rec.Code != 404 || errCode(out) != CodeNotFound {
		t.Fatalf("second delete = %d %v", rec.Code, out)
	}
	_, out = h.do(t, "GET", base+"/watchlist", nil)
	if items := out["items"].([]any); len(items) != 0 {
		t.Fatalf("watchlist should be empty JSON array, got %v", out)
	}
}

func TestExitQuoteAndUnsignedTransaction(t *testing.T) {
	h := newHarness(t)
	rec, q := h.do(t, "POST", "/v1/exit/quote", map[string]any{"wallet": wallet, "inputMint": mint, "amount": "1000"})
	if rec.Code != 200 || q["outputMint"] != sol || q["slippageBps"].(float64) != 300 || q["quoteId"] == "" {
		t.Fatalf("quote = %d %v", rec.Code, q)
	}
	id := q["quoteId"].(string)

	// Another wallet cannot redeem this quote.
	if rec, out := h.do(t, "POST", "/v1/exit/transaction", map[string]any{"wallet": other, "quoteId": id}); rec.Code != 410 || errCode(out) != CodeQuoteExpired {
		t.Fatalf("foreign wallet = %d %v", rec.Code, out)
	}

	// take() consumed it above, so get a fresh one.
	_, q = h.do(t, "POST", "/v1/exit/quote", map[string]any{"wallet": wallet, "inputMint": mint, "amount": "1000"})
	id = q["quoteId"].(string)
	rec, tx := h.do(t, "POST", "/v1/exit/transaction", map[string]any{"wallet": wallet, "quoteId": id})
	if rec.Code != 200 || tx["transactionBase64"] != "AQID" || h.swap.builtFor != wallet {
		t.Fatalf("tx = %d %v", rec.Code, tx)
	}
	// Single use.
	if rec, _ := h.do(t, "POST", "/v1/exit/transaction", map[string]any{"wallet": wallet, "quoteId": id}); rec.Code != 410 {
		t.Fatalf("reuse should be 410, got %d", rec.Code)
	}
}

func TestExitQuoteExpires(t *testing.T) {
	h := newHarness(t)
	_, q := h.do(t, "POST", "/v1/exit/quote", map[string]any{"wallet": wallet, "inputMint": mint, "amount": "1000"})
	h.now = h.now.Add(61 * time.Second)
	if rec, _ := h.do(t, "POST", "/v1/exit/transaction", map[string]any{"wallet": wallet, "quoteId": q["quoteId"]}); rec.Code != 410 {
		t.Fatalf("expired quote should be 410, got %d", rec.Code)
	}
	if h.swap.buildCall != 1 { // the one built at quote (tap) time
		t.Fatal("must not build another transaction for an expired quote")
	}
}

func TestExitQuoteValidationAndUpstream(t *testing.T) {
	h := newHarness(t)
	bad := []map[string]any{
		{"wallet": wallet, "inputMint": mint, "amount": "0"},
		{"wallet": wallet, "inputMint": sol, "amount": "1"}, // same as default output
		{"wallet": wallet, "inputMint": mint, "amount": "1", "slippageBps": 9000},
	}
	for i, b := range bad {
		if rec, _ := h.do(t, "POST", "/v1/exit/quote", b); rec.Code != 400 {
			t.Errorf("case %d: got %d", i, rec.Code)
		}
	}
	h.swap.quoteErr = errors.New("boom")
	if rec, out := h.do(t, "POST", "/v1/exit/quote", map[string]any{"wallet": wallet, "inputMint": mint, "amount": "1"}); rec.Code != http.StatusBadGateway || errCode(out) != CodeUpstreamFailure {
		t.Fatalf("upstream = %d %v", rec.Code, out)
	}
}

func TestHighCostQuoteRequiresAcknowledgementAndNoRouteIs422(t *testing.T) {
	h := newHarness(t)
	// Fake quote: 1000 units ($1000 at $1, 0 decimals) → 42 SOL lamports-units valued ≈ $0 => ~100% cost.
	h.swap.prices = map[string]jupiter.Price{mint: {USD: 1, Decimals: 0}, sol: {USD: 1, Decimals: 0}}
	_, q := h.do(t, "POST", "/v1/exit/quote", map[string]any{"wallet": wallet, "inputMint": mint, "amount": "1000"})
	a := q["assessment"].(map[string]any)
	if a["requiresAcknowledgement"] != true || q["quotedAt"] == nil || q["disclaimer"] == "" {
		t.Fatalf("quote = %v", q)
	}
	id := q["quoteId"]
	rec, out := h.do(t, "POST", "/v1/sell/transaction", map[string]any{"wallet": wallet, "quoteId": id})
	if rec.Code != 409 || errCode(out) != CodeAcknowledgementRequired {
		t.Fatalf("unacknowledged build: %d %v", rec.Code, out)
	}
	// The 409 did not consume the quote; acknowledging succeeds.
	if rec, _ := h.do(t, "POST", "/v1/sell/transaction", map[string]any{"wallet": wallet, "quoteId": id, "acknowledgeWarnings": true}); rec.Code != 200 {
		t.Fatalf("acknowledged build: %d", rec.Code)
	}

	h.swap.quoteErr = &jupiter.APIError{Status: 400, ErrorCode: "COULD_NOT_FIND_ANY_ROUTE"}
	if rec, out := h.do(t, "POST", "/v1/sell/quote", map[string]any{"wallet": wallet, "inputMint": mint, "amount": "1"}); rec.Code != 422 || errCode(out) != CodeNoRoute {
		t.Fatalf("no route: %d %v", rec.Code, out)
	}
}

// ---- M5: quote re-validation before transaction construction ------------------

func TestTransactionIsRevalidatedAgainstAFreshQuote(t *testing.T) {
	cases := []struct {
		name        string
		freshOut    string
		freshImpact string
		wantCode    int
	}{
		{"unchanged", "", "", 200},
		{"better price", "50", "", 200},
		{"fresh output below reviewed minimum", "39", "", 409},
		{"impact rose past acknowledgement threshold", "", "0.2", 409},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.swap.freshOut, h.swap.freshImpact = c.freshOut, c.freshImpact
			_, q := h.do(t, "POST", "/v1/sell/quote", map[string]any{"wallet": wallet, "inputMint": mint, "amount": "1000"})
			rec, out := h.do(t, "POST", "/v1/sell/transaction", map[string]any{"wallet": wallet, "quoteId": q["quoteId"]})
			if rec.Code != c.wantCode {
				t.Fatalf("got %d %v", rec.Code, out)
			}
			if c.wantCode == 409 {
				if errCode(out) != CodeQuoteChanged || h.swap.buildCall != 1 { // only the quote-time build
					t.Fatalf("stale quote must not build a transaction: %v builds=%d", out, h.swap.buildCall)
				}
				// The stale quote is gone: retrying it cannot silently proceed.
				if rec, _ := h.do(t, "POST", "/v1/sell/transaction", map[string]any{"wallet": wallet, "quoteId": q["quoteId"]}); rec.Code != 410 {
					t.Fatalf("stale quote reusable: %d", rec.Code)
				}
				return
			}
			// Built from the REVIEWED quote: its minimum is what the user saw.
			if out["minOutAmount"] != "40" || out["revalidatedAt"] == nil || out["revalidatedOutAmount"] == "" {
				t.Fatalf("transaction = %v", out)
			}
		})
	}
}

func TestRevalidationNoRouteIsQuoteChanged(t *testing.T) {
	h := newHarness(t)
	_, q := h.do(t, "POST", "/v1/sell/quote", map[string]any{"wallet": wallet, "inputMint": mint, "amount": "1000"})
	h.swap.quoteErr = &jupiter.APIError{Status: 400, ErrorCode: "COULD_NOT_FIND_ANY_ROUTE"}
	if rec, out := h.do(t, "POST", "/v1/sell/transaction", map[string]any{"wallet": wallet, "quoteId": q["quoteId"]}); rec.Code != 409 || errCode(out) != CodeQuoteChanged {
		t.Fatalf("no route at build: %d %v", rec.Code, out)
	}
	if h.swap.buildCall != 1 { // only the quote-time build
		t.Fatal("no transaction may be built without a route")
	}
}
