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
		FROM devices d JOIN watches w ON w.wallet = d.wallet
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

// AddWatch watches mint for wallet. It is idempotent; created reports whether
// a new watch was inserted.
func (s *Store) AddWatch(ctx context.Context, wallet, mint string) (w domain.Watch, created bool, err error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO watches (wallet, mint, created_at) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, wallet, mint, s.now().Unix())
	if err != nil {
		return domain.Watch{}, false, err
	}
	n, _ := res.RowsAffected()
	list, err := s.queryWatches(ctx, `WHERE w.wallet = ? AND w.mint = ?`, wallet, mint)
	if err != nil {
		return domain.Watch{}, false, err
	}
	if len(list) == 0 {
		return domain.Watch{}, false, ErrNotFound
	}
	return list[0], n > 0, nil
}

// RemoveWatch deletes a watch by id. The wallet must own it, otherwise ErrNotFound.
func (s *Store) RemoveWatch(ctx context.Context, id int64, wallet string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM watches WHERE id = ? AND wallet = ?`, id, wallet)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) Watches(ctx context.Context, wallet string) ([]domain.Watch, error) {
	return s.queryWatches(ctx, `WHERE w.wallet = ?`, wallet)
}

// FindWatch returns the wallet's watch on mint, or ErrNotFound.
func (s *Store) FindWatch(ctx context.Context, wallet, mint string) (domain.Watch, error) {
	list, err := s.queryWatches(ctx, `WHERE w.wallet = ? AND w.mint = ?`, wallet, mint)
	if err != nil {
		return domain.Watch{}, err
	}
	if len(list) == 0 {
		return domain.Watch{}, ErrNotFound
	}
	return list[0], nil
}

// Deprecated Phase 1 helpers (used by /v1/wallets/{wallet}/watchlist aliases).

func (s *Store) AddToWatchlist(ctx context.Context, wallet, mint string) (domain.WatchedToken, error) {
	w, _, err := s.AddWatch(ctx, wallet, mint)
	return w, err
}

func (s *Store) RemoveFromWatchlist(ctx context.Context, wallet, mint string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM watches WHERE wallet = ? AND mint = ?`, wallet, mint)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) Watchlist(ctx context.Context, wallet string) ([]domain.WatchedToken, error) {
	return s.Watches(ctx, wallet)
}

func (s *Store) queryWatches(ctx context.Context, where string, args ...any) ([]domain.Watch, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT w.id, w.wallet, w.mint, COALESCE(t.symbol, ''), COALESCE(t.name, ''), w.created_at
		FROM watches w LEFT JOIN tokens t ON t.mint = w.mint `+where+` ORDER BY w.created_at, w.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Watch{}
	for rows.Next() {
		var w domain.Watch
		var created int64
		if err := rows.Scan(&w.ID, &w.Wallet, &w.Mint, &w.Symbol, &w.Name, &created); err != nil {
			return nil, err
		}
		w.CreatedAt = time.Unix(created, 0).UTC()
		out = append(out, w)
	}
	return out, rows.Err()
}

// UpsertToken caches token metadata. Empty fields do not overwrite known values.
func (s *Store) UpsertToken(ctx context.Context, t domain.TokenMeta) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO tokens (mint, symbol, name, decimals, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (mint) DO UPDATE SET
			symbol = CASE WHEN excluded.symbol != '' THEN excluded.symbol ELSE tokens.symbol END,
			name = CASE WHEN excluded.name != '' THEN excluded.name ELSE tokens.name END,
			decimals = COALESCE(excluded.decimals, tokens.decimals),
			updated_at = excluded.updated_at`,
		t.Mint, t.Symbol, t.Name, t.Decimals, s.now().Unix())
	return err
}

// Token returns cached metadata; unknown mints return just the mint.
func (s *Store) Token(ctx context.Context, mint string) (domain.TokenMeta, error) {
	t := domain.TokenMeta{Mint: mint}
	var decimals sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT symbol, name, decimals FROM tokens WHERE mint = ?`, mint).Scan(&t.Symbol, &t.Name, &decimals)
	if errors.Is(err, sql.ErrNoRows) {
		return t, nil
	}
	if decimals.Valid {
		d := int(decimals.Int64)
		t.Decimals = &d
	}
	return t, err
}

// TokensByMint returns cached metadata for the given mints (missing ones are omitted).
func (s *Store) TokensByMint(ctx context.Context, mints []string) (map[string]domain.TokenMeta, error) {
	out := map[string]domain.TokenMeta{}
	for _, m := range mints {
		t, err := s.Token(ctx, m)
		if err != nil {
			return nil, err
		}
		out[m] = t
	}
	return out, nil
}

func (s *Store) DeleteDeviceByToken(ctx context.Context, pushToken string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM devices WHERE push_token = ?`, pushToken)
	return err
}

func (s *Store) CreateSell(ctx context.Context, sell domain.Sell) (domain.Sell, error) {
	now := s.now().UTC().Truncate(time.Second)
	sell.CreatedAt, sell.UpdatedAt = now, now
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sells (signature, wallet, quote_id, input_mint, output_mint, in_amount, out_amount, status, error, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sell.Signature, sell.Wallet, sell.QuoteID, sell.InputMint, sell.OutputMint, sell.InAmount, sell.OutAmount,
		sell.Status, sell.Error, now.Unix(), now.Unix())
	return sell, err
}

func (s *Store) Sell(ctx context.Context, signature string) (domain.Sell, error) {
	var sell domain.Sell
	var created, updated int64
	err := s.db.QueryRowContext(ctx, `
		SELECT signature, wallet, quote_id, input_mint, output_mint, in_amount, out_amount, status, error, created_at, updated_at
		FROM sells WHERE signature = ?`, signature).Scan(
		&sell.Signature, &sell.Wallet, &sell.QuoteID, &sell.InputMint, &sell.OutputMint, &sell.InAmount, &sell.OutAmount,
		&sell.Status, &sell.Error, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Sell{}, ErrNotFound
	}
	sell.CreatedAt, sell.UpdatedAt = time.Unix(created, 0).UTC(), time.Unix(updated, 0).UTC()
	return sell, err
}

func (s *Store) UpdateSellStatus(ctx context.Context, signature string, status domain.SellStatus, errMsg string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sells SET status = ?, error = ?, updated_at = ? WHERE signature = ?`,
		status, errMsg, s.now().Unix(), signature)
	return err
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
		FROM alerts a JOIN watches w ON w.mint = a.mint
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

// AlertsForMint returns the most recent alerts for one token.
func (s *Store) AlertsForMint(ctx context.Context, mint string, limit int) ([]domain.Alert, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, mint, level, reason, created_at FROM alerts
		WHERE mint = ? ORDER BY created_at DESC, id DESC LIMIT ?`, mint, limit)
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
