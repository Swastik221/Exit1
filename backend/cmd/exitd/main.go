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

	"github.com/Swastik221/Exit/backend/internal/coingecko"
	"github.com/Swastik221/Exit/backend/internal/config"
	"github.com/Swastik221/Exit/backend/internal/httpapi"
	"github.com/Swastik221/Exit/backend/internal/jupiter"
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

	api := httpapi.New(httpapi.Options{
		Store:              st,
		Swap:               jupiter.New(cfg.JupiterBaseURL, cfg.JupiterAPIKey, nil),
		Chain:              solana.NewRPC(cfg.SolanaRPCURL, nil),
		Market:             coingecko.New(cfg.CoinGeckoBaseURL, cfg.CoinGeckoAPIKey, nil),
		Notifier:           notifier,
		DemoEnabled:        cfg.DemoEnabled,
		Logger:             log,
		DefaultExitMint:    cfg.DefaultExitMint,
		DefaultSlippageBps: cfg.DefaultSlippageBps,
		QuoteTTL:           cfg.QuoteTTL,
	})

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
	return srv.Shutdown(shutdownCtx)
}
