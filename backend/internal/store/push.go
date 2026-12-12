package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Delivery statuses in push_deliveries.
const (
	DeliveryPending   = "pending"
	DeliveryDelivered = "delivered"
	DeliveryFailed    = "failed"
	DeliveryPruned    = "pruned"
	DeliverySimulated = "simulated"
)

// staleClaim: a "pending" claim older than this is from a crashed send and may be retried.
const staleClaim = 5 * time.Minute

// ClaimDelivery reserves (alert, device) for sending. It returns false when
// the pair was already delivered/simulated/pruned/failed, or another sender
// holds a recent claim - so the same alert is never pushed twice to a device.
func (s *Store) ClaimDelivery(ctx context.Context, alertID, deviceID int64) (bool, error) {
	now := s.now().Unix()
	res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO push_deliveries (alert_id, device_id, status, attempts, updated_at)
		VALUES (?, ?, 'pending', 0, ?)`, alertID, deviceID, now)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return true, nil
	}
	// Re-claim only an abandoned pending row.
	res, err = s.db.ExecContext(ctx, `UPDATE push_deliveries SET updated_at = ?
		WHERE alert_id = ? AND device_id = ? AND status = 'pending' AND updated_at < ?`,
		now, alertID, deviceID, now-int64(staleClaim/time.Second))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// FinishDelivery records the outcome. errMsg must not contain tokens or payloads.
func (s *Store) FinishDelivery(ctx context.Context, alertID, deviceID int64, status string, attempts int, errMsg string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE push_deliveries SET status = ?, attempts = attempts + ?, last_error = ?, updated_at = ?
		WHERE alert_id = ? AND device_id = ?`, status, attempts, errMsg, s.now().Unix(), alertID, deviceID)
	return err
}

// DeliveryStatus returns the recorded status for (alert, device).
func (s *Store) DeliveryStatus(ctx context.Context, alertID, deviceID int64) (string, error) {
	var st string
	err := s.db.QueryRowContext(ctx, `SELECT status FROM push_deliveries WHERE alert_id = ? AND device_id = ?`, alertID, deviceID).Scan(&st)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return st, err
}
