package alerting

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/intel"
)

// ---- the liquidity index ----------------------------------------------------------
//
// For a constant-product pool, reserve_in_usd = 2·√(k·P·q), so reserve scales
// with √price. Dividing it out,
//
//	liquidity_index = reserve_in_usd / √price_usd
//
// is proportional to √k: it does not move when the price moves, only when
// liquidity is added or removed. The token's index is the sum over its pools,
// so liquidity moving between venues is not a drop.

// IndexPoint is the token's aggregate liquidity index at one poll.
type IndexPoint struct {
	At         time.Time
	Index      float64
	ReserveUSD float64
}

// PoolIndex is one pool's contribution (0 when the price is unknown).
func PoolIndex(reserveUSD, priceUSD float64) float64 {
	if reserveUSD <= 0 || priceUSD <= 0 {
		return 0
	}
	return reserveUSD / math.Sqrt(priceUSD)
}

// pollGap separates polls: snapshots of one fetch share (almost) one time.
const pollGap = 15 * time.Second

// IndexSeries groups stored pool snapshots into polls and sums the index across
// pools. A pool absent from a poll carries its last known value forward, so a
// data gap never reads as liquidity removed (the same rule the intel engine
// uses); a pool that is drained still reports its (tiny) reserve and counts.
func IndexSeries(points []intel.Point) []IndexPoint {
	if len(points) == 0 {
		return nil
	}
	pts := append([]intel.Point(nil), points...)
	sort.Slice(pts, func(i, j int) bool { return pts[i].TakenAt.Before(pts[j].TakenAt) })

	type poll struct {
		at    time.Time
		pools map[string]intel.Point
	}
	var polls []poll
	for _, p := range pts {
		if n := len(polls); n == 0 || p.TakenAt.Sub(polls[n-1].at) > pollGap {
			polls = append(polls, poll{at: p.TakenAt, pools: map[string]intel.Point{}})
		}
		cur := &polls[len(polls)-1]
		cur.pools[p.Pool] = p
		if p.TakenAt.After(cur.at) {
			cur.at = p.TakenAt
		}
	}
	last := map[string]intel.Point{}
	out := make([]IndexPoint, 0, len(polls))
	for _, pl := range polls {
		for k, v := range pl.pools {
			last[k] = v
		}
		var ip IndexPoint
		ip.At = pl.at
		for _, v := range last {
			ip.Index += PoolIndex(v.ReserveUSD, v.TokenPriceUSD)
			ip.ReserveUSD += v.ReserveUSD
		}
		out = append(out, ip)
	}
	return out
}

// ---- the rule ------------------------------------------------------------------------

type RuleConfig struct {
	Debounce        int           // consecutive polls below the threshold before firing
	Cooldown        time.Duration // at most one alert per watch per Cooldown
	FloorReserveUSD float64       // watches on tokens below this reserve never fire
}

func DefaultRuleConfig() RuleConfig {
	return RuleConfig{Debounce: 2, Cooldown: 15 * time.Minute, FloorReserveUSD: 1_000}
}

// DropDecision is the outcome of one evaluation of one watch.
type DropDecision struct {
	Fire        bool
	Suppressed  string  // why a below-threshold reading did not fire
	TrailingMax float64 // index
	Current     float64 // index
	DropPct     float64 // (1 - current/trailingMax)·100
	Threshold   float64 // index level that counts as "below"
	MaxAt       time.Time
	Level       domain.RiskLevel
}

// EvaluateDrop applies the liquidity_drop rule to one watch:
//
//	fire when current < trailing_max(window) × (1 - dropPct/100)
//
// with suppression: arming (no alert before ArmedAt), floor (tokens whose
// reserve was < $1,000 when watched never fire), debounce (N consecutive polls
// below), cooldown (one alert per watch per 15 min) and recovery (back above
// the threshold resets the trailing max; so does an alert, so the next alert
// needs a further drop from the new level).
//
// series must be ordered by time and its last point is "now". Pure.
func EvaluateDrop(st domain.WatchState, series []IndexPoint, now time.Time, cfg RuleConfig) (DropDecision, domain.WatchState) {
	next := st
	d := DropDecision{}
	if len(series) == 0 {
		return DropDecision{Suppressed: "no data"}, next
	}
	cur := series[len(series)-1]
	d.Current = cur.Index

	if next.FloorReserveUSD == nil {
		v := cur.ReserveUSD
		next.FloorReserveUSD = &v
	}

	windowStart := now.Add(-time.Duration(st.Rule.WindowMin) * time.Minute)
	if st.ResetAt.After(windowStart) {
		windowStart = st.ResetAt
	}
	for _, p := range series {
		if p.At.Before(windowStart) || p.At.After(now) {
			continue
		}
		if p.Index > d.TrailingMax {
			d.TrailingMax, d.MaxAt = p.Index, p.At
		}
	}
	if d.TrailingMax <= 0 {
		next.BelowCount = 0
		d.Suppressed = "no history in window"
		return d, next
	}
	d.Threshold = d.TrailingMax * (1 - st.Rule.DropPct/100)
	d.DropPct = (1 - cur.Index/d.TrailingMax) * 100
	d.Level = LevelForDrop(d.DropPct)

	if cur.Index >= d.Threshold {
		if st.BelowCount > 0 {
			next.ResetAt = cur.At // recovery: start the trailing max afresh
		}
		next.BelowCount = 0
		return d, next
	}
	next.BelowCount = st.BelowCount + 1

	switch {
	case *next.FloorReserveUSD < cfg.FloorReserveUSD:
		d.Suppressed = fmt.Sprintf("floor: reserve was $%.0f when watched", *next.FloorReserveUSD)
	case now.Before(st.ArmedAt):
		d.Suppressed = "arming: watch is younger than 5 minutes"
	case next.BelowCount < cfg.Debounce:
		d.Suppressed = fmt.Sprintf("debounce: %d of %d polls below", next.BelowCount, cfg.Debounce)
	case !st.LastAlertAt.IsZero() && now.Sub(st.LastAlertAt) < cfg.Cooldown:
		d.Suppressed = fmt.Sprintf("cooldown: alerted %s ago", now.Sub(st.LastAlertAt).Round(time.Second))
	default:
		d.Fire = true
		next.LastAlertAt = now
		next.BelowCount = 0
		next.ResetAt = now
	}
	return d, next
}

// LevelForDrop maps the drop to the stored alert level.
func LevelForDrop(drop float64) domain.RiskLevel {
	switch {
	case drop >= 50:
		return domain.RiskCritical
	case drop >= 35:
		return domain.RiskHigh
	default:
		return domain.RiskElevated
	}
}

// ---- copy -------------------------------------------------------------------------
//
// Cold, factual, no decoration: no exclamation marks, no emoji.

// DropTitle: "The ice is cracking under $BONK".
func DropTitle(symbol string, demo bool) string {
	t := "The ice is cracking under $" + symbol
	if demo {
		t = "[Demo] " + t
	}
	return t
}

// DropBody: "Liquidity down 41% in 20 minutes. Your exit cost: 3% → 21%."
// The exit-cost clause is omitted when the position is unknown.
func DropBody(drop float64, since time.Duration, costBefore, costAfter *float64) string {
	mins := int(math.Round(since.Minutes()))
	if mins < 1 {
		mins = 1
	}
	unit := "minutes"
	if mins == 1 {
		unit = "minute"
	}
	b := fmt.Sprintf("Liquidity down %.0f%% in %d %s.", drop, mins, unit)
	if costBefore != nil && costAfter != nil {
		b += fmt.Sprintf(" Your exit cost: %s → %s.", pct(*costBefore), pct(*costAfter))
	}
	return b
}

func pct(v float64) string {
	if v < 10 {
		return fmt.Sprintf("%.1f%%", v)
	}
	return fmt.Sprintf("%.0f%%", v)
}

// ---- position thickness -----------------------------------------------------------

// Thickness = min(100, 100 × safeSizeUsd / positionValueUsd): 100 means the
// whole position can be exited for under the cost budget (2%).
func Thickness(safeSizeUSD, positionUSD float64) float64 {
	if positionUSD <= 0 {
		return 100
	}
	return math.Round(math.Min(100, 100*safeSizeUSD/positionUSD)*10) / 10
}
