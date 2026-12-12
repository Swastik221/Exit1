package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/Swastik221/Exit/backend/internal/domain"
	"github.com/Swastik221/Exit/backend/internal/intel"
)

// ---- alerts --------------------------------------------------------------------

// InsertAlert stores an engine alert without measurements (kept for callers
// from earlier milestones and tests).
func (s *Store) InsertAlert(ctx context.Context, mint string, level domain.RiskLevel, reason string) (domain.Alert, error) {
	return s.InsertAlertRecord(ctx, domain.AlertInput{Mint: mint, Level: level, Reason: reason, Source: "engine"})
}

// InsertAlertRecord persists an alert with its measurements and observation time.
func (s *Store) InsertAlertRecord(ctx context.Context, in domain.AlertInput) (domain.Alert, error) {
	if !in.Level.Valid() {
		return domain.Alert{}, fmt.Errorf("invalid risk level %q", in.Level)
	}
	if in.Source == "" {
		in.Source = "engine"
	}
	m := in.Measurements
	if m == nil {
		m = map[string]any{}
	}
	payload, err := json.Marshal(m)
	if err != nil {
		return domain.Alert{}, err
	}
	var observed any
	if in.ObservedAt != nil {
		observed = in.ObservedAt.Unix()
	}
	now := s.now().UTC().Truncate(time.Second)
	var watchID, wallet any
	if in.WatchID > 0 {
		watchID, wallet = in.WatchID, in.Wallet
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO alerts (mint, level, reason, created_at, source, kind, measurements, observed_at, watch_id, wallet,
		                    from_index, to_index, drop_pct)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.Mint, in.Level, in.Reason, now.Unix(), in.Source, in.Kind, string(payload), observed, watchID, wallet,
		nullFloat(in.FromIndex), nullFloat(in.ToIndex), nullFloat(in.DropPct))
	if err != nil {
		return domain.Alert{}, err
	}
	id, _ := res.LastInsertId()
	a := domain.Alert{ID: id, Mint: in.Mint, Level: in.Level, Reason: in.Reason, CreatedAt: now,
		Source: in.Source, Kind: in.Kind, Measurements: payload}
	if in.WatchID > 0 {
		id := in.WatchID
		a.WatchID = &id
	}
	if in.ObservedAt != nil {
		t := in.ObservedAt.UTC().Truncate(time.Second)
		a.ObservedAt = &t
	}
	return a, nil
}

const alertColumns = `a.id, a.mint, a.level, a.reason, a.created_at, a.source, a.kind, a.measurements, a.observed_at, a.watch_id`

func scanAlerts(rows *sql.Rows) ([]domain.Alert, error) {
	defer rows.Close()
	out := []domain.Alert{}
	for rows.Next() {
		var a domain.Alert
		var created int64
		var measurements string
		var observed, watchID sql.NullInt64
		if err := rows.Scan(&a.ID, &a.Mint, &a.Level, &a.Reason, &created, &a.Source, &a.Kind, &measurements, &observed, &watchID); err != nil {
			return nil, err
		}
		if watchID.Valid {
			id := watchID.Int64
			a.WatchID = &id
		}
		a.CreatedAt = time.Unix(created, 0).UTC()
		if measurements != "" && measurements != "{}" {
			a.Measurements = json.RawMessage(measurements)
		}
		if observed.Valid {
			t := time.Unix(observed.Int64, 0).UTC()
			a.ObservedAt = &t
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AlertsForWallet returns the most recent alerts for tokens the wallet watches.
func (s *Store) AlertsForWallet(ctx context.Context, wallet string, limit int) ([]domain.Alert, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+alertColumns+`
		FROM alerts a JOIN watches w ON w.mint = a.mint
		WHERE w.wallet = ? AND (a.wallet IS NULL OR a.wallet = w.wallet)
		ORDER BY a.created_at DESC, a.id DESC LIMIT ?`, wallet, limit)
	if err != nil {
		return nil, err
	}
	return scanAlerts(rows)
}

// AlertsForMint returns the most recent alerts for one token.
func (s *Store) AlertsForMint(ctx context.Context, mint string, limit int) ([]domain.Alert, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+alertColumns+`
		FROM alerts a WHERE a.mint = ? ORDER BY a.created_at DESC, a.id DESC LIMIT ?`, mint, limit)
	if err != nil {
		return nil, err
	}
	return scanAlerts(rows)
}

// ---- pool snapshots ----------------------------------------------------------------

// PoolSnapshot is one row of pool_snapshots.
type PoolSnapshot struct {
	Mint, PoolAddress, DEX, BaseMint, QuoteMint string
	TokenIsBase                                 bool
	TakenAt                                     time.Time
	TokenPriceUSD, CounterPriceUSD, ReserveUSD  float64
	TokenReserve, CounterReserve                float64
	LiquidityUnits                              float64
	FeeBps                                      int
	VolumeUSD24h                                float64 // NaN = unknown
	TxnsKnown                                   bool
	Buys1h, Sells1h                             int
	LiqChange5m, LiqChange15m, LiqChange1h      *float64
	Source                                      string
}

// SnapshotBucket is the dedupe granularity: one row per pool per bucket.
const SnapshotBucket = 5 * time.Second

// InsertPoolSnapshots stores snapshots, ignoring duplicates (same mint, pool
// and bucket). Returns how many rows were actually inserted.
func (s *Store) InsertPoolSnapshots(ctx context.Context, snaps []PoolSnapshot) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `
		INSERT OR IGNORE INTO pool_snapshots (mint, pool_address, dex, base_mint, quote_mint, token_is_base, taken_at, bucket,
			token_price_usd, counter_price_usd, reserve_usd, token_reserve, counter_reserve, liquidity_units, fee_bps,
			volume_24h_usd, buys_1h, sells_1h, liq_change_5m_pct, liq_change_15m_pct, liq_change_1h_pct, source)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	inserted := 0
	for _, p := range snaps {
		var volume, buys, sells any
		if !math.IsNaN(p.VolumeUSD24h) {
			volume = p.VolumeUSD24h
		}
		if p.TxnsKnown {
			buys, sells = p.Buys1h, p.Sells1h
		}
		ts := p.TakenAt.Unix()
		res, err := stmt.ExecContext(ctx, p.Mint, p.PoolAddress, p.DEX, p.BaseMint, p.QuoteMint, p.TokenIsBase, ts,
			ts/int64(SnapshotBucket/time.Second), p.TokenPriceUSD, p.CounterPriceUSD, p.ReserveUSD, p.TokenReserve,
			p.CounterReserve, p.LiquidityUnits, p.FeeBps, volume, buys, sells,
			ptr(p.LiqChange5m), ptr(p.LiqChange15m), ptr(p.LiqChange1h), p.Source)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			inserted++
		}
	}
	return inserted, tx.Commit()
}

// PoolHistory returns all snapshots for mint taken at or after since, oldest first.
func (s *Store) PoolHistory(ctx context.Context, mint string, since time.Time) ([]intel.Point, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT pool_address, dex, taken_at, reserve_usd, liquidity_units, token_price_usd, token_reserve, fee_bps,
			volume_24h_usd, buys_1h, sells_1h
		FROM pool_snapshots WHERE mint = ? AND taken_at >= ? ORDER BY taken_at, id`, mint, since.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []intel.Point
	for rows.Next() {
		var p intel.Point
		var ts int64
		var volume sql.NullFloat64
		var buys, sells sql.NullInt64
		if err := rows.Scan(&p.Pool, &p.DEX, &ts, &p.ReserveUSD, &p.LiquidityUnits, &p.TokenPriceUSD, &p.TokenReserve,
			&p.FeeBps, &volume, &buys, &sells); err != nil {
			return nil, err
		}
		p.TakenAt = time.Unix(ts, 0).UTC()
		p.Volume24hUSD = math.NaN()
		if volume.Valid {
			p.Volume24hUSD = volume.Float64
		}
		if buys.Valid && sells.Valid {
			p.TxnsKnown, p.Buys1h, p.Sells1h = true, int(buys.Int64), int(sells.Int64)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Withdrawal5mBaseline returns past aggregate 5-minute withdrawals (%), one
// per observation bucket, reserve-weighted across pools, in [since, before).
func (s *Store) Withdrawal5mBaseline(ctx context.Context, mint string, since, before time.Time) ([]float64, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT SUM(reserve_usd * -liq_change_5m_pct) / SUM(reserve_usd)
		FROM pool_snapshots
		WHERE mint = ? AND taken_at >= ? AND taken_at < ? AND liq_change_5m_pct IS NOT NULL AND reserve_usd > 0
		GROUP BY bucket ORDER BY bucket`, mint, since.Unix(), before.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []float64
	for rows.Next() {
		var v sql.NullFloat64
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		if v.Valid {
			out = append(out, v.Float64)
		}
	}
	return out, rows.Err()
}

// PruneSnapshots deletes snapshots older than before, in batches of
// pruneBatch rows so the single SQLite writer is never held for long
// (a single 720k-row DELETE blocked for ~10s in the M3 load test).
func (s *Store) PruneSnapshots(ctx context.Context, before time.Time) (int64, error) {
	var total int64
	for {
		res, err := s.db.ExecContext(ctx, `DELETE FROM pool_snapshots WHERE id IN (
			SELECT id FROM pool_snapshots WHERE taken_at < ? LIMIT ?)`, before.Unix(), pruneBatch)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n < pruneBatch {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}

const pruneBatch = 5000

// CountSnapshots is used by tests and diagnostics.
func (s *Store) CountSnapshots(ctx context.Context, mint string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM pool_snapshots WHERE mint = ?`, mint).Scan(&n)
	return n, err
}

// WatchedMints returns every distinct mint any wallet watches.
func (s *Store) WatchedMints(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT mint FROM watches ORDER BY mint`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ResetMintAnalytics deletes snapshots, intelligence and alert state for a mint (demo resets).
func (s *Store) ResetMintAnalytics(ctx context.Context, mint string) error {
	for _, q := range []string{
		`DELETE FROM pool_snapshots WHERE mint = ?`,
		`DELETE FROM token_intel WHERE mint = ?`,
		`DELETE FROM alert_state WHERE mint = ?`,
	} {
		if _, err := s.db.ExecContext(ctx, q, mint); err != nil {
			return err
		}
	}
	return nil
}

// ---- intelligence ------------------------------------------------------------------

func (s *Store) SaveIntel(ctx context.Context, in domain.Intelligence) error {
	payload, err := json.Marshal(in)
	if err != nil {
		return err
	}
	var ice any
	if in.IceThickness != nil {
		ice = *in.IceThickness
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO token_intel (mint, computed_at, status, ice_thickness, payload) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (mint) DO UPDATE SET computed_at = excluded.computed_at, status = excluded.status,
			ice_thickness = excluded.ice_thickness, payload = excluded.payload`,
		in.Mint, in.ComputedAt.Unix(), in.Classification.Status, ice, string(payload))
	return err
}

// RecordIntelError notes the last ingestion failure for a mint (diagnostics).
func (s *Store) RecordIntelError(ctx context.Context, mint string, msg string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE token_intel SET last_error = ?, last_error_at = ? WHERE mint = ?`, msg, s.now().Unix(), mint)
	return err
}

// LatestIntel returns the stored intelligence for mint, or ErrNotFound.
func (s *Store) LatestIntel(ctx context.Context, mint string) (domain.Intelligence, error) {
	var payload string
	err := s.db.QueryRowContext(ctx, `SELECT payload FROM token_intel WHERE mint = ?`, mint).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Intelligence{}, ErrNotFound
	}
	if err != nil {
		return domain.Intelligence{}, err
	}
	var in domain.Intelligence
	if err := json.Unmarshal([]byte(payload), &in); err != nil {
		return domain.Intelligence{}, fmt.Errorf("decode intel for %s: %w", mint, err)
	}
	return in, nil
}

// ---- alert state -------------------------------------------------------------------

func (s *Store) AlertState(ctx context.Context, mint string) (domain.AlertState, error) {
	st := domain.AlertState{Mint: mint}
	var lastAt sql.NullInt64
	var updated int64
	err := s.db.QueryRowContext(ctx, `
		SELECT level, last_alert_level, last_alert_at, last_alert_withdrawal, consecutive, updated_at
		FROM alert_state WHERE mint = ?`, mint).Scan(&st.Level, &st.LastAlertLevel, &lastAt, &st.LastAlertWithdrawal, &st.Consecutive, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if lastAt.Valid {
		st.LastAlertAt = time.Unix(lastAt.Int64, 0).UTC()
	}
	st.UpdatedAt = time.Unix(updated, 0).UTC()
	return st, nil
}

func (s *Store) SaveAlertState(ctx context.Context, st domain.AlertState) error {
	var lastAt any
	if !st.LastAlertAt.IsZero() {
		lastAt = st.LastAlertAt.Unix()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO alert_state (mint, level, last_alert_level, last_alert_at, last_alert_withdrawal, consecutive, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (mint) DO UPDATE SET level = excluded.level, last_alert_level = excluded.last_alert_level,
			last_alert_at = excluded.last_alert_at, last_alert_withdrawal = excluded.last_alert_withdrawal,
			consecutive = excluded.consecutive, updated_at = excluded.updated_at`,
		st.Mint, st.Level, st.LastAlertLevel, lastAt, st.LastAlertWithdrawal, st.Consecutive, st.UpdatedAt.Unix())
	return err
}

func ptr(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func nullFloat(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

// MarkAlertDelivered records the first time FCM accepted the alert for a device.
func (s *Store) MarkAlertDelivered(ctx context.Context, alertID int64, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE alerts SET delivered_at = ? WHERE id = ? AND delivered_at IS NULL`, at.Unix(), alertID)
	return err
}

// MarkAlertTapped records the first time the alert's wallet opened it.
// Returns ErrNotFound when the alert does not belong to that wallet.
func (s *Store) MarkAlertTapped(ctx context.Context, alertID int64, wallet string, at time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE alerts SET tapped_at = COALESCE(tapped_at, ?)
		WHERE id = ? AND (wallet = ? OR (wallet IS NULL AND mint IN (SELECT mint FROM watches WHERE wallet = ?)))`,
		at.Unix(), alertID, wallet, wallet)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
