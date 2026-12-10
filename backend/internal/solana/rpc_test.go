package solana

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func rpcServer(t *testing.T, handle func(method string, params []json.RawMessage) string) *RPC {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		io.WriteString(w, `{"jsonrpc":"2.0","id":1,`+handle(req.Method, req.Params)+`}`)
	}))
	t.Cleanup(srv.Close)
	return NewRPC(srv.URL+"/?api-key=SECRET", srv.Client())
}

func TestTokenHoldingsSkipsZeroBalances(t *testing.T) {
	c := rpcServer(t, func(method string, params []json.RawMessage) string {
		if method != "getTokenAccountsByOwner" {
			t.Fatalf("method %s", method)
		}
		if strings.Contains(string(params[1]), Token2022Program) {
			return `"result":{"value":[]}`
		}
		return `"result":{"value":[
			{"account":{"data":{"parsed":{"info":{"mint":"M1","tokenAmount":{"amount":"1500","decimals":3,"uiAmountString":"1.5"}}}}}},
			{"account":{"data":{"parsed":{"info":{"mint":"M2","tokenAmount":{"amount":"0","decimals":6,"uiAmountString":"0"}}}}}}]}`
	})
	h, err := c.TokenHoldings(context.Background(), "owner")
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != 1 || h[0].Mint != "M1" || h[0].UIAmount != "1.5" || h[0].TokenProgram != TokenProgram {
		t.Fatalf("holdings = %+v", h)
	}
}

func TestSignatureStatusAndErrorsDoNotLeakURL(t *testing.T) {
	c := rpcServer(t, func(method string, _ []json.RawMessage) string {
		switch method {
		case "getSignatureStatuses":
			return `"result":{"value":[{"confirmationStatus":"confirmed","err":{"InstructionError":[0,"Custom"]}}]}`
		default:
			return `"error":{"code":-32002,"message":"Transaction simulation failed"}`
		}
	})
	st, err := c.SignatureStatus(context.Background(), "sig")
	if err != nil || !st.Found || st.ConfirmationStatus != "confirmed" || st.Err == "" {
		t.Fatalf("status = %+v, %v", st, err)
	}
	_, err = c.SendTransaction(context.Background(), "AAAA")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("expected RPC error without URL, got %v", err)
	}

	unreachable := NewRPC("http://127.0.0.1:1/?api-key=SECRET", nil)
	if _, err := unreachable.SendTransaction(context.Background(), "AAAA"); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("network error leaked URL: %v", err)
	}
}

// Regression: a wrong Token-2022 constant was only caught against the real RPC.
func TestProgramIDsAreValidPublicKeys(t *testing.T) {
	for _, id := range []string{TokenProgram, Token2022Program} {
		if _, err := DecodePublicKey(id); err != nil {
			t.Fatalf("%s is not a 32-byte public key: %v", id, err)
		}
	}
}

// M5: a slow RPC must time out with an error that does not leak the (keyed) URL.
func TestRPCTimeoutIsBoundedAndDoesNotLeakURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
	}))
	defer srv.Close()
	c := NewRPC(srv.URL+"/?api-key=SECRET", &http.Client{Timeout: 50 * time.Millisecond})
	start := time.Now()
	_, err := c.TokenHoldings(context.Background(), "owner")
	if err == nil || strings.Contains(err.Error(), "SECRET") || time.Since(start) > 250*time.Millisecond {
		t.Fatalf("timeout handling: err=%v after %v", err, time.Since(start))
	}
}
