package db

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// WithScope keeps the RLS context and the query on the same pooled connection.
// PostgreSQL clears transaction-local settings on both commit and rollback.
func WithScope(ctx context.Context, pool *pgxpool.Pool, setting, value string, operation func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config($1, $2, true)", setting, value); err != nil {
			return err
		}
		return operation(tx)
	})
}
