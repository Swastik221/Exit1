package market

import (
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Swastik221/Exit/backend/internal/coingecko"
)

const (
	tok = "TOKEN"
	sol = "SOL"
	usd = "USDC"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func pool(addr, base, quote string, bp, qp, reserve float64) coingecko.Pool {
	return coingecko.Pool{Address: addr, BaseMint: base, QuoteMint: quote, BasePriceUSD: bp, QuotePriceUSD: qp, ReserveUSD: reserve,
		Txns: map[string]coingecko.TxnCounts{"h1": {Buys: 10, Sells: 30}, "m5": {Buys: 1, Sells: 5}}}
}

func TestNormalizeResolvesTokenSideAndInvariant(t *testing.T) {
	obs, excl := Normalize(tok, []coingecko.Pool{
		pool("A", tok, sol, 2, 50, 10_000), // token is base
		pool("B", sol, tok, 50, 2, 4_000),  // token is QUOTE: price must come from quote side
	}, t0, "test")
	if len(obs) != 2 || len(excl) != 0 {
		t.Fatalf("obs=%v excl=%v", obs, excl)
	}
	a, b := obs[0], obs[1]
	if !a.TokenIsBase || a.TokenPriceUSD != 2 || b.TokenIsBase || b.TokenPriceUSD != 2 || b.CounterPriceUSD != 50 {
		t.Fatalf("sides wrong: %+v %+v", a, b)
	}
	// Balanced pool: token side holds half the value.
	if a.TokenReserve != 2_500 || a.CounterReserve != 100 {
		t.Fatalf("reserves = %v %v", a.TokenReserve, a.CounterReserve)
	}
	if want := math.Sqrt(a.TokenReserve * a.CounterReserve); math.Abs(a.LiquidityUnits-want) > 1e-9 {
		t.Fatalf("invariant = %v want %v", a.LiquidityUnits, want)
	}
	// Trade counts are flipped when the token is the quote asset.
	if a.Buys1h != 10 || a.Sells1h != 30 || b.Buys1h != 30 || b.Sells1h != 10 {
		t.Fatalf("txn sides: %+v %+v", a, b)
	}
}

func TestNormalizeInvariantIgnoresPriceOnlyMoves(t *testing.T) {
	// CPMM: x·y = k. Sell tokens into the pool: price falls, k is unchanged.
	x, y := 1_000_000.0, 1_000.0 // token units, SOL units
	solUSD := 50.0
	snapshot := func(x, y float64) Observation {
		price := y / x * solUSD
		o, _ := Normalize(tok, []coingecko.Pool{pool("A", tok, sol, price, solUSD, 2*y*solUSD)}, t0, "test")
		return o[0]
	}
	before := snapshot(x, y)
	k := x * y
	x2 := x * 1.17 // big sell: price drops ~27%
	after := snapshot(x2, k/x2)
	if after.TokenPriceUSD >= before.TokenPriceUSD*0.8 {
		t.Fatalf("expected a large price drop: %v -> %v", before.TokenPriceUSD, after.TokenPriceUSD)
	}
	if d := math.Abs(after.LiquidityUnits/before.LiquidityUnits - 1); d > 1e-9 {
		t.Fatalf("invariant moved %.6f on a pure swap", d)
	}
	if after.ReserveUSD >= before.ReserveUSD {
		t.Fatal("nominal USD reserve should fall even though no liquidity was removed")
	}
}

func TestNormalizeExcludesBadDataInsteadOfZeroing(t *testing.T) {
	obs, excl := Normalize(tok, []coingecko.Pool{
		pool("OK", tok, sol, 1, 50, 5_000),
		pool("OK", tok, sol, 1, 50, 5_000), // duplicate
		pool("OTHER", "X", sol, 1, 50, 5_000),
		pool("NOPRICE", tok, sol, math.NaN(), 50, 5_000),
		pool("NORES", tok, sol, 1, 50, math.NaN()),
		pool("NEG", tok, sol, 1, 50, -1),
		pool("ZEROPRICE", tok, sol, 0, 50, 5_000),
		pool("DRAINED", tok, sol, 1, 50, 0), // explicit zero is a real observation
	}, t0, "test")
	reasons := map[string]string{}
	for _, e := range excl {
		reasons[e.PoolAddress] = e.Reason
	}
	want := map[string]string{"OK": ReasonDuplicate, "OTHER": ReasonTokenMissing, "NOPRICE": ReasonMissingData,
		"NORES": ReasonMissingData, "NEG": ReasonInvalidData, "ZEROPRICE": ReasonInvalidData}
	for k, v := range want {
		if reasons[k] != v {
			t.Errorf("%s: reason %q want %q", k, reasons[k], v)
		}
	}
	if len(obs) != 2 || obs[1].PoolAddress != "DRAINED" || obs[1].LiquidityUnits != 0 {
		t.Fatalf("included = %+v", obs)
	}
}

func TestNormalizeDropsPriceOutliers(t *testing.T) {
	obs, excl := Normalize(tok, []coingecko.Pool{
		pool("BIG", tok, sol, 1.00, 50, 100_000),
		pool("MID", tok, usd, 1.02, 1, 50_000),
		pool("STALE", tok, sol, 3.00, 50, 20_000), // 3x the market: broken/stale pool
		pool("DUST", tok, sol, 9.00, 50, 50),      // dust does not vote but is still checked
	}, t0, "test")
	if len(obs) != 2 || len(excl) != 2 || excl[0].Reason != ReasonPriceOutlier {
		t.Fatalf("obs=%d excl=%v", len(obs), excl)
	}
}

type fakeSource struct {
	calls atomic.Int32
	gate  chan struct{}
	err   error
}

func (f *fakeSource) Mode() coingecko.Mode { return "test" }
func (f *fakeSource) TokenPools(context.Context, string) ([]coingecko.Pool, error) {
	f.calls.Add(1)
	if f.gate != nil {
		<-f.gate
	}
	return []coingecko.Pool{pool("A", tok, sol, 1, 50, 1000)}, f.err
}

func TestIngestorCachesAndCoalesces(t *testing.T) {
	now := t0
	src := &fakeSource{gate: make(chan struct{})}
	in := NewIngestor(src, 30*time.Second, func() time.Time { return now })

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); in.Fetch(context.Background(), tok) }()
	}
	time.Sleep(20 * time.Millisecond)
	close(src.gate)
	wg.Wait()
	if src.calls.Load() != 1 {
		t.Fatalf("concurrent fetches made %d calls, want 1", src.calls.Load())
	}
	in.Fetch(context.Background(), tok)
	if src.calls.Load() != 1 {
		t.Fatal("cached fetch hit the API")
	}
	now = now.Add(31 * time.Second)
	in.Fetch(context.Background(), tok)
	if src.calls.Load() != 2 {
		t.Fatal("expired cache did not refetch")
	}
}

func TestIngestorDoesNotCacheErrors(t *testing.T) {
	src := &fakeSource{err: errors.New("down")}
	in := NewIngestor(src, time.Minute, nil)
	if _, err := in.Fetch(context.Background(), tok); err == nil {
		t.Fatal("expected error")
	}
	src.err = nil
	if f, err := in.Fetch(context.Background(), tok); err != nil || len(f.Observations) != 1 || src.calls.Load() != 2 {
		t.Fatalf("retry after error: %v %+v calls=%d", err, f, src.calls.Load())
	}
}
