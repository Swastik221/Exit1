package alerting

import (
	"strings"
	"testing"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func intelWith(status domain.RiskStatus, level domain.RiskLevel, w5, w1h float64, signals ...string) domain.Intelligence {
	observed := t0
	return domain.Intelligence{
		Mint:      "MINT",
		Freshness: domain.Freshness{Status: domain.Fresh, LastObservedAt: &observed},
		Liquidity: domain.LiquidityNow{USD: 120_000, PoolCount: 2},
		Trend: []domain.WindowChange{
			{Window: "5m", WithdrawalPct: &w5},
			{Window: "1h", WithdrawalPct: &w1h},
		},
		Classification: domain.Classification{Status: status, Level: level, Signals: signals,
			Explanation: []string{"Liquidity down 42.0% in 5m (price-adjusted; nominal -45.0%)."}},
	}
}

func normal() domain.Intelligence { return intelWith(domain.StatusNormal, "", 0, 0) }

func elevated(w float64) domain.Intelligence {
	return intelWith(domain.StatusElevated, domain.RiskElevated, w, w, "withdrawal_1h_elevated")
}

func critical5m(w float64) domain.Intelligence {
	return intelWith(domain.StatusCritical, domain.RiskCritical, w, 0, "withdrawal_5m_critical")
}

func TestEscalationAlertsAndDeescalationDoesNot(t *testing.T) {
	cfg := DefaultEngineConfig()
	d, s := Decide(State{}, elevated(22), t0, cfg)
	if !d.Alert || d.Level != domain.RiskElevated || d.Kind != KindThresholdCrossing || !strings.Contains(d.Reason, "Liquidity down") {
		t.Fatalf("first elevated: %+v", d)
	}
	d, s = Decide(s, critical5m(45), t0.Add(time.Minute), cfg)
	if !d.Alert || d.Level != domain.RiskCritical || d.Kind != KindSuddenWithdrawal {
		t.Fatalf("escalation to critical: %+v", d)
	}
	d, s = Decide(s, normal(), t0.Add(2*time.Minute), cfg)
	if d.Alert || s.Level != "" || s.LastAlertLevel != domain.RiskCritical {
		t.Fatalf("recovery should not alert and should keep history: %+v %+v", d, s)
	}
}

func TestSameLevelIsSuppressedUntilCooldownAndWorsening(t *testing.T) {
	cfg := DefaultEngineConfig()
	_, s := Decide(State{}, elevated(22), t0, cfg)

	d, s := Decide(s, elevated(25), t0.Add(10*time.Minute), cfg)
	if d.Alert || !strings.HasPrefix(d.Suppressed, "cooldown") {
		t.Fatalf("within cooldown: %+v", d)
	}
	d, s = Decide(s, elevated(25), t0.Add(61*time.Minute), cfg)
	if d.Alert || d.Suppressed != "no material deterioration since last alert" {
		t.Fatalf("after cooldown but not worse: %+v", d)
	}
	d, _ = Decide(s, elevated(33), t0.Add(62*time.Minute), cfg)
	if !d.Alert || d.Kind != KindRepeatedDeterioration {
		t.Fatalf("after cooldown and ≥10pp worse: %+v", d)
	}
}

func TestFlappingAcrossThresholdIsSuppressed(t *testing.T) {
	cfg := DefaultEngineConfig()
	_, s := Decide(State{}, elevated(21), t0, cfg)
	_, s = Decide(s, normal(), t0.Add(2*time.Minute), cfg) // dips below threshold
	d, s := Decide(s, elevated(22), t0.Add(4*time.Minute), cfg)
	if d.Alert || !strings.HasPrefix(d.Suppressed, "cooldown") {
		t.Fatalf("re-crossing within cooldown must not re-alert: %+v", d)
	}
	// ...unless it escalates above the last alerted level.
	d, _ = Decide(s, critical5m(40), t0.Add(5*time.Minute), cfg)
	if !d.Alert || d.Level != domain.RiskCritical {
		t.Fatalf("escalation above the last alerted level must alert: %+v", d)
	}
}

func TestInsufficientDataNeverAlertsOrResets(t *testing.T) {
	cfg := DefaultEngineConfig()
	_, s := Decide(State{}, critical5m(50), t0, cfg)
	stale := domain.Intelligence{Mint: "MINT", Classification: domain.Classification{Status: domain.StatusInsufficientData}}
	d, s2 := Decide(s, stale, t0.Add(time.Minute), cfg)
	if d.Alert || s2.Level != domain.RiskCritical {
		t.Fatalf("stale data must not alert or clear the level: %+v %+v", d, s2)
	}
}

func TestSustainedDrainEscalatesToElevated(t *testing.T) {
	cfg := DefaultEngineConfig()
	s := State{}
	drip := intelWith(domain.StatusNormal, "", 3, 8)
	var d Decision
	for i := 0; i < 5; i++ {
		d, s = Decide(s, drip, t0.Add(time.Duration(i)*time.Minute), cfg)
		if i < 4 && d.Alert {
			t.Fatalf("alerted too early at evaluation %d", i)
		}
	}
	if !d.Alert || d.Kind != KindSustainedDrain || d.Level != domain.RiskElevated || s.Consecutive != 5 {
		t.Fatalf("sustained drain: %+v %+v", d, s)
	}
	_, s = Decide(s, normal(), t0.Add(10*time.Minute), cfg)
	if s.Consecutive != 0 {
		t.Fatal("a calm evaluation resets the streak")
	}
}

func TestMeasurementsIncludeWindowsAndTimestamp(t *testing.T) {
	m := Measurements(critical5m(45), KindSuddenWithdrawal)
	if m["withdrawal5mPct"] != 45.0 || m["observedAt"] != t0.Format(time.RFC3339) || m["liquidityUsd"] != 120_000.0 || m["kind"] != KindSuddenWithdrawal {
		t.Fatalf("measurements = %v", m)
	}
}
