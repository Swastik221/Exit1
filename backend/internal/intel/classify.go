package intel

import (
	"fmt"

	"github.com/Swastik221/Exit/backend/internal/domain"
)

// Classify maps intelligence to a risk status with human explanations.
//
//	stale_data         last observation older than StaleAfter (M4; M3 used insufficient_data)
//	insufficient_data  no observation at all, or no usable pools
//	critical           any window withdrawal ≥ Critical threshold
//	significant        any window ≥ Significant
//	elevated           any window ≥ Elevated, OR an abnormal 5m withdrawal
//	normal             otherwise (including price-only declines)
//
// Windows below MinCoverage are reported but do not escalate.
func Classify(in domain.Intelligence, cfg Config) domain.Classification {
	switch {
	case in.Freshness.Status == domain.Stale:
		// M4: reported as its own status (M3 reported insufficient_data).
		age := "unknown"
		if in.Freshness.AgeSeconds != nil {
			age = fmt.Sprintf("%.0f min ago", *in.Freshness.AgeSeconds/60)
		}
		return domain.Classification{Status: domain.StatusStale, Signals: []string{"stale_data"}, Explanation: []string{
			fmt.Sprintf("Market data is stale (last observation %s); EXIT will not assess risk on old data. Last known values are shown for reference only.", age)}}
	case in.Freshness.Status != domain.Fresh:
		return insufficient("No recent market observations for this token.", "no_data")
	case in.Liquidity.PoolCount == 0:
		return insufficient("No pool for this token passed data checks in the latest observation.", "no_usable_pools")
	}

	c := domain.Classification{Status: domain.StatusNormal, Explanation: []string{}, Signals: []string{}}
	rank := 0
	raise := func(r int, s domain.RiskStatus) {
		if r > rank {
			rank, c.Status = r, s
		}
	}

	known := 0
	for _, w := range in.Trend {
		if w.WithdrawalPct == nil {
			continue
		}
		known++
		if w.Coverage != nil && *w.Coverage < cfg.MinCoverage {
			c.Explanation = append(c.Explanation, fmt.Sprintf("%s change covers only %.0f%% of earlier liquidity (pools missing from the latest data); not used for escalation.", w.Window, *w.Coverage*100))
			c.Signals = append(c.Signals, "low_coverage_"+w.Window)
			continue
		}
		v := *w.WithdrawalPct
		var level string
		switch {
		case v >= cfg.Critical.For(w.Window):
			raise(3, domain.StatusCritical)
			level = "critical"
		case v >= cfg.Significant.For(w.Window):
			raise(2, domain.StatusSignificant)
			level = "significant"
		case v >= cfg.Elevated.For(w.Window):
			raise(1, domain.StatusElevated)
			level = "elevated"
		}
		if level != "" {
			c.Signals = append(c.Signals, fmt.Sprintf("withdrawal_%s_%s", w.Window, level))
			c.Explanation = append(c.Explanation, withdrawalSentence(w))
		}
	}

	if in.Abnormal.Abnormal && in.Abnormal.ZScore != nil {
		raise(1, domain.StatusElevated)
		c.Signals = append(c.Signals, "abnormal_withdrawal_5m")
		w5, _ := in.Window("5m")
		c.Explanation = append(c.Explanation, fmt.Sprintf("The 5-minute withdrawal (%.1f%%) is %.1f standard deviations above this token's recent norm.", deref(w5.WithdrawalPct), *in.Abnormal.ZScore))
	}

	switch in.PriceVsLiquidity {
	case "price_decline_without_liquidity_removal":
		if w, ok := bestWindow(in, cfg); ok {
			c.Signals = append(c.Signals, "price_decline_without_withdrawal")
			c.Explanation = append(c.Explanation, fmt.Sprintf("Price fell %.1f%% over %s but price-adjusted liquidity changed only %+.1f%%: this is a price move, not liquidity being pulled.", -deref(w.PriceChangePct), w.Window, -deref(w.WithdrawalPct)))
		}
	case "liquidity_added":
		c.Signals = append(c.Signals, "liquidity_added")
		c.Explanation = append(c.Explanation, "Liquidity was added recently.")
	}

	if known == 0 {
		c.Signals = append(c.Signals, "no_history")
		c.Explanation = append(c.Explanation, "Not enough history yet to measure liquidity changes; current depth only.")
	}
	if c.Status == domain.StatusNormal && len(c.Explanation) == 0 {
		c.Explanation = append(c.Explanation, "Liquidity is stable across the measured windows.")
	}
	if ice := in.IceThickness; ice != nil {
		c.Explanation = append(c.Explanation, fmt.Sprintf("Ice thickness %.0f/100 (%s); about $%s can be sold for ≤%.0f%% total cost.", *ice, in.IceLabel, money(in.Exit.SafeExitUSD), cfg.MaxExitCostPct))
	}
	c.Level = LevelFor(c.Status)
	return c
}

// LevelFor maps a status to the alert level ("" = no alert).
func LevelFor(s domain.RiskStatus) domain.RiskLevel {
	switch s {
	case domain.StatusElevated:
		return domain.RiskElevated
	case domain.StatusSignificant:
		return domain.RiskHigh
	case domain.StatusCritical:
		return domain.RiskCritical
	}
	return ""
}

func withdrawalSentence(w domain.WindowChange) string {
	s := fmt.Sprintf("Liquidity down %.1f%% in %s (price-adjusted; nominal %+.1f%%)", *w.WithdrawalPct, w.Window, deref(w.NominalChangePct))
	if w.PriceChangePct != nil {
		s += fmt.Sprintf(", price %+.1f%%", *w.PriceChangePct)
	}
	return s + "."
}

func deref(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

func money(p *float64) string {
	if p == nil {
		return "0"
	}
	v := *p
	switch {
	case v >= 1e6:
		return fmt.Sprintf("%.1fM", v/1e6)
	case v >= 1e3:
		return fmt.Sprintf("%.1fk", v/1e3)
	default:
		return fmt.Sprintf("%.0f", v)
	}
}
