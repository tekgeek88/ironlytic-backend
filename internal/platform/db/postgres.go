package db

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Postgres struct {
	Pool *pgxpool.Pool
}

func NewPostgres(ctx context.Context, dsn string) (*Postgres, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("invalid PostgreSQL connection settings")
	}

	cfg.MaxConns = 10
	cfg.MinConns = 2
	cfg.MaxConnLifetime = 1 * time.Hour
	cfg.MaxConnIdleTime = 15 * time.Minute
	cfg.HealthCheckPeriod = 1 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create postgres pool: %w", err)
	}

	pingCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	if err := CheckRuntimeRole(pingCtx, pool); err != nil {
		pool.Close()
		return nil, err
	}

	return &Postgres{
		Pool: pool,
	}, nil
}

// CheckRuntimeRole prevents the API from starting under the bootstrap login or
// before the owner policies have been installed in its active schema.
func CheckRuntimeRole(ctx context.Context, pool *pgxpool.Pool) error {
	var restricted, protected bool
	err := pool.QueryRow(ctx, `SELECT
        NOT (r.rolsuper OR r.rolbypassrls OR r.rolcreaterole OR r.rolcreatedb OR r.rolreplication)
        AND NOT EXISTS (SELECT FROM pg_auth_members WHERE member=r.oid)
        AND NOT has_schema_privilege(current_schema(),'CREATE')
        AND NOT has_database_privilege(current_database(),'CREATE'),
        NOT has_table_privilege('users','DELETE')
        AND has_column_privilege('users','deleted_at','UPDATE')
        AND (SELECT count(*)=17 AND bool_and(c.relrowsecurity AND c.relforcerowsecurity AND c.relowner<>r.oid
              AND has_table_privilege(c.oid,'SELECT') AND NOT has_table_privilege(c.oid,'TRUNCATE')
              AND NOT has_table_privilege(c.oid,'TRIGGER'))
         FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
         WHERE n.nspname=current_schema() AND c.relkind='r' AND c.relname IN (
             'users','sessions','password_resets','workouts','workout_exercises','workout_sets','deleted_workout_sets',
             'exercise_categories','exercise_catalog','exercise_preferences','training_preferences','training_exercise_choices',
             'routines','routine_exercises','workout_targets','workout_target_completions','workout_set_timers'))
        FROM pg_roles r WHERE r.rolname=current_user`).Scan(&restricted, &protected)
	if err != nil {
		return fmt.Errorf("verify PostgreSQL runtime role: %w", err)
	}
	if !restricted {
		return fmt.Errorf("API requires a dedicated non-owner database login without elevated privileges or role memberships; configure the runtime credentials")
	}
	if !protected {
		return fmt.Errorf("API tables require forced row security, separate ownership and restricted table grants; apply migrations and runtime grants using the migration login")
	}
	return nil
}

func (p *Postgres) Close() {
	if p == nil || p.Pool == nil {
		return
	}
	p.Pool.Close()
}

func (p *Postgres) Ping(ctx context.Context) error {
	if p == nil || p.Pool == nil {
		return fmt.Errorf("postgres pool is nil")
	}
	return p.Pool.Ping(ctx)
}
