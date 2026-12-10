package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Swastik221/Exit/backend/internal/auth"
)

// ---- SIWS nonces -----------------------------------------------------------------

func (s *Store) CreateNonce(ctx context.Context, n auth.Nonce) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO auth_nonces (nonce, wallet, message, issued_at, expires_at) VALUES (?, ?, ?, ?, ?)`,
		n.Value, n.Wallet, n.Message, n.IssuedAt.Unix(), n.ExpiresAt.Unix())
	return err
}

func (s *Store) CountOutstandingNonces(ctx context.Context, wallet string, now time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM auth_nonces WHERE wallet = ? AND used_at IS NULL AND expires_at > ?`,
		wallet, now.Unix()).Scan(&n)
	return n, err
}

func (s *Store) GetNonce(ctx context.Context, value string) (auth.Nonce, error) {
	var n auth.Nonce
	var issued, expires int64
	err := s.db.QueryRowContext(ctx, `SELECT nonce, wallet, message, issued_at, expires_at FROM auth_nonces WHERE nonce = ?`, value).
		Scan(&n.Value, &n.Wallet, &n.Message, &issued, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return auth.Nonce{}, auth.ErrNonceInvalid
	}
	n.IssuedAt, n.ExpiresAt = time.Unix(issued, 0).UTC(), time.Unix(expires, 0).UTC()
	return n, err
}

// ConsumeNonce is a single conditional UPDATE: of N concurrent verifications
// of the same nonce exactly one can succeed.
func (s *Store) ConsumeNonce(ctx context.Context, value, wallet string, now time.Time) (auth.Nonce, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE auth_nonces SET used_at = ?
		WHERE nonce = ? AND wallet = ? AND used_at IS NULL AND expires_at > ?`, now.Unix(), value, wallet, now.Unix())
	if err != nil {
		return auth.Nonce{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return auth.Nonce{}, auth.ErrNonceInvalid
	}
	return s.GetNonce(ctx, value)
}

// ---- sessions --------------------------------------------------------------------------

func (s *Store) CreateSession(ctx context.Context, sess auth.Session) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO auth_sessions (token_hash, wallet, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		sess.TokenHash, sess.Wallet, sess.CreatedAt.Unix(), sess.ExpiresAt.Unix())
	return err
}

func (s *Store) SessionByHash(ctx context.Context, hash string, now time.Time) (auth.Session, error) {
	var sess auth.Session
	var created, expires int64
	err := s.db.QueryRowContext(ctx, `SELECT token_hash, wallet, created_at, expires_at FROM auth_sessions
		WHERE token_hash = ? AND revoked_at IS NULL AND expires_at > ?`, hash, now.Unix()).
		Scan(&sess.TokenHash, &sess.Wallet, &created, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return auth.Session{}, auth.ErrSessionInvalid
	}
	sess.CreatedAt, sess.ExpiresAt = time.Unix(created, 0).UTC(), time.Unix(expires, 0).UTC()
	return sess, err
}

func (s *Store) RevokeSession(ctx context.Context, hash string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE auth_sessions SET revoked_at = ? WHERE token_hash = ? AND revoked_at IS NULL`, now.Unix(), hash)
	return err
}

// PruneAuth deletes nonces and sessions that can no longer be used.
func (s *Store) PruneAuth(ctx context.Context, now time.Time) (int64, error) {
	var total int64
	for _, q := range []string{
		`DELETE FROM auth_nonces WHERE expires_at < ?`,
		`DELETE FROM auth_sessions WHERE expires_at < ? OR revoked_at IS NOT NULL`,
	} {
		res, err := s.db.ExecContext(ctx, q, now.Add(-time.Hour).Unix())
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}
