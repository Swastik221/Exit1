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
	wallet, err := pubkeyParam(r)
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

	if wallet := r.URL.Query().Get("wallet"); wallet != "" {
		if err := domain.ValidateAddress(wallet); err != nil {
			return badRequest("wallet: " + err.Error())
		}
		watch, err := s.store.FindWatch(ctx, wallet, mint)
		switch {
		case err == nil:
			detail.Watch = &watch
		case !errors.Is(err, store.ErrNotFound):
			return err
		}
	}

	detail.Market, detail.MarketStatus = s.marketFor(ctx, mint, detail.Risk)
	writeJSON(w, http.StatusOK, detail)
	return nil
}

func (s *Server) marketFor(ctx context.Context, mint string, latest *domain.Alert) (*domain.Market, domain.MarketStatus) {
	if mint == DemoMint {
		return demoMarket(latest, s.now()), domain.MarketOK
	}
	if s.market == nil || !s.market.Configured() {
		return nil, domain.MarketNotConfigured
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	pools, err := s.market.TokenPools(ctx, mint)
	if err != nil {
		s.log.Warn("market data", "mint", mint, "err", err)
		return nil, domain.MarketUnavailable
	}
	if len(pools) == 0 {
		return nil, domain.MarketNoPools
	}
	m := &domain.Market{PoolCount: len(pools), ObservedAt: s.now().UTC()}
	top := pools[0]
	for _, p := range pools {
		m.LiquidityUSD += p.ReserveUSD
		m.Volume24hUSD += p.VolumeUSD24h
		m.Buys1h += p.Buys1h
		m.Sells1h += p.Sells1h
		if p.ReserveUSD > top.ReserveUSD {
			top = p
		}
	}
	m.PriceUSD, m.PriceChange1h = top.PriceUSD, top.PriceChange1h
	m.TopPoolAddress, m.TopPoolDEX = top.Address, top.DEX
	return m, domain.MarketOK
}
