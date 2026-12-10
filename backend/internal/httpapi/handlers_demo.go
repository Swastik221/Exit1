package httpapi

import (
	"context"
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
}

// DefaultDemoSteps simulate a rug: elevated → significant → critical.
var DefaultDemoSteps = []DemoStep{
	{After: 3 * time.Second, LPRemaining: 0.87, SellFraction: 0.03, Buys: 6, Sells: 38},
	{After: 12 * time.Second, LPRemaining: 0.72, SellFraction: 0.08, Buys: 3, Sells: 95},
	{After: 22 * time.Second, LPRemaining: 0.25, SellFraction: 0.20, Buys: 1, Sells: 160},
}

type DemoStartRequest struct {
	Wallet string `json:"wallet"`
}

type DemoStartResponse struct {
	Mint     string             `json:"mint"`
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
	wallet, err := s.identity(r, req.Wallet)
	if err != nil {
		return err
	}
	req.Wallet = wallet
	if s.intel == nil { // checked after authentication: do not reveal config to anonymous callers
		return notConfigured("the liquidity engine is not running")
	}
	ctx := r.Context()
	decimals := 6
	if err := s.store.UpsertToken(ctx, domain.TokenMeta{Mint: DemoMint, Symbol: "DEMO", Name: "EXIT Demo Token", Decimals: &decimals}); err != nil {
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
	for _, back := range []time.Duration{time.Hour, 15 * time.Minute, 5 * time.Minute, 10 * time.Second} {
		if _, _, err := s.intel.Ingest(ctx, demoFetch(start.Add(-back), 1, 0, 20, 18), start.Add(-back), false); err != nil {
			return err
		}
	}
	if _, _, err := s.intel.Ingest(ctx, demoFetch(start, 1, 0, 20, 18), start, true); err != nil {
		return err
	}

	resp := DemoStartResponse{Mint: DemoMint, Watch: watch, PushMode: s.alerts.Notifier.Mode()}
	for _, st := range s.demoSteps {
		resp.Steps = append(resp.Steps, DemoStepResponse{AfterSeconds: st.After.Seconds(), LPRemaining: st.LPRemaining})
	}

	s.demoWG.Add(1)
	go func() {
		defer s.demoWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		wall := time.Now()
		for i, st := range s.demoSteps {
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
			if _, _, err := s.intel.Ingest(ctx, demoFetch(at, st.LPRemaining, st.SellFraction, st.Buys, st.Sells), at, true); err != nil {
				s.log.Warn("demo step", "step", i, "err", err)
			}
		}
	}()

	writeJSON(w, http.StatusAccepted, resp)
	return nil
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
