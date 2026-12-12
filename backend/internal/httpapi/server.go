// Package httpapi exposes EXIT's REST API using net/http.
package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/Swastik221/Exit/backend/internal/alerting"
	"github.com/Swastik221/Exit/backend/internal/auth"
	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/execution"
	"github.com/Swastik221/Exit/backend/internal/jupiter"
	"github.com/Swastik221/Exit/backend/internal/market"
	"github.com/Swastik221/Exit/backend/internal/push"
	"github.com/Swastik221/Exit/backend/internal/solana"
	"github.com/Swastik221/Exit/backend/internal/store"
)

// Version is overridden at build time with -ldflags "-X ...httpapi.Version=...".
var Version = "dev"

type Store interface {
	alerting.Store
	Ping(ctx context.Context) error
	UpsertDevice(ctx context.Context, wallet, pushToken string, platform domain.Platform) (domain.Device, error)
	DeleteDevice(ctx context.Context, wallet, pushToken string) error

	AddWatch(ctx context.Context, wallet, mint string) (domain.Watch, bool, error)
	AddWatchRule(ctx context.Context, wallet, mint string, rule domain.WatchRule) (domain.Watch, bool, error)
	ResetWatchStates(ctx context.Context, mint string, armedAt time.Time) error
	RemoveWatch(ctx context.Context, id int64, wallet string) error
	Watches(ctx context.Context, wallet string) ([]domain.Watch, error)
	FindWatch(ctx context.Context, wallet, mint string) (domain.Watch, error)
	AddToWatchlist(ctx context.Context, wallet, mint string) (domain.WatchedToken, error)
	RemoveFromWatchlist(ctx context.Context, wallet, mint string) error
	Watchlist(ctx context.Context, wallet string) ([]domain.WatchedToken, error)

	AlertsForWallet(ctx context.Context, wallet string, limit int) ([]domain.Alert, error)
	AlertsForMint(ctx context.Context, mint string, limit int) ([]domain.Alert, error)

	UpsertToken(ctx context.Context, t domain.TokenMeta) error
	LatestIntel(ctx context.Context, mint string) (domain.Intelligence, error)
	ResetMintAnalytics(ctx context.Context, mint string) error
	TokensByMint(ctx context.Context, mints []string) (map[string]domain.TokenMeta, error)

	CreateSell(ctx context.Context, sell domain.Sell) (domain.Sell, error)
	Sell(ctx context.Context, signature string) (domain.Sell, error)
	UpdateSellStatus(ctx context.Context, signature string, status domain.SellStatus, errMsg string) error
	SettleSell(ctx context.Context, signature string, st store.SellSettlement, repriceAt time.Time) error
	SellsDueForReprice(ctx context.Context, now time.Time, limit int) ([]domain.Sell, error)
	RepriceSell(ctx context.Context, signature string, valueLaterUSD float64) error
	MarkAlertTapped(ctx context.Context, alertID int64, wallet string, at time.Time) error
}

type SwapBuilder interface {
	Quote(ctx context.Context, r jupiter.QuoteRequest) (jupiter.Quote, error)
	Prices(ctx context.Context, mints ...string) (map[string]jupiter.Price, error)
	BuildSwapTransaction(ctx context.Context, q jupiter.Quote, userPublicKey string) (jupiter.SwapTransaction, error)
}

// Chain is the subset of Solana RPC the API uses.
type Chain interface {
	TokenHoldings(ctx context.Context, owner string) ([]solana.TokenHolding, error)
	SendTransaction(ctx context.Context, txBase64 string) (string, error)
	SignatureStatus(ctx context.Context, signature string) (solana.SignatureStatus, error)
	Transaction(ctx context.Context, signature string) (solana.TxDetails, error)
}

// IntelService is the liquidity engine (internal/monitor.Monitor).
type IntelService interface {
	Refresh(ctx context.Context, mint string) (domain.Intelligence, error)
	Ingest(ctx context.Context, f market.Fetch, at time.Time, evaluate bool) (domain.Intelligence, int, error)
}

type Options struct {
	Store Store
	Swap  SwapBuilder
	Chain Chain
	// Auth enables SIWS sessions. nil = development mode: client-supplied
	// wallets are trusted (M1-M3 behaviour). Production refuses to start without it.
	Auth               *auth.Service
	AuthRatePerMinute  int  // per client IP on /v1/auth/* (default 20)
	AuthBurst          int  // default 10
	TrustProxyHeaders  bool // use X-Forwarded-For for rate limiting (only behind your own proxy)
	Intel              IntelService
	Market             MarketData    // CoinGecko token info + pools for the verdict card (nil = rows unavailable)
	IntelStaleAfter    time.Duration // token detail refreshes on demand past this age (default 2m)
	MarketMode         string        // "coingecko_pro" | "geckoterminal_public" (health only)
	Notifier           push.Notifier
	Logger             *slog.Logger
	DefaultExitMint    string
	DefaultSlippageBps int
	QuoteTTL           time.Duration
	DemoEnabled        bool
	DemoSteps          []DemoStep       // nil = DefaultDemoSteps
	Execution          execution.Config // quote warning thresholds (zero value = defaults)
	ConfirmEvery       time.Duration    // background sell confirmation poll (default 2s)
	Now                func() time.Time
}

type Server struct {
	store           Store
	swap            SwapBuilder
	chain           Chain
	auth            *auth.Service
	authLimiter     *ipLimiter
	intel           IntelService
	market          MarketData
	verdicts        *verdictCache
	intelStaleAfter time.Duration
	marketMode      string
	alerts          *alerting.Service
	log             *slog.Logger
	exitMint        string
	slippage        int
	quotes          *quoteCache
	execCfg         execution.Config
	now             func() time.Time
	confirmEvery    time.Duration // background sell confirmation poll

	demoEnabled bool
	demoSteps   []DemoStep
	// demoStepsOverride: tests pass explicit steps; then the fixture is not used.
	demoStepsOverride []DemoStep
	bgWG              sync.WaitGroup // lets tests wait for demo goroutines

	handler http.Handler
}

func New(o Options) *Server {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.QuoteTTL <= 0 {
		o.QuoteTTL = 60 * time.Second
	}
	if o.ConfirmEvery <= 0 {
		o.ConfirmEvery = 2 * time.Second
	}
	if o.Notifier == nil {
		o.Notifier = push.LogNotifier{Log: o.Logger}
	}
	if o.AuthRatePerMinute <= 0 {
		o.AuthRatePerMinute = 20
	}
	if o.AuthBurst <= 0 {
		o.AuthBurst = 10
	}
	if o.IntelStaleAfter <= 0 {
		o.IntelStaleAfter = 2 * time.Minute
	}
	if o.Execution == (execution.Config{}) {
		o.Execution = execution.DefaultConfig()
	}
	override := o.DemoSteps
	if o.DemoSteps == nil {
		o.DemoSteps = DefaultDemoSteps
	}
	s := &Server{
		store:             o.Store,
		swap:              o.Swap,
		chain:             o.Chain,
		auth:              o.Auth,
		authLimiter:       newIPLimiter(o.AuthRatePerMinute, o.AuthBurst, o.TrustProxyHeaders, o.Now),
		intel:             o.Intel,
		market:            o.Market,
		verdicts:          &verdictCache{ttl: 5 * time.Minute, m: map[string]verdictEntry{}},
		intelStaleAfter:   o.IntelStaleAfter,
		marketMode:        o.MarketMode,
		alerts:            &alerting.Service{Store: o.Store, Notifier: o.Notifier, Log: o.Logger},
		log:               o.Logger,
		exitMint:          o.DefaultExitMint,
		slippage:          o.DefaultSlippageBps,
		quotes:            newQuoteCache(o.QuoteTTL, o.Now),
		execCfg:           o.Execution,
		now:               o.Now,
		confirmEvery:      o.ConfirmEvery,
		demoEnabled:       o.DemoEnabled,
		demoSteps:         o.DemoSteps,
		demoStepsOverride: override,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handle(s.health))

	// ---- auth (SIWS) ----
	mux.HandleFunc("POST /v1/auth/challenge", s.handle(s.limited(s.authChallenge)))
	mux.HandleFunc("POST /v1/auth/verify", s.handle(s.limited(s.authVerify)))
	mux.HandleFunc("GET /v1/auth/session", s.handle(s.authSession))
	mux.HandleFunc("POST /v1/auth/logout", s.handle(s.authLogout))

	// ---- v1 (spec routes, see docs/api.md). Wallet-scoped routes require a session when auth is enabled. ----
	mux.HandleFunc("POST /v1/device", s.handle(s.registerDevice))
	mux.HandleFunc("DELETE /v1/device", s.handle(s.unregisterDevice))
	mux.HandleFunc("GET /v1/wallet/{pubkey}/holdings", s.handle(s.walletHoldings))
	mux.HandleFunc("GET /v1/wallet/{pubkey}/watches", s.handle(s.listWatches))
	mux.HandleFunc("GET /v1/wallet/{pubkey}/alerts", s.handle(s.listAlerts))
	mux.HandleFunc("GET /v1/token/{mint}", s.handle(s.tokenDetail))
	mux.HandleFunc("POST /v1/watch", s.handle(s.createWatch))
	mux.HandleFunc("DELETE /v1/watch/{watchId}", s.handle(s.deleteWatch))
	mux.HandleFunc("POST /v1/sell/quote", s.handle(s.sellQuote))
	mux.HandleFunc("POST /v1/sell/transaction", s.handle(s.sellTransaction))
	mux.HandleFunc("POST /v1/sell/submit", s.handle(s.sellSubmit))
	mux.HandleFunc("GET /v1/sell/{signature}", s.handle(s.sellStatus))
	mux.HandleFunc("POST /v1/demo/start", s.handle(s.demoStart))

	// ---- deprecated Phase 1 aliases (kept for one milestone) ----
	mux.HandleFunc("POST /v1/devices", s.handle(s.registerDevice))
	mux.HandleFunc("GET /v1/wallets/{pubkey}/watchlist", s.handle(s.legacyListWatchlist))
	mux.HandleFunc("POST /v1/wallets/{pubkey}/watchlist", s.handle(s.legacyAddWatchlist))
	mux.HandleFunc("DELETE /v1/wallets/{pubkey}/watchlist/{mint}", s.handle(s.legacyRemoveWatchlist))
	mux.HandleFunc("GET /v1/wallets/{pubkey}/alerts", s.handle(s.listAlerts))
	mux.HandleFunc("POST /v1/exit/quote", s.handle(s.sellQuote))
	mux.HandleFunc("POST /v1/exit/transaction", s.handle(s.sellTransaction))

	mux.HandleFunc("/", s.handle(func(http.ResponseWriter, *http.Request) error {
		return notFound("route not found")
	}))
	s.handler = withMiddleware(o.Logger, mux)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

// WaitForBackground blocks until background work (demo sequences) finishes.
func (s *Server) WaitForBackground() { s.bgWG.Wait() }

type HealthResponse struct {
	Status   string    `json:"status"`
	Version  string    `json:"version"`
	Time     time.Time `json:"time"`
	Database string    `json:"database"`
	Push     string    `json:"push"`   // "fcm" | "simulated"
	Market   string    `json:"market"` // "coingecko_pro" | "geckoterminal_public" | "not_configured"
	Engine   bool      `json:"engine"` // liquidity engine running
	Auth     bool      `json:"auth"`   // wallet sessions required on wallet-scoped routes
	Demo     bool      `json:"demo"`
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	resp := HealthResponse{
		Status: "ok", Version: Version, Time: s.now().UTC(), Database: "ok",
		Push: s.alerts.Notifier.Mode(), Market: "not_configured", Demo: s.demoEnabled, Engine: s.intel != nil, Auth: s.auth != nil,
	}
	if s.marketMode != "" {
		resp.Market = s.marketMode
	}
	status := http.StatusOK
	if err := s.store.Ping(ctx); err != nil {
		resp.Status, resp.Database, status = "degraded", "unavailable", http.StatusServiceUnavailable
	}
	writeJSON(w, status, resp)
	return nil
}

type ListResponse[T any] struct {
	Items []T `json:"items"`
}

func pubkeyParam(r *http.Request) (string, error) {
	pk := r.PathValue("pubkey")
	if err := domain.ValidateAddress(pk); err != nil {
		return "", badRequest("wallet: " + err.Error())
	}
	return pk, nil
}

func upstream(msg string, err error) *APIError {
	return &APIError{Status: http.StatusBadGateway, Code: CodeUpstreamFailure, Message: msg + ": " + err.Error()}
}

func notConfigured(msg string) *APIError {
	return &APIError{Status: http.StatusServiceUnavailable, Code: CodeNotConfigured, Message: msg}
}
