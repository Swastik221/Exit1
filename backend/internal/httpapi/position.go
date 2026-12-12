package httpapi

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/Swastik221/Exit/backend/internal/alerting"
	"github.com/Swastik221/Exit/backend/internal/coingecko"
	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/intel"
)

// Attribution is shown on every screen that displays CoinGecko data.
const Attribution = "Data by CoinGecko"

// MarketData is the CoinGecko access the verdict card needs (nil = rows unavailable).
type MarketData interface {
	TokenInfo(ctx context.Context, mint string) (coingecko.TokenInfo, error)
	TokenPools(ctx context.Context, mint string) ([]coingecko.Pool, error)
}

// ---- positions -----------------------------------------------------------------

// PositionUSD values wallet's balance of mint at priceUSD via RPC.
func PositionUSD(ctx context.Context, chain Chain, wallet, mint string, priceUSD float64) (float64, bool) {
	if chain == nil || priceUSD <= 0 {
		return 0, false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	hs, err := chain.TokenHoldings(ctx, wallet)
	if err != nil {
		return 0, false
	}
	for _, h := range hs {
		if h.Mint == mint {
			ui, err := strconv.ParseFloat(h.UIAmount, 64)
			if err != nil {
				return 0, false
			}
			return ui * priceUSD, true
		}
	}
	return 0, false
}

// positionAnalytics applies the intelligence to a position of valueUSD.
func positionAnalytics(in domain.Intelligence, valueUSD float64) (thickness, safe *float64, cost *domain.ExitCostPct) {
	if in.Freshness.Status == domain.Missing || in.Liquidity.TokenSideUSD <= 0 {
		return nil, nil, nil
	}
	f := float64(in.Exit.FeeBps) / 10_000
	depth := in.Liquidity.TokenSideUSD
	budget := in.Exit.MaxCostPct / 100
	if budget <= 0 {
		budget = 0.02
	}
	s := 0.0
	if v := intel.SafeExitUSD(depth, f, budget); v != nil {
		s = *v
	}
	safe = &s
	if valueUSD > 0 {
		t := alerting.Thickness(s, valueUSD)
		thickness = &t
		cost = &domain.ExitCostPct{
			At25:   round2(intel.ExitCost(valueUSD*0.25, depth, f).CostPct),
			At50:   round2(intel.ExitCost(valueUSD*0.5, depth, f).CostPct),
			AtFull: round2(intel.ExitCost(valueUSD, depth, f).CostPct),
		}
	}
	return thickness, safe, cost
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// uiAmount converts base units to a float (precision is fine for display/valuation).
func uiAmount(raw string, decimals int) (float64, bool) {
	n, ok := new(big.Float).SetString(raw)
	if !ok {
		return 0, false
	}
	n.Quo(n, new(big.Float).SetFloat64(math.Pow10(decimals)))
	v, _ := n.Float64()
	return v, true
}

// ---- slippage --------------------------------------------------------------------

// slippageFor derives the swap tolerance from the modelled exit cost of this
// sell instead of a flat default: a thin pool moves more between quote and
// landing, so it needs more room. bps = 100 + half the modelled cost, clamped
// to [100, 2000].
func slippageFor(in *domain.Intelligence, sizeUSD float64) (int, string, bool) {
	if in == nil || sizeUSD <= 0 || in.Liquidity.TokenSideUSD <= 0 || in.Freshness.Status == domain.Missing {
		return 0, "", false
	}
	cost := intel.ExitCost(sizeUSD, in.Liquidity.TokenSideUSD, float64(in.Exit.FeeBps)/10_000).CostPct
	bps := 100 + int(math.Ceil(cost*100/2))
	if bps > 2000 {
		bps = 2000
	}
	reason := fmt.Sprintf("Modelled exit cost for this size is %.1f%%, so the tolerance is 1%% plus half of that (%.1f%%).", cost, float64(bps)/100)
	if bps == 2000 {
		reason = fmt.Sprintf("Modelled exit cost for this size is %.1f%%; tolerance is capped at 20%%.", cost)
	}
	return bps, reason, true
}

// ---- verdict card ------------------------------------------------------------------

type verdictEntry struct {
	at    time.Time
	info  coingecko.TokenInfo
	pools []coingecko.Pool
	err   error
}

type verdictCache struct {
	mu       sync.Mutex
	ttl      time.Duration
	m        map[string]verdictEntry
	inflight map[string]*verdictCall
}

// verdictCall is one fetch shared by every concurrent caller for a mint, so a
// slow first look on a rate-limited API is not multiplied by refetches.
type verdictCall struct {
	done  chan struct{}
	entry verdictEntry
}

// verdictFetchBudget bounds one shared fetch. Callers stop waiting earlier
// (GET /token waits verdictWait); the fetch keeps filling the cache.
const verdictFetchBudget = 60 * time.Second

func (c *verdictCache) get(ctx context.Context, md MarketData, mint string, now time.Time) (coingecko.TokenInfo, []coingecko.Pool, error) {
	c.mu.Lock()
	if e, ok := c.m[mint]; ok && now.Sub(e.at) < c.ttl {
		c.mu.Unlock()
		return e.info, e.pools, e.err
	}
	if c.inflight == nil {
		c.inflight = map[string]*verdictCall{}
	}
	call, running := c.inflight[mint]
	if !running {
		call = &verdictCall{done: make(chan struct{})}
		c.inflight[mint] = call
	}
	c.mu.Unlock()

	if !running {
		go c.fetch(md, mint, now, call)
	}
	select {
	case <-call.done:
		return call.entry.info, call.entry.pools, call.entry.err
	case <-ctx.Done():
		return coingecko.TokenInfo{}, nil, ctx.Err()
	}
}

func (c *verdictCache) fetch(md MarketData, mint string, now time.Time, call *verdictCall) {
	ctx, cancel := context.WithTimeout(context.Background(), verdictFetchBudget)
	defer cancel()
	info, err := md.TokenInfo(ctx, mint)
	var pools []coingecko.Pool
	if err == nil {
		pools, err = md.TokenPools(ctx, mint)
	}
	call.entry = verdictEntry{at: now, info: info, pools: pools, err: err}

	c.mu.Lock()
	delete(c.inflight, mint)
	switch {
	case err == nil:
		c.m[mint] = call.entry
	case ctx.Err() == nil:
		// A real failure: retry after 30s rather than the full TTL.
		e := call.entry
		e.at = now.Add(-c.ttl + 30*time.Second)
		c.m[mint] = e
	}
	// Budget exhaustion is not cached: the next request starts a fresh fetch.
	c.mu.Unlock()
	close(call.done)
}

// verdictRows builds the evidence rows. Every row names the CoinGecko field it
// came from; the app shows that as a caption.
func verdictRows(info coingecko.TokenInfo, pools []coingecko.Pool, now time.Time) ([]domain.VerdictRow, []domain.PoolSummary) {
	rows := []domain.VerdictRow{}
	authority := func(key, label, v, field string) {
		r := domain.VerdictRow{Key: key, Label: label, Field: field}
		switch v {
		case "no":
			r.Value, r.Severity = "Revoked", "ok"
		case "yes":
			r.Value, r.Severity = "Active", "alarm"
		default:
			r.Value, r.Severity = "Unknown", "unknown"
		}
		rows = append(rows, r)
	}
	authority("mint_authority", "Mint authority", info.MintAuthority, "tokens/{address}/info · mint_authority")
	authority("freeze_authority", "Freeze authority", info.FreezeAuthority, "tokens/{address}/info · freeze_authority")

	top := domain.VerdictRow{Key: "top10_share", Label: "Top 10 holders", Field: "tokens/{address}/info · holders.distribution_percentage.top_10", Value: "Unknown", Severity: "unknown"}
	if !math.IsNaN(info.Top10Pct) {
		top.Value, top.Severity = fmt.Sprintf("%.0f%% of supply", info.Top10Pct), grade(info.Top10Pct, 50, 80)
	}
	rows = append(rows, top)

	var oldest time.Time
	var buys, sells int
	summaries := make([]domain.PoolSummary, 0, len(pools))
	for _, p := range pools {
		if !p.PoolCreatedAt.IsZero() && (oldest.IsZero() || p.PoolCreatedAt.Before(oldest)) {
			oldest = p.PoolCreatedAt
		}
		buys += p.Txns["h24"].Buys
		sells += p.Txns["h24"].Sells
		summaries = append(summaries, domain.PoolSummary{DEX: p.DEX, Address: p.Address, ReserveUSD: p.ReserveUSD})
	}
	sort.Slice(summaries, func(i, j int) bool { return summaries[i].ReserveUSD > summaries[j].ReserveUSD })
	if len(summaries) > 5 {
		summaries = summaries[:5]
	}

	age := domain.VerdictRow{Key: "oldest_pool_age", Label: "Oldest pool", Field: "tokens/{address}/pools · pool_created_at", Value: "Unknown", Severity: "unknown"}
	if !oldest.IsZero() {
		days := now.Sub(oldest).Hours() / 24
		age.Value = humanAge(now.Sub(oldest))
		switch {
		case days < 1:
			age.Severity = "alarm"
		case days < 7:
			age.Severity = "warn"
		default:
			age.Severity = "ok"
		}
	}
	rows = append(rows, age)

	liq := domain.VerdictRow{Key: "liquidity_fdv", Label: "Liquidity against FDV", Field: "tokens/{address} · total_reserve_in_usd / fdv_usd", Value: "Unknown", Severity: "unknown"}
	if !math.IsNaN(info.FDVUSD) && info.FDVUSD > 0 && info.ReserveUSD > 0 {
		r := info.ReserveUSD / info.FDVUSD * 100
		liq.Value = fmt.Sprintf("%.2f%%", r)
		switch {
		case r < 1:
			liq.Severity = "alarm"
		case r < 3:
			liq.Severity = "warn"
		default:
			liq.Severity = "ok"
		}
	}
	rows = append(rows, liq)

	flow := domain.VerdictRow{Key: "buy_sell_24h", Label: "24h buys / sells", Field: "tokens/{address}/pools · transactions.h24", Value: "Unknown", Severity: "unknown"}
	if buys+sells > 0 {
		share := float64(sells) / float64(buys+sells) * 100
		flow.Value = fmt.Sprintf("%d / %d (%.0f%% sells)", buys, sells, share)
		flow.Severity = grade(share, 60, 70)
	}
	rows = append(rows, flow)

	count := domain.VerdictRow{Key: "pool_count", Label: "Pools", Field: "tokens/{address}/pools", Value: strconv.Itoa(len(pools)), Severity: "ok"}
	if len(pools) == 0 {
		count.Severity = "alarm"
	}
	rows = append(rows, count)
	return rows, summaries
}

func grade(v, warn, alarm float64) string {
	switch {
	case v >= alarm:
		return "alarm"
	case v >= warn:
		return "warn"
	default:
		return "ok"
	}
}

func humanAge(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	default:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	}
}
