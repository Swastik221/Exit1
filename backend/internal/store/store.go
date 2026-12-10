// Package store persists EXIT data in SQLite (pure-Go modernc.org/sqlite).
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/Swastik221/Exit/backend/internal/domain"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

var ErrNotFound = errors.New("not found")

type Store struct {
	db  *sql.DB
	now func() time.Time
}

// Open opens (creating if needed) the SQLite database at path and applies
// pending migrations. Use ":memory:" for tests.
func Open(ctx context.Context, path string) (*Store, error) {
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite allows one writer; a single connection avoids SQLITE_BUSY and
	// keeps ":memory:" databases consistent across queries.
	db.SetMaxOpenConns(1)

	s := &Store{db: db, now: time.Now}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version TEXT PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	names, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		version := strings.TrimSuffix(filepath.Base(name), ".sql")
		var exists int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, version).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			continue
		}
		body, err := migrationsFS.ReadFile(name)
		if err != nil {
			return err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %s: %w", version, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, version, s.now().Unix()); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// UpsertDevice registers or re-assigns a push token to a wallet.
func (s *Store) UpsertDevice(ctx context.Context, wallet, pushToken string, platform domain.Platform) (domain.Device, error) {
	now := s.now().Unix()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO devices (wallet, push_token, platform, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (push_token) DO UPDATE SET wallet = excluded.wallet, platform = excluded.platform, updated_at = excluded.updated_at`,
		wallet, pushToken, platform, now, now)
	if err != nil {
		return domain.Device{}, err
	}
	var d domain.Device
	var created, updated int64
	err = s.db.QueryRowContext(ctx, `SELECT id, wallet, push_token, platform, created_at, updated_at FROM devices WHERE push_token = ?`, pushToken).
		Scan(&d.ID, &d.Wallet, &d.PushToken, &d.Platform, &created, &updated)
	d.CreatedAt, d.UpdatedAt = time.Unix(created, 0).UTC(), time.Unix(updated, 0).UTC()
	return d, err
}

// DevicesForMint returns push targets for every wallet watching mint.
func (s *Store) DevicesForMint(ctx context.Context, mint string) ([]domain.Device, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT d.id, d.wallet, d.push_token, d.platform, d.created_at, d.updated_at
		FROM devices d JOIN watchlist w ON w.wallet = d.wallet
		WHERE w.mint = ? ORDER BY d.id`, mint)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Device{}
	for rows.Next() {
		var d domain.Device
		var created, updated int64
		if err := rows.Scan(&d.ID, &d.Wallet, &d.PushToken, &d.Platform, &created, &updated); err != nil {
			return nil, err
		}
		d.CreatedAt, d.UpdatedAt = time.Unix(created, 0).UTC(), time.Unix(updated, 0).UTC()
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) AddToWatchlist(ctx context.Context, wallet, mint string) (domain.WatchedToken, error) {
	now := s.now().Unix()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO watchlist (wallet, mint, created_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, wallet, mint, now); err != nil {
		return domain.WatchedToken{}, err
	}
	list, err := s.queryWatchlist(ctx, `WHERE w.wallet = ? AND w.mint = ?`, wallet, mint)
	if err != nil {
		return domain.WatchedToken{}, err
	}
	if len(list) == 0 {
		return domain.WatchedToken{}, ErrNotFound
	}
	return list[0], nil
}

func (s *Store) RemoveFromWatchlist(ctx context.Context, wallet, mint string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM watchlist WHERE wallet = ? AND mint = ?`, wallet, mint)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) Watchlist(ctx context.Context, wallet string) ([]domain.WatchedToken, error) {
	return s.queryWatchlist(ctx, `WHERE w.wallet = ?`, wallet)
}

func (s *Store) queryWatchlist(ctx context.Context, where string, args ...any) ([]domain.WatchedToken, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT w.wallet, w.mint, COALESCE(t.symbol, ''), COALESCE(t.name, ''), w.created_at
		FROM watchlist w LEFT JOIN tokens t ON t.mint = w.mint `+where+` ORDER BY w.created_at, w.mint`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.WatchedToken{}
	for rows.Next() {
		var w domain.WatchedToken
		var created int64
		if err := rows.Scan(&w.Wallet, &w.Mint, &w.Symbol, &w.Name, &created); err != nil {
			return nil, err
		}
		w.CreatedAt = time.Unix(created, 0).UTC()
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) InsertAlert(ctx context.Context, mint string, level domain.RiskLevel, reason string) (domain.Alert, error) {
	if !level.Valid() {
		return domain.Alert{}, fmt.Errorf("invalid risk level %q", level)
	}
	now := s.now().UTC().Truncate(time.Second)
	res, err := s.db.ExecContext(ctx, `INSERT INTO alerts (mint, level, reason, created_at) VALUES (?, ?, ?, ?)`, mint, level, reason, now.Unix())
	if err != nil {
		return domain.Alert{}, err
	}
	id, _ := res.LastInsertId()
	return domain.Alert{ID: id, Mint: mint, Level: level, Reason: reason, CreatedAt: now}, nil
}

// AlertsForWallet returns the most recent alerts for tokens the wallet watches.
func (s *Store) AlertsForWallet(ctx context.Context, wallet string, limit int) ([]domain.Alert, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.id, a.mint, a.level, a.reason, a.created_at
		FROM alerts a JOIN watchlist w ON w.mint = a.mint
		WHERE w.wallet = ? ORDER BY a.created_at DESC, a.id DESC LIMIT ?`, wallet, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Alert{}
	for rows.Next() {
		var a domain.Alert
		var created int64
		if err := rows.Scan(&a.ID, &a.Mint, &a.Level, &a.Reason, &created); err != nil {
			return nil, err
		}
		a.CreatedAt = time.Unix(created, 0).UTC()
		out = append(out, a)
	}
	return out, rows.Err()
}
