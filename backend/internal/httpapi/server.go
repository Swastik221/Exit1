// Package httpapi exposes EXIT's REST API using net/http.
package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/jupiter"
	"github.com/Swastik221/Exit/backend/internal/store"
)

// Version is overridden at build time with -ldflags "-X ...httpapi.Version=...".
var Version = "dev"

type Store interface {
	Ping(ctx context.Context) error
	UpsertDevice(ctx context.Context, wallet, pushToken string, platform domain.Platform) (domain.Device, error)
	AddToWatchlist(ctx context.Context, wallet, mint string) (domain.WatchedToken, error)
	RemoveFromWatchlist(ctx context.Context, wallet, mint string) error
	Watchlist(ctx context.Context, wallet string) ([]domain.WatchedToken, error)
	AlertsForWallet(ctx context.Context, wallet string, limit int) ([]domain.Alert, error)
}

type SwapBuilder interface {
	Quote(ctx context.Context, r jupiter.QuoteRequest) (jupiter.Quote, error)
	BuildSwapTransaction(ctx context.Context, q jupiter.Quote, userPublicKey string) (jupiter.SwapTransaction, error)
}

type Options struct {
	Store              Store
	Swap               SwapBuilder
	Logger             *slog.Logger
	DefaultExitMint    string
	DefaultSlippageBps int
	QuoteTTL           time.Duration
	Now                func() time.Time
}

type Server struct {
	store    Store
	swap     SwapBuilder
	log      *slog.Logger
	exitMint string
	slippage int
	quotes   *quoteCache
	now      func() time.Time
	handler  http.Handler
}

func New(o Options) *Server {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.QuoteTTL <= 0 {
		o.QuoteTTL = 30 * time.Second
	}
	s := &Server{
		store:    o.Store,
		swap:     o.Swap,
		log:      o.Logger,
		exitMint: o.DefaultExitMint,
		slippage: o.DefaultSlippageBps,
		quotes:   newQuoteCache(o.QuoteTTL, o.Now),
		now:      o.Now,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handle(s.health))
	mux.HandleFunc("POST /v1/devices", s.handle(s.registerDevice))
	mux.HandleFunc("GET /v1/wallets/{wallet}/watchlist", s.handle(s.listWatchlist))
	mux.HandleFunc("POST /v1/wallets/{wallet}/watchlist", s.handle(s.addWatchlist))
	mux.HandleFunc("DELETE /v1/wallets/{wallet}/watchlist/{mint}", s.handle(s.removeWatchlist))
	mux.HandleFunc("GET /v1/wallets/{wallet}/alerts", s.handle(s.listAlerts))
	mux.HandleFunc("POST /v1/exit/quote", s.handle(s.exitQuote))
	mux.HandleFunc("POST /v1/exit/transaction", s.handle(s.exitTransaction))
	mux.HandleFunc("/", s.handle(func(http.ResponseWriter, *http.Request) error {
		return notFound("route not found")
	}))
	s.handler = withMiddleware(o.Logger, mux)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// ---- handlers ---------------------------------------------------------------

type HealthResponse struct {
	Status   string    `json:"status"`
	Version  string    `json:"version"`
	Time     time.Time `json:"time"`
	Database string    `json:"database"`
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	resp := HealthResponse{Status: "ok", Version: Version, Time: s.now().UTC(), Database: "ok"}
	status := http.StatusOK
	if err := s.store.Ping(ctx); err != nil {
		resp.Status, resp.Database, status = "degraded", "unavailable", http.StatusServiceUnavailable
	}
	writeJSON(w, status, resp)
	return nil
}

type RegisterDeviceRequest struct {
	Wallet    string          `json:"wallet"`
	PushToken string          `json:"pushToken"`
	Platform  domain.Platform `json:"platform"`
}

func (s *Server) registerDevice(w http.ResponseWriter, r *http.Request) error {
	var req RegisterDeviceRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	if err := domain.ValidateAddress(req.Wallet); err != nil {
		return badRequest("wallet: " + err.Error())
	}
	if req.PushToken == "" || len(req.PushToken) > 4096 {
		return badRequest("pushToken is required")
	}
	if req.Platform != domain.PlatformAndroid && req.Platform != domain.PlatformIOS {
		return badRequest(`platform must be "android" or "ios"`)
	}
	d, err := s.store.UpsertDevice(r.Context(), req.Wallet, req.PushToken, req.Platform)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, d)
	return nil
}

func walletParam(r *http.Request) (string, error) {
	wallet := r.PathValue("wallet")
	if err := domain.ValidateAddress(wallet); err != nil {
		return "", badRequest("wallet: " + err.Error())
	}
	return wallet, nil
}

type ListResponse[T any] struct {
	Items []T `json:"items"`
}

func (s *Server) listWatchlist(w http.ResponseWriter, r *http.Request) error {
	wallet, err := walletParam(r)
	if err != nil {
		return err
	}
	items, err := s.store.Watchlist(r.Context(), wallet)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, ListResponse[domain.WatchedToken]{Items: items})
	return nil
}

type AddWatchlistRequest struct {
	Mint string `json:"mint"`
}

func (s *Server) addWatchlist(w http.ResponseWriter, r *http.Request) error {
	wallet, err := walletParam(r)
	if err != nil {
		return err
	}
	var req AddWatchlistRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	if err := domain.ValidateAddress(req.Mint); err != nil {
		return badRequest("mint: " + err.Error())
	}
	item, err := s.store.AddToWatchlist(r.Context(), wallet, req.Mint)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, item)
	return nil
}

func (s *Server) removeWatchlist(w http.ResponseWriter, r *http.Request) error {
	wallet, err := walletParam(r)
	if err != nil {
		return err
	}
	mint := r.PathValue("mint")
	if err := domain.ValidateAddress(mint); err != nil {
		return badRequest("mint: " + err.Error())
	}
	if err := s.store.RemoveFromWatchlist(r.Context(), wallet, mint); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return notFound("token is not on this wallet's watchlist")
		}
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request) error {
	wallet, err := walletParam(r)
	if err != nil {
		return err
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > 200 {
			return badRequest("limit must be between 1 and 200")
		}
	}
	items, err := s.store.AlertsForWallet(r.Context(), wallet, limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, ListResponse[domain.Alert]{Items: items})
	return nil
}

type ExitQuoteRequest struct {
	Wallet      string `json:"wallet"`
	InputMint   string `json:"inputMint"`
	Amount      string `json:"amount"`
	OutputMint  string `json:"outputMint,omitempty"`
	SlippageBps int    `json:"slippageBps,omitempty"`
}

func (s *Server) exitQuote(w http.ResponseWriter, r *http.Request) error {
	var req ExitQuoteRequest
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

type ExitTransactionRequest struct {
	Wallet  string `json:"wallet"`
	QuoteID string `json:"quoteId"`
}

// exitTransaction returns an UNSIGNED transaction. The app must show the user
// what it does and have the wallet sign it on-device.
func (s *Server) exitTransaction(w http.ResponseWriter, r *http.Request) error {
	var req ExitTransactionRequest
	if err := decodeJSON(r, &req); err != nil {
		return err
	}
	if err := domain.ValidateAddress(req.Wallet); err != nil {
		return badRequest("wallet: " + err.Error())
	}
	cached, ok := s.quotes.take(req.QuoteID)
	if !ok || cached.wallet != req.Wallet {
		return &APIError{Status: http.StatusGone, Code: CodeQuoteExpired, Message: "quote expired or unknown; request a new quote"}
	}
	tx, err := s.swap.BuildSwapTransaction(r.Context(), cached.quote, req.Wallet)
	if err != nil {
		return upstream("could not build the swap transaction", err)
	}
	writeJSON(w, http.StatusOK, domain.UnsignedExitTransaction{
		QuoteID:              req.QuoteID,
		Wallet:               req.Wallet,
		TransactionBase64:    tx.TransactionBase64,
		LastValidBlockHeight: tx.LastValidBlockHeight,
	})
	return nil
}

func upstream(msg string, err error) *APIError {
	return &APIError{Status: http.StatusBadGateway, Code: CodeUpstreamFailure, Message: msg + ": " + err.Error()}
}
