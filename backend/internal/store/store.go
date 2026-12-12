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

// AddWatch watches mint for wallet with the default rule. It is idempotent;
// created reports whether a new watch was inserted.
func (s *Store) AddWatch(ctx context.Context, wallet, mint string) (w domain.Watch, created bool, err error) {
	return s.AddWatchRule(ctx, wallet, mint, domain.DefaultWatchRule())
}

// ArmDelay: a watch cannot fire until it has this much history.
const ArmDelay = 5 * time.Minute

// AddWatchRule watches mint for wallet with rule. Re-adding an existing watch
// updates its rule but keeps its arming time and suppression state.
func (s *Store) AddWatchRule(ctx context.Context, wallet, mint string, rule domain.WatchRule) (w domain.Watch, created bool, err error) {
	now := s.now().Unix()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO watches (wallet, mint, created_at, rule_type, drop_pct, window_min, armed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		wallet, mint, now, rule.Type, rule.DropPct, rule.WindowMin, now+int64(ArmDelay/time.Second))
	if err != nil {
		return domain.Watch{}, false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		if _, err := s.db.ExecContext(ctx, `UPDATE watches SET rule_type = ?, drop_pct = ?, window_min = ? WHERE wallet = ? AND mint = ?`,
			rule.Type, rule.DropPct, rule.WindowMin, wallet, mint); err != nil {
			return domain.Watch{}, false, err
		}
	}
	list, err := s.queryWatches(ctx, `WHERE w.wallet = ? AND w.mint = ?`, wallet, mint)
	if err != nil {
		return domain.Watch{}, false, err
	}
	if len(list) == 0 {
		return domain.Watch{}, false, ErrNotFound
	}
	return list[0], n > 0, nil
}

// WatchStates returns every watch on mint with its trigger state.
func (s *Store) WatchStates(ctx context.Context, mint string) ([]domain.WatchState, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT w.id, w.wallet, w.mint, COALESCE(t.symbol, ''), COALESCE(t.name, ''), w.created_at,
		       w.rule_type, w.drop_pct, w.window_min, w.armed_at,
		       w.floor_reserve_usd, w.below_count, w.reset_at, w.last_alert_at
		FROM watches w LEFT JOIN tokens t ON t.mint = w.mint WHERE w.mint = ? ORDER BY w.id`, mint)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.WatchState
	for rows.Next() {
		var st domain.WatchState
		var created, armed, reset, last int64
		var floor sql.NullFloat64
		if err := rows.Scan(&st.ID, &st.Wallet, &st.Mint, &st.Symbol, &st.Name, &created,
			&st.Rule.Type, &st.Rule.DropPct, &st.Rule.WindowMin, &armed,
			&floor, &st.BelowCount, &reset, &last); err != nil {
			return nil, err
		}
		st.CreatedAt, st.ArmedAt = time.Unix(created, 0).UTC(), time.Unix(armed, 0).UTC()
		if reset > 0 {
			st.ResetAt = time.Unix(reset, 0).UTC()
		}
		if last > 0 {
			st.LastAlertAt = time.Unix(last, 0).UTC()
		}
		if floor.Valid {
			v := floor.Float64
			st.FloorReserveUSD = &v
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// SaveWatchState persists the suppression state of one watch.
func (s *Store) SaveWatchState(ctx context.Context, st domain.WatchState) error {
	var floor any
	if st.FloorReserveUSD != nil {
		floor = *st.FloorReserveUSD
	}
	unix := func(t time.Time) int64 {
		if t.IsZero() {
			return 0
		}
		return t.Unix()
	}
	_, err := s.db.ExecContext(ctx, `UPDATE watches SET floor_reserve_usd = ?, below_count = ?, reset_at = ?, last_alert_at = ? WHERE id = ?`,
		floor, st.BelowCount, unix(st.ResetAt), unix(st.LastAlertAt), st.ID)
	return err
}

// ResetWatchStates clears the trigger state of every watch on mint and arms
// them at armedAt (used by the demo replay).
func (s *Store) ResetWatchStates(ctx context.Context, mint string, armedAt time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE watches SET floor_reserve_usd = NULL, below_count = 0, reset_at = 0, last_alert_at = 0, armed_at = ? WHERE mint = ?`,
		armedAt.Unix(), mint)
	return err
}

// DevicesForWallet returns the push targets registered to one wallet.
func (s *Store) DevicesForWallet(ctx context.Context, wallet string) ([]domain.Device, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, wallet, push_token, platform, created_at, updated_at
		FROM devices WHERE wallet = ? ORDER BY id`, wallet)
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
		SELECT w.id, w.wallet, w.mint, COALESCE(t.symbol, ''), COALESCE(t.name, ''), w.created_at,
		       w.rule_type, w.drop_pct, w.window_min, w.armed_at
		FROM watches w LEFT JOIN tokens t ON t.mint = w.mint `+where+` ORDER BY w.created_at, w.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Watch{}
	for rows.Next() {
		var w domain.Watch
		var created, armed int64
		if err := rows.Scan(&w.ID, &w.Wallet, &w.Mint, &w.Symbol, &w.Name, &created,
			&w.Rule.Type, &w.Rule.DropPct, &w.Rule.WindowMin, &armed); err != nil {
			return nil, err
		}
		w.CreatedAt, w.ArmedAt = time.Unix(created, 0).UTC(), time.Unix(armed, 0).UTC()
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

// DeleteDevice removes a push token only if it belongs to wallet.
func (s *Store) DeleteDevice(ctx context.Context, wallet, pushToken string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM devices WHERE wallet = ? AND push_token = ?`, wallet, pushToken)
	return err
}

func (s *Store) DeleteDeviceByToken(ctx context.Context, pushToken string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM devices WHERE push_token = ?`, pushToken)
	return err
}

func (s *Store) CreateSell(ctx context.Context, sell domain.Sell) (domain.Sell, error) {
	now := s.now().UTC().Truncate(time.Second)
	sell.CreatedAt, sell.UpdatedAt = now, now
	if sell.Source == "" {
		sell.Source = "relay"
	}
	var alertID any
	if sell.AlertID != nil {
		alertID = *sell.AlertID
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO sells (signature, wallet, quote_id, input_mint, output_mint, in_amount, out_amount, status, error,
		                   created_at, updated_at, source, alert_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sell.Signature, sell.Wallet, sell.QuoteID, sell.InputMint, sell.OutputMint, sell.InAmount, sell.OutAmount,
		sell.Status, sell.Error, now.Unix(), now.Unix(), sell.Source, alertID)
	return sell, err
}

const sellColumns = `signature, wallet, quote_id, input_mint, output_mint, in_amount, out_amount, status, error,
	created_at, updated_at, source, alert_id, slot, sold_tokens, out_usdc, reprice_due_at, value_later_usd, saved_usd`

type rowScanner interface{ Scan(dest ...any) error }

func scanSell(r rowScanner) (domain.Sell, error) {
	var sell domain.Sell
	var created, updated int64
	var alertID, slot, due sql.NullInt64
	var sold, out, later, saved sql.NullFloat64
	err := r.Scan(&sell.Signature, &sell.Wallet, &sell.QuoteID, &sell.InputMint, &sell.OutputMint, &sell.InAmount,
		&sell.OutAmount, &sell.Status, &sell.Error, &created, &updated, &sell.Source, &alertID, &slot, &sold, &out, &due,
		&later, &saved)
	if err != nil {
		return domain.Sell{}, err
	}
	sell.CreatedAt, sell.UpdatedAt = time.Unix(created, 0).UTC(), time.Unix(updated, 0).UTC()
	if alertID.Valid {
		sell.AlertID = &alertID.Int64
	}
	if slot.Valid {
		v := uint64(slot.Int64)
		sell.Slot = &v
	}
	if due.Valid {
		t := time.Unix(due.Int64, 0).UTC()
		sell.RepriceDueAt = &t
	}
	f := func(n sql.NullFloat64) *float64 {
		if !n.Valid {
			return nil
		}
		return &n.Float64
	}
	sell.SoldTokens, sell.OutUSDC, sell.ValueLaterUSD, sell.SavedUSD = f(sold), f(out), f(later), f(saved)
	sell.Confirmed = (sell.Status == domain.SellConfirmed || sell.Status == domain.SellFinalized) && sell.Error == ""
	return sell, nil
}

func (s *Store) Sell(ctx context.Context, signature string) (domain.Sell, error) {
	sell, err := scanSell(s.db.QueryRowContext(ctx, `SELECT `+sellColumns+` FROM sells WHERE signature = ?`, signature))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Sell{}, ErrNotFound
	}
	return sell, err
}

func (s *Store) UpdateSellStatus(ctx context.Context, signature string, status domain.SellStatus, errMsg string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sells SET status = ?, error = ?, updated_at = ? WHERE signature = ?`,
		status, errMsg, s.now().Unix(), signature)
	return err
}

// SellSettlement is what a confirmed transaction actually did to the wallet.
type SellSettlement struct {
	Slot       uint64
	SoldTokens *float64 // input token that left the wallet
	OutUSDC    *float64 // USDC that arrived
}

// SettleSell records the landed transaction and schedules the re-price.
func (s *Store) SettleSell(ctx context.Context, signature string, st SellSettlement, repriceAt time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sells SET slot = ?, sold_tokens = ?, out_usdc = ?, reprice_due_at = ?, updated_at = ?
		WHERE signature = ?`, int64(st.Slot), nullFloat(st.SoldTokens), nullFloat(st.OutUSDC), repriceAt.Unix(),
		s.now().Unix(), signature)
	return err
}

// SellsDueForReprice returns settled sells whose re-price time has come.
func (s *Store) SellsDueForReprice(ctx context.Context, now time.Time, limit int) ([]domain.Sell, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sellColumns+` FROM sells
		WHERE value_later_usd IS NULL AND reprice_due_at IS NOT NULL AND reprice_due_at <= ? AND sold_tokens IS NOT NULL
		ORDER BY reprice_due_at LIMIT ?`, now.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Sell
	for rows.Next() {
		sell, err := scanSell(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sell)
	}
	return out, rows.Err()
}

// RepriceSell fills value_later_usd and saved_usd (saved only when out_usdc is known).
func (s *Store) RepriceSell(ctx context.Context, signature string, valueLaterUSD float64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sells SET value_later_usd = ?,
		saved_usd = CASE WHEN out_usdc IS NULL THEN NULL ELSE out_usdc - ? END, updated_at = ?
		WHERE signature = ?`, valueLaterUSD, valueLaterUSD, s.now().Unix(), signature)
	return err
}
