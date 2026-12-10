package coingecko

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const poolsJSON = `{"data":[{"attributes":{"address":"POOL","name":"X / SOL 0.25%","base_token_price_usd":"0.0123",
	"quote_token_price_usd":"61.5","reserve_in_usd":"45678.9","pool_created_at":"2026-12-01T00:00:00Z",
	"volume_usd":{"h24":"1000.5"},"price_change_percentage":{"h1":"-12.5","m5":"-1"},
	"transactions":{"h1":{"buys":3,"sells":40},"m5":{"buys":0,"sells":4}}},
	"relationships":{"dex":{"data":{"id":"raydium"}},"base_token":{"data":{"id":"solana_MINT"}},
	"quote_token":{"data":{"id":"solana_So11111111111111111111111111111111111111112"}}}}]}`

func noSleep(context.Context, time.Duration) error { return nil }

func TestTokenPoolsPublicModeParsesSidesAndFees(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-cg-pro-api-key") != "" {
			t.Error("public mode must not send an API key")
		}
		if r.URL.Path != "/networks/solana/tokens/MINT/pools" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		io.WriteString(w, poolsJSON)
	}))
	defer srv.Close()

	c := New(Options{PublicBaseURL: srv.URL, HTTP: srv.Client(), Sleep: noSleep, RatePerMinute: 6000})
	if c.Mode() != ModePublic {
		t.Fatalf("mode = %s", c.Mode())
	}
	pools, err := c.TokenPools(context.Background(), "MINT")
	if err != nil {
		t.Fatal(err)
	}
	p := pools[0]
	if p.BaseMint != "MINT" || p.QuoteMint != "So11111111111111111111111111111111111111112" || p.QuotePriceUSD != 61.5 {
		t.Fatalf("sides = %+v", p)
	}
	if p.FeeBps != 25 || p.Txns["m5"].Sells != 4 || p.PriceChange["m5"] != -1 || p.ReserveUSD != 45678.9 {
		t.Fatalf("pool = %+v", p)
	}
	if p.PriceUSD != 0.0123 || p.Sells1h != 40 || p.PriceChange1h != -12.5 {
		t.Fatalf("compat fields = %+v", p)
	}
}

func TestProModeUsesKeyAndOnchainPrefix(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-cg-pro-api-key") != "key" || r.URL.Path != "/onchain/networks/solana/tokens/MINT/pools" {
			t.Errorf("pro request wrong: %s key=%q", r.URL.Path, r.Header.Get("x-cg-pro-api-key"))
		}
		io.WriteString(w, `{"data":[]}`)
	}))
	defer srv.Close()
	c := New(Options{ProBaseURL: srv.URL, APIKey: "key", HTTP: srv.Client(), Sleep: noSleep, RatePerMinute: 6000})
	if _, err := c.TokenPools(context.Background(), "MINT"); err != nil || c.Mode() != ModePro {
		t.Fatalf("err=%v mode=%s", err, c.Mode())
	}
}

func TestRetriesRateLimitAndServerErrorsThenSucceeds(t *testing.T) {
	var calls atomic.Int32
	var slept []time.Duration
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
		case 2:
			w.WriteHeader(http.StatusBadGateway)
		default:
			io.WriteString(w, `{"data":[]}`)
		}
	}))
	defer srv.Close()
	c := New(Options{PublicBaseURL: srv.URL, HTTP: srv.Client(), RatePerMinute: 6000,
		Sleep: func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }})
	if _, err := c.TokenPools(context.Background(), "MINT"); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d", calls.Load())
	}
	var honored bool
	for _, d := range slept {
		if d >= 7*time.Second {
			honored = true
		}
	}
	if !honored {
		t.Fatalf("Retry-After not honored: %v", slept)
	}
}

func TestDoesNotRetryClientErrorsAndGivesUp(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("page") == "1" && r.URL.Path == "/networks/solana/tokens/BAD/pools" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c := New(Options{PublicBaseURL: srv.URL, HTTP: srv.Client(), Sleep: noSleep, RatePerMinute: 6000, MaxRetries: 2})

	var apiErr *APIError
	if _, err := c.TokenPools(context.Background(), "BAD"); !errors.As(err, &apiErr) || apiErr.Status != 404 || calls.Load() != 1 {
		t.Fatalf("404 should not retry: err=%v calls=%d", err, calls.Load())
	}
	calls.Store(0)
	if _, err := c.TokenPools(context.Background(), "DOWN"); err == nil || calls.Load() != 3 {
		t.Fatalf("503 should retry twice then fail: err=%v calls=%d", err, calls.Load())
	}
}

func TestMissingValuesAreUnknownNotZero(t *testing.T) {
	if !math.IsNaN(num("")) || !math.IsNaN(num("abc")) || num("0") != 0 || num(" 1.5 ") != 1.5 {
		t.Fatal("num must return NaN for missing values and parse real zeros")
	}
}

func TestLimiterSpacesRequests(t *testing.T) {
	l := newLimiter(60) // 1 per second
	var waits []time.Duration
	rec := func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	for i := 0; i < 3; i++ {
		l.wait(context.Background(), rec)
	}
	if len(waits) != 2 || waits[1] < 1500*time.Millisecond {
		t.Fatalf("waits = %v", waits)
	}
}

// Live smoke test against the free public API. Opt in: EXIT_LIVE_TESTS=1.
func TestLivePublicTokenPools(t *testing.T) {
	if os.Getenv("EXIT_LIVE_TESTS") != "1" {
		t.Skip("set EXIT_LIVE_TESTS=1 to call the live GeckoTerminal API")
	}
	const bonk = "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263"
	pools, err := New(Options{}).TokenPools(context.Background(), bonk)
	if err != nil {
		t.Fatal(err)
	}
	if len(pools) == 0 {
		t.Fatal("expected pools for BONK")
	}
	var sawToken bool
	for _, p := range pools {
		if p.BaseMint == bonk || p.QuoteMint == bonk {
			sawToken = true
		}
		if p.ReserveUSD < 0 || p.Address == "" {
			t.Fatalf("bad pool %+v", p)
		}
	}
	if !sawToken {
		t.Fatal("no pool references the token on either side")
	}
	t.Logf("live: %d pools, top %s %s reserve=$%.0f", len(pools), pools[0].DEX, pools[0].Name, pools[0].ReserveUSD)
}

func TestRateLimitPausesTheSharedLimiter(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests) // no Retry-After header
			return
		}
		io.WriteString(w, `{"data":[]}`)
	}))
	defer srv.Close()
	var maxWait time.Duration
	c := New(Options{PublicBaseURL: srv.URL, HTTP: srv.Client(), RatePerMinute: 6000,
		Sleep: func(_ context.Context, d time.Duration) error {
			if d > maxWait {
				maxWait = d
			}
			return nil
		}})
	if _, err := c.TokenPools(context.Background(), "MINT"); err != nil {
		t.Fatal(err)
	}
	if maxWait < 29*time.Second {
		t.Fatalf("a 429 without Retry-After should pause the limiter ~30s, max wait was %v", maxWait)
	}
	if New(Options{}).limiter.interval != 6*time.Second {
		t.Fatal("public mode should default to 10 requests/minute")
	}
}

// A 429 seen by one caller must delay OTHER callers sharing the client
// (they must not each retry independently), and requests recover afterwards.
func TestRateLimitPauseIsSharedAcrossCallersAndRecovers(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		io.WriteString(w, `{"data":[]}`)
	}))
	defer srv.Close()
	c := New(Options{PublicBaseURL: srv.URL, HTTP: srv.Client(), RatePerMinute: 6000}) // real sleeps

	start := time.Now()
	if _, err := c.TokenPools(context.Background(), "A"); err != nil { // hits 429, pauses ~2s, retries
		t.Fatal(err)
	}
	firstDone := time.Since(start)
	// A different caller arriving right after must also respect the remaining pause window
	// (here it has already elapsed) and succeed without another 429.
	if _, err := c.TokenPools(context.Background(), "B"); err != nil {
		t.Fatal(err)
	}
	if firstDone < 1900*time.Millisecond {
		t.Fatalf("first caller did not wait for Retry-After: %v", firstDone)
	}
	if calls.Load() != 3 {
		t.Fatalf("expected 429 + retry + second caller = 3 calls, got %d", calls.Load())
	}

	// Concurrent case: penalize, then two callers start at once; both must wait.
	c.limiter.penalize(1500 * time.Millisecond)
	var wg sync.WaitGroup
	waits := make([]time.Duration, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			t0 := time.Now()
			if _, err := c.TokenPools(context.Background(), "C"); err != nil {
				t.Error(err)
			}
			waits[i] = time.Since(t0)
		}(i)
	}
	wg.Wait()
	for i, w := range waits {
		if w < 1400*time.Millisecond {
			t.Fatalf("caller %d ignored the shared pause: waited %v", i, w)
		}
	}
}
