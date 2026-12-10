package httpapi

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/jupiter"
	"github.com/Swastik221/Exit/backend/internal/solana"
	"github.com/Swastik221/Exit/backend/internal/store"
)

type SellQuoteRequest struct {
	Wallet      string `json:"wallet"`
	InputMint   string `json:"inputMint"`
	Amount      string `json:"amount"`
	OutputMint  string `json:"outputMint,omitempty"`
	SlippageBps int    `json:"slippageBps,omitempty"`
}

// Deprecated alias used by Phase 1 clients.
type ExitQuoteRequest = SellQuoteRequest

func (s *Server) sellQuote(w http.ResponseWriter, r *http.Request) error {
	var req SellQuoteRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	if err := domain.ValidateAddress(req.Wallet); err != nil {
		return badRequest("wallet: " + err.Error())
	}
	if err := domain.ValidateAddress(req.InputMint); err != nil {
		return badRequest("inputMint: " + err.Error())
	}
	if err := domain.ValidateAmount(req.Amount); err != nil {
		return badRequest("amount: " + err.Error())
	}
	if req.OutputMint == "" {
		req.OutputMint = s.exitMint
	} else if err := domain.ValidateAddress(req.OutputMint); err != nil {
		return badRequest("outputMint: " + err.Error())
	}
	if req.InputMint == req.OutputMint {
		return badRequest("inputMint and outputMint must differ")
	}
	if req.SlippageBps == 0 {
		req.SlippageBps = s.slippage
	}
	if req.SlippageBps < 1 || req.SlippageBps > 5000 {
		return badRequest("slippageBps must be between 1 and 5000")
	}

	q, err := s.swap.Quote(r.Context(), jupiter.QuoteRequest{
		InputMint: req.InputMint, OutputMint: req.OutputMint, Amount: req.Amount, SlippageBps: req.SlippageBps,
	})
	if err != nil {
		return upstream("could not get a quote from Jupiter", err)
	}
	id, expiresAt := s.quotes.put(req.Wallet, q)
	writeJSON(w, http.StatusOK, domain.ExitQuote{
		QuoteID:        id,
		InputMint:      q.InputMint,
		OutputMint:     q.OutputMint,
		InAmount:       q.InAmount,
		OutAmount:      q.OutAmount,
		MinOutAmount:   q.OtherAmountThreshold,
		SlippageBps:    q.SlippageBps,
		PriceImpactPct: q.PriceImpactPct,
		RouteLabels:    q.RouteLabels(),
		ExpiresAt:      expiresAt.UTC(),
	})
	return nil
}

type SellTransactionRequest struct {
	Wallet  string `json:"wallet"`
	QuoteID string `json:"quoteId"`
}

// Deprecated alias used by Phase 1 clients.
type ExitTransactionRequest = SellTransactionRequest

// sellTransaction returns an UNSIGNED transaction. The app verifies it, shows
// it to the user, and the wallet signs on-device.
func (s *Server) sellTransaction(w http.ResponseWriter, r *http.Request) error {
	var req SellTransactionRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	if err := domain.ValidateAddress(req.Wallet); err != nil {
		return badRequest("wallet: " + err.Error())
	}
	cached, ok := s.quotes.take(req.QuoteID, req.Wallet)
	if !ok {
		return &APIError{Status: http.StatusGone, Code: CodeQuoteExpired, Message: "quote expired or unknown; request a new quote"}
	}
	tx, err := s.swap.BuildSwapTransaction(r.Context(), cached.quote, req.Wallet)
	if err != nil {
		return upstream("could not build the swap transaction", err)
	}
	raw, err := base64.StdEncoding.DecodeString(tx.TransactionBase64)
	if err != nil {
		return upstream("Jupiter returned an invalid transaction", err)
	}
	s.quotes.putBuilt(req.QuoteID, builtTx{wallet: req.Wallet, quote: cached.quote, tx: raw})
	writeJSON(w, http.StatusOK, domain.UnsignedExitTransaction{
		QuoteID:              req.QuoteID,
		Wallet:               req.Wallet,
		TransactionBase64:    tx.TransactionBase64,
		LastValidBlockHeight: tx.LastValidBlockHeight,
	})
	return nil
}

type SellSubmitRequest struct {
	Wallet                  string `json:"wallet"`
	QuoteID                 string `json:"quoteId"`
	SignedTransactionBase64 string `json:"signedTransactionBase64"`
}

// sellSubmit relays a transaction the user's wallet signed on-device. It only
// accepts the exact transaction EXIT built for that quote, validly signed by
// the wallet. EXIT never signs.
func (s *Server) sellSubmit(w http.ResponseWriter, r *http.Request) error {
	var req SellSubmitRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	if err := domain.ValidateAddress(req.Wallet); err != nil {
		return badRequest("wallet: " + err.Error())
	}
	signed, err := base64.StdEncoding.DecodeString(req.SignedTransactionBase64)
	if err != nil || len(signed) == 0 {
		return badRequest("signedTransactionBase64 is not valid base64")
	}
	if s.chain == nil {
		return notConfigured("Solana RPC is not configured")
	}
	built, ok := s.quotes.takeBuilt(req.QuoteID, req.Wallet)
	if !ok {
		return &APIError{Status: http.StatusGone, Code: CodeQuoteExpired, Message: "transaction expired or unknown; request a new quote"}
	}
	signature, err := solana.VerifySignedMatchesBuilt(built.tx, signed, req.Wallet)
	if err != nil {
		return &APIError{Status: http.StatusUnprocessableEntity, Code: CodeTransactionRejected, Message: err.Error()}
	}
	sent, err := s.chain.SendTransaction(r.Context(), req.SignedTransactionBase64)
	if err != nil {
		return upstream("the network rejected the transaction", err)
	}
	if sent != "" && sent != signature {
		s.log.Warn("rpc returned unexpected signature", "expected", signature, "got", sent)
	}
	sell, err := s.store.CreateSell(r.Context(), domain.Sell{
		Signature: signature, Wallet: req.Wallet, QuoteID: req.QuoteID,
		InputMint: built.quote.InputMint, OutputMint: built.quote.OutputMint,
		InAmount: built.quote.InAmount, OutAmount: built.quote.OutAmount, Status: domain.SellSubmitted,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, sell)
	return nil
}

// sellStatus refreshes on-chain status for a sell EXIT relayed.
func (s *Server) sellStatus(w http.ResponseWriter, r *http.Request) error {
	sig := r.PathValue("signature")
	if b, err := solana.DecodeBase58(sig); err != nil || len(b) != 64 {
		return badRequest("signature must be a base58 transaction signature")
	}
	sell, err := s.store.Sell(r.Context(), sig)
	if errors.Is(err, store.ErrNotFound) {
		return notFound("no sell with this signature was submitted through EXIT")
	}
	if err != nil {
		return err
	}
	if s.chain != nil && (sell.Status == domain.SellSubmitted || sell.Status == domain.SellConfirmed) {
		st, err := s.chain.SignatureStatus(r.Context(), sig)
		if err != nil {
			s.log.Warn("signature status", "err", err) // serve last known status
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
				if err := s.store.UpdateSellStatus(r.Context(), sig, next, st.Err); err != nil {
					return err
				}
				sell.Status, sell.Error, sell.UpdatedAt = next, st.Err, s.now().UTC()
			}
		}
	}
	writeJSON(w, http.StatusOK, sell)
	return nil
}
