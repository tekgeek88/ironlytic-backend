package account

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tekgeek88/ironlytic-backend/internal/auth"
	"github.com/tekgeek88/ironlytic-backend/internal/domain"
	"github.com/tekgeek88/ironlytic-backend/internal/http/middleware"
	platformdb "github.com/tekgeek88/ironlytic-backend/internal/platform/db"
	"github.com/tekgeek88/ironlytic-backend/internal/workout"
)

type units struct {
	WeightUnit   string `json:"weightUnit"`
	DistanceUnit string `json:"distanceUnit"`
}

func Register(group *gin.RouterGroup, db *pgxpool.Pool, cookie auth.SessionConfig) {
	account := group.Group("/account")
	account.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") })
	account.PUT("/units", func(c *gin.Context) {
		var settings units
		if c.ShouldBindJSON(&settings) != nil ||
			(settings.WeightUnit != "lb" && settings.WeightUnit != "kg") ||
			(settings.DistanceUnit != "mi" && settings.DistanceUnit != "km") {
			fail(c, 400, "invalid_units", "Choose a weight unit and a distance unit.")
			return
		}
		user := c.MustGet(middleware.CurrentUserKey).(*domain.User)
		ctx := c.Request.Context()
		var tag pgconn.CommandTag
		err := platformdb.WithScope(ctx, db, "ironlytic.owner_id", user.ID.String(), func(tx pgx.Tx) error {
			var err error
			tag, err = tx.Exec(ctx, `UPDATE users SET weight_unit=$2, distance_unit=$3, updated_at=now() WHERE id=$1 AND deleted_at IS NULL`,
				user.ID, settings.WeightUnit, settings.DistanceUnit)
			return err
		})
		if err != nil {
			serverError(c, err)
			return
		}
		if tag.RowsAffected() == 0 {
			fail(c, 401, "unauthorized", "Sign in to update your account.")
			return
		}
		c.JSON(http.StatusOK, settings)
	})
	account.PUT("/ai-preferences", func(c *gin.Context) {
		var input struct {
			PlannerUseHistory *bool `json:"plannerUseHistory"`
		}
		if c.ShouldBindJSON(&input) != nil || input.PlannerUseHistory == nil {
			fail(c, 400, "invalid_preference", "Choose whether to use workout history.")
			return
		}
		user := c.MustGet(middleware.CurrentUserKey).(*domain.User)
		ctx := c.Request.Context()
		err := platformdb.WithScope(ctx, db, "ironlytic.owner_id", user.ID.String(), func(tx pgx.Tx) error {
			var saved bool
			return tx.QueryRow(ctx, `UPDATE users SET planner_use_history=$2, updated_at=now()
				WHERE id=$1 AND deleted_at IS NULL RETURNING planner_use_history`, user.ID, *input.PlannerUseHistory).Scan(&saved)
		})
		if errors.Is(err, pgx.ErrNoRows) {
			fail(c, 401, "unauthorized", "Sign in to update your account.")
			return
		}
		if err != nil {
			serverError(c, err)
			return
		}
		c.JSON(http.StatusOK, input)
	})
	account.POST("/import/preview", importBackup(db, true))
	account.POST("/import", importBackup(db, false))
	account.GET("/export", func(c *gin.Context) {
		user := c.MustGet(middleware.CurrentUserKey).(*domain.User)
		ctx := c.Request.Context()
		var data map[string]any
		// A single snapshot keeps related sets, exercises and targets consistent while logging continues.
		err := pgx.BeginTxFunc(ctx, db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT set_config('ironlytic.owner_id',$1,true)", user.ID.String()); err != nil {
				return err
			}
			var err error
			data, err = exportAccount(ctx, tx, user)
			return err
		})
		if err != nil {
			serverError(c, err)
			return
		}
		c.Header("Content-Disposition", `attachment; filename="ironlytic-account.json"`)
		c.JSON(http.StatusOK, data)
	})
	account.DELETE("", func(c *gin.Context) {
		var input struct{ Password, Confirmation string }
		if c.ShouldBindJSON(&input) != nil || input.Password == "" {
			fail(c, 400, "confirmation_required", "Confirm deletion and enter your current password.")
			return
		}
		// A cached client promising permanent erasure must show the new terms first.
		if input.Confirmation == "DELETE" {
			fail(c, 409, "refresh_required", "Refresh Ironlytic to review how account deletion works.")
			return
		}
		if input.Confirmation != "SOFT_DELETE" {
			fail(c, 400, "confirmation_required", "Confirm deletion and enter your current password.")
			return
		}
		user := c.MustGet(middleware.CurrentUserKey).(*domain.User)
		valid, err := auth.VerifyPassword(input.Password, user.PasswordHash)
		if err != nil {
			serverError(c, err)
			return
		}
		if !valid {
			fail(c, 403, "incorrect_password", "Your password did not match.")
			return
		}
		// Lock the same user row as login and password recovery before invalidating
		// credentials. No old session or reset can be issued after this commits.
		ctx := c.Request.Context()
		var tag pgconn.CommandTag
		err = platformdb.WithScope(ctx, db, "ironlytic.owner_id", user.ID.String(), func(tx pgx.Tx) error {
			var err error
			tag, err = tx.Exec(ctx, `UPDATE users
				SET deleted_at=now(), updated_at=now(), password_hash=''
				WHERE id=$1 AND password_hash=$2 AND deleted_at IS NULL`, user.ID, user.PasswordHash)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			if _, err = tx.Exec(ctx, `UPDATE password_resets SET consumed_at=now()
				WHERE user_id=$1 AND consumed_at IS NULL`, user.ID); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE sessions SET revoked_at=now(), updated_at=now()
				WHERE user_id=$1 AND revoked_at IS NULL`, user.ID)
			return err
		})
		if err != nil {
			serverError(c, err)
			return
		}
		if tag.RowsAffected() == 0 {
			fail(c, 409, "account_changed", "Your account changed. Sign in again.")
			return
		}
		auth.ClearSessionCookie(c.Writer, cookie)
		c.Status(http.StatusNoContent)
	})
}

func exportAccount(ctx context.Context, tx pgx.Tx, user *domain.User) (map[string]any, error) {
	var profile json.RawMessage
	err := tx.QueryRow(ctx, `SELECT jsonb_build_object('id',id,'email',email,'displayName',display_name,
		'createdAt',created_at,'weightUnit',weight_unit,'distanceUnit',distance_unit,'plannerUseHistory',planner_use_history)
		FROM users WHERE id=$1 AND deleted_at IS NULL`, user.ID).Scan(&profile)
	if err != nil {
		return nil, err
	}
	data, err := trainingRows(ctx, tx, user.ID, nil)
	if err != nil {
		return nil, err
	}
	data["schemaVersion"] = 2
	data["exportedAt"] = time.Now().UTC()
	data["profile"] = profile
	return data, nil
}

// A nil workout selection exports the whole account. The importer only reads
// history for sessions which can match this upload (and the current active one).
func trainingRows(ctx context.Context, tx pgx.Tx, owner uuid.UUID, workoutIDs []string) (map[string]any, error) {
	data := map[string]any{}
	prefs, err := workout.LoadTrainingPreferences(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	if !prefs.Empty() {
		data["trainingPreferences"] = prefs
	}
	// These are fixed training tables. Credentials, session tokens and deletion receipts are never exported.
	sections := []struct{ name, table, order string }{
		{"categories", "exercise_categories", "name,id"},
		{"exercises", "(SELECT owner_id,slug,name,category_id,load_label,tracking_type,supports_side,measurement_hint,archived FROM exercise_catalog WHERE merged_into IS NULL)", "name,slug"},
		{"exercisePreferences", "exercise_preferences", "exercise_slug"},
		{"routines", "routines", "position,id"},
		{"routineExercises", "routine_exercises", "routine_id,position"},
		{"workouts", "(SELECT owner_id,id,title,started_at,local_day,time_zone,ended_at,routine_id,effort,note FROM workouts)", "started_at,id"},
		{"workoutExercises", "workout_exercises", "workout_id,position"},
		{"plannedSets", "workout_targets", "workout_id,exercise_slug,position"},
		{"sets", "workout_sets", "workout_id,exercise_slug,position"},
		{"completedTargets", "workout_target_completions", "workout_id,exercise_slug,target_id"},
	}
	for _, section := range sections {
		query := "SELECT to_jsonb(record) - 'owner_id' - 'create_fingerprint' FROM " + section.table + " AS record WHERE owner_id=$1"
		args := []any{owner}
		if workoutIDs != nil {
			key := ""
			switch section.name {
			case "workouts":
				key = "id"
			case "workoutExercises", "plannedSets", "sets", "completedTargets":
				key = "workout_id"
			}
			if key != "" {
				query += " AND " + key + "=ANY($2::text[]::uuid[])"
				args = append(args, workoutIDs)
			}
		}
		rows, err := tx.Query(ctx, query+" ORDER BY "+section.order, args...)
		if err != nil {
			return nil, err
		}
		values, err := pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
		if err != nil {
			return nil, err
		}
		data[section.name] = values
	}
	return data, nil
}

func fail(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{"error": gin.H{"code": code, "message": message}})
}

func serverError(c *gin.Context, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		fail(c, 401, "unauthorized", "Sign in to access your account.")
		return
	}
	_ = c.Error(err)
	fail(c, 500, "account_error", "Could not complete the account request. Please retry.")
}
