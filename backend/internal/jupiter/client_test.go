package jupiter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const (
	mintIn  = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
	mintOut = "So11111111111111111111111111111111111111112"
	user    = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM"
)

const quoteJSON = `{"inputMint":"` + mintIn + `","outputMint":"` + mintOut + `","inAmount":"1000000","outAmount":"5000","otherAmountThreshold":"4850","slippageBps":300,"priceImpactPct":"0.01","routePlan":[{"swapInfo":{"label":"Raydium"}}],"extra":"kept"}`

func TestQuoteAndSwap(t *testing.T) {
	var swapBody map[string]json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "k" {
			t.Errorf("missing api key header")
		}
		switch r.URL.Path {
		case "/quote":
			if r.URL.Query().Get("amount") != "1000000" || r.URL.Query().Get("slippageBps") != "300" {
				t.Errorf("bad query %s", r.URL.RawQuery)
			}
			io.WriteString(w, quoteJSON)
		case "/swap":
			json.NewDecoder(r.Body).Decode(&swapBody)
			io.WriteString(w, `{"swapTransaction":"AQID","lastValidBlockHeight":123}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := New(srv.URL, "k", srv.Client())
	q, err := c.Quote(context.Background(), QuoteRequest{InputMint: mintIn, OutputMint: mintOut, Amount: "1000000", SlippageBps: 300})
	if err != nil {
		t.Fatal(err)
	}
	if q.OutAmount != "5000" || len(q.RouteLabels()) != 1 || q.RouteLabels()[0] != "Raydium" {
		t.Fatalf("unexpected quote %+v", q)
	}

	tx, err := c.BuildSwapTransaction(context.Background(), q, user)
	if err != nil {
		t.Fatal(err)
	}
	if tx.TransactionBase64 != "AQID" || tx.LastValidBlockHeight != 123 {
		t.Fatalf("unexpected tx %+v", tx)
	}
	// The raw quote (including unknown fields) must be forwarded verbatim.
	if string(swapBody["quoteResponse"]) != quoteJSON {
		t.Fatalf("quote not forwarded verbatim: %s", swapBody["quoteResponse"])
	}
	if string(swapBody["userPublicKey"]) != `"`+user+`"` {
		t.Fatalf("wrong userPublicKey: %s", swapBody["userPublicKey"])
	}
}

func TestQuoteMismatchRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, quoteJSON)
	}))
	defer srv.Close()
	_, err := New(srv.URL, "", srv.Client()).Quote(context.Background(), QuoteRequest{InputMint: mintOut, OutputMint: mintIn, Amount: "1", SlippageBps: 50})
	if err == nil {
		t.Fatal("expected mismatch error")
	}
}

func TestAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"no route"}`, http.StatusBadRequest)
	}))
	defer srv.Close()
	_, err := New(srv.URL, "", srv.Client()).Quote(context.Background(), QuoteRequest{InputMint: mintIn, OutputMint: mintOut, Amount: "1", SlippageBps: 50})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest {
		t.Fatalf("expected APIError 400, got %v", err)
	}
}

func TestNoRouteErrorsAreTyped(t *testing.T) {
	for _, code := range []string{"COULD_NOT_FIND_ANY_ROUTE", "TOKEN_NOT_TRADABLE"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":"x","errorCode":"`+code+`"}`)
		}))
		_, err := New(srv.URL, "", srv.Client()).Quote(context.Background(), QuoteRequest{InputMint: mintIn, OutputMint: mintOut, Amount: "1", SlippageBps: 50})
		srv.Close()
		if !errors.Is(err, ErrNoRoute) {
			t.Fatalf("%s: expected ErrNoRoute, got %v", code, err)
		}
	}
}

func TestTimeoutIsAnErrorNotAQuote(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		io.WriteString(w, quoteJSON)
	}))
	defer srv.Close()
	c := New(srv.URL, "", &http.Client{Timeout: 50 * time.Millisecond})
	if _, err := c.Quote(context.Background(), QuoteRequest{InputMint: mintIn, OutputMint: mintOut, Amount: "1", SlippageBps: 50}); err == nil {
		t.Fatal("expected timeout error")
	}
}

func TestPrices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"`+mintIn+`":{"usdPrice":0.5,"decimals":6,"blockId":9},"`+mintOut+`":null}`)
	}))
	defer srv.Close()
	p, err := New("", "", srv.Client()).WithPriceURL(srv.URL).Prices(context.Background(), mintIn, mintOut)
	if err != nil || p[mintIn].USD != 0.5 || p[mintIn].Decimals != 6 || len(p) != 1 {
		t.Fatalf("prices = %+v %v", p, err)
	}
}
