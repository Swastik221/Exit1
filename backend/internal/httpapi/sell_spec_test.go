package httpapi

import (
	"bytes"
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/jupiter"
	"github.com/Swastik221/Exit/backend/internal/solana"
)

// Build spec sell flow: quote returns the unsigned transaction (built at tap
// time); the wallet signs AND sends it; /sell/submit {quoteId, signature}
// only records it; the backend confirms against RPC, records what arrived and
// re-prices the sold tokens an hour later.

// specMint is the long-tail token being sold (any valid address; not USDC).
const specMint = "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263"

func (h *v1Harness) specQuote(t *testing.T, extra map[string]any) map[string]any {
	t.Helper()
	body := map[string]any{"pubkey": h.wallet, "mint": specMint, "amountRaw": "1000", "outputMint": domain.MintUSDC}
	for k, v := range extra {
		body[k] = v
	}
	rec, q := h.do(t, "POST", "/v1/sell/quote", body)
	if rec.Code != 200 {
		t.Fatalf("quote = %d %v", rec.Code, q)
	}
	return q
}

func sigOf(b byte) string { return solana.EncodeBase58(bytes.Repeat([]byte{b}, 64)) }

// landed is what a successful sell of 2.5 tokens for 3.75 USDC looks like on chain.
func (h *v1Harness) landed(feePayer string) solana.TxDetails {
	return solana.TxDetails{
		Found: true, Slot: 321, FeePayer: feePayer,
		Pre: []solana.TokenBalance{
			{Mint: specMint, Owner: h.wallet, Amount: "2500000", Decimals: 6},
			{Mint: domain.MintUSDC, Owner: h.wallet, Amount: "1000000", Decimals: 6},
		},
		Post: []solana.TokenBalance{
			{Mint: domain.MintUSDC, Owner: h.wallet, Amount: "4750000", Decimals: 6},
		},
	}
}

func TestSpecQuoteReturnsUnsignedTransactionBuiltAtTapTime(t *testing.T) {
	h := newV1(t)
	q := h.specQuote(t, map[string]any{"alertId": 7})
	if q["unsignedTxBase64"] == "" || q["unsignedTxBase64"] == nil || q["lastValidBlockHeight"].(float64) != 100 {
		t.Fatalf("quote must carry the unsigned transaction: %v", q)
	}
	if q["routeLabel"] == nil || q["expiresAt"] == nil || q["slippageBps"] == nil || q["priceImpactPct"] == nil {
		t.Fatalf("spec fields missing: %v", q)
	}
	if q["outUsdc"].(float64) != 0.000009 { // signingSwap quotes 9 raw units out
		t.Fatalf("outUsdc = %v", q["outUsdc"])
	}
	_, viaSOL := h.do(t, "POST", "/v1/sell/quote", map[string]any{"pubkey": h.wallet, "mint": specMint, "amountRaw": "1000"})
	if viaSOL["outUsdc"] != nil { // harness default exit is SOL
		t.Fatalf("outUsdc must be null when the output is not USDC: %v", viaSOL["outUsdc"])
	}
	// Built for the wallet, unsigned: the signature slot is empty.
	if exp := h.now.Add(60 * time.Second).UTC().Format(time.RFC3339); q["expiresAt"] != exp {
		t.Fatalf("expiresAt = %v, want %s", q["expiresAt"], exp)
	}
	// Conflicting aliases are refused.
	if rec, _ := h.do(t, "POST", "/v1/sell/quote", map[string]any{"pubkey": h.wallet, "wallet": wallet, "mint": specMint, "amountRaw": "1"}); rec.Code != 400 {
		t.Fatalf("conflicting pubkey/wallet should be 400, got %d", rec.Code)
	}
}

func TestSpecSubmitRecordsConfirmsAndReprices(t *testing.T) {
	h := newV1(t)
	q := h.specQuote(t, map[string]any{"alertId": 7})
	h.chain.set(solana.SignatureStatus{Found: true, ConfirmationStatus: "confirmed"}, h.landed(h.wallet))

	sig := sigOf(5)
	rec, sell := h.do(t, "POST", "/v1/sell/submit", map[string]any{"quoteId": q["quoteId"], "signature": sig, "pubkey": h.wallet})
	if rec.Code != 202 || sell["source"] != "wallet" || sell["signature"] != sig || sell["alertId"].(float64) != 7 {
		t.Fatalf("submit = %d %v", rec.Code, sell)
	}
	if len(h.chain.sent) != 0 {
		t.Fatal("the wallet sends; the backend must not relay anything")
	}
	h.srv.WaitForBackground()

	_, st := h.do(t, "GET", "/v1/sell/"+sig, nil)
	if st["confirmed"] != true || st["slot"].(float64) != 321 || st["outUsdc"].(float64) != 3.75 || st["soldTokens"].(float64) != 2.5 {
		t.Fatalf("status = %v", st)
	}
	if st["repriceDueAt"] != h.now.Add(time.Hour).UTC().Format(time.RFC3339) {
		t.Fatalf("reprice not scheduled an hour out: %v", st["repriceDueAt"])
	}

	// Idempotent retry by the same wallet; refused for another wallet.
	if rec, again := h.do(t, "POST", "/v1/sell/submit", map[string]any{"quoteId": q["quoteId"], "signature": sig, "pubkey": h.wallet}); rec.Code != 202 || again["slot"].(float64) != 321 {
		t.Fatalf("retry = %d %v", rec.Code, again)
	}
	if rec, _ := h.do(t, "POST", "/v1/sell/submit", map[string]any{"quoteId": q["quoteId"], "signature": sig, "pubkey": wallet}); rec.Code != 409 {
		t.Fatalf("another wallet claiming the signature should be 409, got %d", rec.Code)
	}

	// Not due yet: nothing changes.
	h.swap.prices = map[string]jupiter.Price{specMint: {USD: 0.5}}
	h.srv.repriceDue(context.Background())
	if _, st := h.do(t, "GET", "/v1/sell/"+sig, nil); st["savedUsd"] != nil {
		t.Fatalf("re-priced too early: %v", st)
	}
	// An hour later the 2.5 tokens are worth $1.25: the exit saved $2.50.
	h.now = h.now.Add(time.Hour)
	h.srv.repriceDue(context.Background())
	_, st = h.do(t, "GET", "/v1/sell/"+sig, nil)
	if st["valueLaterUsd"].(float64) != 1.25 || st["savedUsd"].(float64) != 2.5 {
		t.Fatalf("reprice = %v", st)
	}
}

func TestSpecSubmitRefusesTransactionsThisWalletDidNotPay(t *testing.T) {
	h := newV1(t)
	q := h.specQuote(t, nil)
	h.chain.set(solana.SignatureStatus{Found: true, ConfirmationStatus: "finalized"}, h.landed(wallet))
	sig := sigOf(6)
	if rec, _ := h.do(t, "POST", "/v1/sell/submit", map[string]any{"quoteId": q["quoteId"], "signature": sig, "pubkey": h.wallet}); rec.Code != 202 {
		t.Fatalf("submit = %d", rec.Code)
	}
	h.srv.WaitForBackground()
	_, st := h.do(t, "GET", "/v1/sell/"+sig, nil)
	if st["status"] != "failed" || st["confirmed"] != false || st["outUsdc"] != nil {
		t.Fatalf("a transaction paid by another wallet must not be attributed: %v", st)
	}
}

func TestSpecSubmitFailedOnChain(t *testing.T) {
	h := newV1(t)
	q := h.specQuote(t, nil)
	h.chain.set(solana.SignatureStatus{Found: true, ConfirmationStatus: "confirmed", Err: `{"InstructionError":[3,{"Custom":6001}]}`}, solana.TxDetails{})
	sig := sigOf(8)
	h.do(t, "POST", "/v1/sell/submit", map[string]any{"quoteId": q["quoteId"], "signature": sig, "pubkey": h.wallet})
	h.srv.WaitForBackground()
	if _, st := h.do(t, "GET", "/v1/sell/"+sig, nil); st["status"] != "failed" || st["error"] == "" || st["confirmed"] != false {
		t.Fatalf("status = %v", st)
	}
}

func TestSpecSubmitValidation(t *testing.T) {
	h := newV1(t)
	q := h.specQuote(t, nil)
	cases := []struct {
		body map[string]any
		code int
	}{
		{map[string]any{"quoteId": q["quoteId"], "signature": "notasig", "pubkey": h.wallet}, 400},
		{map[string]any{"quoteId": "nope", "signature": sigOf(9), "pubkey": h.wallet}, 410},
		{map[string]any{"quoteId": q["quoteId"], "signature": sigOf(9), "pubkey": wallet}, 410}, // quote belongs to another wallet
		{map[string]any{"quoteId": q["quoteId"], "signature": sigOf(9), "signedTransactionBase64": "AQID", "pubkey": h.wallet}, 400},
		{map[string]any{"quoteId": q["quoteId"], "pubkey": h.wallet}, 400},
	}
	for i, c := range cases {
		if rec, out := h.do(t, "POST", "/v1/sell/submit", c.body); rec.Code != c.code {
			t.Errorf("case %d: got %d %v, want %d", i, rec.Code, out, c.code)
		}
	}
	// A wallet that lingers past the signing window can still be recorded (submit grace).
	h.now = h.now.Add(5 * time.Minute)
	if rec, _ := h.do(t, "POST", "/v1/sell/submit", map[string]any{"quoteId": q["quoteId"], "signature": sigOf(10), "pubkey": h.wallet}); rec.Code != 202 {
		t.Fatalf("late submit within grace should be 202, got %d", rec.Code)
	}
	h.srv.WaitForBackground()
}

func TestSpecContractNames(t *testing.T) {
	h := newV1(t)
	rec, w := h.do(t, "POST", "/v1/watch", map[string]any{"pubkey": h.wallet, "mint": specMint,
		"rule": map[string]any{"type": "liquidity_drop", "dropPct": 25, "windowMin": 60}})
	if rec.Code != 201 || w["watchId"] == nil || w["watchId"] != w["id"] {
		t.Fatalf("watch = %d %v", rec.Code, w)
	}
	_, hold := h.do(t, "GET", "/v1/wallet/"+h.wallet+"/holdings", nil)
	if _, ok := hold["positions"].([]any); !ok || hold["asOf"] == nil {
		t.Fatalf("holdings = %v", hold)
	}
	rec, demo := h.do(t, "POST", "/v1/demo/start", map[string]any{"pubkey": h.wallet})
	if rec.Code != 202 || demo["runId"] == "" || demo["runId"] == nil {
		t.Fatalf("demo = %d %v", rec.Code, demo)
	}
	h.srv.WaitForBackground()
	// A tap on the demo alert is recorded for the latency budget.
	_, alerts := h.do(t, "GET", "/v1/wallet/"+h.wallet+"/alerts", nil)
	items := alerts["items"].([]any)
	if len(items) == 0 {
		t.Fatal("demo raised no alert")
	}
	id := int64(items[0].(map[string]any)["id"].(float64))
	if rec, _ := h.do(t, "GET", "/v1/token/"+DemoMint+"?wallet="+h.wallet+"&alertId="+strconv.FormatInt(id, 10), nil); rec.Code != 200 {
		t.Fatalf("token detail = %d", rec.Code)
	}
}
