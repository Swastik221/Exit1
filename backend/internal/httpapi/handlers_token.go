package httpapi

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/Swastik221/Exit/backend/internal/coingecko"
	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/store"
)

type HoldingsResponse struct {
	Wallet string    `json:"wallet"`
	AsOf   time.Time `json:"asOf"`
	// Positions is the build spec name; Items is the same list (earlier clients).
	Positions   []domain.Holding `json:"positions"`
	Items       []domain.Holding `json:"items"`
	Attribution string           `json:"attribution"`
	// DemoLabel is set while the demo position is shown: the mandatory banner text.
	DemoLabel string `json:"demoLabel,omitempty"`
}

// holdingsRefreshBudget bounds how long GET holdings waits for market data of
// tokens nobody is watching yet (their first look).
const holdingsRefreshBudget = 6 * time.Second

func (s *Server) walletHoldings(w http.ResponseWriter, r *http.Request) error {
	wallet, err := s.pathIdentity(r)
	if err != nil {
		return err
	}
	if s.chain == nil {
		return notConfigured("Solana RPC is not configured")
	}
	ctx := r.Context()
	holdings, err := s.chain.TokenHoldings(ctx, wallet)
	if err != nil {
		return upstream("could not read token balances", err)
	}
	watches, err := s.store.Watches(ctx, wallet)
	if err != nil {
		return err
	}
	watchByMint := map[string]int64{}
	for _, wt := range watches {
		watchByMint[wt.Mint] = wt.ID
	}

	items := make([]domain.Holding, 0, len(holdings)+1)
	// The demo position appears while the wallet watches the demo token. It
	// goes first so a wallet with thousands of accounts cannot crowd it out.
	if _, ok := watchByMint[DemoMint]; ok && s.demoEnabled {
		items = append(items, demoHolding())
	}
	for _, h := range holdings {
		if h.Decimals == 0 && h.Amount == "1" {
			continue // NFTs: no pool, no exit to model
		}
		items = append(items, domain.Holding{
			Mint: h.Mint, Amount: h.Amount, Decimals: h.Decimals, UIAmount: h.UIAmount, TokenProgram: h.TokenProgram,
		})
	}
	mints := make([]string, 0, len(items))
	for _, it := range items {
		mints = append(mints, it.Mint)
	}
	// First-look lookups (metadata, market data) share one time budget and a
	// per-request cap; whatever is left is filled on the next refetch.
	bctx, cancel := context.WithTimeout(ctx, holdingsRefreshBudget)
	defer cancel()
	s.fillMetadata(bctx, items)
	meta, err := s.store.TokensByMint(ctx, mints)
	if err != nil {
		return err
	}
	intels := s.intelligenceMany(ctx, bctx, mints)

	for i := range items {
		it := &items[i]
		if m, ok := meta[it.Mint]; ok {
			it.Symbol, it.Name = m.Symbol, m.Name
		}
		if id, ok := watchByMint[it.Mint]; ok {
			it.WatchID, it.Watched = &id, true
		}
		in, ok := intels[it.Mint]
		if !ok || in.Liquidity.PriceUSD == nil {
			continue
		}
		price := *in.Liquidity.PriceUSD
		it.PriceUSD = &price
		if ui, ok := uiAmount(it.Amount, it.Decimals); ok {
			v := ui * price
			it.ValueUSD = &v
			it.Thickness, it.SafeSizeUSD, it.ExitCostPct = positionAnalytics(in, v)
		}
	}
	// Most at-risk first: thinnest ice, then unknown, then by value.
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if (a.Thickness == nil) != (b.Thickness == nil) {
			return a.Thickness != nil
		}
		if a.Thickness != nil && *a.Thickness != *b.Thickness {
			return *a.Thickness < *b.Thickness
		}
		return val(a.ValueUSD) > val(b.ValueUSD)
	})
	for i := range items {
		items[i].BalanceRaw = items[i].Amount
	}
	resp := HoldingsResponse{Wallet: wallet, AsOf: s.now().UTC(), Positions: items, Items: items, Attribution: Attribution}
	if _, ok := watchByMint[DemoMint]; ok && s.demoEnabled {
		resp.DemoLabel = s.demoScenario().Label
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

func val(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

// intelligenceMany returns stored intelligence per mint, refreshing missing or
// stale tokens in parallel within holdingsRefreshBudget.
// intelligenceMany reads stored intelligence under ctx (local, fast) and
// refreshes missing or stale entries under the tighter refresh budget rctx.
func (s *Server) intelligenceMany(ctx, rctx context.Context, mints []string) map[string]domain.Intelligence {
	out := map[string]domain.Intelligence{}
	if s.intel == nil {
		return out
	}
	var stale []string
	for _, m := range mints {
		in, err := s.store.LatestIntel(ctx, m)
		if err == nil && (m == DemoMint || s.now().Sub(in.ComputedAt) <= s.intelStaleAfter) {
			out[m] = in
			continue
		}
		if err == nil {
			out[m] = in // stale but better than nothing if the refresh fails
		}
		stale = append(stale, m)
	}
	if len(stale) == 0 {
		return out
	}
	if len(stale) > maxFirstLooks {
		stale = stale[:maxFirstLooks]
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 3)
	for _, m := range stale {
		wg.Add(1)
		go func(m string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-rctx.Done():
				return
			}
			defer func() { <-sem }()
			in, err := s.intel.Refresh(rctx, m)
			if err != nil {
				return
			}
			mu.Lock()
			out[m] = in
			mu.Unlock()
		}(m)
	}
	wg.Wait()
	return out
}

// maxFirstLooks caps market lookups per holdings request (rate limits).
const maxFirstLooks = 6

// fillMetadata stores decimals for every holding and, when CoinGecko is
// available, symbol/name for tokens not seen before (one request each, cached
// forever in the tokens table).
func (s *Server) fillMetadata(ctx context.Context, items []domain.Holding) {
	mints := make([]string, 0, len(items))
	for _, it := range items {
		mints = append(mints, it.Mint)
	}
	known, err := s.store.TokensByMint(ctx, mints)
	if err != nil {
		return
	}
	var todo []domain.TokenMeta
	for _, it := range items {
		if m, ok := known[it.Mint]; ok && m.Symbol != "" {
			continue
		}
		d := it.Decimals
		todo = append(todo, domain.TokenMeta{Mint: it.Mint, Decimals: &d})
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 3)
	for i, meta := range todo {
		if s.market == nil || i >= maxFirstLooks {
			_ = s.store.UpsertToken(ctx, meta)
			continue
		}
		wg.Add(1)
		go func(meta domain.TokenMeta) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
				if info, _, err := s.verdicts.get(ctx, s.market, meta.Mint, s.now()); err == nil {
					meta.Symbol, meta.Name = info.Symbol, info.Name
				}
			case <-ctx.Done():
			}
			_ = s.store.UpsertToken(context.WithoutCancel(ctx), meta)
		}(meta)
	}
	wg.Wait()
}

// tokenDetail: GET /v1/token/{mint}?wallet=<optional>
//
// Intelligence comes from the monitor's stored computation. If it is missing
// or older than the stale threshold, the token is refreshed on demand (bounded
// by a timeout); if that fails the last known result is returned with its
// freshness status rather than an error.
func (s *Server) tokenDetail(w http.ResponseWriter, r *http.Request) error {
	mint := r.PathValue("mint")
	if err := domain.ValidateAddress(mint); err != nil {
		return badRequest("mint: " + err.Error())
	}
	ctx := r.Context()
	metas, err := s.store.TokensByMint(ctx, []string{mint})
	if err != nil {
		return err
	}
	alerts, err := s.store.AlertsForMint(ctx, mint, 20)
	if err != nil {
		return err
	}
	detail := domain.TokenDetail{TokenMeta: metas[mint], Demo: mint == DemoMint, Attribution: Attribution,
		Rows: []domain.VerdictRow{}, Pools: []domain.PoolSummary{}}

	// Watch status is private: only for the signed-in wallet (or the named
	// wallet in development mode without auth). Watch alerts are addressed to
	// one wallet and are only shown to it.
	wallet := s.optionalIdentity(r)
	// Opened from a notification: record the tap (latency budget: fired -> delivered -> tapped).
	if v := r.URL.Query().Get("alertId"); v != "" && wallet != "" {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil && id > 0 {
			if err := s.store.MarkAlertTapped(ctx, id, wallet, s.now()); err != nil && !errors.Is(err, store.ErrNotFound) {
				s.log.Warn("mark alert tapped", "err", err)
			}
		}
	}
	detail.Alerts = []domain.Alert{}
	for _, a := range alerts {
		if a.WatchID == nil || wallet != "" && s.ownsWatch(ctx, wallet, *a.WatchID) {
			detail.Alerts = append(detail.Alerts, a)
		}
	}
	if len(detail.Alerts) > 0 {
		detail.Risk = &detail.Alerts[0]
	}
	if wallet != "" {
		watch, err := s.store.FindWatch(ctx, wallet, mint)
		switch {
		case err == nil:
			detail.Watch = &watch
		case !errors.Is(err, store.ErrNotFound):
			return err
		}
	}

	// The verdict rows (token info + pools) and the market intelligence are
	// fetched in parallel. A first look at a token can be slow on the public
	// API's rate limit, so the response waits at most verdictWait for the rows;
	// a slower fetch keeps running into the cache for the app's next refetch.
	started := s.now()
	var verdictCh chan verdictResult
	if detail.Demo {
		detail.Rows, detail.Pools = demoVerdict()
		detail.DemoLabel = s.demoScenario().Label
	} else if s.market != nil {
		// The cache runs one shared fetch per mint on its own budget; this
		// request only waits verdictWait for it.
		verdictCh = make(chan verdictResult, 1)
		vctx, vcancel := context.WithTimeout(ctx, verdictWait)
		go func() {
			defer vcancel()
			info, pools, err := s.verdicts.get(vctx, s.market, mint, s.now())
			verdictCh <- verdictResult{info, pools, err}
		}()
	}

	in, haveIntel := s.intelligenceFor(ctx, mint)

	if verdictCh != nil {
		wait := verdictWait - s.now().Sub(started)
		if wait < 0 {
			wait = 0
		}
		timer := time.NewTimer(wait)
		select {
		case v := <-verdictCh:
			switch {
			case v.err == nil:
				detail.Rows, detail.Pools = verdictRows(v.info, v.pools, s.now())
				if detail.Symbol == "" && v.info.Symbol != "" {
					detail.Symbol, detail.Name = v.info.Symbol, v.info.Name
					_ = s.store.UpsertToken(ctx, domain.TokenMeta{Mint: mint, Symbol: v.info.Symbol, Name: v.info.Name, Decimals: v.info.Decimals})
				}
			case errors.Is(v.err, context.DeadlineExceeded) || errors.Is(v.err, context.Canceled):
				s.log.Info("verdict data still loading", "mint", mint)
			default:
				s.log.Warn("verdict data unavailable", "mint", mint, "err", v.err)
			}
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
	}

	if haveIntel {
		detail.Intelligence = &in
		detail.Market, detail.MarketStatus = legacyMarket(in)
		detail.PriceUSD = in.Liquidity.PriceUSD
		_, detail.SafeSizeUSD, _ = positionAnalytics(in, 0)
	} else if s.intel == nil {
		detail.MarketStatus = domain.MarketNotConfigured
	} else {
		detail.MarketStatus = domain.MarketUnavailable
	}
	writeJSON(w, http.StatusOK, detail)
	return nil
}

// verdictWait bounds how long GET /token waits for the verdict rows, so the
// whole response stays well inside the app's 15 s request timeout.
const verdictWait = 9 * time.Second

type verdictResult struct {
	info  coingecko.TokenInfo
	pools []coingecko.Pool
	err   error
}

func (s *Server) ownsWatch(ctx context.Context, wallet string, id int64) bool {
	ws, err := s.store.Watches(ctx, wallet)
	if err != nil {
		return false
	}
	for _, w := range ws {
		if w.ID == id {
			return true
		}
	}
	return false
}

func (s *Server) intelligenceFor(ctx context.Context, mint string) (domain.Intelligence, bool) {
	if s.intel == nil {
		return domain.Intelligence{}, false
	}
	stored, err := s.store.LatestIntel(ctx, mint)
	found := err == nil
	fresh := found && s.now().Sub(stored.ComputedAt) <= s.intelStaleAfter
	if fresh || mint == DemoMint {
		return stored, found
	}
	rctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	refreshed, err := s.intel.Refresh(rctx, mint)
	if err == nil {
		return refreshed, true
	}
	s.log.Warn("on-demand token refresh failed", "mint", mint, "err", err)
	if again, err := s.store.LatestIntel(ctx, mint); err == nil {
		return again, true // the failed refresh still re-evaluated freshness
	}
	return stored, found
}

// legacyMarket fills the Phase 1/M2 `market` + `marketStatus` fields from intelligence.
func legacyMarket(in domain.Intelligence) (*domain.Market, domain.MarketStatus) {
	switch {
	case in.Freshness.Status != domain.Fresh:
		return nil, domain.MarketUnavailable
	case in.Liquidity.PoolCount == 0:
		return nil, domain.MarketNoPools
	}
	m := &domain.Market{
		LiquidityUSD: in.Liquidity.USD, PoolCount: in.Liquidity.PoolCount,
		TopPoolAddress: in.Liquidity.TopPoolAddress, TopPoolDEX: in.Liquidity.TopPoolDEX,
	}
	if in.Freshness.LastObservedAt != nil {
		m.ObservedAt = *in.Freshness.LastObservedAt
	}
	if in.Liquidity.PriceUSD != nil {
		m.PriceUSD = *in.Liquidity.PriceUSD
	}
	if in.Liquidity.Volume24hUSD != nil {
		m.Volume24hUSD = *in.Liquidity.Volume24hUSD
	}
	if in.Liquidity.Buys1h != nil && in.Liquidity.Sells1h != nil {
		m.Buys1h, m.Sells1h = *in.Liquidity.Buys1h, *in.Liquidity.Sells1h
	}
	if w, ok := in.Window("1h"); ok && w.PriceChangePct != nil {
		m.PriceChange1h = *w.PriceChangePct
	}
	return m, domain.MarketOK
}
