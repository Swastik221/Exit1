// Package intel computes EXIT's liquidity intelligence from stored pool
// snapshots. It is pure and deterministic: no I/O, time is an input.
//
// Formulas are documented in docs/intelligence.md. The repository contains no
// earlier specification of them, so each one is a documented, configurable
// proposal rather than a transcription.
package intel

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
)

// Point is one stored pool observation.
type Point struct {
	Pool           string
	DEX            string
	TakenAt        time.Time
	ReserveUSD     float64
	LiquidityUnits float64
	TokenPriceUSD  float64
	TokenReserve   float64
	FeeBps         int
	TxnsKnown      bool
	Buys1h         int
	Sells1h        int
	Volume24hUSD   float64 // NaN if unknown
}

// Input is everything Compute needs.
type Input struct {
	Mint string
	Now  time.Time
	// History holds every snapshot for the mint over at least the longest
	// window plus tolerance, any order. The newest point per pool is "current".
	History []Point
	// Withdrawal5mBaseline: past aggregate 5-minute withdrawals (%) for the
	// abnormality baseline, excluding the current observation.
	Withdrawal5mBaseline []float64
	Excluded             []domain.ExcludedPool
	Source               string
}

// Thresholds are per-window withdrawal percentages (price-adjusted).
type Thresholds struct {
	W5m, W15m, W1h float64
}

func (t Thresholds) For(window string) float64 {
	switch window {
	case "5m":
		return t.W5m
	case "15m":
		return t.W15m
	default:
		return t.W1h
	}
}

type Config struct {
	PollInterval time.Duration
	StaleAfter   time.Duration // observations older than this are stale

	Elevated    Thresholds
	Significant Thresholds
	Critical    Thresholds

	AbnormalZ          float64 // z-score for an abnormal 5m withdrawal
	AbnormalMinPct     float64 // ...and at least this much withdrawn
	AbnormalMinSamples int

	PriceDropPct   float64 // price drop that is called out when liquidity is stable
	MinCoverage    float64 // below this, a window is reported but not used to escalate
	DefaultFeeBps  int
	MaxExitCostPct float64   // safe exit size threshold
	ExitSizesUSD   []float64 // sizes to estimate

	DepthFloorUSD float64 // depth score 0 at/below
	DepthRefUSD   float64 // depth score 1 at/above
}

func DefaultConfig() Config {
	return Config{
		PollInterval:       60 * time.Second,
		StaleAfter:         5 * time.Minute,
		Elevated:           Thresholds{W5m: 10, W15m: 15, W1h: 20},
		Significant:        Thresholds{W5m: 20, W15m: 30, W1h: 40},
		Critical:           Thresholds{W5m: 35, W15m: 50, W1h: 65},
		AbnormalZ:          3,
		AbnormalMinPct:     5,
		AbnormalMinSamples: 12,
		PriceDropPct:       15,
		MinCoverage:        0.5,
		DefaultFeeBps:      25,
		MaxExitCostPct:     2,
		ExitSizesUSD:       []float64{100, 1_000, 10_000, 100_000},
		DepthFloorUSD:      1_000,
		DepthRefUSD:        1_000_000,
	}
}

var windows = []struct {
	label string
	d     time.Duration
}{{"5m", 5 * time.Minute}, {"15m", 15 * time.Minute}, {"1h", time.Hour}}

// WindowTolerance: how far from (now - window) an earlier observation may be.
func WindowTolerance(d time.Duration) time.Duration {
	t := d / 4
	if t < 90*time.Second {
		t = 90 * time.Second
	}
	return t
}

// MaxLookback is the oldest history Compute uses.
func MaxLookback() time.Duration { return time.Hour + WindowTolerance(time.Hour) }

const Disclaimer = "Signals derived from on-chain pool data. They describe observed liquidity, not a prediction or financial advice."

// Compute produces the intelligence for one token.
func Compute(in Input, cfg Config) domain.Intelligence {
	out := domain.Intelligence{
		Mint: in.Mint, ComputedAt: in.Now.UTC(), Source: in.Source, Disclaimer: Disclaimer,
		Trend: []domain.WindowChange{}, IceLabel: "unknown", PriceVsLiquidity: "unknown",
	}
	out.Liquidity.ExcludedPools = nonNil(in.Excluded)
	out.Liquidity.MissingInLatest = []string{}
	out.Freshness.StaleAfterSecs = cfg.StaleAfter.Seconds()
	out.Exit = domain.ExitAnalysis{MaxCostPct: cfg.MaxExitCostPct, Estimates: []domain.ExitEstimate{}, Model: "constant-product, optimal split across included pools"}

	byPool := map[string][]Point{}
	for _, p := range in.History {
		if p.TakenAt.After(in.Now) {
			continue // ignore clock-skewed future points
		}
		byPool[p.Pool] = append(byPool[p.Pool], p)
	}
	for _, pts := range byPool {
		sort.Slice(pts, func(i, j int) bool { return pts[i].TakenAt.Before(pts[j].TakenAt) })
	}

	// Latest observation time across pools.
	var last time.Time
	for _, pts := range byPool {
		if t := pts[len(pts)-1].TakenAt; t.After(last) {
			last = t
		}
	}
	if last.IsZero() {
		out.Freshness.Status = domain.Missing
		out.Classification = insufficient("No market observations for this token yet.", "no_data")
		return out
	}
	age := in.Now.Sub(last).Seconds()
	lastUTC := last.UTC()
	out.Freshness.LastObservedAt, out.Freshness.AgeSeconds = &lastUTC, &age
	switch {
	case in.Now.Sub(last) <= cfg.StaleAfter:
		out.Freshness.Status = domain.Fresh
	case in.Now.Sub(last) <= 24*time.Hour:
		out.Freshness.Status = domain.Stale
	default:
		out.Freshness.Status = domain.Missing
	}

	// Current pools: those observed in the latest fetch (same instant ± skew).
	// Pools seen earlier but absent now are reported, not counted as zero.
	const fetchSkew = 30 * time.Second
	current := map[string]Point{}
	var missingReserve float64 // last-known reserve of pools absent from the latest fetch
	for pool, pts := range byPool {
		p := pts[len(pts)-1]
		if last.Sub(p.TakenAt) <= fetchSkew {
			current[pool] = p
		} else if in.Now.Sub(p.TakenAt) <= MaxLookback() {
			out.Liquidity.MissingInLatest = append(out.Liquidity.MissingInLatest, pool)
			missingReserve += p.ReserveUSD
		}
	}
	sort.Strings(out.Liquidity.MissingInLatest)

	// ---- current liquidity -----------------------------------------------------
	var top Point
	var buys, sells, feeWeighted, feeWeight, feeKnownWeight, volume float64
	txnsKnown, volumeKnown := false, false
	for _, p := range current {
		out.Liquidity.USD += p.ReserveUSD
		out.Liquidity.TokenSideUSD += p.ReserveUSD / 2
		if p.ReserveUSD > top.ReserveUSD || top.Pool == "" {
			top = p
		}
		if p.TxnsKnown {
			txnsKnown = true
			buys += float64(p.Buys1h)
			sells += float64(p.Sells1h)
		}
		if !math.IsNaN(p.Volume24hUSD) {
			volumeKnown = true
			volume += p.Volume24hUSD
		}
		// Fee: reserve-weighted over ALL pools; pools without a known fee
		// count at the default so a few labelled pools cannot dominate.
		fee := cfg.DefaultFeeBps
		if p.FeeBps > 0 {
			fee = p.FeeBps
			feeKnownWeight += p.ReserveUSD
		}
		feeWeighted += float64(fee) * p.ReserveUSD
		feeWeight += p.ReserveUSD
	}
	out.Liquidity.PoolCount = len(current)
	out.Liquidity.TopPoolAddress, out.Liquidity.TopPoolDEX = top.Pool, top.DEX
	if top.TokenPriceUSD > 0 {
		price := top.TokenPriceUSD
		out.Liquidity.PriceUSD = &price
	}
	if txnsKnown {
		b, s := int(buys), int(sells)
		out.Liquidity.Buys1h, out.Liquidity.Sells1h = &b, &s
	}
	if volumeKnown {
		out.Liquidity.Volume24hUSD = &volume
	}

	// ---- windows -----------------------------------------------------------------
	for _, w := range windows {
		out.Trend = append(out.Trend, windowChange(w.label, w.d, in.Now, current, byPool, top.Pool))
	}

	// ---- abnormal withdrawal (z-score of the 5m withdrawal vs. its own history)
	if w5, ok := out.Window("5m"); ok && w5.WithdrawalPct != nil {
		out.Abnormal = abnormality(*w5.WithdrawalPct, in.Withdrawal5mBaseline, cfg)
	} else {
		out.Abnormal.SamplesUsed = len(in.Withdrawal5mBaseline)
	}

	// ---- exit cost ---------------------------------------------------------------
	feeBps := cfg.DefaultFeeBps
	if feeWeight > 0 {
		feeBps = int(math.Round(feeWeighted / feeWeight))
	}
	// "Assumed" when most of the depth has no published fee tier.
	out.Exit.FeeBps, out.Exit.FeeAssumed = feeBps, feeWeight == 0 || feeKnownWeight < feeWeight/2
	if out.Freshness.Status == domain.Fresh && out.Liquidity.TokenSideUSD > 0 {
		depth := out.Liquidity.TokenSideUSD
		f := float64(feeBps) / 10_000
		for _, size := range cfg.ExitSizesUSD {
			out.Exit.Estimates = append(out.Exit.Estimates, ExitCost(size, depth, f))
		}
		if safe := SafeExitUSD(depth, f, cfg.MaxExitCostPct/100); safe != nil {
			out.Exit.SafeExitUSD = safe
			if out.Liquidity.PriceUSD != nil {
				tokens := *safe / *out.Liquidity.PriceUSD
				out.Exit.SafeExitTokens = &tokens
			}
		}
	}

	// ---- scores --------------------------------------------------------------------
	if out.Freshness.Status == domain.Fresh && len(current) > 0 {
		stability := StabilityScore(out.Trend, out.Abnormal.Abnormal, cfg)
		out.StabilityScore = &stability
		var flow *float64
		if txnsKnown && buys+sells > 0 {
			v := FlowScore(buys, sells)
			flow = &v
		}
		ice := IceThickness(stability, DepthScore(out.Liquidity.USD, cfg), flow)
		out.IceThickness = &ice
		out.IceLabel = IceLabel(ice)
	}

	out.PriceVsLiquidity = priceVsLiquidity(out, cfg)
	out.DataQuality = dataQuality(out, missingReserve, in.Excluded, cfg)
	out.Classification = Classify(out, cfg)
	if c := out.DataQuality.Confidence; c == "low" || c == "medium" {
		out.Classification.Explanation = append(out.Classification.Explanation,
			fmt.Sprintf("Data confidence is %s: %s.", c, joinReasons(out.DataQuality.Reasons)))
	}
	if out.DataQuality.PoolCoverage != nil && *out.DataQuality.PoolCoverage <= 1-MajorPoolMissingShare && out.Freshness.Status == domain.Fresh {
		out.Classification.Signals = append(out.Classification.Signals, "major_pool_missing")
		out.Classification.Explanation = append(out.Classification.Explanation, fmt.Sprintf(
			"Pools holding %.0f%% of recently observed liquidity are missing from the latest data. This can mean a delisting, a drained pool or a data gap; EXIT does not count missing pools as removed liquidity.",
			(1-*out.DataQuality.PoolCoverage)*100))
	}
	return out
}

// MajorPoolMissingShare: missing pools at or above this share of recent
// liquidity raise the major_pool_missing signal.
const MajorPoolMissingShare = 0.25

// dataQuality scores how far the result can be trusted:
//
//	score = coverage × history × consistency    (0 if not fresh)
//	coverage    = current liquidity / (current + last-known liquidity of pools missing from the latest fetch)
//	history     = 1.0 / 0.9 / 0.75 / 0.5 for 3 / 2 / 1 / 0 windows with adequate coverage
//	consistency = 0.9 if any pool was excluded as contradictory (price outlier / invalid data), else 1
//
// confidence: high ≥ 0.8, medium ≥ 0.5, low > 0, none = 0.
func dataQuality(in domain.Intelligence, missingReserve float64, excluded []domain.ExcludedPool, cfg Config) domain.DataQuality {
	q := domain.DataQuality{Reasons: []string{}}
	if in.Freshness.Status != domain.Fresh || in.Liquidity.PoolCount == 0 {
		q.Confidence = "none"
		q.Reasons = append(q.Reasons, "no fresh observation")
		return q
	}
	coverage := 1.0
	if total := in.Liquidity.USD + missingReserve; total > 0 {
		coverage = in.Liquidity.USD / total
	}
	q.PoolCoverage = &coverage
	if coverage < 0.95 {
		q.Reasons = append(q.Reasons, fmt.Sprintf("%.0f%% of recently seen liquidity is missing from the latest data", (1-coverage)*100))
	}
	for _, w := range in.Trend {
		if w.WithdrawalPct != nil && w.Coverage != nil && *w.Coverage >= cfg.MinCoverage {
			q.WindowsAvailable++
		}
	}
	history := map[int]float64{3: 1, 2: 0.9, 1: 0.75, 0: 0.5}[q.WindowsAvailable]
	if q.WindowsAvailable < 3 {
		q.Reasons = append(q.Reasons, fmt.Sprintf("history covers %d of 3 windows", q.WindowsAvailable))
	}
	consistency := 1.0
	for _, e := range excluded {
		if e.Reason == "price_outlier" || e.Reason == "invalid_reserve_or_price" || e.Reason == "missing_reserve_or_price" {
			consistency = 0.9
			q.Reasons = append(q.Reasons, "some pools reported contradictory or incomplete data and were excluded")
			break
		}
	}
	q.Score = round1(coverage*history*consistency*100) / 100
	switch {
	case q.Score >= 0.8:
		q.Confidence = "high"
	case q.Score >= 0.5:
		q.Confidence = "medium"
	default:
		q.Confidence = "low"
	}
	return q
}

func joinReasons(r []string) string {
	if len(r) == 0 {
		return "no issues detected"
	}
	out := r[0]
	for _, x := range r[1:] {
		out += "; " + x
	}
	return out
}

func windowChange(label string, d time.Duration, now time.Time, current map[string]Point, byPool map[string][]Point, topPool string) domain.WindowChange {
	wc := domain.WindowChange{Window: label}
	target := now.Add(-d)
	tol := WindowTolerance(d)

	var thenTotal, matchedThen, matchedNow, weightedWithdrawal float64
	var compared time.Time
	pairs := 0
	for pool, pts := range byPool {
		then, ok := nearest(pts, target, tol)
		if !ok {
			continue
		}
		thenTotal += then.ReserveUSD
		cur, isCurrent := current[pool]
		if !isCurrent || cur.TakenAt.Sub(then.TakenAt) < d/2 {
			continue // missing now: lowers coverage, never treated as zero
		}
		pairs++
		matchedThen += then.ReserveUSD
		matchedNow += cur.ReserveUSD
		if then.LiquidityUnits > 0 {
			weightedWithdrawal += then.ReserveUSD * (1 - cur.LiquidityUnits/then.LiquidityUnits)
		}
		if then.TakenAt.After(compared) {
			compared = then.TakenAt
		}
		if pool == topPool && then.TokenPriceUSD > 0 {
			p := (cur.TokenPriceUSD/then.TokenPriceUSD - 1) * 100
			wc.PriceChangePct = &p
		}
	}
	if pairs == 0 || matchedThen <= 0 {
		wc.InsufficientReason = fmt.Sprintf("no observation near %s ago", label)
		return wc
	}
	withdrawal := weightedWithdrawal / matchedThen * 100
	nominal := (matchedNow/matchedThen - 1) * 100
	coverage := matchedThen / thenTotal
	c := compared.UTC()
	wc.WithdrawalPct, wc.NominalChangePct, wc.Coverage, wc.ComparedAt = &withdrawal, &nominal, &coverage, &c
	return wc
}

func nearest(pts []Point, target time.Time, tol time.Duration) (Point, bool) {
	var best Point
	bestDiff := time.Duration(math.MaxInt64)
	for _, p := range pts {
		diff := p.TakenAt.Sub(target)
		if diff < 0 {
			diff = -diff
		}
		if diff <= tol && diff < bestDiff {
			best, bestDiff = p, diff
		}
	}
	return best, bestDiff != time.Duration(math.MaxInt64)
}

func abnormality(current float64, baseline []float64, cfg Config) domain.Abnormality {
	a := domain.Abnormality{SamplesUsed: len(baseline)}
	if len(baseline) < cfg.AbnormalMinSamples {
		return a
	}
	var mean float64
	for _, v := range baseline {
		mean += v
	}
	mean /= float64(len(baseline))
	var variance float64
	for _, v := range baseline {
		variance += (v - mean) * (v - mean)
	}
	std := math.Sqrt(variance / float64(len(baseline)))
	floor := math.Max(std, 1) // 1pp floor: a flat history must not make tiny moves "abnormal"
	z := (current - mean) / floor
	a.ZScore, a.BaselineMean, a.BaselineStdev = &z, &mean, &std
	a.Abnormal = z >= cfg.AbnormalZ && current >= cfg.AbnormalMinPct
	return a
}

// ExitCost: selling sizeUSD into a constant-product pool whose token side is
// worth depthUSD, with fee f. Output = V(1-f)·D / (D + V(1-f)) in value terms.
func ExitCost(sizeUSD, depthUSD, f float64) domain.ExitEstimate {
	in := sizeUSD * (1 - f)
	out := in * depthUSD / (depthUSD + in)
	slippage := in / (depthUSD + in) * 100
	costPct := (1 - out/sizeUSD) * 100
	return domain.ExitEstimate{SizeUSD: sizeUSD, SlippagePct: slippage, CostPct: costPct, CostUSD: sizeUSD - out}
}

// SafeExitUSD: largest V with total cost ≤ c. Solving
// (1-f)·D / (D + V(1-f)) = 1 - c  =>  V = D·(c - f) / ((1 - c)(1 - f)).
// Nil when the fee alone exceeds the budget.
func SafeExitUSD(depthUSD, f, c float64) *float64 {
	if c <= f || depthUSD <= 0 {
		return nil
	}
	v := depthUSD * (c - f) / ((1 - c) * (1 - f))
	return &v
}

// StabilityScore = 100 · Π_w (1 - clamp(withdrawal_w / critical_w)), × 0.7 if abnormal.
// Windows with unknown data are skipped; liquidity added counts as no penalty.
func StabilityScore(trend []domain.WindowChange, abnormal bool, cfg Config) float64 {
	s := 1.0
	for _, w := range trend {
		if w.WithdrawalPct == nil {
			continue
		}
		s *= 1 - clamp(*w.WithdrawalPct/cfg.Critical.For(w.Window), 0, 1)
	}
	if abnormal {
		s *= 0.7
	}
	return round1(s * 100)
}

// DepthScore: log-scaled 0..1 between DepthFloorUSD and DepthRefUSD.
func DepthScore(liquidityUSD float64, cfg Config) float64 {
	if liquidityUSD <= 0 {
		return 0
	}
	return clamp((math.Log10(liquidityUSD)-math.Log10(cfg.DepthFloorUSD))/(math.Log10(cfg.DepthRefUSD)-math.Log10(cfg.DepthFloorUSD)), 0, 1)
}

// FlowScore: 1 when buys ≥ sells, falling linearly to 0 when all trades are sells.
func FlowScore(buys, sells float64) float64 {
	sellShare := sells / (buys + sells)
	return clamp(1-2*math.Max(0, sellShare-0.5), 0, 1)
}

// IceThickness = stability × (0.6·depth + 0.4·flow); flow unknown => depth only.
func IceThickness(stability, depth float64, flow *float64) float64 {
	quality := depth
	if flow != nil {
		quality = 0.6*depth + 0.4**flow
	}
	return round1(stability * quality)
}

func IceLabel(ice float64) string {
	switch {
	case ice >= 70:
		return "thick"
	case ice >= 40:
		return "firm"
	case ice >= 15:
		return "thin"
	default:
		return "cracking"
	}
}

func priceVsLiquidity(in domain.Intelligence, cfg Config) string {
	w, ok := bestWindow(in, cfg)
	if !ok || w.WithdrawalPct == nil {
		return "unknown"
	}
	withdrawal := *w.WithdrawalPct
	priceDrop := 0.0
	if w.PriceChangePct != nil {
		priceDrop = -*w.PriceChangePct
	}
	elevated := cfg.Elevated.For(w.Window)
	switch {
	case withdrawal >= elevated && priceDrop >= 5:
		return "liquidity_removed_with_price_drop"
	case withdrawal >= elevated:
		return "liquidity_removed"
	case priceDrop >= cfg.PriceDropPct:
		return "price_decline_without_liquidity_removal"
	case withdrawal <= -elevated:
		return "liquidity_added"
	default:
		return "stable"
	}
}

// bestWindow: the longest window with adequate coverage.
func bestWindow(in domain.Intelligence, cfg Config) (domain.WindowChange, bool) {
	for i := len(in.Trend) - 1; i >= 0; i-- {
		w := in.Trend[i]
		if w.WithdrawalPct != nil && w.Coverage != nil && *w.Coverage >= cfg.MinCoverage {
			return w, true
		}
	}
	return domain.WindowChange{}, false
}

func insufficient(msg, signal string) domain.Classification {
	return domain.Classification{Status: domain.StatusInsufficientData, Explanation: []string{msg}, Signals: []string{signal}}
}

func clamp(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }
func round1(v float64) float64        { return math.Round(v*10) / 10 }

func nonNil(e []domain.ExcludedPool) []domain.ExcludedPool {
	if e == nil {
		return []domain.ExcludedPool{}
	}
	return e
}
