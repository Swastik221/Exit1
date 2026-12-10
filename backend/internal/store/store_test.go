package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/Swastik221/Exit/backend/internal/domain"
)

const (
	walletA = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM"
	walletB = "4Nd1mBQtrMJVYVfKf2PJy9NZUZdTAsp7D4xWLs4gDB4T"
	mintX   = "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestMigrationsAreIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exit.db")
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		s, err := Open(ctx, path)
		if err != nil {
			t.Fatalf("open #%d: %v", i, err)
		}
		s.Close()
	}
}

func TestDeviceUpsertReassignsToken(t *testing.T) {
	s, ctx := open(t), context.Background()
	d1, err := s.UpsertDevice(ctx, walletA, "token-1", domain.PlatformAndroid)
	if err != nil {
		t.Fatal(err)
	}
	d2, err := s.UpsertDevice(ctx, walletB, "token-1", domain.PlatformAndroid)
	if err != nil {
		t.Fatal(err)
	}
	if d1.ID != d2.ID || d2.Wallet != walletB {
		t.Fatalf("expected same row reassigned to walletB, got %+v then %+v", d1, d2)
	}
}

func TestWatchlistAndAlertsFlow(t *testing.T) {
	s, ctx := open(t), context.Background()

	if _, err := s.AddToWatchlist(ctx, walletA, mintX); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddToWatchlist(ctx, walletA, mintX); err != nil {
		t.Fatalf("duplicate add should be a no-op: %v", err)
	}
	list, err := s.Watchlist(ctx, walletA)
	if err != nil || len(list) != 1 {
		t.Fatalf("watchlist = %v, %v", list, err)
	}

	if _, err := s.UpsertDevice(ctx, walletA, "tok-a", domain.PlatformAndroid); err != nil {
		t.Fatal(err)
	}
	devs, err := s.DevicesForMint(ctx, mintX)
	if err != nil || len(devs) != 1 || devs[0].PushToken != "tok-a" {
		t.Fatalf("devices for mint = %v, %v", devs, err)
	}

	if _, err := s.InsertAlert(ctx, mintX, domain.RiskHigh, "liquidity fell 60% in 10m"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InsertAlert(ctx, mintX, "bogus", "x"); err == nil {
		t.Fatal("expected invalid level to be rejected")
	}
	alerts, err := s.AlertsForWallet(ctx, walletA, 10)
	if err != nil || len(alerts) != 1 || alerts[0].Level != domain.RiskHigh {
		t.Fatalf("alerts = %v, %v", alerts, err)
	}
	if other, _ := s.AlertsForWallet(ctx, walletB, 10); len(other) != 0 {
		t.Fatalf("walletB should see no alerts, got %v", other)
	}

	if err := s.RemoveFromWatchlist(ctx, walletA, mintX); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveFromWatchlist(ctx, walletA, mintX); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestMigration0002PreservesWatchlistRows(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "upgrade.db")

	// Simulate a Phase 1 database: only migration 0001 applied, with data.
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	mustExec := func(q string, args ...any) {
		if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	mustExec(`DROP TABLE watches`)
	mustExec(`DROP TABLE sells`)
	mustExec(`DELETE FROM schema_migrations WHERE version = '0002_watches_sells'`)
	mustExec(`CREATE TABLE watchlist (wallet TEXT NOT NULL, mint TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY (wallet, mint))`)
	mustExec(`INSERT INTO watchlist VALUES (?, ?, 100)`, walletA, mintX)
	s.Close()

	s, err = Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen/migrate: %v", err)
	}
	defer s.Close()
	list, err := s.Watches(ctx, walletA)
	if err != nil || len(list) != 1 || list[0].Mint != mintX || list[0].ID == 0 {
		t.Fatalf("watches after upgrade = %+v, %v", list, err)
	}
}

func TestWatchOwnershipAndSells(t *testing.T) {
	s, ctx := open(t), context.Background()
	w, created, err := s.AddWatch(ctx, walletA, mintX)
	if err != nil || !created {
		t.Fatalf("add = %+v %v %v", w, created, err)
	}
	if _, created, _ := s.AddWatch(ctx, walletA, mintX); created {
		t.Fatal("second add should not create")
	}
	if err := s.RemoveWatch(ctx, w.ID, walletB); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other wallet must not delete: %v", err)
	}
	if err := s.RemoveWatch(ctx, w.ID, walletA); err != nil {
		t.Fatal(err)
	}

	if err := s.UpsertToken(ctx, domain.TokenMeta{Mint: mintX, Symbol: "USDC"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertToken(ctx, domain.TokenMeta{Mint: mintX, Name: "USD Coin"}); err != nil {
		t.Fatal(err)
	}
	if tok, _ := s.Token(ctx, mintX); tok.Symbol != "USDC" || tok.Name != "USD Coin" {
		t.Fatalf("token merge = %+v", tok)
	}

	if _, err := s.CreateSell(ctx, domain.Sell{Signature: "sig1", Wallet: walletA, QuoteID: "q", InputMint: mintX,
		OutputMint: "SOL", InAmount: "1", OutAmount: "2", Status: domain.SellSubmitted}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateSellStatus(ctx, "sig1", domain.SellConfirmed, ""); err != nil {
		t.Fatal(err)
	}
	if sell, err := s.Sell(ctx, "sig1"); err != nil || sell.Status != domain.SellConfirmed {
		t.Fatalf("sell = %+v %v", sell, err)
	}
	if _, err := s.Sell(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing sell: %v", err)
	}
}
