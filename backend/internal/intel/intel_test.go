package intel

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
)

var now = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

const solUSD = 60.0

// cpmm returns a snapshot of a constant-product pool holding x tokens and y SOL.
func cpmm(pool string, at time.Time, x, y float64) Point {
	price := y / x * solUSD
	reserve := 2 * y * solUSD
	return Point{Pool: pool, DEX: "raydium", TakenAt: at, ReserveUSD: reserve, TokenPriceUSD: price,
		LiquidityUnits: reserve / (2 * math.Sqrt(price*solUSD)), TokenReserve: x, FeeBps: 25,
		TxnsKnown: true, Buys1h: 20, Sells1h: 20, Volume24hUSD: 50_000}
}

func ago(d time.Duration) time.Time { return now.Add(-d) }

// steady: a pool with identical reserves at -60m, -15m, -5m and now.
func steady(pool string, x, y float64) []Point {
	return []Point{cpmm(pool, ago(time.Hour), x, y), cpmm(pool, ago(15*time.Minute), x, y),
		cpmm(pool, ago(5*time.Minute), x, y), cpmm(pool, now, x, y)}
}

func compute(hist []Point) domain.Intelligence {
	return Compute(Input{Mint: "TOKEN", Now: now, History: hist, Source: "test"}, DefaultConfig())
}

func window(t *testing.T, in domain.Intelligence, label string) domain.WindowChange {
	t.Helper()
	w, ok := in.Window(label)
	if !ok {
		t.Fatalf("no %s window", label)
	}
	return w
}

func approx(t *testing.T, name string, got *float64, want, tol float64) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s is nil, want %.3f", name, want)
	}
	if math.Abs(*got-want) > tol {
		t.Fatalf("%s = %.4f, want %.4f ± %.4f", name, *got, want, tol)
	}
}

func TestStableMultiPoolAggregationIsNormal(t *testing.T) {
	hist := append(steady("A", 1_000_000, 1_000), steady("B", 500_000, 500)...)
	in := compute(hist)
	if in.Freshness.Status != domain.Fresh || in.Liquidity.PoolCount != 2 {
		t.Fatalf("freshness/pools: %+v", in.Liquidity)
	}
	// Aggregate = sum of both pools, counted once each.
	if in.Liquidity.USD != 2*1000*solUSD+2*500*solUSD {
		t.Fatalf("liquidity = %v", in.Liquidity.USD)
	}
	if in.Liquidity.TopPoolAddress != "A" {
		t.Fatalf("top pool = %s", in.Liquidity.TopPoolAddress)
	}
	for _, w := range in.Trend {
		approx(t, w.Window+" withdrawal", w.WithdrawalPct, 0, 1e-9)
		approx(t, w.Window+" coverage", w.Coverage, 1, 1e-9)
	}
	if in.Classification.Status != domain.StatusNormal || in.Classification.Level != "" {
		t.Fatalf("classification = %+v", in.Classification)
	}
	if in.StabilityScore == nil || *in.StabilityScore != 100 || in.IceThickness == nil {
		t.Fatalf("scores: %v %v", in.StabilityScore, in.IceThickness)
	}
}

func TestPriceOnlyDeclineIsNotLiquidityRemoval(t *testing.T) {
	x, y := 1_000_000.0, 1_000.0
	k := x * y
	x2 := x * 1.25 // heavy selling: price -36%, no LP removed
	hist := []Point{cpmm("A", ago(time.Hour), x, y), cpmm("A", ago(15*time.Minute), x2, k/x2),
		cpmm("A", ago(5*time.Minute), x2, k/x2), cpmm("A", now, x2, k/x2)}
	in := compute(hist)
	h := window(t, in, "1h")
	approx(t, "1h withdrawal", h.WithdrawalPct, 0, 1e-6)
	if *h.PriceChangePct > -30 || *h.NominalChangePct > -10 {
		t.Fatalf("expected large price and nominal drop: price %.1f nominal %.1f", *h.PriceChangePct, *h.NominalChangePct)
	}
	if in.PriceVsLiquidity != "price_decline_without_liquidity_removal" {
		t.Fatalf("priceVsLiquidity = %s", in.PriceVsLiquidity)
	}
	if in.Classification.Status != domain.StatusNormal {
		t.Fatalf("a price-only decline must not be classified as deterioration: %+v", in.Classification)
	}
	if !strings.Contains(strings.Join(in.Classification.Explanation, " "), "not liquidity being pulled") {
		t.Fatalf("explanation should say it is a price move: %v", in.Classification.Explanation)
	}
}

func TestLiquidityWithdrawalLevels(t *testing.T) {
	cases := []struct {
		name    string
		keep15m float64 // fraction of LP remaining at -5m relative to -15m
		keepNow float64 // fraction remaining now relative to -5m
		status  domain.RiskStatus
		level   domain.RiskLevel
	}{
		{"small", 0.97, 0.98, domain.StatusNormal, ""},
		{"elevated", 0.95, 0.88, domain.StatusElevated, domain.RiskElevated},  // 5m -12%
		{"significant", 1.0, 0.75, domain.StatusSignificant, domain.RiskHigh}, // 5m -25%
		{"critical", 1.0, 0.55, domain.StatusCritical, domain.RiskCritical},   // 5m -45%
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			x, y := 1_000_000.0, 1_000.0
			// LP removal scales both reserves equally: price unchanged, k shrinks.
			r1 := c.keep15m
			r2 := c.keep15m * c.keepNow
			hist := []Point{cpmm("A", ago(time.Hour), x, y), cpmm("A", ago(15*time.Minute), x, y),
				cpmm("A", ago(5*time.Minute), x*r1, y*r1), cpmm("A", now, x*r2, y*r2)}
			in := compute(hist)
			approx(t, "5m withdrawal", window(t, in, "5m").WithdrawalPct, (1-c.keepNow)*100, 1e-6)
			approx(t, "5m price change", window(t, in, "5m").PriceChangePct, 0, 1e-9)
			if in.Classification.Status != c.status || in.Classification.Level != c.level {
				t.Fatalf("got %s/%s want %s/%s: %v", in.Classification.Status, in.Classification.Level, c.status, c.level, in.Classification.Explanation)
			}
		})
	}
}

func TestWithdrawalIsValueWeightedAcrossPools(t *testing.T) {
	// Pool A ($120k) loses 50% of LP; pool B ($60k) unchanged => 1/3 withdrawn overall.
	hist := []Point{
		cpmm("A", ago(5*time.Minute), 1_000_000, 1_000), cpmm("A", now, 500_000, 500),
		cpmm("B", ago(5*time.Minute), 500_000, 500), cpmm("B", now, 500_000, 500),
	}
	in := compute(hist)
	approx(t, "5m withdrawal", window(t, in, "5m").WithdrawalPct, 100.0/3, 1e-6)
}

func TestPoolMissingFromLatestFetchIsNotZeroLiquidity(t *testing.T) {
	// B vanished from the latest API response: that is missing data, not a drain.
	hist := []Point{
		cpmm("A", ago(5*time.Minute), 1_000_000, 1_000), cpmm("A", now, 1_000_000, 1_000),
		cpmm("B", ago(5*time.Minute), 3_000_000, 3_000),
	}
	in := compute(hist)
	w := window(t, in, "5m")
	approx(t, "withdrawal", w.WithdrawalPct, 0, 1e-9)
	approx(t, "coverage", w.Coverage, 0.25, 1e-9)
	if len(in.Liquidity.MissingInLatest) != 1 || in.Liquidity.MissingInLatest[0] != "B" {
		t.Fatalf("missing = %v", in.Liquidity.MissingInLatest)
	}
	if in.Classification.Status != domain.StatusNormal {
		t.Fatalf("missing pool must not escalate: %+v", in.Classification)
	}
	// Even a large withdrawal on low coverage is reported but does not escalate.
	hist = []Point{
		cpmm("A", ago(5*time.Minute), 1_000_000, 1_000), cpmm("A", now, 400_000, 400),
		cpmm("B", ago(5*time.Minute), 3_000_000, 3_000),
	}
	in = compute(hist)
	approx(t, "withdrawal", window(t, in, "5m").WithdrawalPct, 60, 1e-6)
	if in.Classification.Status != domain.StatusNormal || !containsSignal(in, "low_coverage_5m") {
		t.Fatalf("low coverage should not escalate: %+v", in.Classification)
	}
}

func TestStaleAndMissingDataAreInsufficient(t *testing.T) {
	in := Compute(Input{Mint: "TOKEN", Now: now}, DefaultConfig())
	if in.Freshness.Status != domain.Missing || in.Classification.Status != domain.StatusInsufficientData {
		t.Fatalf("no data: %+v", in.Classification)
	}
	stale := []Point{cpmm("A", ago(20*time.Minute), 1_000_000, 1_000)}
	in = compute(stale)
	// Behaviour change M3 → M4: stale data was "insufficient_data", now "stale_data".
	if in.Freshness.Status != domain.Stale || in.Classification.Status != domain.StatusStale {
		t.Fatalf("stale: %s %s", in.Freshness.Status, in.Classification.Status)
	}
	if in.DataQuality.Confidence != "none" || in.Classification.Level != "" {
		t.Fatalf("stale data must have no confidence and no alert level: %+v", in.DataQuality)
	}
	if in.IceThickness != nil || len(in.Exit.Estimates) != 0 {
		t.Fatal("no scores or exit estimates on stale data")
	}
	if in.Liquidity.USD == 0 {
		t.Fatal("stale data still reports last known liquidity, it is not zeroed")
	}
}

func TestFirstObservationHasNoHistory(t *testing.T) {
	in := compute([]Point{cpmm("A", now, 1_000_000, 1_000)})
	if in.Classification.Status != domain.StatusNormal || !containsSignal(in, "no_history") {
		t.Fatalf("first observation: %+v", in.Classification)
	}
	for _, w := range in.Trend {
		if w.WithdrawalPct != nil || w.InsufficientReason == "" {
			t.Fatalf("window %s should be unknown: %+v", w.Window, w)
		}
	}
}

func TestFuturePointsAreIgnored(t *testing.T) {
	hist := append(steady("A", 1_000_000, 1_000), cpmm("A", now.Add(time.Minute), 1, 1))
	if in := compute(hist); in.Classification.Status != domain.StatusNormal {
		t.Fatalf("future point changed result: %+v", in.Classification)
	}
}

func TestAbnormalWithdrawal(t *testing.T) {
	baseline := make([]float64, 30)
	for i := range baseline {
		baseline[i] = []float64{0.2, -0.3, 0.5, 0.1}[i%4] // calm history
	}
	hist := []Point{cpmm("A", ago(5*time.Minute), 1_000_000, 1_000), cpmm("A", now, 930_000, 930)} // -7%
	in := Compute(Input{Mint: "TOKEN", Now: now, History: hist, Withdrawal5mBaseline: baseline}, DefaultConfig())
	if !in.Abnormal.Abnormal || in.Classification.Status != domain.StatusElevated || !containsSignal(in, "abnormal_withdrawal_5m") {
		t.Fatalf("7%% on a calm token should be abnormal & elevated: %+v %+v", in.Abnormal, in.Classification)
	}
	// Same move with too little history: not judged abnormal.
	in = Compute(Input{Mint: "TOKEN", Now: now, History: hist, Withdrawal5mBaseline: baseline[:5]}, DefaultConfig())
	if in.Abnormal.Abnormal || in.Classification.Status != domain.StatusNormal {
		t.Fatalf("insufficient baseline: %+v", in.Abnormal)
	}
}

func TestExitCostAndSafeExit(t *testing.T) {
	f := 0.0025
	// Selling an amount equal to the token-side depth costs ~50% in a CPMM.
	e := ExitCost(100_000, 100_000, f)
	if math.Abs(e.CostPct-50.06) > 0.1 {
		t.Fatalf("cost = %.3f", e.CostPct)
	}
	// Safe exit: cost at that size equals the budget exactly.
	safe := SafeExitUSD(100_000, f, 0.02)
	if safe == nil {
		t.Fatal("nil safe exit")
	}
	if got := ExitCost(*safe, 100_000, f).CostPct; math.Abs(got-2) > 1e-9 {
		t.Fatalf("cost at safe size = %.6f, want 2", got)
	}
	if SafeExitUSD(100_000, 0.03, 0.02) != nil {
		t.Fatal("fee above budget must yield no safe size")
	}

	in := compute(steady("A", 1_000_000, 1_000))
	if len(in.Exit.Estimates) != 4 || in.Exit.SafeExitUSD == nil || in.Exit.SafeExitTokens == nil || in.Exit.FeeBps != 25 {
		t.Fatalf("exit analysis: %+v", in.Exit)
	}
	if in.Exit.Estimates[0].CostPct >= in.Exit.Estimates[3].CostPct {
		t.Fatal("cost must grow with size")
	}
}

func TestScores(t *testing.T) {
	cfg := DefaultConfig()
	if math.Abs(DepthScore(1_000, cfg)) > 1e-9 || math.Abs(DepthScore(1_000_000, cfg)-1) > 1e-9 || math.Abs(DepthScore(31_622.78, cfg)-0.5) > 1e-4 || DepthScore(10, cfg) != 0 || DepthScore(1e9, cfg) != 1 {
		t.Fatal("depth score scale")
	}
	if FlowScore(10, 10) != 1 || FlowScore(0, 10) != 0 || FlowScore(25, 75) != 0.5 {
		t.Fatal("flow score")
	}
	half := 25.0
	trend := []domain.WindowChange{{Window: "1h", WithdrawalPct: &half}} // half of critical 1h (65%)? 25/65
	if s := StabilityScore(trend, false, cfg); math.Abs(s-61.5) > 0.1 {
		t.Fatalf("stability = %v", s)
	}
	if IceLabel(80) != "thick" || IceLabel(50) != "firm" || IceLabel(20) != "thin" || IceLabel(5) != "cracking" {
		t.Fatal("ice labels")
	}
	flow := 0.0
	if IceThickness(100, 1, &flow) != 60 || IceThickness(100, 0.5, nil) != 50 {
		t.Fatal("ice formula")
	}
}

func containsSignal(in domain.Intelligence, s string) bool {
	for _, v := range in.Classification.Signals {
		if v == s {
			return true
		}
	}
	return false
}

func TestFeeIsWeightedOverAllPools(t *testing.T) {
	big := steady("BIG", 9_000_000, 9_000) // $1.08M, fee unknown
	for i := range big {
		big[i].FeeBps = 0
	}
	small := steady("SMALL", 1_000_000, 1_000) // $120k at 1%
	for i := range small {
		small[i].FeeBps = 100
	}
	in := compute(append(big, small...))
	// 0.9 × 25 + 0.1 × 100 = 32.5 → 33 bps, and mostly assumed.
	if in.Exit.FeeBps != 33 || !in.Exit.FeeAssumed {
		t.Fatalf("fee = %d assumed=%v", in.Exit.FeeBps, in.Exit.FeeAssumed)
	}
}

// ---- M4 data-quality regressions -------------------------------------------------

func TestConfidenceHighWithFullHistoryAndCoverage(t *testing.T) {
	in := compute(append(steady("A", 1_000_000, 1_000), steady("B", 500_000, 500)...))
	q := in.DataQuality
	if q.Confidence != "high" || q.Score != 1 || q.WindowsAvailable != 3 || *q.PoolCoverage != 1 || len(q.Reasons) != 0 {
		t.Fatalf("quality = %+v", q)
	}
}

func TestConfidenceLowWithoutHistory(t *testing.T) {
	in := compute([]Point{cpmm("A", now, 1_000_000, 1_000)})
	if in.DataQuality.Confidence != "medium" || in.DataQuality.WindowsAvailable != 0 || in.DataQuality.Score != 0.5 {
		t.Fatalf("first observation: %+v", in.DataQuality)
	}
}

func TestMajorPoolMissingIsFlaggedButNeverCountedAsWithdrawal(t *testing.T) {
	// Pool B ($360k) vanishes from the feed; A ($120k) is steady.
	hist := append(steady("A", 1_000_000, 1_000),
		cpmm("B", ago(time.Hour), 3_000_000, 3_000), cpmm("B", ago(15*time.Minute), 3_000_000, 3_000), cpmm("B", ago(5*time.Minute), 3_000_000, 3_000))
	in := compute(hist)
	if in.Classification.Status != domain.StatusNormal {
		t.Fatalf("missing pool escalated: %+v", in.Classification)
	}
	if !containsSignal(in, "major_pool_missing") || *in.DataQuality.PoolCoverage != 0.25 || in.DataQuality.Confidence != "low" {
		t.Fatalf("major missing pool not flagged: %+v %v", in.DataQuality, in.Classification.Signals)
	}
	if in.Liquidity.USD != 120_000 {
		t.Fatalf("liquidity must only count observed pools: %v", in.Liquidity.USD)
	}
}

func TestContradictoryDataLowersConfidence(t *testing.T) {
	in := Compute(Input{Mint: "TOKEN", Now: now, History: steady("A", 1_000_000, 1_000),
		Excluded: []domain.ExcludedPool{{PoolAddress: "X", Reason: "price_outlier"}}}, DefaultConfig())
	if in.DataQuality.Score != 0.9 || in.DataQuality.Confidence != "high" || len(in.DataQuality.Reasons) != 1 {
		t.Fatalf("quality = %+v", in.DataQuality)
	}
}

func TestExplicitlyDrainedPoolIsRealWithdrawal(t *testing.T) {
	// A pool REPORTING zero reserve (with valid prices) is an observation, not missing data.
	hist := []Point{cpmm("A", ago(5*time.Minute), 1_000_000, 1_000), {Pool: "A", TakenAt: now, ReserveUSD: 0, LiquidityUnits: 0, TokenPriceUSD: 0.06, FeeBps: 25}}
	in := compute(hist)
	if in.Classification.Status != domain.StatusCritical {
		t.Fatalf("drained pool: %+v", in.Classification)
	}
}

func TestPriceOnlyCrashWithThinHistoryStaysNormalAndHonest(t *testing.T) {
	// Only a 5m window; price -50% from swaps, no LP change. Must not be called a withdrawal.
	x, y := 1_000_000.0, 1_000.0
	x2 := x * 1.414
	in := compute([]Point{cpmm("A", ago(5*time.Minute), x, y), cpmm("A", now, x2, x*y/x2)})
	if in.Classification.Status != domain.StatusNormal || in.PriceVsLiquidity != "price_decline_without_liquidity_removal" {
		t.Fatalf("price crash: %s %+v", in.PriceVsLiquidity, in.Classification)
	}
	if in.DataQuality.Confidence != "medium" {
		t.Fatalf("one window => medium confidence: %+v", in.DataQuality)
	}
}
