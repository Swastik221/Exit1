package execution

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/Swastik221/Exit/backend/internal/coingecko"
	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/intel"
	"github.com/Swastik221/Exit/backend/internal/jupiter"
	"github.com/Swastik221/Exit/backend/internal/market"
)

const (
	tok  = "TOKEN"
	usdc = "USDC"
)

// clmmQuoter simulates a routed quote whose cost grows faster than CPMM
// (liquidity concentrated near the price, thin beyond it).
type clmmQuoter struct {
	tokenPrice float64
	depthUSD   float64 // effective depth near the current price
	errAbove   float64 // sizes above this have no route
}

func (c clmmQuoter) Prices(context.Context, ...string) (map[string]jupiter.Price, error) {
	return map[string]jupiter.Price{tok: {USD: c.tokenPrice, Decimals: 6}, usdc: {USD: 1, Decimals: 6}}, nil
}

func (c clmmQuoter) Quote(_ context.Context, r jupiter.QuoteRequest) (jupiter.Quote, error) {
	amt, _ := strconv.ParseFloat(r.Amount, 64)
	inUSD := amt / 1e6 * c.tokenPrice
	if c.errAbove > 0 && inUSD > c.errAbove {
		return jupiter.Quote{}, &jupiter.APIError{Status: 400, ErrorCode: "COULD_NOT_FIND_ANY_ROUTE"}
	}
	impact := inUSD / (c.depthUSD + inUSD)
	impact = math.Min(0.99, impact*(1+inUSD/c.depthUSD)) // super-linear beyond the concentrated range
	out := inUSD * (1 - impact) * 0.9975                 // 25 bps fee
	return jupiter.Quote{InputMint: r.InputMint, OutputMint: r.OutputMint, InAmount: r.Amount,
		OutAmount: strconv.FormatFloat(math.Floor(out*1e6), 'f', 0, 64), PriceImpactPct: strconv.FormatFloat(impact, 'f', 6, 64),
		ContextSlot: 42, QuotedAt: time.Unix(0, 0)}, nil
}

func freshIntel(tokenSideUSD float64) domain.Intelligence {
	return domain.Intelligence{Mint: tok, Freshness: domain.Freshness{Status: domain.Fresh},
		Liquidity:      domain.LiquidityNow{TokenSideUSD: tokenSideUSD, USD: 2 * tokenSideUSD, PoolCount: 3},
		Exit:           domain.ExitAnalysis{FeeBps: 25},
		Classification: domain.Classification{Status: domain.StatusNormal}}
}

func TestCompareShowsModelDivergenceGrowingWithSize(t *testing.T) {
	q := clmmQuoter{tokenPrice: 2, depthUSD: 100_000}
	rows, err := Compare(context.Background(), q, freshIntel(100_000), usdc, []float64{100, 1_000, 10_000, 100_000}, 50)
	if err != nil {
		t.Fatal(err)
	}
	var prevDiv float64 = -1
	for _, r := range rows {
		if r.Err != "" || r.QuotedCostPct == nil || r.EngineCostPct == nil {
			t.Fatalf("row %+v", r)
		}
		t.Logf("$%-7.0f engine %.3f%%  quoted %.3f%%  impact %.3f%%  divergence %+.3fpp", r.SizeUSD, *r.EngineCostPct, *r.QuotedCostPct, *r.PriceImpactPct, *r.DivergencePct)
		if *r.DivergencePct < prevDiv {
			t.Fatal("divergence should grow with size for concentrated liquidity")
		}
		prevDiv = *r.DivergencePct
	}
	if *rows[0].DivergencePct > 0.1 {
		t.Fatalf("small trades should agree closely: %+v", *rows[0].DivergencePct)
	}
	if *rows[3].DivergencePct < 10 {
		t.Fatalf("large trade should show the CPMM model underestimating: %.2f", *rows[3].DivergencePct)
	}
}

func TestCompareRecordsNoRouteWithoutFailingOtherSizes(t *testing.T) {
	rows, err := Compare(context.Background(), clmmQuoter{tokenPrice: 2, depthUSD: 100_000, errAbove: 5_000}, freshIntel(100_000), usdc, []float64{100, 10_000}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].Err != "" || rows[1].Err == "" {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestAssessWarningsAndAcknowledgement(t *testing.T) {
	q := clmmQuoter{tokenPrice: 2, depthUSD: 100_000}
	prices, _ := q.Prices(context.Background())
	small, _ := q.Quote(context.Background(), jupiter.QuoteRequest{InputMint: tok, OutputMint: usdc, Amount: "50000000"})   // $100
	huge, _ := q.Quote(context.Background(), jupiter.QuoteRequest{InputMint: tok, OutputMint: usdc, Amount: "50000000000"}) // $100k

	in := freshIntel(100_000)
	a := Assess(small, prices, &in, DefaultConfig())
	if a.RequiresAck || len(a.Warnings) != 0 || a.QuotedCostPct == nil || a.EngineCostPct == nil {
		t.Fatalf("small trade: %+v", a)
	}
	a = Assess(huge, prices, &in, DefaultConfig())
	codes := map[string]bool{}
	for _, w := range a.Warnings {
		codes[w.Code] = true
	}
	if !a.RequiresAck || !codes["extreme_price_impact"] || !codes["high_exit_cost"] || !codes["model_underestimate"] {
		t.Fatalf("huge trade warnings: %+v", a.Warnings)
	}

	// Missing prices: reported, not zeroed; no engine comparison possible.
	a = Assess(small, map[string]jupiter.Price{}, &in, DefaultConfig())
	if !a.PricesUnavailable || a.QuotedCostPct != nil || a.EngineCostPct != nil {
		t.Fatalf("missing prices: %+v", a)
	}
	// Stale intelligence: no engine estimate, explicit warning.
	stale := in
	stale.Freshness.Status, stale.Classification.Status = domain.Stale, domain.StatusStale
	a = Assess(small, prices, &stale, DefaultConfig())
	if a.EngineCostPct != nil || a.Warnings[0].Code != "market_data_unavailable" {
		t.Fatalf("stale intel: %+v", a)
	}
	// Critical risk is surfaced.
	crit := in
	crit.Classification.Status = domain.StatusCritical
	if a = Assess(small, prices, &crit, DefaultConfig()); a.Warnings[0].Code != "liquidity_risk" {
		t.Fatalf("critical: %+v", a.Warnings)
	}
}

func TestUnitsIsExactForLargeAmounts(t *testing.T) {
	if v, ok := units("18446744073709551615", 9); !ok || math.Abs(v-18446744073.709553) > 1e-3 {
		t.Fatalf("units = %v %v", v, ok)
	}
	if _, ok := units("abc", 6); ok {
		t.Fatal("invalid amount accepted")
	}
}

// Live comparison: real GeckoTerminal intelligence vs real Jupiter quotes
// (QUOTES ONLY - no swap transaction is built, signed or sent).
// EXIT_LIVE_TESTS=1 go test -run LiveJupiter -v ./internal/execution
func TestLiveJupiterComparison(t *testing.T) {
	if os.Getenv("EXIT_LIVE_TESTS") != "1" {
		t.Skip("set EXIT_LIVE_TESTS=1 for live Jupiter quotes")
	}
	tokens := map[string]string{
		"BONK": "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263",
		"WIF":  "EKpQGSJtjMFqKZ9KQanSqYXRcF8fBopzLHYxdM65zcjm",
	}
	const usdcMint = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
	gecko := coingecko.New(coingecko.Options{})
	jup := jupiter.New("https://api.jup.ag/swap/v1", os.Getenv("JUPITER_API_KEY"), nil)
	for _, name := range []string{"BONK", "WIF"} {
		mint := tokens[name]
		pools, err := gecko.TokenPools(context.Background(), mint)
		if err != nil {
			t.Fatalf("%s pools: %v", name, err)
		}
		now := time.Now()
		obs, excl := market.Normalize(mint, pools, now, "live")
		var hist []intel.Point
		for _, o := range obs {
			hist = append(hist, intel.Point{Pool: o.PoolAddress, DEX: o.DEX, TakenAt: o.ObservedAt, ReserveUSD: o.ReserveUSD,
				LiquidityUnits: o.LiquidityUnits, TokenPriceUSD: o.TokenPriceUSD, FeeBps: o.FeeBps, Volume24hUSD: math.NaN()})
		}
		in := intel.Compute(intel.Input{Mint: mint, Now: now, History: hist}, intel.DefaultConfig())
		rows, err := Compare(context.Background(), jup, in, usdcMint, []float64{100, 1_000, 10_000, 100_000}, 50)
		if err != nil {
			t.Fatalf("%s compare: %v", name, err)
		}
		t.Logf("%s: EXIT model depth (top-20 pools, token side) $%.0f, %d pools, %d excluded", name, in.Liquidity.TokenSideUSD, in.Liquidity.PoolCount, len(excl))
		for _, r := range rows {
			if r.Err != "" {
				t.Logf("  $%-7.0f ERROR %s", r.SizeUSD, r.Err)
				continue
			}
			t.Logf("  $%-7.0f EXIT est %6.3f%% | Jupiter cost %6.3f%% impact %6.3f%% | diff %+7.3fpp | slot %d | %v",
				r.SizeUSD, val(r.EngineCostPct), val(r.QuotedCostPct), val(r.PriceImpactPct), val(r.DivergencePct), r.ContextSlot, r.Routes)
		}
		time.Sleep(1500 * time.Millisecond) // be polite to public APIs
	}
	_ = errors.New
	_ = fmt.Sprint
}

func val(p *float64) float64 {
	if p == nil {
		return math.NaN()
	}
	return *p
}
