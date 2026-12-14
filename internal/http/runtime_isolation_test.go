package http_test

import (
	"context"
	"errors"
	"testing"

	"github.com/gofrs/uuid/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/tekgeek88/ironlytic-backend/internal/platform/db"
)

func TestRuntimeDatabaseEnforcesIsolation(t *testing.T) {
	pool := newIsolatedRuntimeDB(t)
	ctx := context.Background()
	a, b := uuid.Must(uuid.NewV4()), uuid.Must(uuid.NewV4())
	// Each owner has one private row in every account or training table.
	for _, owner := range []uuid.UUID{a, b} {
		err := db.WithScope(ctx, pool, "ironlytic.owner_id", owner.String(), func(tx pgx.Tx) error {
			for _, sql := range []string{
				"INSERT INTO users(id,email,password_hash) VALUES($1,$1::uuid::text,'fixture')",
				"INSERT INTO sessions(user_id,token_hash,expires_at) VALUES($1,$1::uuid::text,now()+interval '1 hour')",
				"INSERT INTO exercise_categories(id,name,owner_id) VALUES($1::uuid::text,'Arms',$1)",
				"INSERT INTO exercise_catalog(slug,name,category_id,load_label,owner_id) VALUES($1::uuid::text,'Curl',$1::uuid::text,'lb',$1)",
				"INSERT INTO routines(owner_id,id,name,create_fingerprint) VALUES($1,$1,'Upper','fixture')",
				"INSERT INTO routine_exercises(owner_id,routine_id,exercise_slug,position,targets) VALUES($1,$1,$1::uuid::text,1,'[]')",
				"INSERT INTO workouts(owner_id,id,title,started_at,local_day,routine_id) VALUES($1,$1,'Upper',now(),current_date,$1)",
				"INSERT INTO workout_exercises(owner_id,workout_id,exercise_slug) VALUES($1,$1,$1::uuid::text)",
				"INSERT INTO workout_sets(owner_id,workout_id,exercise_slug,id,weight_lb,reps,kind) VALUES($1,$1,$1::uuid::text,$1,25,8,'normal')",
				"INSERT INTO deleted_workout_sets(owner_id,workout_id,exercise_slug,id) VALUES($1,$1,$1::uuid::text,gen_random_uuid())",
				"INSERT INTO workout_targets(owner_id,workout_id,exercise_slug,id,position,prescription) VALUES($1,$1,$1::uuid::text,$1,1,'{}')",
				"INSERT INTO exercise_preferences(owner_id,exercise_slug,favorite) VALUES($1,$1::uuid::text,true)",
				"INSERT INTO training_preferences(owner_id,goal) VALUES($1,'strength')",
				"INSERT INTO training_exercise_choices(owner_id,exercise_slug,avoid) VALUES($1,$1::uuid::text,true)",
				"INSERT INTO workout_set_timers(owner_id,workout_id,exercise_slug,set_id,kind) VALUES($1,$1,$1::uuid::text,$1,'normal')",
				"INSERT INTO workout_target_completions(owner_id,workout_id,exercise_slug,target_id,set_id) VALUES($1,$1,$1::uuid::text,$1,$1)",
			} {
				if _, err := tx.Exec(ctx, sql, owner); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	err := db.WithScope(ctx, pool, "ironlytic.owner_id", a.String(), func(tx pgx.Tx) error {
		tables := map[string]string{"users": "id", "sessions": "user_id", "exercise_categories": "owner_id", "exercise_catalog": "owner_id", "exercise_preferences": "owner_id",
			"training_preferences": "owner_id", "training_exercise_choices": "owner_id",
			"workouts": "owner_id", "workout_exercises": "owner_id", "workout_sets": "owner_id", "deleted_workout_sets": "owner_id",
			"routines": "owner_id", "routine_exercises": "owner_id", "workout_targets": "owner_id", "workout_set_timers": "owner_id", "workout_target_completions": "owner_id"}
		for table, column := range tables {
			// Intentionally omit a WHERE clause. Only this owner's private rows may be visible.
			var count int
			var own bool
			sql := "SELECT count(" + column + "), bool_and(" + column + " IS NULL OR " + column + "=$1) FROM " + table
			if err := tx.QueryRow(ctx, sql, a).Scan(&count, &own); err != nil {
				return err
			}
			if count != 1 || !own {
				t.Fatalf("%s exposed another owner's data", table)
			}
		}
		tag, err := tx.Exec(ctx, "UPDATE workouts SET title='Changed A'")
		if err == nil && tag.RowsAffected() != 1 {
			t.Fatalf("unfiltered update reached %d workouts", tag.RowsAffected())
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	err = db.WithScope(ctx, pool, "ironlytic.owner_id", b.String(), func(tx pgx.Tx) error {
		var title string
		if err := tx.QueryRow(ctx, "SELECT title FROM workouts").Scan(&title); err != nil {
			return err
		}
		if title != "Upper" {
			t.Fatal("unfiltered UPDATE changed B's workout")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		code, sql string
		args      []any
	}{
		{"42501", "INSERT INTO workouts(owner_id,id,title,started_at,local_day) VALUES($1,gen_random_uuid(),'Outside',now(),current_date)", []any{b}},
		{"23503", "INSERT INTO routine_exercises(owner_id,routine_id,exercise_slug,position,targets) VALUES($1,$1,$2,2,'[]')", []any{a, b.String()}},
		{"23503", "INSERT INTO workout_exercises(owner_id,workout_id,exercise_slug) VALUES($1,$1,$2)", []any{a, b.String()}},
		{"23503", "INSERT INTO exercise_preferences(owner_id,exercise_slug) VALUES($1,$2)", []any{a, b.String()}},
		{"23503", "INSERT INTO training_exercise_choices(owner_id,exercise_slug,avoid) VALUES($1,$2,true)", []any{a, b.String()}},
		{"42501", "INSERT INTO training_preferences(owner_id) VALUES($1)", []any{b}},
		{"23503", "INSERT INTO exercise_catalog(owner_id,slug,name,category_id,load_label) VALUES($1,'bad','bad',$2,'lb')", []any{a, b.String()}},
		{"42501", "UPDATE sessions SET user_id=$1", []any{b}},
		{"42501", "TRUNCATE workouts CASCADE", nil},
		{"42501", "DELETE FROM users WHERE id=$1", []any{a}},
	} {
		err := db.WithScope(ctx, pool, "ironlytic.owner_id", a.String(), func(tx pgx.Tx) error { _, err := tx.Exec(ctx, tc.sql, tc.args...); return err })
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != tc.code {
			t.Errorf("%s: expected %s, got %v", tc.sql, tc.code, err)
		}
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM users").Scan(&count); err != nil || count != 0 {
		t.Fatalf("identity outside scoped transaction: %d, %v", count, err)
	}
}
