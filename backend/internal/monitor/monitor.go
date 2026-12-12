// Package monitor runs the liquidity pipeline for watched tokens:
//
//	market data → pool snapshots → intelligence → risk classification → alert → persistence
//
// All state lives in SQLite (snapshots, latest intelligence, alert state), so
// a restart resumes exactly where it left off.
package monitor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/Swastik221/Exit/backend/internal/alerting"
	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/intel"
	"github.com/Swastik221/Exit/backend/internal/market"
	"github.com/Swastik221/Exit/backend/internal/store"
)

type Store interface {
	WatchedMints(ctx context.Context) ([]string, error)
	InsertPoolSnapshots(ctx context.Context, snaps []store.PoolSnapshot) (int, error)
	PoolHistory(ctx context.Context, mint string, since time.Time) ([]intel.Point, error)
	Withdrawal5mBaseline(ctx context.Context, mint string, since, before time.Time) ([]float64, error)
	SaveIntel(ctx context.Context, in domain.Intelligence) error
	LatestIntel(ctx context.Context, mint string) (domain.Intelligence, error)
	RecordIntelError(ctx context.Context, mint string, msg string) error
	AlertState(ctx context.Context, mint string) (domain.AlertState, error)
	SaveAlertState(ctx context.Context, st domain.AlertState) error
	WatchStates(ctx context.Context, mint string) ([]domain.WatchState, error)
	SaveWatchState(ctx context.Context, st domain.WatchState) error
	PruneSnapshots(ctx context.Context, before time.Time) (int64, error)
}

type Fetcher interface {
	Fetch(ctx context.Context, mint string) (market.Fetch, error)
}

type Alerter interface {
	RaiseWith(ctx context.Context, in domain.AlertInput) (alerting.Result, error)
}

type Config struct {
	Interval    time.Duration // poll interval (default 60s)
	Concurrency int           // tokens polled in parallel (default 2)
	Retention   time.Duration // snapshot retention (default 72h; ≥ 24h for the abnormality baseline)
	Intel       intel.Config
	Engine      alerting.EngineConfig
	Skip        func(mint string) bool // tokens never polled (e.g. the synthetic demo token)
	// DisableEngineAlerts: the token-wide risk engine still classifies (for the
	// UI) but no longer raises alerts; the per-watch liquidity_drop rule is the
	// only trigger (build spec: one trigger type). Off by default so earlier
	// milestone tests keep exercising the engine.
	DisableEngineAlerts bool
	Rule                alerting.RuleConfig
	// Position values a wallet's holding of mint in USD for the alert copy
	// ("Your exit cost: 3% → 21%"). Optional.
	Position func(ctx context.Context, wallet, mint string, priceUSD float64) (float64, bool)
	// SlowEvery: tokens that are not thin are polled every SlowEvery rounds
	// (two cadence tiers: watched-and-thin every Interval, others less often).
	// 0 or 1 = every round.
	SlowEvery int
	// RequestBudgetPerMin: the market API budget. If watched tokens × polls/min
	// exceed it, rounds will hit rate limits; the monitor logs a warning. 0 = unchecked.
	RequestBudgetPerMin int
}

func (c *Config) defaults() {
	if c.Interval <= 0 {
		c.Interval = 60 * time.Second
	}
	if c.Concurrency <= 0 {
		c.Concurrency = 2
	}
	if c.Retention < 24*time.Hour {
		c.Retention = 72 * time.Hour
	}
	if c.Intel.StaleAfter == 0 {
		c.Intel = intel.DefaultConfig()
	}
	if c.Engine.Cooldown == nil {
		c.Engine = alerting.DefaultEngineConfig()
	}
	if c.Rule.Debounce == 0 {
		c.Rule = alerting.DefaultRuleConfig()
	}
	if c.Skip == nil {
		c.Skip = func(string) bool { return false }
	}
}

// ErrBusy means the token is already being processed.
var ErrBusy = errors.New("monitor: token is already being refreshed")

type Monitor struct {
	store   Store
	fetcher Fetcher
	alerter Alerter
	cfg     Config
	log     *slog.Logger
	now     func() time.Time

	mu       sync.Mutex
	inflight map[string]bool
	stats    Stats
	round    int64
}

// Stats are exposed for diagnostics.
type Stats struct {
	Rounds        int64
	LastRoundAt   time.Time
	LastRoundTook time.Duration
	Succeeded     int64
	Failed        int64
	Skipped       int64
	Alerts        int64
	Pruned        int64
}

func New(st Store, f Fetcher, a Alerter, cfg Config, log *slog.Logger, now func() time.Time) *Monitor {
	cfg.defaults()
	if log == nil {
		log = slog.Default()
	}
	if now == nil {
		now = time.Now
	}
	return &Monitor{store: st, fetcher: f, alerter: a, cfg: cfg, log: log, now: now, inflight: map[string]bool{}}
}

func (m *Monitor) Config() Config { return m.cfg }

func (m *Monitor) Stats() Stats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stats
}

// Run polls immediately, then every Interval, until ctx is cancelled. Rounds
// never overlap: a slow round delays the next tick instead of stacking up.
func (m *Monitor) Run(ctx context.Context) {
	m.log.Info("monitor started", "interval", m.cfg.Interval, "concurrency", m.cfg.Concurrency, "retention", m.cfg.Retention)
	ticker := time.NewTicker(m.cfg.Interval)
	defer ticker.Stop()
	lastPrune := time.Time{}
	for {
		m.PollAll(ctx)
		if m.now().Sub(lastPrune) >= time.Hour {
			m.prune(ctx)
			lastPrune = m.now()
		}
		select {
		case <-ctx.Done():
			m.log.Info("monitor stopped")
			return
		case <-ticker.C:
		}
	}
}

// RoundSummary describes one polling round.
type RoundSummary struct {
	Mints, Succeeded, Failed, Skipped, Alerts int
}

// PollAll refreshes every watched token with bounded concurrency. One token's
// failure never stops the others.
func (m *Monitor) PollAll(ctx context.Context) RoundSummary {
	start := time.Now()
	mints, err := m.store.WatchedMints(ctx)
	if err != nil {
		m.log.Error("monitor: list watched tokens", "err", err)
		return RoundSummary{}
	}
	if b := m.cfg.RequestBudgetPerMin; b > 0 {
		perMin := float64(len(mints)) * float64(time.Minute) / float64(m.cfg.Interval)
		if perMin > float64(b) {
			m.log.Warn("monitor: watched tokens exceed the market API budget; polls will be rate limited",
				"tokens", len(mints), "requests_per_min", perMin, "budget_per_min", b,
				"hint", "raise EXIT_POLL_INTERVAL or set COINGECKO_API_KEY")
		}
	}
	var (
		mu  sync.Mutex
		sum = RoundSummary{}
		wg  sync.WaitGroup
		sem = make(chan struct{}, m.cfg.Concurrency)
	)
	m.mu.Lock()
	m.round++
	round := m.round
	m.mu.Unlock()
	for _, mint := range mints {
		if m.cfg.Skip(mint) {
			continue
		}
		if !m.dueThisRound(ctx, mint, round) {
			continue
		}
		sum.Mints++
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(mint string) {
			defer wg.Done()
			defer func() { <-sem }()
			res, err := m.refresh(ctx, mint)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case errors.Is(err, ErrBusy):
				sum.Skipped++
			case err != nil:
				sum.Failed++
			default:
				sum.Succeeded++
				sum.Alerts += res.alerts
			}
		}(mint)
	}
	wg.Wait()

	m.mu.Lock()
	m.stats.Rounds++
	m.stats.LastRoundAt, m.stats.LastRoundTook = m.now(), time.Since(start)
	m.stats.Succeeded += int64(sum.Succeeded)
	m.stats.Failed += int64(sum.Failed)
	m.stats.Skipped += int64(sum.Skipped)
	m.stats.Alerts += int64(sum.Alerts)
	m.mu.Unlock()
	if sum.Mints > 0 {
		m.log.Info("monitor round", "tokens", sum.Mints, "ok", sum.Succeeded, "failed", sum.Failed,
			"skipped", sum.Skipped, "alerts", sum.Alerts, "took_ms", time.Since(start).Milliseconds())
	}
	return sum
}

// dueThisRound implements the two cadence tiers: thin tokens (ice below 40 or
// unknown) every round, everything else every SlowEvery rounds.
func (m *Monitor) dueThisRound(ctx context.Context, mint string, round int64) bool {
	if m.cfg.SlowEvery <= 1 || round%int64(m.cfg.SlowEvery) == 1 {
		return true
	}
	in, err := m.store.LatestIntel(ctx, mint)
	if err != nil || in.IceThickness == nil {
		return true
	}
	return *in.IceThickness < 40
}

// Refresh fetches, stores and evaluates one token now (used by the API for
// tokens without fresh data). Returns ErrBusy if a refresh is already running.
func (m *Monitor) Refresh(ctx context.Context, mint string) (domain.Intelligence, error) {
	res, err := m.refresh(ctx, mint)
	return res.intel, err
}

type refreshResult struct {
	intel  domain.Intelligence
	alerts int
}

func (m *Monitor) refresh(ctx context.Context, mint string) (refreshResult, error) {
	if !m.acquire(mint) {
		return refreshResult{}, ErrBusy
	}
	defer m.release(mint)

	f, err := m.fetcher.Fetch(ctx, mint)
	if err != nil {
		m.log.Warn("monitor: market fetch failed", "mint", mint, "err", err)
		// Re-evaluate from stored data so freshness degrades visibly; never alert on it.
		in, _, evalErr := m.evaluate(ctx, mint, "", nil, m.now(), false)
		if evalErr == nil {
			_ = m.store.RecordIntelError(ctx, mint, err.Error())
		}
		return refreshResult{intel: in}, err
	}
	return m.ingest(ctx, f, m.now(), true)
}

// Ingest stores an externally produced fetch (e.g. the demo's synthetic pool
// data) and runs the full pipeline evaluated at `at`. With evaluate=false it
// only stores snapshots (used to seed history).
func (m *Monitor) Ingest(ctx context.Context, f market.Fetch, at time.Time, evaluate bool) (domain.Intelligence, int, error) {
	if !m.acquire(f.Mint) {
		return domain.Intelligence{}, 0, ErrBusy
	}
	defer m.release(f.Mint)
	if !evaluate {
		_, err := m.storeSnapshots(ctx, f)
		return domain.Intelligence{}, 0, err
	}
	res, err := m.ingest(ctx, f, at, true)
	return res.intel, res.alerts, err
}

func (m *Monitor) ingest(ctx context.Context, f market.Fetch, at time.Time, allowAlerts bool) (refreshResult, error) {
	if _, err := m.storeSnapshots(ctx, f); err != nil {
		return refreshResult{}, err
	}
	excluded := make([]domain.ExcludedPool, 0, len(f.Excluded))
	for _, e := range f.Excluded {
		excluded = append(excluded, domain.ExcludedPool{PoolAddress: e.PoolAddress, Reason: e.Reason})
	}
	in, alerted, err := m.evaluate(ctx, f.Mint, f.Source, excluded, at, allowAlerts)
	if err != nil {
		return refreshResult{}, err
	}
	res := refreshResult{intel: in}
	if alerted {
		res.alerts = 1
	}
	return res, nil
}

// storeSnapshots persists observations, annotating each with its own
// price-adjusted liquidity change vs ~5m/15m/1h earlier.
func (m *Monitor) storeSnapshots(ctx context.Context, f market.Fetch) (int, error) {
	if len(f.Observations) == 0 {
		return 0, nil
	}
	hist, err := m.store.PoolHistory(ctx, f.Mint, f.FetchedAt.Add(-intel.MaxLookback()))
	if err != nil {
		return 0, err
	}
	byPool := map[string][]intel.Point{}
	for _, p := range hist {
		byPool[p.Pool] = append(byPool[p.Pool], p)
	}
	snaps := make([]store.PoolSnapshot, 0, len(f.Observations))
	for _, o := range f.Observations {
		s := store.PoolSnapshot{
			Mint: o.Mint, PoolAddress: o.PoolAddress, DEX: o.DEX, BaseMint: o.BaseMint, QuoteMint: o.QuoteMint,
			TokenIsBase: o.TokenIsBase, TakenAt: o.ObservedAt, TokenPriceUSD: o.TokenPriceUSD, CounterPriceUSD: o.CounterPriceUSD,
			ReserveUSD: o.ReserveUSD, TokenReserve: o.TokenReserve, CounterReserve: o.CounterReserve,
			LiquidityUnits: o.LiquidityUnits, FeeBps: o.FeeBps, VolumeUSD24h: o.VolumeUSD24h,
			TxnsKnown: o.TxnsKnown, Buys1h: o.Buys1h, Sells1h: o.Sells1h, Source: o.Source,
		}
		s.LiqChange5m = liqChange(byPool[o.PoolAddress], o, 5*time.Minute)
		s.LiqChange15m = liqChange(byPool[o.PoolAddress], o, 15*time.Minute)
		s.LiqChange1h = liqChange(byPool[o.PoolAddress], o, time.Hour)
		snaps = append(snaps, s)
	}
	return m.store.InsertPoolSnapshots(ctx, snaps)
}

func liqChange(pts []intel.Point, o market.Observation, d time.Duration) *float64 {
	target := o.ObservedAt.Add(-d)
	tol := intel.WindowTolerance(d)
	var best *intel.Point
	bestDiff := time.Duration(math.MaxInt64)
	for i := range pts {
		diff := pts[i].TakenAt.Sub(target)
		if diff < 0 {
			diff = -diff
		}
		if diff <= tol && diff < bestDiff && o.ObservedAt.Sub(pts[i].TakenAt) >= d/2 {
			best, bestDiff = &pts[i], diff
		}
	}
	if best == nil || best.LiquidityUnits <= 0 {
		return nil
	}
	v := (o.LiquidityUnits/best.LiquidityUnits - 1) * 100
	return &v
}

// evaluate computes intelligence from stored data, saves it, and (optionally) runs the alert engine.
func (m *Monitor) evaluate(ctx context.Context, mint, source string, excluded []domain.ExcludedPool, at time.Time, allowAlerts bool) (domain.Intelligence, bool, error) {
	hist, err := m.store.PoolHistory(ctx, mint, at.Add(-intel.MaxLookback()))
	if err != nil {
		return domain.Intelligence{}, false, err
	}
	// Baseline excludes the observation being judged.
	baseline, err := m.store.Withdrawal5mBaseline(ctx, mint, at.Add(-24*time.Hour), at.Add(-store.SnapshotBucket))
	if err != nil {
		return domain.Intelligence{}, false, err
	}
	if source == "" {
		if prev, err := m.store.LatestIntel(ctx, mint); err == nil {
			source = prev.Source
			if excluded == nil {
				excluded = prev.Liquidity.ExcludedPools
			}
		}
	}
	in := intel.Compute(intel.Input{Mint: mint, Now: at, History: hist, Withdrawal5mBaseline: baseline, Excluded: excluded, Source: source}, m.cfg.Intel)
	in.Demo = source == "demo"
	if err := m.store.SaveIntel(ctx, in); err != nil {
		return in, false, err
	}
	if !allowAlerts {
		return in, false, nil
	}

	prev, err := m.store.AlertState(ctx, mint)
	if err != nil {
		return in, false, err
	}
	decision, next := alerting.Decide(prev, in, at, m.cfg.Engine)
	watchAlerts, werr := m.evaluateWatches(ctx, in, at)
	if werr != nil {
		m.log.Warn("watch evaluation", "mint", mint, "err", werr)
	}
	if m.cfg.DisableEngineAlerts {
		return in, watchAlerts > 0, m.store.SaveAlertState(ctx, next)
	}
	if decision.Alert {
		reason, src := decision.Reason, "engine"
		if in.Demo {
			reason, src = "[Demo] Simulated: "+reason, "demo"
		}
		observed := in.Freshness.LastObservedAt
		if _, err := m.alerter.RaiseWith(ctx, domain.AlertInput{
			Mint: mint, Level: decision.Level, Reason: reason, Source: src, Kind: string(decision.Kind),
			Measurements: alerting.Measurements(in, decision.Kind), ObservedAt: observed,
		}); err != nil {
			return in, false, err // state not advanced: the alert will be retried next round
		}
		m.log.Info("alert", "mint", mint, "level", decision.Level, "kind", decision.Kind, "source", src)
	} else if decision.Suppressed != "" && decision.Level != "" {
		m.log.Debug("alert suppressed", "mint", mint, "level", decision.Level, "why", decision.Suppressed)
	}
	return in, decision.Alert, m.store.SaveAlertState(ctx, next)
}

func (m *Monitor) prune(ctx context.Context) {
	n, err := m.store.PruneSnapshots(ctx, m.now().Add(-m.cfg.Retention))
	if err != nil {
		m.log.Warn("monitor: prune snapshots", "err", err)
		return
	}
	m.mu.Lock()
	m.stats.Pruned += n
	m.mu.Unlock()
	if n > 0 {
		m.log.Info("monitor: pruned snapshots", "rows", n, "retention", m.cfg.Retention)
	}
}

// ---- in-flight guard --------------------------------------------

func (m *Monitor) acquire(mint string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.inflight[mint] {
		return false
	}
	m.inflight[mint] = true
	return true
}

func (m *Monitor) release(mint string) {
	m.mu.Lock()
	delete(m.inflight, mint)
	m.mu.Unlock()
}

// evaluateWatches runs the liquidity_drop rule for every watch on the token
// and raises an alert addressed to each watch whose rule fires.
func (m *Monitor) evaluateWatches(ctx context.Context, in domain.Intelligence, at time.Time) (int, error) {
	watches, err := m.store.WatchStates(ctx, in.Mint)
	if err != nil || len(watches) == 0 {
		return 0, err
	}
	if in.Freshness.Status != domain.Fresh {
		return 0, nil // never judge stale data
	}
	maxWindow := 0
	for _, w := range watches {
		if w.Rule.WindowMin > maxWindow {
			maxWindow = w.Rule.WindowMin
		}
	}
	hist, err := m.store.PoolHistory(ctx, in.Mint, at.Add(-time.Duration(maxWindow)*time.Minute-time.Minute))
	if err != nil {
		return 0, err
	}
	series := alerting.IndexSeries(hist)
	fired := 0
	for _, w := range watches {
		d, next := alerting.EvaluateDrop(w, series, at, m.cfg.Rule)
		if d.Fire {
			if err := m.raiseDrop(ctx, in, w, d, at); err != nil {
				return fired, err // state not advanced: retried next poll
			}
			fired++
		} else if d.Suppressed != "" && d.DropPct >= w.Rule.DropPct {
			m.log.Info("watch alert suppressed", "watch_id", w.ID, "mint", in.Mint, "drop_pct", round1(d.DropPct), "why", d.Suppressed)
		}
		if err := m.store.SaveWatchState(ctx, next); err != nil {
			return fired, err
		}
	}
	return fired, nil
}

func (m *Monitor) raiseDrop(ctx context.Context, in domain.Intelligence, w domain.WatchState, d alerting.DropDecision, at time.Time) error {
	symbol := w.Symbol
	if symbol == "" {
		symbol = in.Mint[:4]
	}
	f := float64(in.Exit.FeeBps) / 10_000
	depthNow := in.Liquidity.TokenSideUSD
	depthBefore := depthNow
	if d.Current > 0 {
		depthBefore = depthNow * d.TrailingMax / d.Current
	}
	data := map[string]string{
		"watchId": fmt.Sprint(w.ID),
		"dropPct": fmt.Sprintf("%.1f", d.DropPct),
	}
	if in.Demo {
		data["demo"] = "1"
	}
	var costBefore, costAfter *float64
	price := 0.0
	if in.Liquidity.PriceUSD != nil {
		price = *in.Liquidity.PriceUSD
	}
	if m.cfg.Position != nil && depthNow > 0 {
		if value, ok := m.cfg.Position(ctx, w.Wallet, in.Mint, price); ok && value > 0 {
			// Value before the drop: the same tokens at the price at the trailing max
			// is unknown here; the position is valued now, which only understates.
			b := intel.ExitCost(value, depthBefore, f).CostPct
			a := intel.ExitCost(value, depthNow, f).CostPct
			costBefore, costAfter = &b, &a
			budget := m.cfg.Intel.MaxExitCostPct / 100
			if sb := intel.SafeExitUSD(depthBefore, f, budget); sb != nil {
				data["thicknessBefore"] = fmt.Sprintf("%.0f", alerting.Thickness(*sb, value))
			}
			if sa := intel.SafeExitUSD(depthNow, f, budget); sa != nil {
				data["thicknessAfter"] = fmt.Sprintf("%.0f", alerting.Thickness(*sa, value))
			} else {
				data["thicknessAfter"] = "0"
			}
		}
	}
	src := "engine"
	if in.Demo {
		src = "demo"
	}
	reason := alerting.DropBody(d.DropPct, at.Sub(d.MaxAt), costBefore, costAfter)
	if in.Demo {
		reason = "[Demo] " + reason
	}
	measurements := alerting.Measurements(in, "liquidity_drop")
	measurements["indexTrailingMax"], measurements["indexNow"], measurements["dropPct"] = d.TrailingMax, d.Current, d.DropPct
	measurements["watchId"], measurements["rule"] = w.ID, w.Rule
	observed := in.Freshness.LastObservedAt
	_, err := m.alerter.RaiseWith(ctx, domain.AlertInput{
		Mint: in.Mint, WatchID: w.ID, Wallet: w.Wallet, Level: d.Level, Reason: reason, Source: src, Kind: "liquidity_drop",
		Title: alerting.DropTitle(symbol, in.Demo), PushData: data, Measurements: measurements, ObservedAt: observed,
		FromIndex: &d.TrailingMax, ToIndex: &d.Current, DropPct: &d.DropPct,
	})
	if err == nil {
		m.log.Info("watch alert", "watch_id", w.ID, "mint", in.Mint, "drop_pct", round1(d.DropPct), "level", d.Level, "source", src)
	}
	return err
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
