package httpapi

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/market"
)

// DemoMint is a synthetic, deterministic address (base58 of
// sha256("exit-demo-token")). It is not a real token; it exists so the demo
// never makes claims about a real asset.
const DemoMint = "7ygzu2CAH73wKQPNhibwxcqps4uhkNjX559Tqn8MfU9x"

const (
	demoPool     = "DemoPoo1111111111111111111111111111111111111"
	demoSOL      = "So11111111111111111111111111111111111111112"
	demoSOLPrice = 60.0
	demoTokens   = 30_000_000.0 // token units in the pool before the scenario
	demoSOLUnits = 1_500.0      // SOL in the pool before the scenario (≈$180k liquidity)
)

// DemoStep is one scripted change to the synthetic pool. LPRemaining is the
// fraction of the original liquidity left; SellFraction then swaps that share
// of the pool's tokens in (price drops, liquidity units unchanged).
type DemoStep struct {
	After        time.Duration
	LPRemaining  float64
	SellFraction float64
	Buys, Sells  int
	// Replay of a real observation (fixture): when ReserveUSD > 0 these are
	// used as-is instead of the synthetic LP/sell model.
	PriceUSD, ReserveUSD, QuotePriceUSD float64
}

// DefaultDemoSteps simulate a rug: elevated → significant → critical.
var DefaultDemoSteps = []DemoStep{
	{After: 3 * time.Second, LPRemaining: 0.87, SellFraction: 0.03, Buys: 6, Sells: 38},
	{After: 12 * time.Second, LPRemaining: 0.72, SellFraction: 0.08, Buys: 3, Sells: 95},
	{After: 22 * time.Second, LPRemaining: 0.25, SellFraction: 0.20, Buys: 1, Sells: 160},
}

type DemoStartRequest struct {
	Pubkey string `json:"pubkey,omitempty"` // build spec name
	Wallet string `json:"wallet,omitempty"`
}

type DemoStartResponse struct {
	RunID    string             `json:"runId"`
	Mint     string             `json:"mint"`
	Symbol   string             `json:"symbol"`
	Label    string             `json:"label"` // mandatory on-screen disclosure
	Watch    domain.Watch       `json:"watch"`
	PushMode string             `json:"pushMode"` // "fcm" | "simulated"
	Steps    []DemoStepResponse `json:"steps"`
}

type DemoStepResponse struct {
	AfterSeconds float64 `json:"afterSeconds"`
	LPRemaining  float64 `json:"lpRemaining"`
}

// demoStart watches the synthetic DEMO token for the wallet and replays a
// scripted liquidity pull through the REAL pipeline (snapshots → intelligence
// → classification → alert engine → push). Every alert it produces is stored
// with source "demo" and prefixed "[Demo] Simulated:".
func (s *Server) demoStart(w http.ResponseWriter, r *http.Request) error {
	if !s.demoEnabled {
		return &APIError{Status: http.StatusForbidden, Code: CodeNotConfigured, Message: "demo mode is disabled (EXIT_DEMO_ENABLED)"}
	}
	var req DemoStartRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	claimed, err := pick("pubkey", req.Pubkey, req.Wallet)
	if err != nil {
		return err
	}
	wallet, err := s.identity(r, claimed)
	if err != nil {
		return err
	}
	req.Wallet = wallet
	if s.intel == nil { // checked after authentication: do not reveal config to anonymous callers
		return notConfigured("the liquidity engine is not running")
	}
	ctx := r.Context()
	decimals := demoDecimals
	sc := s.demoScenario()
	if err := s.store.UpsertToken(ctx, domain.TokenMeta{Mint: DemoMint, Symbol: sc.Symbol, Name: sc.Name, Decimals: &decimals}); err != nil {
		return err
	}
	watch, _, err := s.store.AddWatch(ctx, req.Wallet, DemoMint)
	if err != nil {
		return err
	}
	// Each run starts from a clean, steady history so the scenario is repeatable.
	if err := s.store.ResetMintAnalytics(ctx, DemoMint); err != nil {
		return err
	}
	start := s.now()
	// The demo watch is armed at once: its history is the replayed pre-removal data.
	if err := s.store.ResetWatchStates(ctx, DemoMint, start.Add(-time.Second)); err != nil {
		return err
	}
	for _, seed := range sc.Seed {
		at := start.Add(-seed.Before)
		if _, _, err := s.intel.Ingest(ctx, demoStepFetch(at, seed.Step), at, false); err != nil {
			return err
		}
	}
	if _, _, err := s.intel.Ingest(ctx, demoStepFetch(start, sc.Start), start, true); err != nil {
		return err
	}

	resp := DemoStartResponse{RunID: newID(8), Mint: DemoMint, Watch: watch, PushMode: s.alerts.Notifier.Mode(), Label: sc.Label, Symbol: sc.Symbol}
	for _, st := range sc.Steps {
		resp.Steps = append(resp.Steps, DemoStepResponse{AfterSeconds: st.After.Seconds(), LPRemaining: st.LPRemaining})
	}

	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		wall := time.Now()
		for i, st := range sc.Steps {
			if wait := st.After - time.Since(wall); wait > 0 {
				select {
				case <-time.After(wait):
				case <-ctx.Done():
					return
				}
			}
			// Distinct observation times even when steps have no delay (tests).
			at := start.Add(st.After)
			if min := start.Add(time.Duration(i+1) * 6 * time.Second); at.Before(min) {
				at = min
			}
			if _, _, err := s.intel.Ingest(ctx, demoStepFetch(at, st), at, true); err != nil {
				s.log.Warn("demo step", "step", i, "err", err)
			}
		}
	}()

	writeJSON(w, http.StatusAccepted, resp)
	return nil
}

// demoStepFetch builds the observation for one step: a replayed real point
// when the step carries one, else the synthetic constant-product model.
func demoStepFetch(at time.Time, st DemoStep) market.Fetch {
	if st.ReserveUSD <= 0 {
		return demoFetch(at, st.LPRemaining, st.SellFraction, st.Buys, st.Sells)
	}
	q := st.QuotePriceUSD
	if q <= 0 {
		q = demoSOLPrice
	}
	counter := st.ReserveUSD / 2 / q
	tokens := st.ReserveUSD / 2 / st.PriceUSD
	o := market.Observation{
		Mint: DemoMint, PoolAddress: demoPool, DEX: "demo", BaseMint: DemoMint, QuoteMint: demoSOL, TokenIsBase: true,
		TokenPriceUSD: st.PriceUSD, CounterPriceUSD: q, ReserveUSD: st.ReserveUSD, TokenReserve: tokens, CounterReserve: counter,
		LiquidityUnits: st.ReserveUSD / (2 * math.Sqrt(st.PriceUSD*q)), FeeBps: 25, VolumeUSD24h: math.NaN(),
		TxnsKnown: st.Buys+st.Sells > 0, Buys1h: st.Buys, Sells1h: st.Sells, ObservedAt: at.UTC(), Source: "demo",
	}
	return market.Fetch{Mint: DemoMint, Observations: []market.Observation{o}, FetchedAt: at, Source: "demo", PoolsSeen: 1}
}

// demoFetch builds one synthetic constant-product observation.
func demoFetch(at time.Time, lpRemaining, sellFraction float64, buys, sells int) market.Fetch {
	x, y := demoTokens*lpRemaining, demoSOLUnits*lpRemaining
	if sellFraction > 0 {
		k := x * y
		x *= 1 + sellFraction
		y = k / x
	}
	price := y / x * demoSOLPrice
	reserve := 2 * y * demoSOLPrice
	o := market.Observation{
		Mint: DemoMint, PoolAddress: demoPool, DEX: "demo", BaseMint: DemoMint, QuoteMint: demoSOL, TokenIsBase: true,
		TokenPriceUSD: price, CounterPriceUSD: demoSOLPrice, ReserveUSD: reserve, TokenReserve: x, CounterReserve: y,
		LiquidityUnits: reserve / (2 * math.Sqrt(price*demoSOLPrice)), FeeBps: 25, VolumeUSD24h: 96_000,
		TxnsKnown: true, Buys1h: buys, Sells1h: sells, ObservedAt: at.UTC(), Source: "demo",
	}
	return market.Fetch{Mint: DemoMint, Observations: []market.Observation{o}, FetchedAt: at, Source: "demo", PoolsSeen: 1}
}

// ---- scenario -----------------------------------------------------------------------

const demoDecimals = 6

// demoRugJSON is a real historical liquidity removal (see testdata/demo_rug.json
// and its "sources"); empty if no fixture is present.
//
//go:embed testdata/demo_rug.json
var demoRugJSON []byte

type rugFixture struct {
	Token struct {
		Mint, Symbol, Name string
	} `json:"token"`
	Pool struct {
		Address, Dex, QuoteMint, QuoteSymbol string
	} `json:"pool"`
	Event struct {
		Date        string  `json:"date"`
		Description string  `json:"description"`
		Signature   *string `json:"removalTxSignature"`
	} `json:"event"`
	Points []struct {
		T             int64   `json:"t"`
		PriceUSD      float64 `json:"priceUsd"`
		ReserveUSD    float64 `json:"reserveUsd"`
		QuotePriceUSD float64 `json:"quotePriceUsd"`
		Buys          *int    `json:"buys"`
		Sells         *int    `json:"sells"`
	} `json:"points"`
}

type demoSeed struct {
	Before time.Duration
	Step   DemoStep
}

type demoScenario struct {
	Symbol, Name, Label string
	Seed                []demoSeed // history before the replay starts
	Start               DemoStep   // t+0
	Steps               []DemoStep // the replay
	PositionTokens      float64    // synthetic position size (UI units)
}

// DemoLabel is the mandatory disclosure, shown as a persistent banner.
func demoLabel(symbol, date string) string {
	return fmt.Sprintf("Demo - replaying a real liquidity removal on %s, %s. No real transaction will be signed.", symbol, date)
}

func loadRugFixture() (rugFixture, bool) {
	var f rugFixture
	if len(demoRugJSON) == 0 || json.Unmarshal(demoRugJSON, &f) != nil || len(f.Points) < 4 || f.Token.Symbol == "" {
		return f, false
	}
	return f, true
}

// Compressed clock: three healthy replayed polls, the removal at t+20s (the
// ice visibly breaks), then the post-removal polls. The rule's debounce fires
// on the second poll below the threshold, at t+35s.
var (
	preDropOffsets  = []time.Duration{5 * time.Second, 10 * time.Second, 15 * time.Second}
	dropOffset      = 20 * time.Second
	postDropOffsets = []time.Duration{35 * time.Second, 45 * time.Second, 55 * time.Second}
)

func (s *Server) demoScenario() demoScenario {
	if s.demoStepsOverride == nil {
		if f, ok := loadRugFixture(); ok {
			return scenarioFromFixture(f)
		}
	}
	steps := s.demoSteps
	sc := demoScenario{Symbol: "DEMO", Name: "EXIT Demo Token", Label: "Demo - synthetic liquidity removal. No real transaction will be signed.",
		Start: DemoStep{LPRemaining: 1, Buys: 20, Sells: 18}, Steps: steps}
	for _, back := range []time.Duration{time.Hour, 15 * time.Minute, 5 * time.Minute, 10 * time.Second} {
		sc.Seed = append(sc.Seed, demoSeed{Before: back, Step: sc.Start})
	}
	sc.PositionTokens = demoPositionTokens(demoStepFetch(time.Now(), sc.Start))
	return sc
}

// scenarioFromFixture: points before the largest single drop in the
// liquidity index become history; the drop and what follows is replayed on
// the compressed clock (evenly resampled onto replayOffsets).
func scenarioFromFixture(f rugFixture) demoScenario {
	pts := f.Points
	idx := func(i int) float64 {
		q := pts[i].QuotePriceUSD
		if q <= 0 {
			q = 1
		}
		return pts[i].ReserveUSD / (2 * math.Sqrt(pts[i].PriceUSD*q))
	}
	drop, worst := 1, 0.0
	for i := 1; i < len(pts); i++ {
		if d := 1 - idx(i)/idx(i-1); d > worst {
			worst, drop = d, i
		}
	}
	step := func(i int) DemoStep {
		p := pts[i]
		st := DemoStep{PriceUSD: p.PriceUSD, ReserveUSD: p.ReserveUSD, QuotePriceUSD: p.QuotePriceUSD}
		if p.Buys != nil {
			st.Buys = *p.Buys
		}
		if p.Sells != nil {
			st.Sells = *p.Sells
		}
		return st
	}
	// t+0 is the point len(preDropOffsets)+1 polls before the removal; points
	// before it become history at their real offsets (within the lookback).
	startIdx := drop - len(preDropOffsets) - 1
	if startIdx < 0 {
		startIdx = 0
	}
	sc := demoScenario{Symbol: f.Token.Symbol, Name: "Demo replay: " + f.Token.Name, Label: demoLabel(f.Token.Symbol, f.Event.Date)}
	for i := 0; i < startIdx; i++ {
		before := time.Duration(pts[startIdx].T-pts[i].T) * time.Second
		if before <= 0 || before > 70*time.Minute {
			continue
		}
		sc.Seed = append(sc.Seed, demoSeed{Before: before, Step: step(i)})
	}
	sc.Start = step(startIdx)
	k := 0
	for i := startIdx + 1; i < drop && k < len(preDropOffsets); i++ {
		st := step(i)
		st.After = preDropOffsets[k]
		sc.Steps = append(sc.Steps, st)
		k++
	}
	st := step(drop)
	st.After = dropOffset
	sc.Steps = append(sc.Steps, st)
	for k, i := 0, drop+1; k < len(postDropOffsets); k, i = k+1, i+1 {
		if i >= len(pts) {
			i = len(pts) - 1
		}
		st := step(i)
		st.After = postDropOffsets[k]
		sc.Steps = append(sc.Steps, st)
	}
	sc.PositionTokens = demoPositionTokens(demoStepFetch(time.Now(), sc.Start))
	return sc
}

// demoPositionTokens sizes the synthetic position at half the safe exit size
// at the start, so the ice starts solid (thickness 100) and visibly thins.
func demoPositionTokens(f market.Fetch) float64 {
	o := f.Observations[0]
	depth := o.ReserveUSD / 2
	const fee, budget = 0.0025, 0.02
	safe := depth * (budget - fee) / ((1 - budget) * (1 - fee))
	return 0.5 * safe / o.TokenPriceUSD
}

// DemoPositionUSD values the synthetic demo position (ok=false for other mints).
func DemoPositionUSD(mint string, priceUSD float64) (float64, bool) {
	if mint != DemoMint || priceUSD <= 0 {
		return 0, false
	}
	return currentDemoPositionTokens() * priceUSD, true
}

var demoPositionCache = func() float64 {
	if f, ok := loadRugFixture(); ok {
		return scenarioFromFixture(f).PositionTokens
	}
	return demoPositionTokens(demoFetch(time.Now(), 1, 0, 0, 0))
}()

func currentDemoPositionTokens() float64 { return demoPositionCache }

func demoHolding() domain.Holding {
	tokens := currentDemoPositionTokens()
	raw := fmt.Sprintf("%.0f", tokens*math.Pow10(demoDecimals))
	return domain.Holding{Mint: DemoMint, Amount: raw, Decimals: demoDecimals, UIAmount: fmt.Sprintf("%.6f", tokens), Demo: true}
}

// demoVerdict: the demo token is synthetic; its rows say so rather than
// inventing on-chain facts.
func demoVerdict() ([]domain.VerdictRow, []domain.PoolSummary) {
	rows := []domain.VerdictRow{
		{Key: "demo", Label: "Data", Value: "Replayed pool history", Severity: "unknown", Field: "demo fixture (not live CoinGecko data)"},
		{Key: "pool_count", Label: "Pools", Value: "1", Severity: "ok", Field: "demo fixture"},
	}
	return rows, []domain.PoolSummary{{DEX: "demo", Address: demoPool}}
}
