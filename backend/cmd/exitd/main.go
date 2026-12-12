// Command exitd runs the EXIT backend API.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Swastik221/Exit/backend/internal/alerting"
	"github.com/Swastik221/Exit/backend/internal/auth"
	"github.com/Swastik221/Exit/backend/internal/coingecko"
	"github.com/Swastik221/Exit/backend/internal/config"
	"github.com/Swastik221/Exit/backend/internal/execution"
	"github.com/Swastik221/Exit/backend/internal/httpapi"
	"github.com/Swastik221/Exit/backend/internal/intel"
	"github.com/Swastik221/Exit/backend/internal/jupiter"
	"github.com/Swastik221/Exit/backend/internal/market"
	"github.com/Swastik221/Exit/backend/internal/monitor"
	"github.com/Swastik221/Exit/backend/internal/push"
	"github.com/Swastik221/Exit/backend/internal/solana"
	"github.com/Swastik221/Exit/backend/internal/store"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("exitd stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load(".env")
	if err != nil {
		return err
	}
	log.Info("starting exitd", "version", httpapi.Version, "config", cfg.Summary())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()

	var notifier push.Notifier = push.LogNotifier{Log: log}
	if cfg.FCMCredentialsFile != "" {
		fcm, err := push.NewFCMFromFile(ctx, cfg.FCMCredentialsFile)
		if err != nil {
			return err
		}
		notifier = fcm
	} else {
		log.Warn("FCM_CREDENTIALS_FILE not set: push notifications are SIMULATED (logged only, never delivered)")
	}

	// ---- liquidity engine --------------------------------------------------------
	gecko := coingecko.New(coingecko.Options{
		ProBaseURL: cfg.CoinGeckoBaseURL, PublicBaseURL: cfg.GeckoTerminalBaseURL,
		APIKey: cfg.CoinGeckoAPIKey, RatePerMinute: cfg.MarketRatePerMin,
	})
	if gecko.Mode() == coingecko.ModePublic {
		log.Warn("COINGECKO_API_KEY not set: using CoinGecko's free GeckoTerminal API (≈30 req/min, development only)")
	}
	icfg := intel.DefaultConfig()
	icfg.PollInterval, icfg.StaleAfter, icfg.MaxExitCostPct = cfg.PollInterval, cfg.StaleAfter, cfg.SafeExitMaxCostPct
	icfg.Elevated = intel.Thresholds{W5m: cfg.RiskElevated[0], W15m: cfg.RiskElevated[1], W1h: cfg.RiskElevated[2]}
	icfg.Significant = intel.Thresholds{W5m: cfg.RiskSignificant[0], W15m: cfg.RiskSignificant[1], W1h: cfg.RiskSignificant[2]}
	icfg.Critical = intel.Thresholds{W5m: cfg.RiskCritical[0], W15m: cfg.RiskCritical[1], W1h: cfg.RiskCritical[2]}
	cacheTTL := cfg.PollInterval / 2
	chain := solana.NewRPC(cfg.SolanaRPCURL, nil)
	// Two cadence tiers: thin tokens every PollInterval (20s recommended),
	// everything else about once a minute.
	slowEvery := int(time.Minute / cfg.PollInterval)
	engine := monitor.New(st, market.NewIngestor(gecko, cacheTTL, nil),
		&alerting.Service{Store: st, Notifier: notifier, Log: log},
		monitor.Config{
			Interval: cfg.PollInterval, Concurrency: cfg.MonitorConcurrency, Retention: cfg.SnapshotRetention,
			Intel: icfg, Engine: alerting.DefaultEngineConfig(),
			Skip:                func(mint string) bool { return mint == httpapi.DemoMint },
			RequestBudgetPerMin: gecko.RatePerMinute(),
			DisableEngineAlerts: true, // the per-watch liquidity_drop rule is the one trigger
			SlowEvery:           slowEvery,
			Position: func(ctx context.Context, wallet, mint string, priceUSD float64) (float64, bool) {
				if v, ok := httpapi.DemoPositionUSD(mint, priceUSD); ok {
					return v, true
				}
				return httpapi.PositionUSD(ctx, chain, wallet, mint, priceUSD)
			},
		}, log, nil)
	engineDone := make(chan struct{})
	if cfg.MonitorEnabled {
		go func() { engine.Run(ctx); close(engineDone) }()
	} else {
		close(engineDone)
		log.Warn("EXIT_MONITOR_ENABLED=false: background polling disabled (token detail still refreshes on demand)")
	}

	var authSvc *auth.Service
	if cfg.AuthRequired {
		authSvc = auth.NewService(st, auth.Config{
			Domain: cfg.AuthDomain, URI: cfg.AuthURI, ChainID: cfg.AuthChainID,
			NonceTTL: cfg.NonceTTL, SessionTTL: cfg.SessionTTL,
		}, nil)
	} else {
		log.Warn("EXIT_AUTH_REQUIRED=false: wallet-scoped routes TRUST client-supplied wallets (development only)")
	}

	api := httpapi.New(httpapi.Options{
		Auth:              authSvc,
		AuthRatePerMinute: cfg.AuthRatePerMin,
		TrustProxyHeaders: cfg.TrustProxyHeaders,
		Execution: execution.Config{ImpactWarnPct: cfg.QuoteImpactWarnPct, ImpactAckPct: cfg.QuoteImpactAckPct,
			CostAckPct: cfg.QuoteCostAckPct, UnderestimateMarginPct: cfg.QuoteModelMarginPct},
		Store:              st,
		Swap:               jupiter.New(cfg.JupiterBaseURL, cfg.JupiterAPIKey, nil).WithPriceURL(cfg.JupiterPriceURL),
		Chain:              chain,
		Intel:              engine,
		Market:             gecko,
		IntelStaleAfter:    cfg.PollInterval * 2,
		MarketMode:         string(gecko.Mode()),
		Notifier:           notifier,
		DemoEnabled:        cfg.DemoEnabled,
		Logger:             log,
		DefaultExitMint:    cfg.DefaultExitMint,
		DefaultSlippageBps: cfg.DefaultSlippageBps,
		QuoteTTL:           cfg.QuoteTTL,
	})

	go api.RunBackground(ctx) // one-hour re-price of landed sells (saved_usd)

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           api,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.HTTPAddr)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("shutting down")
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	stop() // stop the monitor even if the HTTP server exited on its own
	defer func() {
		// The store closes after this (deferred earlier): let an in-progress poll finish first.
		select {
		case <-engineDone:
		case <-shutdownCtx.Done():
			log.Warn("monitor did not stop before the shutdown timeout")
		}
	}()
	return srv.Shutdown(shutdownCtx)
}
