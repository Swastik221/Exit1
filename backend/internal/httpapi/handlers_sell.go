package httpapi

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"

	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/execution"
	"github.com/Swastik221/Exit/backend/internal/jupiter"
	"github.com/Swastik221/Exit/backend/internal/solana"
	"github.com/Swastik221/Exit/backend/internal/store"
)

type SellQuoteRequest struct {
	// Build spec names.
	Pubkey    string `json:"pubkey,omitempty"`
	Mint      string `json:"mint,omitempty"`
	AmountRaw string `json:"amountRaw,omitempty"`
	AlertID   *int64 `json:"alertId,omitempty"` // the alert the user tapped, if any (recorded on the sell)
	// Earlier names, still accepted.
	Wallet      string `json:"wallet,omitempty"`
	InputMint   string `json:"inputMint,omitempty"`
	Amount      string `json:"amount,omitempty"`
	OutputMint  string `json:"outputMint,omitempty"`
	SlippageBps int    `json:"slippageBps,omitempty"`
}

// pick returns the one value two aliases agree on.
func pick(field, a, b string) (string, error) {
	if a != "" && b != "" && a != b {
		return "", badRequest(field + ": conflicting values")
	}
	if a != "" {
		return a, nil
	}
	return b, nil
}

// Deprecated alias used by Phase 1 clients.
type ExitQuoteRequest = SellQuoteRequest

func (s *Server) sellQuote(w http.ResponseWriter, r *http.Request) error {
	var req SellQuoteRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	claimed, err := pick("pubkey", req.Pubkey, req.Wallet)
	if err != nil {
		return err
	}
	if req.InputMint, err = pick("mint", req.Mint, req.InputMint); err != nil {
		return err
	}
	if req.Amount, err = pick("amountRaw", req.AmountRaw, req.Amount); err != nil {
		return err
	}
	wallet, err := s.identity(r, claimed)
	if err != nil {
		return err
	}
	req.Wallet = wallet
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
	var tokenIntel *domain.Intelligence
	if in, err := s.store.LatestIntel(r.Context(), req.InputMint); err == nil {
		tokenIntel = &in
	}
	slippageReason := "Requested by the app."
	if req.SlippageBps == 0 {
		req.SlippageBps, slippageReason = s.slippage, fmt.Sprintf("Default tolerance (%.1f%%): no recent pool data for this token.", float64(s.slippage)/100)
		if tokenIntel != nil && tokenIntel.Liquidity.PriceUSD != nil {
			if metas, err := s.store.TokensByMint(r.Context(), []string{req.InputMint}); err == nil && metas[req.InputMint].Decimals != nil {
				if ui, ok := uiAmount(req.Amount, *metas[req.InputMint].Decimals); ok {
					if bps, why, ok := slippageFor(tokenIntel, ui**tokenIntel.Liquidity.PriceUSD); ok {
						req.SlippageBps, slippageReason = bps, why
					}
				}
			}
		}
	}
	if req.SlippageBps < 1 || req.SlippageBps > 5000 {
		return badRequest("slippageBps must be between 1 and 5000")
	}

	q, err := s.swap.Quote(r.Context(), jupiter.QuoteRequest{
		InputMint: req.InputMint, OutputMint: req.OutputMint, Amount: req.Amount, SlippageBps: req.SlippageBps,
	})
	if errors.Is(err, jupiter.ErrNoRoute) {
		return &APIError{Status: http.StatusUnprocessableEntity, Code: CodeNoRoute,
			Message: "no route can sell this amount right now (token not tradable or not enough liquidity); try a smaller amount"}
	}
	if err != nil {
		return upstream("could not get a quote from Jupiter", err)
	}
	if q.QuotedAt.IsZero() {
		q.QuotedAt = s.now()
	}

	// Assessment: value both legs with Jupiter prices and compare with EXIT's
	// model. Failures here never block the quote; they are reported.
	prices, perr := s.swap.Prices(r.Context(), q.InputMint, q.OutputMint)
	if perr != nil {
		s.log.Warn("jupiter prices unavailable", "err", perr)
	}
	assessment := execution.Assess(q, prices, tokenIntel, s.execCfg)

	// Build at tap time (never when the alert fires: a blockhash lives ~60-90s).
	// The wallet signs and sends this exact transaction.
	tx, err := s.swap.BuildSwapTransaction(r.Context(), q, req.Wallet)
	if err != nil {
		return upstream("could not build the swap transaction", err)
	}
	raw, err := base64.StdEncoding.DecodeString(tx.TransactionBase64)
	if err != nil {
		return upstream("Jupiter returned an invalid transaction", err)
	}

	id, expiresAt := s.quotes.put(cachedQuote{wallet: req.Wallet, quote: q, requiresAck: assessment.RequiresAck,
		tx: raw, alertID: req.AlertID})
	labels := q.RouteLabels()
	writeJSON(w, http.StatusOK, domain.ExitQuote{
		QuoteID:              id,
		InputMint:            q.InputMint,
		OutputMint:           q.OutputMint,
		InAmount:             q.InAmount,
		OutAmount:            q.OutAmount,
		MinOutAmount:         q.OtherAmountThreshold,
		SlippageBps:          q.SlippageBps,
		SlippageReason:       slippageReason,
		PriceImpactPct:       q.PriceImpactPct,
		RouteLabels:          labels,
		RouteLabel:           strings.Join(labels, " > "),
		ExpiresAt:            expiresAt.UTC(),
		QuotedAt:             q.QuotedAt.UTC(),
		ContextSlot:          q.ContextSlot,
		Routes:               execution.Routes(q),
		Assessment:           &assessment,
		Disclaimer:           execution.Disclaimer,
		OutUSDC:              usdcAmount(q.OutputMint, q.OutAmount),
		UnsignedTxBase64:     tx.TransactionBase64,
		LastValidBlockHeight: tx.LastValidBlockHeight,
	})
	return nil
}

// usdcAmount converts a raw USDC amount to UI units (nil for other mints).
func usdcAmount(mint, raw string) *float64 {
	if mint != domain.MintUSDC {
		return nil
	}
	v, ok := uiAmount(raw, 6)
	if !ok {
		return nil
	}
	return &v
}

type SellTransactionRequest struct {
	Wallet  string `json:"wallet"`
	QuoteID string `json:"quoteId"`
	// AcknowledgeWarnings must be true when the quote's assessment required
	// acknowledgement (extreme impact / cost). The app sets it only after the
	// user explicitly confirms those warnings.
	AcknowledgeWarnings bool `json:"acknowledgeWarnings,omitempty"`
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
	wallet, err := s.identity(r, req.Wallet)
	if err != nil {
		return err
	}
	req.Wallet = wallet
	if s.quotes.needsAck(req.QuoteID, req.Wallet) && !req.AcknowledgeWarnings {
		return &APIError{Status: http.StatusConflict, Code: CodeAcknowledgementRequired,
			Message: "this quote has warnings the user must acknowledge before a transaction is built"}
	}
	cached, ok := s.quotes.take(req.QuoteID, req.Wallet)
	if !ok {
		return &APIError{Status: http.StatusGone, Code: CodeQuoteExpired, Message: "quote expired or unknown; request a new quote"}
	}

	// Re-validate against a FRESH quote before building. The transaction is
	// still built from the reviewed quote (its minimum is what the user saw and
	// is enforced on-chain); the fresh quote only decides whether proceeding is
	// still sound. The reviewed quote is consumed either way.
	fresh, err := s.swap.Quote(r.Context(), jupiter.QuoteRequest{InputMint: cached.quote.InputMint,
		OutputMint: cached.quote.OutputMint, Amount: cached.quote.InAmount, SlippageBps: cached.quote.SlippageBps})
	if errors.Is(err, jupiter.ErrNoRoute) {
		return &APIError{Status: http.StatusConflict, Code: CodeQuoteChanged, Message: "no route is available any more; request a new quote"}
	}
	if err != nil {
		return upstream("could not re-validate the quote", err)
	}
	if reason := quoteDrift(cached, fresh, s.execCfg); reason != "" {
		return &APIError{Status: http.StatusConflict, Code: CodeQuoteChanged, Message: reason + "; review the new quote before approving"}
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
		MinOutAmount:         cached.quote.OtherAmountThreshold,
		RevalidatedOutAmount: fresh.OutAmount,
		RevalidatedAt:        s.now().UTC(),
	})
	return nil
}

// quoteDrift explains why a fresh quote makes the reviewed one unsafe to
// execute, or returns "" if proceeding is still sound:
//   - the fresh expected output is below the reviewed minimum (the transaction
//     would most likely fail on-chain, or the market has moved against the user);
//   - the fresh quote crosses an acknowledgement threshold the reviewed one did not.
func quoteDrift(reviewed cachedQuote, fresh jupiter.Quote, cfg execution.Config) string {
	freshOut, ok1 := new(big.Int).SetString(fresh.OutAmount, 10)
	minOut, ok2 := new(big.Int).SetString(reviewed.quote.OtherAmountThreshold, 10)
	if !ok1 || !ok2 {
		return "the quote could not be re-validated"
	}
	if freshOut.Cmp(minOut) < 0 {
		return "the price moved below the minimum you reviewed"
	}
	if !reviewed.requiresAck {
		if a := execution.Assess(fresh, nil, nil, cfg); a.RequiresAck {
			return "price impact increased past the warning threshold since you reviewed"
		}
	}
	return ""
}

type SellSubmitRequest struct {
	// Build spec: the wallet signed AND sent the transaction; this only records it.
	QuoteID   string `json:"quoteId"`
	Signature string `json:"signature,omitempty"`
	Pubkey    string `json:"pubkey,omitempty"`
	Wallet    string `json:"wallet,omitempty"`
	// Legacy relay path: EXIT sends a transaction the wallet only signed.
	SignedTransactionBase64 string `json:"signedTransactionBase64,omitempty"`
}

// sellSubmit records a sell. With a signature (the spec flow) the wallet has
// already submitted the transaction: EXIT records it, confirms it against RPC
// in the background and schedules the one-hour re-price. With a signed
// transaction (legacy) EXIT relays it, accepting only the exact transaction
// it built for that quote, validly signed by the wallet. EXIT never signs.
func (s *Server) sellSubmit(w http.ResponseWriter, r *http.Request) error {
	var req SellSubmitRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	claimed, err := pick("pubkey", req.Pubkey, req.Wallet)
	if err != nil {
		return err
	}
	wallet, err := s.identity(r, claimed)
	if err != nil {
		return err
	}
	switch {
	case req.Signature != "" && req.SignedTransactionBase64 != "":
		return badRequest("send either signature or signedTransactionBase64, not both")
	case req.Signature != "":
		return s.recordWalletSell(w, r, wallet, req)
	}
	signed, err := base64.StdEncoding.DecodeString(req.SignedTransactionBase64)
	if err != nil || len(signed) == 0 {
		return badRequest("signature or signedTransactionBase64 is required")
	}
	if s.chain == nil {
		return notConfigured("Solana RPC is not configured")
	}
	built, ok := s.quotes.takeBuilt(req.QuoteID, wallet)
	if !ok {
		return &APIError{Status: http.StatusGone, Code: CodeQuoteExpired, Message: "transaction expired or unknown; request a new quote"}
	}
	signature, err := solana.VerifySignedMatchesBuilt(built.tx, signed, wallet)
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
	var alertID *int64
	if q, ok := s.quotes.lookup(req.QuoteID, wallet); ok {
		alertID = q.alertID
	}
	sell, err := s.store.CreateSell(r.Context(), domain.Sell{
		Signature: signature, Wallet: wallet, QuoteID: req.QuoteID, Source: "relay", AlertID: alertID,
		InputMint: built.quote.InputMint, OutputMint: built.quote.OutputMint,
		InAmount: built.quote.InAmount, OutAmount: built.quote.OutAmount, Status: domain.SellSubmitted,
	})
	if err != nil {
		return err
	}
	s.confirmInBackground(sell)
	writeJSON(w, http.StatusAccepted, sell)
	return nil
}

// recordWalletSell: POST /sell/submit {quoteId, signature} -> 202.
func (s *Server) recordWalletSell(w http.ResponseWriter, r *http.Request, wallet string, req SellSubmitRequest) error {
	if b, err := solana.DecodeBase58(req.Signature); err != nil || len(b) != 64 {
		return badRequest("signature must be a base58 transaction signature")
	}
	ctx := r.Context()
	if existing, err := s.store.Sell(ctx, req.Signature); err == nil {
		if existing.Wallet != wallet {
			return &APIError{Status: http.StatusConflict, Code: CodeTransactionRejected, Message: "this signature is already recorded"}
		}
		writeJSON(w, http.StatusAccepted, existing) // idempotent retry
		return nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	q, ok := s.quotes.lookup(req.QuoteID, wallet)
	if !ok {
		return &APIError{Status: http.StatusGone, Code: CodeQuoteExpired,
			Message: "unknown or expired quote; the transaction may still land, check it on an explorer"}
	}
	sell, err := s.store.CreateSell(ctx, domain.Sell{
		Signature: req.Signature, Wallet: wallet, QuoteID: req.QuoteID, Source: "wallet", AlertID: q.alertID,
		InputMint: q.quote.InputMint, OutputMint: q.quote.OutputMint,
		InAmount: q.quote.InAmount, OutAmount: q.quote.OutAmount, Status: domain.SellSubmitted,
	})
	if err != nil {
		return err
	}
	s.confirmInBackground(sell)
	writeJSON(w, http.StatusAccepted, sell)
	return nil
}

// sellStatus: GET /sell/{signature} -> {confirmed, slot, outUsdc, ...}.
// Refreshes on-chain status for a sell recorded through EXIT.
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
	if s.auth != nil {
		wallet, err := s.identity(r, "")
		if err != nil {
			return err
		}
		if wallet != sell.Wallet {
			return notFound("no sell with this signature was submitted through EXIT") // do not reveal others' sells
		}
	}
	if sell, err = s.refreshSell(r.Context(), sell); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, sell)
	return nil
}
