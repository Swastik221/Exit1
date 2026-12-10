package coingecko

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTokenPools(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-cg-pro-api-key") != "key" {
			t.Errorf("missing api key header")
		}
		if r.URL.Path != "/onchain/networks/solana/tokens/MINT/pools" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		io.WriteString(w, `{"data":[{"attributes":{"address":"POOL","name":"X / SOL","base_token_price_usd":"0.0123",
			"reserve_in_usd":"45678.9","pool_created_at":"2026-12-01T00:00:00Z","volume_usd":{"h24":"1000.5"},
			"price_change_percentage":{"h1":"-12.5"},"transactions":{"h1":{"buys":3,"sells":40}}},
			"relationships":{"dex":{"data":{"id":"raydium"}}}}]}`)
	}))
	defer srv.Close()

	pools, err := New(srv.URL, "key", srv.Client()).TokenPools(context.Background(), "MINT")
	if err != nil {
		t.Fatal(err)
	}
	p := pools[0]
	if p.Address != "POOL" || p.DEX != "raydium" || p.ReserveUSD != 45678.9 || p.Sells1h != 40 || p.PriceChange1h != -12.5 {
		t.Fatalf("unexpected pool %+v", p)
	}
}

func TestUnconfiguredClientFailsWithoutNetwork(t *testing.T) {
	if _, err := New("http://127.0.0.1:1", "", nil).TokenPools(context.Background(), "MINT"); err == nil {
		t.Fatal("expected error without API key")
	}
}
