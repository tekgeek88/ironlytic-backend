package store

import (
	"context"
	"errors"
	"time"

	"github.com/gofrs/uuid/v5"
	"github.com/jackc/pgx/v5"
	"github.com/tekgeek88/ironlytic-backend/internal/platform/db"
)

// IssueReset returns the stored recipient only after a recovery row is
// committed. Unknown accounts and requests inside the issuance limit return
// ErrNotFound and do not invalidate the last link.
func (s *UserStore) IssueReset(ctx context.Context, email, digest string, lifetime time.Duration) (string, error) {
	var recipient string
	err := db.WithScope(ctx, s.db, "ironlytic.login_email", email, func(tx pgx.Tx) error {
		var id uuid.UUID
		if err := tx.QueryRow(ctx, "SELECT id,email FROM users WHERE lower(email)=$1 AND deleted_at IS NULL", email).Scan(&id, &recipient); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SELECT set_config('ironlytic.owner_id',$1,true)", id.String()); err != nil {
			return err
		}
		// Match redemption's order of locks and coordinate every replica.
		if err := tx.QueryRow(ctx, "SELECT id FROM users WHERE id=$1 AND deleted_at IS NULL FOR UPDATE", id).Scan(&id); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO password_resets AS r
            (user_id,token_hash,issued_at,expires_at,window_started_at,request_count)
            VALUES($1,$2,now(),now()+$3::integer*interval '1 second',now(),1)
            ON CONFLICT(user_id) DO UPDATE SET token_hash=excluded.token_hash, issued_at=excluded.issued_at,
              expires_at=excluded.expires_at, consumed_at=NULL,
              window_started_at=CASE WHEN r.window_started_at<=now()-interval '1 hour' THEN now() ELSE r.window_started_at END,
              request_count=CASE WHEN r.window_started_at<=now()-interval '1 hour' THEN 1 ELSE r.request_count+1 END
            WHERE r.issued_at<=now()-interval '1 minute'
              AND (r.request_count<4 OR r.window_started_at<=now()-interval '1 hour')`, id, digest, int(lifetime.Seconds()))
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return recipient, err
}

// Check the indexed digest first so invalid tokens cannot trigger password hashing.
func (s *UserStore) ResetOwner(ctx context.Context, digest string) (uuid.UUID, error) {
	var id uuid.UUID
	err := db.WithScope(ctx, s.db, "ironlytic.reset_hash", digest, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT user_id FROM password_resets
          WHERE token_hash=$1 AND consumed_at IS NULL AND expires_at>clock_timestamp()`, digest).Scan(&id)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrNotFound
	}
	return id, err
}

func (s *UserStore) RedeemReset(ctx context.Context, id uuid.UUID, digest, passwordHash string) error {
	return db.WithScope(ctx, s.db, "ironlytic.owner_id", id.String(), func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT id FROM users WHERE id=$1 AND deleted_at IS NULL FOR UPDATE", id).Scan(&id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE password_resets SET consumed_at=clock_timestamp()
            WHERE user_id=$1 AND token_hash=$2 AND expires_at>clock_timestamp() AND consumed_at IS NULL`, id, digest)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrNotFound
		}
		if _, err = tx.Exec(ctx, "UPDATE users SET password_hash=$2, updated_at=now() WHERE id=$1 AND deleted_at IS NULL", id, passwordHash); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE sessions SET revoked_at=now(),updated_at=now() WHERE user_id=$1 AND revoked_at IS NULL", id)
		return err
	})
}
