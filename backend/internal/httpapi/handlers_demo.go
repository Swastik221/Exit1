package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
)

// DemoMint is a synthetic, deterministic address (base58 of
// sha256("exit-demo-token")). It is not a real token; it exists so the demo
// never makes claims about a real asset.
const DemoMint = "7ygzu2CAH73wKQPNhibwxcqps4uhkNjX559Tqn8MfU9x"

type DemoStep struct {
	After  time.Duration
	Level  domain.RiskLevel
	Reason string
}

// DefaultDemoSteps simulate a liquidity pull. Every reason is labelled
// [Demo] so it can never be mistaken for a real signal.
var DefaultDemoSteps = []DemoStep{
	{3 * time.Second, domain.RiskElevated, "[Demo] Simulated: sell pressure rising, 38 sells vs 4 buys in the last hour."},
	{12 * time.Second, domain.RiskHigh, "[Demo] Simulated: pool liquidity fell 62% in 10 minutes."},
	{22 * time.Second, domain.RiskCritical, "[Demo] Simulated: LP tokens removed — liquidity down 98%."},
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
	AfterSeconds float64          `json:"afterSeconds"`
	Level        domain.RiskLevel `json:"level"`
}

// demoStart watches the synthetic demo token for the wallet and raises a
// scripted sequence of alerts, each pushed to the wallet's registered devices.
func (s *Server) demoStart(w http.ResponseWriter, r *http.Request) error {
	if !s.demoEnabled {
		return &APIError{Status: http.StatusForbidden, Code: CodeNotConfigured, Message: "demo mode is disabled (EXIT_DEMO_ENABLED)"}
	}
	var req DemoStartRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	if err := domain.ValidateAddress(req.Wallet); err != nil {
		return badRequest("wallet: " + err.Error())
	}
	decimals := 6
	if err := s.store.UpsertToken(r.Context(), domain.TokenMeta{Mint: DemoMint, Symbol: "DEMO", Name: "EXIT Demo Token", Decimals: &decimals}); err != nil {
		return err
	}
	watch, _, err := s.store.AddWatch(r.Context(), req.Wallet, DemoMint)
	if err != nil {
		return err
	}

	resp := DemoStartResponse{Mint: DemoMint, Watch: watch, PushMode: s.alerts.Notifier.Mode()}
	for _, st := range s.demoSteps {
		resp.Steps = append(resp.Steps, DemoStepResponse{AfterSeconds: st.After.Seconds(), Level: st.Level})
	}

	s.demoWG.Add(1)
	go func() {
		defer s.demoWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		start := time.Now()
		for _, st := range s.demoSteps {
			if wait := st.After - time.Since(start); wait > 0 {
				select {
				case <-time.After(wait):
				case <-ctx.Done():
					return
				}
			}
			if _, err := s.alerts.Raise(ctx, DemoMint, st.Level, st.Reason); err != nil {
				s.log.Warn("demo alert", "err", err)
			}
		}
	}()

	writeJSON(w, http.StatusAccepted, resp)
	return nil
}

// demoMarket fakes market data that degrades with the latest demo alert.
func demoMarket(latest *domain.Alert, now time.Time) *domain.Market {
	m := &domain.Market{
		PriceUSD: 0.0042, LiquidityUSD: 182_000, Volume24hUSD: 96_000, PriceChange1h: 1.8,
		Buys1h: 41, Sells1h: 37, PoolCount: 1, TopPoolAddress: DemoMint, TopPoolDEX: "demo", ObservedAt: now.UTC(),
	}
	if latest == nil {
		return m
	}
	switch latest.Level {
	case domain.RiskElevated:
		m.LiquidityUSD, m.PriceChange1h, m.Buys1h, m.Sells1h = 151_000, -6.5, 4, 38
	case domain.RiskHigh:
		m.LiquidityUSD, m.PriceUSD, m.PriceChange1h, m.Buys1h, m.Sells1h = 69_000, 0.0031, -26.0, 2, 112
	case domain.RiskCritical:
		m.LiquidityUSD, m.PriceUSD, m.PriceChange1h, m.Buys1h, m.Sells1h = 3_600, 0.0002, -95.2, 0, 140
	}
	return m
}
