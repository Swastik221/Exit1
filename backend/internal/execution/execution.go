// Package execution compares executable Jupiter quotes with EXIT's
// constant-product estimate and turns the comparison into user-facing
// warnings. The Jupiter quote is always the authoritative execution estimate;
// EXIT's model is context (it cannot see concentrated-liquidity ranges, pools
// outside the top 20, or multi-hop routes).
package execution

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/intel"
	"github.com/Swastik221/Exit/backend/internal/jupiter"
)

const Disclaimer = "Executable quote from Jupiter at the time shown, not a guaranteed price. " +
	"If the market moves beyond your slippage limit the transaction fails instead of returning less than the minimum."

// Config holds the safety margins. Defaults are conservative proposals.
type Config struct {
	ImpactWarnPct          float64 // inform above this Jupiter price impact (default 5)
	ImpactAckPct           float64 // require explicit acknowledgement above this impact (default 15)
	CostAckPct             float64 // require acknowledgement above this total quoted cost (default 15)
	UnderestimateMarginPct float64 // warn when the quote costs this many pp more than EXIT's model (default 2)
}

func DefaultConfig() Config {
	return Config{ImpactWarnPct: 5, ImpactAckPct: 15, CostAckPct: 15, UnderestimateMarginPct: 2}
}

// Routes converts Jupiter's route plan to the API shape.
func Routes(q jupiter.Quote) []domain.QuoteRoute {
	out := make([]domain.QuoteRoute, 0, len(q.RoutePlan))
	for _, r := range q.RoutePlan {
		out = append(out, domain.QuoteRoute{Label: r.SwapInfo.Label, AMMKey: r.SwapInfo.AMMKey, Percent: r.Percent,
			InAmount: r.SwapInfo.InAmount, OutAmount: r.SwapInfo.OutAmount, FeeAmount: r.SwapInfo.FeeAmount, FeeMint: r.SwapInfo.FeeMint})
	}
	return out
}

// Assess values the quote with Jupiter USD prices (same source for both legs),
// compares it with EXIT's estimate from the token's intelligence, and derives
// warnings. prices and in may be nil/incomplete; missing inputs are reported,
// never replaced by zero.
func Assess(q jupiter.Quote, prices map[string]jupiter.Price, in *domain.Intelligence, cfg Config) domain.QuoteAssessment {
	a := domain.QuoteAssessment{Warnings: []domain.QuoteWarning{}}
	warn := func(code, msg string, ack bool) {
		a.Warnings = append(a.Warnings, domain.QuoteWarning{Code: code, Message: msg, RequiresAcknowledgement: ack})
		a.RequiresAck = a.RequiresAck || ack
	}

	if f, err := strconv.ParseFloat(q.PriceImpactPct, 64); err == nil && !math.IsNaN(f) {
		pct := f * 100
		a.PriceImpactPct = &pct
		switch {
		case pct >= cfg.ImpactAckPct:
			warn("extreme_price_impact", fmt.Sprintf("This sale moves the price by about %.1f%%. Consider selling a smaller amount.", pct), true)
		case pct >= cfg.ImpactWarnPct:
			warn("high_price_impact", fmt.Sprintf("This sale moves the price by about %.1f%%.", pct), false)
		}
	}

	pin, okIn := prices[q.InputMint]
	pout, okOut := prices[q.OutputMint]
	inUnits, okA := units(q.InAmount, pin.Decimals)
	outUnits, okB := units(q.OutAmount, pout.Decimals)
	if okIn && okOut && okA && okB && inUnits > 0 {
		inUSD, outUSD := inUnits*pin.USD, outUnits*pout.USD
		cost := (1 - outUSD/inUSD) * 100
		a.InputUSD, a.OutputUSD, a.QuotedCostPct = &inUSD, &outUSD, &cost
		if cost >= cfg.CostAckPct {
			warn("high_exit_cost", fmt.Sprintf("You would receive about %.1f%% less than the current market value.", cost), true)
		}
	} else {
		a.PricesUnavailable = true
		warn("prices_unavailable", "Could not value this quote in USD; rely on the minimum received amount.", false)
	}

	if in != nil {
		a.RiskStatus = in.Classification.Status
		switch in.Classification.Status {
		case domain.StatusCritical, domain.StatusSignificant:
			warn("liquidity_risk", fmt.Sprintf("Liquidity risk is %s; quotes can change quickly.", in.Classification.Status), false)
		case domain.StatusStale, domain.StatusInsufficientData:
			warn("market_data_unavailable", "EXIT has no fresh liquidity data for this token; only the Jupiter quote is available.", false)
		}
		if a.InputUSD != nil && in.Freshness.Status == domain.Fresh && in.Liquidity.TokenSideUSD > 0 {
			est := intel.ExitCost(*a.InputUSD, in.Liquidity.TokenSideUSD, float64(in.Exit.FeeBps)/10_000).CostPct
			a.EngineCostPct = &est
			div := *a.QuotedCostPct - est
			a.DivergencePct = &div
			if div >= cfg.UnderestimateMarginPct {
				warn("model_underestimate", fmt.Sprintf("Executing costs %.1f percentage points more than EXIT's pool-model estimate; the Jupiter quote is the one that counts.", div), false)
			}
		}
	}
	return a
}

// units converts a base-unit integer string to token units.
func units(amount string, decimals int) (float64, bool) {
	v, ok := new(big.Float).SetString(amount)
	if !ok || decimals < 0 || decimals > 30 {
		return 0, false
	}
	f, _ := new(big.Float).Quo(v, new(big.Float).SetFloat64(math.Pow10(decimals))).Float64()
	return f, true
}

// ---- comparison harness -----------------------------------------------------------

// Quoter is what the harness needs from Jupiter.
type Quoter interface {
	Quote(ctx context.Context, r jupiter.QuoteRequest) (jupiter.Quote, error)
	Prices(ctx context.Context, mints ...string) (map[string]jupiter.Price, error)
}

// Row is one trade size in the comparison.
type Row struct {
	SizeUSD        float64
	InAmount       string
	EngineCostPct  *float64
	QuotedCostPct  *float64
	PriceImpactPct *float64
	DivergencePct  *float64
	Routes         []string
	ContextSlot    uint64
	QuotedAt       time.Time
	Err            string
}

// Compare quotes each USD size (input token → outputMint) and compares the
// executable cost with EXIT's estimate. Quotes only: nothing is signed or sent.
func Compare(ctx context.Context, q Quoter, in domain.Intelligence, outputMint string, sizesUSD []float64, slippageBps int) ([]Row, error) {
	prices, err := q.Prices(ctx, in.Mint, outputMint)
	if err != nil {
		return nil, fmt.Errorf("prices: %w", err)
	}
	pin, ok := prices[in.Mint]
	if !ok {
		return nil, fmt.Errorf("no Jupiter price for %s", in.Mint)
	}
	rows := make([]Row, 0, len(sizesUSD))
	for _, size := range sizesUSD {
		row := Row{SizeUSD: size}
		amt := new(big.Float).Mul(big.NewFloat(size/pin.USD), new(big.Float).SetFloat64(math.Pow10(pin.Decimals)))
		amtInt, _ := amt.Int(nil)
		row.InAmount = amtInt.String()
		if amtInt.Sign() <= 0 {
			row.Err = "size rounds to zero units"
			rows = append(rows, row)
			continue
		}
		quote, err := q.Quote(ctx, jupiter.QuoteRequest{InputMint: in.Mint, OutputMint: outputMint, Amount: row.InAmount, SlippageBps: slippageBps})
		if err != nil {
			row.Err = err.Error()
			rows = append(rows, row)
			continue
		}
		intel := in
		a := Assess(quote, prices, &intel, DefaultConfig())
		row.EngineCostPct, row.QuotedCostPct, row.PriceImpactPct, row.DivergencePct = a.EngineCostPct, a.QuotedCostPct, a.PriceImpactPct, a.DivergencePct
		row.Routes, row.ContextSlot, row.QuotedAt = quote.RouteLabels(), quote.ContextSlot, quote.QuotedAt
		rows = append(rows, row)
	}
	return rows, nil
}
