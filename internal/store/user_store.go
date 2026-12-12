package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/gofrs/uuid/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tekgeek88/ironlytic-backend/internal/domain"
	"github.com/tekgeek88/ironlytic-backend/internal/platform/db"
)

type UserStore struct{ db *pgxpool.Pool }

func NewUserStore(db *pgxpool.Pool) *UserStore { return &UserStore{db: db} }

const userColumns = "id, email, password_hash, display_name, created_at, updated_at, last_login_at, weight_unit, distance_unit, planner_use_history"

func (s *UserStore) scopedUser(ctx context.Context, setting, value, query string, params ...any) (*domain.User, error) {
	var user domain.User
	err := db.WithScope(ctx, s.db, setting, value, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, query, params...).Scan(&user.ID, &user.Email, &user.PasswordHash, &user.DisplayName,
			&user.CreatedAt, &user.UpdatedAt, &user.LastLoginAt, &user.WeightUnit, &user.DistanceUnit, &user.PlannerUseHistory)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (s *UserStore) Create(ctx context.Context, email, passwordHash string, displayName *string) (*domain.User, error) {
	id, err := uuid.NewV4()
	if err != nil {
		return nil, err
	}
	return s.scopedUser(ctx, "ironlytic.owner_id", id.String(),
		"INSERT INTO users (id,email,password_hash,display_name) VALUES ($1,$2,$3,$4) RETURNING "+userColumns,
		id, email, passwordHash, displayName)
}

func (s *UserStore) GetByEmail(ctx context.Context, email string) (*domain.User, error) {
	email = strings.ToLower(email)
	return s.scopedUser(ctx, "ironlytic.login_email", email, "SELECT "+userColumns+" FROM users WHERE lower(email)=$1 AND deleted_at IS NULL", email)
}

func (s *UserStore) GetByID(ctx context.Context, id uuid.UUID) (*domain.User, error) {
	return s.scopedUser(ctx, "ironlytic.owner_id", id.String(), "SELECT "+userColumns+" FROM users WHERE id=$1 AND deleted_at IS NULL", id)
}

func (s *UserStore) TouchLastLogin(ctx context.Context, id uuid.UUID, at time.Time) error {
	return db.WithScope(ctx, s.db, "ironlytic.owner_id", id.String(), func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "UPDATE users SET last_login_at=$2, updated_at=now() WHERE id=$1 AND deleted_at IS NULL", id, at)
		return err
	})
}
