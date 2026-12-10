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
	for _, mint := range mints {
		if m.cfg.Skip(mint) {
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
