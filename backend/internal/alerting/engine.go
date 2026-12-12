package alerting

import (
	"fmt"
	"strings"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
)

// State is the persisted per-token alert state (table alert_state).
type State = domain.AlertState

type EngineConfig struct {
	Cooldown             map[domain.RiskLevel]time.Duration
	RepeatDeltaPct       float64 // extra withdrawal needed to re-alert at the same level
	DeteriorationStepPct float64 // a "deteriorating" evaluation
	SustainedEvaluations int     // consecutive deteriorating evaluations => elevated
}

func DefaultEngineConfig() EngineConfig {
	return EngineConfig{
		Cooldown: map[domain.RiskLevel]time.Duration{
			domain.RiskElevated: 60 * time.Minute,
			domain.RiskHigh:     30 * time.Minute,
			domain.RiskCritical: 15 * time.Minute,
		},
		RepeatDeltaPct:       10,
		DeteriorationStepPct: 2,
		SustainedEvaluations: 5,
	}
}

type Kind string

const (
	KindThresholdCrossing     Kind = "threshold_crossing"
	KindSuddenWithdrawal      Kind = "sudden_withdrawal"
	KindRepeatedDeterioration Kind = "repeated_deterioration"
	KindSustainedDrain        Kind = "sustained_drain"
)

type Decision struct {
	Alert      bool
	Level      domain.RiskLevel
	Kind       Kind
	Reason     string
	Suppressed string // why an alert-worthy state did not alert
}

func rank(l domain.RiskLevel) int {
	switch l {
	case domain.RiskElevated:
		return 1
	case domain.RiskHigh:
		return 2
	case domain.RiskCritical:
		return 3
	}
	return 0
}

// Decide is pure: given the previous state and fresh intelligence it returns
// whether to alert and the next state. It never alerts on insufficient data.
func Decide(prev State, in domain.Intelligence, now time.Time, cfg EngineConfig) (Decision, State) {
	next := prev
	next.Mint, next.UpdatedAt = in.Mint, now

	if st := in.Classification.Status; st == domain.StatusInsufficientData || st == domain.StatusStale {
		return Decision{Suppressed: string(st)}, next // keep last known level; unknown is not "recovered"
	}

	maxW := 0.0
	if m := in.MaxWithdrawalPct(); m != nil {
		maxW = *m
	}
	w5, _ := in.Window("5m")
	if w5.WithdrawalPct != nil && *w5.WithdrawalPct >= cfg.DeteriorationStepPct {
		next.Consecutive = prev.Consecutive + 1
	} else {
		next.Consecutive = 0
	}

	level := in.Classification.Level
	kind := KindThresholdCrossing
	if level == "" && next.Consecutive >= cfg.SustainedEvaluations {
		level, kind = domain.RiskElevated, KindSustainedDrain
	}
	next.Level = level
	if level == "" {
		return Decision{}, next
	}
	if kind == KindThresholdCrossing && hasSignalPrefix(in, "withdrawal_5m_") && !hasSignalPrefix(in, "withdrawal_15m_") && !hasSignalPrefix(in, "withdrawal_1h_") {
		kind = KindSuddenWithdrawal
	}

	sinceLast := now.Sub(prev.LastAlertAt)
	cooling := !prev.LastAlertAt.IsZero() && sinceLast < cfg.Cooldown[level]
	worsened := maxW >= prev.LastAlertWithdrawal+cfg.RepeatDeltaPct

	d := Decision{Level: level, Kind: kind}
	switch {
	case rank(level) > rank(prev.Level):
		// Upward crossing. Suppress flapping: we alerted at this level or higher
		// recently and things have not materially worsened since.
		if rank(level) <= rank(prev.LastAlertLevel) && cooling && !worsened {
			d.Suppressed = fmt.Sprintf("cooldown: %s alert sent %s ago", prev.LastAlertLevel, sinceLast.Round(time.Second))
			return d, next
		}
		d.Alert = true
	case rank(level) == rank(prev.Level):
		if cooling {
			d.Suppressed = fmt.Sprintf("cooldown: already alerted %s ago", sinceLast.Round(time.Second))
			return d, next
		}
		if !worsened {
			d.Suppressed = "no material deterioration since last alert"
			return d, next
		}
		d.Alert, d.Kind = true, KindRepeatedDeterioration
	default:
		return Decision{Level: level, Suppressed: "de-escalation"}, next
	}

	d.Reason = Reason(in, d.Kind)
	next.LastAlertLevel, next.LastAlertAt, next.LastAlertWithdrawal = level, now, maxW
	return d, next
}

// Reason is the human-readable alert body: what was measured, when.
func Reason(in domain.Intelligence, kind Kind) string {
	var parts []string
	switch kind {
	case KindSustainedDrain:
		parts = append(parts, "Liquidity has been draining steadily over several checks.")
	case KindRepeatedDeterioration:
		parts = append(parts, "Liquidity kept deteriorating since the last alert.")
	}
	// One measurement line keeps push notifications readable: the shortest
	// window that breached a threshold (explanations are ordered 5m → 1h).
	for _, e := range in.Classification.Explanation {
		if strings.HasPrefix(e, "Liquidity down") || strings.HasPrefix(e, "The 5-minute withdrawal") {
			parts = append(parts, e)
			break
		}
	}
	parts = append(parts, fmt.Sprintf("Pool liquidity now $%s across %d pool(s).", compactUSD(in.Liquidity.USD), in.Liquidity.PoolCount))
	if c := in.DataQuality.Confidence; c == "low" || c == "medium" {
		parts = append(parts, "Data confidence: "+c+".")
	}
	if in.Freshness.LastObservedAt != nil {
		parts = append(parts, "Observed "+in.Freshness.LastObservedAt.Format("15:04 MST")+".")
	}
	return strings.Join(parts, " ")
}

// Measurements are persisted with each alert so it can be audited later.
func Measurements(in domain.Intelligence, kind Kind) map[string]any {
	m := map[string]any{
		"kind":         kind,
		"status":       in.Classification.Status,
		"signals":      in.Classification.Signals,
		"liquidityUsd": in.Liquidity.USD,
		"poolCount":    in.Liquidity.PoolCount,
		"source":       in.Source,
	}
	for _, w := range in.Trend {
		if w.WithdrawalPct != nil {
			m["withdrawal"+w.Window+"Pct"] = *w.WithdrawalPct
		}
		if w.PriceChangePct != nil {
			m["priceChange"+w.Window+"Pct"] = *w.PriceChangePct
		}
	}
	if in.Freshness.LastObservedAt != nil {
		m["observedAt"] = in.Freshness.LastObservedAt.Format(time.RFC3339)
	}
	if in.IceThickness != nil {
		m["iceThickness"] = *in.IceThickness
	}
	if in.Exit.SafeExitUSD != nil {
		m["safeExitUsd"] = *in.Exit.SafeExitUSD
	}
	if in.Abnormal.ZScore != nil {
		m["zScore5m"] = *in.Abnormal.ZScore
	}
	m["confidence"] = in.DataQuality.Confidence
	m["dataQualityScore"] = in.DataQuality.Score
	if in.DataQuality.PoolCoverage != nil {
		m["poolCoverage"] = *in.DataQuality.PoolCoverage
	}
	return m
}

func hasSignalPrefix(in domain.Intelligence, prefix string) bool {
	for _, s := range in.Classification.Signals {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

func compactUSD(v float64) string {
	switch {
	case v >= 1e6:
		return fmt.Sprintf("%.2fM", v/1e6)
	case v >= 1e3:
		return fmt.Sprintf("%.1fk", v/1e3)
	default:
		return fmt.Sprintf("%.0f", v)
	}
}
