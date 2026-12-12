package alerting

import (
	"math"
	"testing"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/intel"
)

// cpPool returns a constant-product observation for a pool with invariant k
// (token·USD-quote units) at token price p: reserve = 2·√(k·p).
func cpPool(at time.Time, k, p float64) intel.Point {
	return intel.Point{Pool: "P1", TakenAt: at, ReserveUSD: 2 * math.Sqrt(k*p), TokenPriceUSD: p}
}

// Definition of done: a token whose price moved >30% with no liquidity event
// moves the index by less than 5%.
func TestIndexIgnoresPriceMoves(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	k := 1e10
	series := IndexSeries([]intel.Point{cpPool(t0, k, 1.0), cpPool(t0.Add(time.Hour), k, 0.5)})
	if len(series) != 2 {
		t.Fatalf("series len %d", len(series))
	}
	reserveDrop := 1 - series[1].ReserveUSD/series[0].ReserveUSD
	indexDrop := 1 - series[1].Index/series[0].Index
	if reserveDrop < 0.29 {
		t.Fatalf("reserve should fall ~29%% on a halving, got %.3f", reserveDrop)
	}
	if math.Abs(indexDrop) > 0.05 {
		t.Fatalf("index moved %.3f on a pure price move", indexDrop)
	}
}

func TestIndexSumsPoolsAndCarriesGaps(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	a := intel.Point{Pool: "A", TakenAt: t0, ReserveUSD: 100, TokenPriceUSD: 1}
	b := intel.Point{Pool: "B", TakenAt: t0.Add(time.Second), ReserveUSD: 300, TokenPriceUSD: 1}
	a2 := intel.Point{Pool: "A", TakenAt: t0.Add(time.Minute), ReserveUSD: 100, TokenPriceUSD: 1} // B missing
	s := IndexSeries([]intel.Point{a, b, a2})
	if len(s) != 2 || s[0].Index != 400 || s[1].Index != 400 {
		t.Fatalf("got %+v", s)
	}
}

func watchState(created time.Time) domain.WatchState {
	return domain.WatchState{Watch: domain.Watch{ID: 1, Rule: domain.DefaultWatchRule(), CreatedAt: created, ArmedAt: created.Add(5 * time.Minute)}}
}

// Definition of done: inject a 40% drop. The alert fires within two ticks, not
// on the first, and not again for fifteen minutes.
func TestDropFiresOnSecondTickThenCoolsDown(t *testing.T) {
	cfg := DefaultRuleConfig()
	t0 := time.Unix(1_700_000_000, 0)
	st := watchState(t0.Add(-time.Hour))
	var series []IndexPoint
	tick := func(i int, idx float64) DropDecision {
		at := t0.Add(time.Duration(i) * 20 * time.Second)
		series = append(series, IndexPoint{At: at, Index: idx, ReserveUSD: idx * 10})
		var d DropDecision
		d, st = EvaluateDrop(st, series, at, cfg)
		return d
	}
	for i := 0; i < 10; i++ {
		if d := tick(i, 1000); d.Fire {
			t.Fatal("fired on flat liquidity")
		}
	}
	if d := tick(10, 600); d.Fire || d.Suppressed == "" {
		t.Fatalf("fired on the first tick below: %+v", d)
	}
	d := tick(11, 600)
	if !d.Fire || math.Round(d.DropPct) != 40 || d.Level != domain.RiskHigh {
		t.Fatalf("expected fire at 40%%: %+v", d)
	}
	// A further collapse within 15 minutes is suppressed by cooldown.
	for i := 12; i < 12+3*14; i++ {
		if d := tick(i, 100); d.Fire {
			t.Fatalf("re-fired during cooldown at tick %d", i)
		}
	}
	// After the cooldown, the further 83% drop from the post-alert level fires.
	fired := false
	for i := 12 + 3*14; i < 12+3*20; i++ {
		if tick(i, 100).Fire {
			fired = true
			break
		}
	}
	if !fired {
		t.Fatal("expected a fire after the cooldown for the further drop")
	}
}

func TestDropArmingFloorAndRecovery(t *testing.T) {
	cfg := DefaultRuleConfig()
	t0 := time.Unix(1_700_000_000, 0)

	// Arming: watch made 1 minute ago.
	st := watchState(t0.Add(-time.Minute))
	series := []IndexPoint{{At: t0.Add(-40 * time.Second), Index: 1000, ReserveUSD: 50_000}, {At: t0.Add(-20 * time.Second), Index: 500, ReserveUSD: 25_000}, {At: t0, Index: 500, ReserveUSD: 25_000}}
	st.BelowCount = 1
	d, _ := EvaluateDrop(st, series, t0, cfg)
	if d.Fire || d.Suppressed == "" {
		t.Fatalf("armed too early: %+v", d)
	}

	// Floor: reserve under $1,000 when watched.
	st = watchState(t0.Add(-time.Hour))
	small := 400.0
	st.FloorReserveUSD, st.BelowCount = &small, 1
	if d, _ := EvaluateDrop(st, series, t0, cfg); d.Fire {
		t.Fatal("fired under the floor")
	}

	// Recovery: one tick below, then back above, resets the trailing max.
	st = watchState(t0.Add(-time.Hour))
	s2 := []IndexPoint{{At: t0, Index: 1000, ReserveUSD: 50_000}, {At: t0.Add(20 * time.Second), Index: 700, ReserveUSD: 35_000}}
	_, st = EvaluateDrop(st, s2, s2[1].At, cfg)
	s2 = append(s2, IndexPoint{At: t0.Add(40 * time.Second), Index: 800, ReserveUSD: 40_000})
	_, st = EvaluateDrop(st, s2, s2[2].At, cfg)
	if st.BelowCount != 0 || !st.ResetAt.Equal(s2[2].At) {
		t.Fatalf("recovery did not reset: %+v", st)
	}
}

func TestCopy(t *testing.T) {
	a, b := 3.0, 21.0
	if got := DropBody(41.2, 20*time.Minute, &a, &b); got != "Liquidity down 41% in 20 minutes. Your exit cost: 3.0% → 21%." {
		t.Fatal(got)
	}
	if got := DropTitle("BONK", false); got != "The ice is cracking under $BONK" {
		t.Fatal(got)
	}
	if Thickness(250, 1000) != 25 || Thickness(5000, 1000) != 100 {
		t.Fatal("thickness")
	}
}
