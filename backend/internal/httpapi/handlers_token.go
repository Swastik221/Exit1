package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/store"
)

type HoldingsResponse struct {
	Wallet string           `json:"wallet"`
	Items  []domain.Holding `json:"items"`
}

func (s *Server) walletHoldings(w http.ResponseWriter, r *http.Request) error {
	wallet, err := s.pathIdentity(r)
	if err != nil {
		return err
	}
	if s.chain == nil {
		return notConfigured("Solana RPC is not configured")
	}
	holdings, err := s.chain.TokenHoldings(r.Context(), wallet)
	if err != nil {
		return upstream("could not read token balances", err)
	}
	mints := make([]string, 0, len(holdings))
	for _, h := range holdings {
		mints = append(mints, h.Mint)
	}
	meta, err := s.store.TokensByMint(r.Context(), mints)
	if err != nil {
		return err
	}
	watches, err := s.store.Watches(r.Context(), wallet)
	if err != nil {
		return err
	}
	watchByMint := map[string]int64{}
	for _, wt := range watches {
		watchByMint[wt.Mint] = wt.ID
	}

	items := make([]domain.Holding, 0, len(holdings))
	for _, h := range holdings {
		item := domain.Holding{
			Mint: h.Mint, Amount: h.Amount, Decimals: h.Decimals, UIAmount: h.UIAmount, TokenProgram: h.TokenProgram,
			Symbol: meta[h.Mint].Symbol, Name: meta[h.Mint].Name,
		}
		if id, ok := watchByMint[h.Mint]; ok {
			item.WatchID = &id
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, HoldingsResponse{Wallet: wallet, Items: items})
	return nil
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
	detail := domain.TokenDetail{TokenMeta: metas[mint], Alerts: alerts, Demo: mint == DemoMint}
	if len(alerts) > 0 {
		detail.Risk = &alerts[0]
	}

	// Watch status is private: only for the signed-in wallet (or the named
	// wallet in development mode without auth).
	if wallet := s.optionalIdentity(r); wallet != "" {
		watch, err := s.store.FindWatch(ctx, wallet, mint)
		switch {
		case err == nil:
			detail.Watch = &watch
		case !errors.Is(err, store.ErrNotFound):
			return err
		}
	}

	if in, ok := s.intelligenceFor(ctx, mint); ok {
		detail.Intelligence = &in
		detail.Market, detail.MarketStatus = legacyMarket(in)
	} else if s.intel == nil {
		detail.MarketStatus = domain.MarketNotConfigured
	} else {
		detail.MarketStatus = domain.MarketUnavailable
	}
	writeJSON(w, http.StatusOK, detail)
	return nil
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
