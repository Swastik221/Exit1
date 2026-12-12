package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Swastik221/Exit/backend/internal/alerting"
	"github.com/Swastik221/Exit/backend/internal/coingecko"
	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/market"
	"github.com/Swastik221/Exit/backend/internal/push"
	"github.com/Swastik221/Exit/backend/internal/store"
)

const (
	mintA  = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
	mintB  = "DezXAZ8z7PnrnRJjz3wXBoRgixCa6xjnB7YaB1pPB263"
	solM   = "So11111111111111111111111111111111111111112"
	wallet = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM"
	solUSD = 60.0
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

// ---- deterministic fixtures ---------------------------------------------------------

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

// cp is a constant-product pool with x tokens and y SOL.
type cp struct {
	addr        string
	x, y        float64
	tokenIsBase bool
}

func (p cp) pool(mint string) coingecko.Pool {
	tokenPrice := p.y / p.x * solUSD
	out := coingecko.Pool{Address: p.addr, DEX: "raydium", ReserveUSD: 2 * p.y * solUSD, FeeBps: 25, VolumeUSD24h: 10_000,
		Txns: map[string]coingecko.TxnCounts{"h1": {Buys: 10, Sells: 10}}}
	if p.tokenIsBase {
		out.BaseMint, out.QuoteMint, out.BasePriceUSD, out.QuotePriceUSD = mint, solM, tokenPrice, solUSD
	} else {
		out.BaseMint, out.QuoteMint, out.BasePriceUSD, out.QuotePriceUSD = solM, mint, solUSD, tokenPrice
	}
	return out
}

// scripted market: pools per mint, mutable between polls; errors per mint.
type scripted struct {
	mu    sync.Mutex
	pools map[string][]cp
	fail  map[string]error
	calls int
}

func (s *scripted) Mode() coingecko.Mode { return "test" }
func (s *scripted) TokenPools(_ context.Context, mint string) ([]coingecko.Pool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if err := s.fail[mint]; err != nil {
		return nil, err
	}
	var out []coingecko.Pool
	for _, p := range s.pools[mint] {
		out = append(out, p.pool(mint))
	}
	return out, nil
}
func (s *scripted) set(mint string, pools ...cp) {
	s.mu.Lock()
	s.pools[mint] = pools
	s.mu.Unlock()
}

type recorder struct {
	mu   sync.Mutex
	msgs []push.Message
}

func (r *recorder) Mode() string { return "test" }
func (r *recorder) Send(_ context.Context, _ string, m push.Message) error {
	r.mu.Lock()
	r.msgs = append(r.msgs, m)
	r.mu.Unlock()
	return nil
}
func (r *recorder) count() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.msgs) }

type rig struct {
	t       *testing.T
	st      *store.Store
	src     *scripted
	clk     *clock
	pushes  *recorder
	monitor *Monitor
	path    string
}

func newRig(t *testing.T, path string) *rig {
	t.Helper()
	if path == "" {
		path = ":memory:"
	}
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r := &rig{t: t, st: st, src: &scripted{pools: map[string][]cp{}, fail: map[string]error{}}, clk: &clock{t: t0.Add(-time.Hour)}, pushes: &recorder{}, path: path}
	r.build()
	return r
}

func (r *rig) build() {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ing := market.NewIngestor(r.src, time.Nanosecond, r.clk.Now)
	svc := &alerting.Service{Store: r.st, Notifier: r.pushes, Log: log}
	r.monitor = New(r.st, ing, svc, Config{Concurrency: 2}, log, r.clk.Now)
}

func (r *rig) watch(mint string) {
	if _, _, err := r.st.AddWatch(context.Background(), wallet, mint); err != nil {
		r.t.Fatal(err)
	}
}

// pollAt advances the clock and runs one round.
func (r *rig) pollAt(at time.Time) RoundSummary {
	r.clk.Set(at)
	return r.monitor.PollAll(context.Background())
}

func (r *rig) intel(mint string) domain.Intelligence {
	r.t.Helper()
	in, err := r.st.LatestIntel(context.Background(), mint)
	if err != nil {
		r.t.Fatalf("no intel for %s: %v", mint, err)
	}
	return in
}

func (r *rig) alerts(mint string) []domain.Alert {
	a, err := r.st.AlertsForMint(context.Background(), mint, 50)
	if err != nil {
		r.t.Fatal(err)
	}
	return a
}

// history polls steady pools at -60m, -15m, -5m (relative to t0).
func (r *rig) history(mint string, pools ...cp) {
	r.src.set(mint, pools...)
	for _, d := range []time.Duration{time.Hour, 15 * time.Minute, 5 * time.Minute} {
		r.pollAt(t0.Add(-d))
	}
}

func removeLP(p cp, keep float64) cp { p.x *= keep; p.y *= keep; return p }

func swapSell(p cp, frac float64) cp { // sell frac·x tokens into the pool, no LP change
	k := p.x * p.y
	p.x *= 1 + frac
	p.y = k / p.x
	return p
}

// ---- pipeline tests -------------------------------------------------------------------

func TestPipelineLiquidityPullRaisesCriticalAlertWithMeasurements(t *testing.T) {
	r := newRig(t, "")
	r.watch(mintA)
	r.st.UpsertDevice(context.Background(), wallet, "device-1", domain.PlatformAndroid)
	a := cp{addr: "POOL_A", x: 1_000_000, y: 1_000, tokenIsBase: true}
	b := cp{addr: "POOL_B", x: 500_000, y: 500, tokenIsBase: false} // token is the QUOTE asset here
	r.history(mintA, a, b)
	if len(r.alerts(mintA)) != 0 {
		t.Fatal("steady history must not alert")
	}

	r.src.set(mintA, removeLP(a, 0.5), removeLP(b, 0.5)) // half of all LP pulled within 5m
	sum := r.pollAt(t0)
	if sum.Succeeded != 1 || sum.Alerts != 1 {
		t.Fatalf("round = %+v", sum)
	}

	in := r.intel(mintA)
	if in.Classification.Status != domain.StatusCritical || in.Liquidity.PoolCount != 2 {
		t.Fatalf("intel = %+v", in.Classification)
	}
	w5, _ := in.Window("5m")
	if w5.WithdrawalPct == nil || *w5.WithdrawalPct < 49.9 || *w5.WithdrawalPct > 50.1 {
		t.Fatalf("5m withdrawal = %v", w5.WithdrawalPct)
	}

	alerts := r.alerts(mintA)
	if len(alerts) != 1 || alerts[0].Level != domain.RiskCritical || alerts[0].Source != "engine" || alerts[0].Kind != string(alerting.KindThresholdCrossing) {
		t.Fatalf("alerts = %+v", alerts)
	}
	var m map[string]any
	if err := json.Unmarshal(alerts[0].Measurements, &m); err != nil || m["withdrawal5mPct"] == nil || m["observedAt"] != t0.Format(time.RFC3339) {
		t.Fatalf("measurements = %s (%v)", alerts[0].Measurements, err)
	}
	if alerts[0].ObservedAt == nil || !alerts[0].ObservedAt.Equal(t0) {
		t.Fatalf("observedAt = %v", alerts[0].ObservedAt)
	}
	if r.pushes.count() != 1 {
		t.Fatalf("pushes = %d", r.pushes.count())
	}
	if n, _ := r.st.CountSnapshots(context.Background(), mintA); n != 8 {
		t.Fatalf("snapshots = %d, want 4 polls × 2 pools", n)
	}
}

func TestPipelinePriceOnlyDeclineDoesNotAlert(t *testing.T) {
	r := newRig(t, "")
	r.watch(mintA)
	a := cp{addr: "POOL_A", x: 1_000_000, y: 1_000, tokenIsBase: true}
	r.history(mintA, a)
	r.src.set(mintA, swapSell(a, 0.3)) // price -41%, liquidity untouched
	r.pollAt(t0)

	in := r.intel(mintA)
	w5, _ := in.Window("5m")
	if *w5.PriceChangePct > -35 || *w5.WithdrawalPct > 0.001 {
		t.Fatalf("price %.1f%% withdrawal %.3f%%", *w5.PriceChangePct, *w5.WithdrawalPct)
	}
	if in.Classification.Status != domain.StatusNormal || len(r.alerts(mintA)) != 0 {
		t.Fatalf("price-only decline alerted: %+v", in.Classification)
	}
}

func TestPipelineDuplicateSnapshotsAreIgnored(t *testing.T) {
	r := newRig(t, "")
	r.watch(mintA)
	r.src.set(mintA, cp{addr: "POOL_A", x: 1_000_000, y: 1_000, tokenIsBase: true})
	r.pollAt(t0)
	r.pollAt(t0.Add(2 * time.Second)) // same 5s bucket
	if n, _ := r.st.CountSnapshots(context.Background(), mintA); n != 1 {
		t.Fatalf("snapshots = %d, want 1", n)
	}
}

func TestPipelineCooldownAndRepeatedCrossings(t *testing.T) {
	r := newRig(t, "")
	r.watch(mintA)
	a := cp{addr: "POOL_A", x: 1_000_000, y: 1_000, tokenIsBase: true}
	r.history(mintA, a)

	r.src.set(mintA, removeLP(a, 0.88)) // -12% in 5m => elevated
	r.pollAt(t0)
	r.pollAt(t0.Add(time.Minute)) // still elevated vs 5m ago? (window anchored at -4m: steady) - no new alert either way
	r.pollAt(t0.Add(2 * time.Minute))
	if got := len(r.alerts(mintA)); got != 1 {
		t.Fatalf("alerts = %d, want 1 (cooldown)", got)
	}

	r.src.set(mintA, removeLP(a, 0.4)) // escalates to critical
	r.pollAt(t0.Add(3 * time.Minute))
	alerts := r.alerts(mintA)
	if len(alerts) != 2 || alerts[0].Level != domain.RiskCritical {
		t.Fatalf("escalation alerts = %+v", alerts)
	}
}

func TestPollingFailureIsolatedAndDataGoesStale(t *testing.T) {
	r := newRig(t, "")
	r.watch(mintA)
	r.watch(mintB)
	r.src.set(mintA, cp{addr: "POOL_A", x: 1_000_000, y: 1_000, tokenIsBase: true})
	r.src.set(mintB, cp{addr: "POOL_B", x: 1_000_000, y: 1_000, tokenIsBase: true})
	r.pollAt(t0)

	r.src.mu.Lock()
	r.src.fail[mintA] = errors.New("HTTP 503")
	r.src.mu.Unlock()
	sum := r.pollAt(t0.Add(10 * time.Minute))
	if sum.Failed != 1 || sum.Succeeded != 1 {
		t.Fatalf("round = %+v", sum)
	}
	a := r.intel(mintA)
	// M3 reported insufficient_data here; M4 reports stale_data (documented change).
	if a.Freshness.Status != domain.Stale || a.Classification.Status != domain.StatusStale {
		t.Fatalf("failed token should go stale, not zero: %+v %+v", a.Freshness, a.Classification)
	}
	if a.Liquidity.USD == 0 {
		t.Fatal("stale token must keep last known liquidity")
	}
	if b := r.intel(mintB); b.Freshness.Status != domain.Fresh {
		t.Fatalf("healthy token affected: %+v", b.Freshness)
	}
}

func TestMissingPoolInResponseDoesNotAlert(t *testing.T) {
	r := newRig(t, "")
	r.watch(mintA)
	a := cp{addr: "POOL_A", x: 1_000_000, y: 1_000, tokenIsBase: true}
	b := cp{addr: "POOL_B", x: 4_000_000, y: 4_000, tokenIsBase: true}
	r.history(mintA, a, b)
	r.src.set(mintA, a) // API omitted the larger pool this time
	r.pollAt(t0)
	in := r.intel(mintA)
	if in.Classification.Status != domain.StatusNormal || len(r.alerts(mintA)) != 0 || len(in.Liquidity.MissingInLatest) != 1 {
		t.Fatalf("missing pool treated as withdrawal: %+v missing=%v", in.Classification, in.Liquidity.MissingInLatest)
	}
}

func TestRestartRecoversHistoryAndAlertState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exit.db")
	r := newRig(t, path)
	r.watch(mintA)
	a := cp{addr: "POOL_A", x: 1_000_000, y: 1_000, tokenIsBase: true}
	r.history(mintA, a)
	r.src.set(mintA, removeLP(a, 0.4))
	r.pollAt(t0)
	if len(r.alerts(mintA)) != 1 {
		t.Fatal("expected one critical alert before restart")
	}
	r.st.Close()

	// "Restart": new store handle and monitor on the same database file.
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r.st = st
	r.build()
	r.pollAt(t0.Add(time.Minute)) // still critical, within cooldown
	if got := len(r.alerts(mintA)); got != 1 {
		t.Fatalf("restart re-sent the alert: %d alerts", got)
	}
	in := r.intel(mintA)
	if w1h, _ := in.Window("1h"); w1h.WithdrawalPct == nil {
		t.Fatal("history was not recovered after restart")
	}
}

func TestRefreshIsGuardedAgainstConcurrentDuplicates(t *testing.T) {
	r := newRig(t, "")
	r.watch(mintA)
	r.src.set(mintA, cp{addr: "POOL_A", x: 1, y: 1, tokenIsBase: true})
	if !r.monitor.acquire(mintA) {
		t.Fatal("acquire")
	}
	if _, err := r.monitor.Refresh(context.Background(), mintA); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy, got %v", err)
	}
	sum := r.monitor.PollAll(context.Background())
	if sum.Skipped != 1 || r.src.calls != 0 {
		t.Fatalf("in-flight token was polled again: %+v calls=%d", sum, r.src.calls)
	}
	r.monitor.release(mintA)
}

func TestSkipAndRetention(t *testing.T) {
	r := newRig(t, "")
	r.watch(mintA)
	r.watch(mintB)
	r.monitor.cfg.Skip = func(m string) bool { return m == mintB }
	r.src.set(mintA, cp{addr: "POOL_A", x: 1_000_000, y: 1_000, tokenIsBase: true})
	r.pollAt(t0)
	if sum := r.pollAt(t0.Add(time.Minute)); sum.Mints != 1 {
		t.Fatalf("skipped mint was polled: %+v", sum)
	}
	r.clk.Set(t0.Add(73 * time.Hour))
	r.monitor.prune(context.Background())
	if n, _ := r.st.CountSnapshots(context.Background(), mintA); n != 0 {
		t.Fatalf("retention left %d rows", n)
	}
	if r.monitor.Stats().Pruned != 2 {
		t.Fatalf("pruned = %d", r.monitor.Stats().Pruned)
	}
}

func TestRunStopsOnContextCancel(t *testing.T) {
	r := newRig(t, "")
	r.monitor.cfg.Interval = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.monitor.Run(ctx); close(done) }()
	time.Sleep(35 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Run did not stop on cancel")
	}
	if r.monitor.Stats().Rounds < 2 {
		t.Fatalf("rounds = %d", r.monitor.Stats().Rounds)
	}
}
