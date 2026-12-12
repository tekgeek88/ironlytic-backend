package store

import (
	"context"
	"errors"
	"time"

	"github.com/gofrs/uuid/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tekgeek88/ironlytic-backend/internal/domain"
	"github.com/tekgeek88/ironlytic-backend/internal/platform/db"
)

type SessionStore struct{ db *pgxpool.Pool }

func NewSessionStore(db *pgxpool.Pool) *SessionStore { return &SessionStore{db: db} }

const sessionColumns = "id, user_id, token_hash, created_at, updated_at, expires_at, last_seen_at, revoked_at, user_agent, ip_address::text"

func (s *SessionStore) scopedSession(ctx context.Context, setting, value, query string, params ...any) (*domain.Session, error) {
	var session domain.Session
	err := db.WithScope(ctx, s.db, setting, value, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, query, params...).Scan(&session.ID, &session.UserID, &session.TokenHash, &session.CreatedAt,
			&session.UpdatedAt, &session.ExpiresAt, &session.LastSeenAt, &session.RevokedAt, &session.UserAgent, &session.IPAddress)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &session, nil
}

func (s *SessionStore) CreateForPassword(ctx context.Context, userID uuid.UUID, passwordHash, tokenHash string, expiresAt time.Time, userAgent, ip *string) (*domain.Session, error) {
	return s.scopedSession(ctx, "ironlytic.owner_id", userID.String(),
		// A reset or account closure locks the same user row before changing the credential and revoking
		// sessions. A login that verified the old password cannot insert after it.
		`WITH credential AS (
            SELECT id FROM users WHERE id=$1 AND password_hash=$6 AND deleted_at IS NULL FOR UPDATE
        ) INSERT INTO sessions(user_id,token_hash,expires_at,user_agent,ip_address)
        SELECT id,$2,$3,$4,$5 FROM credential RETURNING `+sessionColumns,
		userID, tokenHash, expiresAt, userAgent, ip, passwordHash)
}

func (s *SessionStore) GetActiveByTokenHash(ctx context.Context, tokenHash string) (*domain.Session, error) {
	return s.scopedSession(ctx, "ironlytic.token_hash", tokenHash, "SELECT "+sessionColumns+
		" FROM sessions WHERE token_hash=$1 AND revoked_at IS NULL AND expires_at>now()", tokenHash)
}

func (s *SessionStore) RevokeByTokenHash(ctx context.Context, tokenHash string) error {
	return db.WithScope(ctx, s.db, "ironlytic.token_hash", tokenHash, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "UPDATE sessions SET revoked_at=now(), updated_at=now() WHERE token_hash=$1 AND revoked_at IS NULL", tokenHash)
		return err
	})
}

func (s *SessionStore) TouchLastSeen(ctx context.Context, tokenHash string, at time.Time) error {
	return db.WithScope(ctx, s.db, "ironlytic.token_hash", tokenHash, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "UPDATE sessions SET last_seen_at=$2, updated_at=now() WHERE token_hash=$1", tokenHash, at)
		return err
	})
}
