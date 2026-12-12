package httpapi

import (
	"context"
	"strings"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/store"
)

// RepriceAfter is how long after a sell lands the sold tokens are re-priced
// to fill saved_usd ("what you saved").
const RepriceAfter = time.Hour

// refreshSell advances a recorded sell from chain state: signature status
// first, then, once it has landed, what the transaction actually did to the
// wallet (input tokens out, USDC in). Chain errors are logged and the last
// known state is served.
func (s *Server) refreshSell(ctx context.Context, sell domain.Sell) (domain.Sell, error) {
	if s.chain == nil {
		return sell, nil
	}
	sig := sell.Signature
	if sell.Status == domain.SellSubmitted || sell.Status == domain.SellConfirmed {
		st, err := s.chain.SignatureStatus(ctx, sig)
		if err != nil {
			s.log.Warn("signature status", "err", err)
		} else if st.Found {
			next := sell.Status
			switch {
			case st.Err != "":
				next = domain.SellFailed
			case strings.EqualFold(st.ConfirmationStatus, "finalized"):
				next = domain.SellFinalized
			case strings.EqualFold(st.ConfirmationStatus, "confirmed"):
				next = domain.SellConfirmed
			}
			if next != sell.Status || st.Err != sell.Error {
				if err := s.store.UpdateSellStatus(ctx, sig, next, st.Err); err != nil {
					return sell, err
				}
				sell.Status, sell.Error = next, st.Err
			}
		}
	}
	landed := (sell.Status == domain.SellConfirmed || sell.Status == domain.SellFinalized) && sell.Error == ""
	if landed && sell.Slot == nil {
		d, err := s.chain.Transaction(ctx, sig)
		switch {
		case err != nil:
			s.log.Warn("get transaction", "err", err)
		case !d.Found:
			// not indexed yet; try again on the next refresh
		case d.FeePayer != sell.Wallet:
			// The wallet submitted this transaction itself; refuse to attribute
			// one that this wallet did not pay for.
			if err := s.store.UpdateSellStatus(ctx, sig, domain.SellFailed, "transaction was not signed by this wallet"); err != nil {
				return sell, err
			}
		case d.Err != "":
			if err := s.store.UpdateSellStatus(ctx, sig, domain.SellFailed, d.Err); err != nil {
				return sell, err
			}
		default:
			st := store.SellSettlement{Slot: d.Slot}
			if delta, ok := d.OwnerDelta(sell.Wallet, sell.InputMint); ok && delta < 0 {
				sold := -delta
				st.SoldTokens = &sold
			}
			if sell.OutputMint == domain.MintUSDC {
				if delta, ok := d.OwnerDelta(sell.Wallet, domain.MintUSDC); ok && delta > 0 {
					st.OutUSDC = &delta
				}
			}
			if err := s.store.SettleSell(ctx, sig, st, s.now().Add(RepriceAfter)); err != nil {
				return sell, err
			}
		}
	}
	fresh, err := s.store.Sell(ctx, sig)
	if err != nil {
		return sell, err
	}
	return fresh, nil
}

// confirmInBackground polls a just-recorded sell until it settles or fails,
// so the saved figure does not depend on the app staying open.
func (s *Server) confirmInBackground(sell domain.Sell) {
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		// ~2 minutes at the default 2s: past a blockhash lifetime, after which an
		// unseen transaction can no longer land (GET /sell/{sig} still refreshes).
		for attempt := 0; attempt < 60; attempt++ {
			next, err := s.refreshSell(ctx, sell)
			if err != nil {
				s.log.Warn("confirm sell", "err", err)
			} else {
				sell = next
			}
			if sell.Status == domain.SellFailed || sell.Slot != nil {
				return
			}
			select {
			case <-time.After(s.confirmEvery):
			case <-ctx.Done():
				return
			}
		}
	}()
}

// RunBackground runs the one-hour re-price job until ctx ends: every sell
// that landed an hour ago is valued again at the current price, which fills
// value_later_usd and saved_usd.
func (s *Server) RunBackground(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		s.repriceDue(ctx)
		select {
		case <-t.C:
		case <-ctx.Done():
			return
		}
	}
}

func (s *Server) repriceDue(ctx context.Context) {
	due, err := s.store.SellsDueForReprice(ctx, s.now(), 20)
	if err != nil {
		s.log.Warn("reprice: list", "err", err)
		return
	}
	for _, sell := range due {
		prices, err := s.swap.Prices(ctx, sell.InputMint)
		if err != nil {
			s.log.Warn("reprice: price", "err", err)
			return // retry on the next tick
		}
		p := prices[sell.InputMint].USD
		if p <= 0 || sell.SoldTokens == nil {
			continue
		}
		if err := s.store.RepriceSell(ctx, sell.Signature, *sell.SoldTokens*p); err != nil {
			s.log.Warn("reprice: save", "err", err)
		}
	}
}
