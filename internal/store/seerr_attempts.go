package store

import (
	"context"
	"crypto/sha256"
	"fmt"
)

const seerrAttemptSchema = `
CREATE TABLE IF NOT EXISTS eris_seerr_attempts(
 action_key TEXT PRIMARY KEY,
 request_id INTEGER NOT NULL DEFAULT 0 CHECK(request_id>=0)
);`

// SeerrAttemptKey preserves the key of existing receipts. Callers pass the
// seasons in increasing order, as sent to Seerr.
func SeerrAttemptKey(base, hubUser string, seerrUser int64, kind string, mediaID int64, seasons []int) string {
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%q:%q:%d:%s:%d:%v:standard", base, hubUser, seerrUser, kind, mediaID, seasons)))
}

// SeerrReceipt reads an existing attempt. Zero means its outcome is unknown.
func (s *Store) SeerrReceipt(ctx context.Context, key string) (int64, error) {
	var requestID int64
	err := s.DB.QueryRowContext(ctx, `SELECT request_id FROM eris_seerr_attempts WHERE action_key=?`, key).Scan(&requestID)
	return requestID, err
}

// ReserveSeerrAttempt commits before Seerr can receive a POST. Zero denotes an
// in-flight or uncertain attempt, which must never be retried automatically.
func (s *Store) ReserveSeerrAttempt(ctx context.Context, key string) (bool, int64, error) {
	result, err := s.DB.ExecContext(ctx, `INSERT INTO eris_seerr_attempts(action_key) VALUES(?) ON CONFLICT(action_key) DO NOTHING`, key)
	if err != nil {
		return false, 0, err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 1 {
		return n == 1, 0, err
	}
	requestID, err := s.SeerrReceipt(ctx, key)
	return false, requestID, err
}

func (s *Store) ConfirmSeerrAttempt(ctx context.Context, key string, requestID int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE eris_seerr_attempts SET request_id=? WHERE action_key=? AND request_id=0`, requestID, key)
	return err
}

// ReleaseSeerrAttempt is for a definitive refusal without a Seerr write.
func (s *Store) ReleaseSeerrAttempt(ctx context.Context, key string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM eris_seerr_attempts WHERE action_key=? AND request_id=0`, key)
	return err
}
