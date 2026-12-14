package workout

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tekgeek88/ironlytic-backend/internal/domain"
	"github.com/tekgeek88/ironlytic-backend/internal/http/middleware"
)

type problem struct {
	status        int
	code, message string
}

func (p problem) Error() string { return p.message }
func invalid(msg string) error  { return problem{400, "invalid_workout", msg} }
func conflict(msg string) error { return problem{409, "workout_conflict", msg} }

type request struct {
	ctx   context.Context
	tx    pgx.Tx
	owner uuid.UUID
	id    string
	slug  string
}
type action func(*gin.Context, request) (any, error)

func Register(group *gin.RouterGroup, db *pgxpool.Pool) {
	route := func(method, path string, work action) {
		group.Handle(method, path, func(c *gin.Context) {
			c.Header("Cache-Control", "no-store")
			user, ok := c.MustGet(middleware.CurrentUserKey).(*domain.User)
			if !ok || user == nil {
				c.AbortWithStatus(http.StatusUnauthorized)
				return
			}
			ctx := c.Request.Context()
			var result any
			err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, "SELECT set_config('ironlytic.owner_id', $1, true)", user.ID.String()); err != nil {
					return err
				}
				req := request{ctx, tx, user.ID, c.Param("workoutId"), c.Param("slug")}
				if req.id != "" {
					if _, err := uuid.FromString(req.id); err != nil {
						return invalid("Invalid workout ID.")
					}
				}
				var err error
				result, err = work(c, req)
				return err
			})
			if err == nil {
				c.JSON(http.StatusOK, result)
				return
			}
			var duplicate duplicateExercise
			if errors.As(err, &duplicate) {
				c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "exercise_duplicate", "message": duplicate.Error()}, "matches": duplicate.matches})
				return
			}
			p := problem{500, "workout_error", "The workout could not be saved or loaded. Please retry."}
			if errors.Is(err, pgx.ErrNoRows) {
				p = problem{404, "not_found", "Workout or exercise not found."}
			} else if !errors.As(err, &p) {
				_ = c.Error(err)
			}
			c.JSON(p.status, gin.H{"error": gin.H{"code": p.code, "message": p.message}})
		})
	}
	registerCatalog(route)
	registerTrainingPreferences(route)
	registerExerciseMerge(route)
	registerAnalytics(route)
	route("GET", "/weekly-review", weeklyReview)
	route("GET", "/routines", listRoutines)
	route("POST", "/routines/program", createProgram)
	route("PUT", "/routines/:routineId", createRoutine)
	route("GET", "/routines/:routineId/recommendations", routineRecommendations)
	route("PUT", "/routines/:routineId/name", renameRoutine)
	route("PUT", "/routines/:routineId/plan", editRoutinePlan)
	route("PATCH", "/routines/:routineId", updateRoutine)
	route("DELETE", "/routines/:routineId", deleteRoutine)
	timerPath := "/workouts/:workoutId/exercises/:slug/sets/:setId/timer"
	// A cached client can still request a timer. It can reload and log its
	// measurements through the normal set endpoint.
	timerRetired := func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusGone, gin.H{"error": gin.H{"code": "timer_retired", "message": "Set timers have been retired. Refresh to log your set manually."}})
	}
	group.PUT(timerPath, timerRetired)
	group.PUT(timerPath+"/stop", timerRetired)
	group.DELETE(timerPath, timerRetired)
	route("GET", "/exercises/:slug/history", history)
	route("GET", "/exercises/:slug/planner-target", plannerTarget)
	route("GET", "/workouts", list)
	route("PUT", "/workouts/:workoutId", start)
	route("GET", "/workouts/:workoutId", detail)
	route("GET", "/workouts/:workoutId/previous-sets", workoutPreviousSets)
	route("GET", "/workouts/:workoutId/exercises/:slug/previous-sets", previousSets)
	route("DELETE", "/workouts/:workoutId", discardEmpty)
	route("PUT", "/workouts/:workoutId/discard", discardActive)
	route("PUT", "/workouts/:workoutId/finish", finish)
	route("PUT", "/workouts/:workoutId/exercises/:slug", addExercise)
	route("PUT", "/workouts/:workoutId/exercises/:slug/swap", swapExercise)
	route("PUT", "/workouts/:workoutId/exercises/:slug/sets/:setId", saveSet)
	route("DELETE", "/workouts/:workoutId/exercises/:slug/sets/:setId", deleteSet)
}

func (r request) lock() (bool, error) {
	var open bool
	err := r.tx.QueryRow(r.ctx, "SELECT ended_at IS NULL FROM workouts WHERE owner_id=$1 AND id=$2 FOR UPDATE", r.owner, r.id).Scan(&open)
	return open, err
}

func start(c *gin.Context, r request) (any, error) {
	var in struct {
		Title           string
		StartedAt       time.Time
		TimeZone        string
		RepeatId        string
		RoutineID       string
		Recommendations []recommendationSelection
	}
	if c.ShouldBindJSON(&in) != nil {
		return nil, invalid("Enter a valid workout date and name.")
	}
	if len(in.Recommendations) > 0 && (in.RoutineID == "" || len(in.Recommendations) > 300) {
		return nil, invalid("Choose adjustments for a single routine.")
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.RoutineID != "" || in.RepeatId != "" {
		if err := r.lockCatalog(); err != nil {
			return nil, err
		}
	}
	var routineID *uuid.UUID
	if in.RoutineID != "" {
		id, err := uuid.FromString(in.RoutineID)
		if err != nil || in.RepeatId != "" {
			return nil, invalid("Select one valid routine to start.")
		}
		routineID = &id
		var name string
		err = r.tx.QueryRow(r.ctx, "SELECT name FROM routines WHERE owner_id=$1 AND id=$2 FOR SHARE", r.owner, id).Scan(&name)
		if err != nil {
			return nil, err
		}
		if in.Title == "" {
			in.Title = name
		}
	}
	if in.Title == "" {
		in.Title = "Workout"
	}
	if len([]rune(in.Title)) > 120 {
		return nil, invalid("Use a workout name of 120 characters or fewer.")
	}
	if in.StartedAt.IsZero() {
		in.StartedAt = time.Now()
	}
	if in.StartedAt.After(time.Now().Add(time.Minute)) {
		return nil, invalid("Start time is in the future.")
	}
	if in.TimeZone == "" {
		in.TimeZone = "UTC"
	}
	zone, err := time.LoadLocation(in.TimeZone)
	if err != nil {
		return nil, invalid("Unknown time zone.")
	}
	created, err := r.tx.Exec(r.ctx, `INSERT INTO workouts(owner_id,id,title,started_at,local_day,time_zone,routine_id)
        VALUES ($1,$2,$3,$4,$5::date,$6,$7) ON CONFLICT DO NOTHING`, r.owner, r.id, in.Title, in.StartedAt, in.StartedAt.In(zone).Format("2006-01-02"), in.TimeZone, routineID)
	if err != nil {
		return nil, err
	}
	if routineID != nil {
		return r.startRoutine(*routineID, created.RowsAffected() == 1, in.StartedAt, in.Recommendations)
	}
	if created.RowsAffected() == 1 && in.RepeatId != "" {
		source, parseErr := uuid.FromString(in.RepeatId)
		if parseErr != nil {
			return nil, invalid("Invalid workout to repeat.")
		}
		var sourceID string
		err = r.tx.QueryRow(r.ctx, "SELECT id::text FROM workouts WHERE owner_id=$1 AND id=$2 AND ended_at IS NOT NULL", r.owner, source).Scan(&sourceID)
		if err != nil {
			return nil, err
		}
		_, err = r.tx.Exec(r.ctx, `INSERT INTO workout_exercises(owner_id,workout_id,exercise_slug)
            SELECT x.owner_id, $2, x.exercise_slug FROM workout_exercises x
            JOIN exercise_catalog e ON e.slug=x.exercise_slug AND (e.owner_id IS NULL OR e.owner_id=x.owner_id)
            WHERE x.owner_id=$1 AND x.workout_id=$3 AND NOT e.archived ORDER BY x.position`, r.owner, r.id, source)
		if err != nil {
			return nil, err
		}
		// Repeat the actual results as editable targets, never as completed
		// sets. Respect the displayed slot order and omit archived exercises.
		_, err = r.tx.Exec(r.ctx, `INSERT INTO workout_targets(owner_id,workout_id,exercise_slug,position,prescription)
            SELECT s.owner_id,$2,s.exercise_slug,
                row_number() OVER (PARTITION BY s.exercise_slug ORDER BY s.kind='warmup' DESC,t.position NULLS LAST,s.position),
                jsonb_strip_nulls(jsonb_build_object('kind',s.kind,'weightLb',s.weight_lb,'reps',s.reps,
                    'durationSec',s.duration_sec,'distanceM',s.distance_m,'side',s.side))
            FROM workout_sets s
            JOIN workout_exercises x ON (x.owner_id,x.workout_id,x.exercise_slug)=(s.owner_id,$2,s.exercise_slug)
            LEFT JOIN workout_target_completions d ON (d.owner_id,d.workout_id,d.exercise_slug,d.set_id)=
                (s.owner_id,s.workout_id,s.exercise_slug,s.id)
            LEFT JOIN workout_targets t ON (t.owner_id,t.workout_id,t.exercise_slug,t.id)=
                (d.owner_id,d.workout_id,d.exercise_slug,d.target_id)
            WHERE s.owner_id=$1 AND s.workout_id=$3`, r.owner, r.id, source)
		if err != nil {
			return nil, err
		}
	}
	var id string
	err = r.tx.QueryRow(r.ctx, `SELECT id::text FROM workouts WHERE owner_id=$1 AND (id=$2 OR ended_at IS NULL) ORDER BY (id=$2) DESC LIMIT 1`, r.owner, r.id).Scan(&id)
	return gin.H{"id": id}, err
}

func finish(c *gin.Context, r request) (any, error) {
	var in struct {
		EndedAt *time.Time
		Effort  *string
		Note    string
	}
	if c.ShouldBindJSON(&in) != nil {
		return nil, invalid("Enter a valid end time.")
	}
	in.Note = strings.TrimSpace(in.Note)
	if !ValidWorkoutReview(in.Effort, in.Note) {
		return nil, invalid("Check the optional rating and keep the note to 1,000 characters or fewer.")
	}
	open, err := r.lock()
	if err != nil {
		return nil, err
	}
	if open {
		empty, err := r.empty()
		if err != nil {
			return nil, err
		}
		if empty {
			return nil, invalid("Record a set before finishing.")
		}
		end := time.Now()
		if in.EndedAt != nil {
			end = *in.EndedAt
		}
		if end.After(time.Now().Add(time.Minute)) {
			return nil, invalid("End time is in the future.")
		}
		tag, err := r.tx.Exec(r.ctx, "UPDATE workouts SET ended_at=$3,effort=$4,note=$5 WHERE owner_id=$1 AND id=$2 AND started_at <= $3", r.owner, r.id, end, in.Effort, in.Note)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, invalid("End time must follow the start time.")
		}
	}
	return gin.H{"id": r.id}, nil
}

func (r request) empty() (bool, error) {
	var empty bool
	err := r.tx.QueryRow(r.ctx, "SELECT NOT EXISTS (SELECT 1 FROM workout_sets WHERE owner_id=$1 AND workout_id=$2)", r.owner, r.id).Scan(&empty)
	return empty, err
}

// Only unused drafts can be discarded by this endpoint.
func discardEmpty(_ *gin.Context, r request) (any, error) {
	return r.discard(0)
}

func discardActive(c *gin.Context, r request) (any, error) {
	var in struct {
		ExpectedSetCount *int `json:"expectedSetCount"`
	}
	if c.ShouldBindJSON(&in) != nil || in.ExpectedSetCount == nil || *in.ExpectedSetCount < 0 {
		return nil, invalid("Confirm how many sets to discard.")
	}
	return r.discard(*in.ExpectedSetCount)
}

func (r request) discard(expected int) (any, error) {
	// All set writes and finish acquire this same workout lock. Count only
	// after acquiring it so another device's newer set can't be discarded.
	open, err := r.lock()
	if errors.Is(err, pgx.ErrNoRows) {
		return gin.H{"id": r.id}, nil
	}
	if err != nil {
		return nil, err
	}
	if !open {
		return nil, conflict("This workout is finished.")
	}
	tag, err := r.tx.Exec(r.ctx, `DELETE FROM workouts WHERE owner_id=$1 AND id=$2 AND ended_at IS NULL
		AND (SELECT count(*) FROM workout_sets WHERE owner_id=$1 AND workout_id=$2)=$3`, r.owner, r.id, expected)
	if err == nil && tag.RowsAffected() == 0 {
		return nil, conflict("The set count changed. Refresh the workout before discarding it.")
	}
	return gin.H{"id": r.id}, err
}

func addExercise(_ *gin.Context, r request) (any, error) {
	if err := r.lockCatalog(); err != nil {
		return nil, err
	}
	open, err := r.lock()
	if err != nil {
		return nil, err
	}
	if !open {
		return nil, conflict("This workout is finished.")
	}
	var name string
	err = r.tx.QueryRow(r.ctx, "SELECT name FROM exercise_catalog WHERE slug=$1 AND (owner_id IS NULL OR owner_id=$2) AND NOT archived", r.slug, r.owner).Scan(&name)
	if err != nil {
		return nil, err
	}
	_, err = r.tx.Exec(r.ctx, `INSERT INTO workout_exercises(owner_id,workout_id,exercise_slug) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, r.owner, r.id, r.slug)
	return gin.H{"slug": r.slug}, err
}

type setInput struct {
	measurements
	Kind          string
	Note          string
	Effort        json.RawMessage `json:"effort"`
	Revision      int
	TargetID      string `json:"targetId"`
	AddToFinished bool   `json:"addToFinished"`
}

func saveSet(c *gin.Context, r request) (any, error) {
	var in setInput
	id, err := uuid.FromString(c.Param("setId"))
	if err != nil {
		return nil, invalid("Invalid set ID.")
	}
	if c.ShouldBindJSON(&in) != nil || (in.Kind != "normal" && in.Kind != "warmup") || len([]rune(in.Note)) > 1000 || in.Revision < 0 {
		return nil, invalid("Check the set type, note and measurements.")
	}
	if in.AddToFinished && (in.Revision != 0 || in.TargetID != "") {
		return nil, invalid("Add a missed set as a new extra set.")
	}
	// Older clients omit effort on edits. Only an explicit null clears it.
	var effort *string
	if in.Effort != nil && (json.Unmarshal(in.Effort, &effort) != nil || !ValidEffort(effort)) {
		return nil, invalid("Choose Easy, Just right or Hard, or clear the effort rating.")
	}
	open, err := r.lock()
	if err != nil {
		return nil, err
	}
	if open && in.AddToFinished {
		return nil, conflict("This workout is still active.")
	}
	var trackingType string
	var supportsSide bool
	err = r.tx.QueryRow(r.ctx, `SELECT e.tracking_type,e.supports_side FROM workout_exercises x
        JOIN exercise_catalog e ON e.slug=x.exercise_slug
        WHERE x.owner_id=$1 AND x.workout_id=$2 AND x.exercise_slug=$3`, r.owner, r.id, r.slug).Scan(&trackingType, &supportsSide)
	if err != nil {
		return nil, err
	}
	if !in.validFor(trackingType, supportsSide, true) {
		return nil, invalid("Check the measurements for this exercise.")
	}
	args := []any{r.owner, r.id, r.slug, id, in.WeightLb, in.Reps, in.Kind, in.Note, in.DurationSec, in.DistanceM, in.Side, effort}
	editArgs := append(args, in.Effort != nil)
	var revision int
	var same bool
	var oldKind string
	err = r.tx.QueryRow(r.ctx, `SELECT revision,kind,
        (weight_lb IS NOT DISTINCT FROM round($5::numeric,2) AND reps IS NOT DISTINCT FROM $6 AND kind=$7 AND note=$8
        AND duration_sec IS NOT DISTINCT FROM $9 AND distance_m IS NOT DISTINCT FROM round($10::numeric,2) AND side IS NOT DISTINCT FROM $11
        AND (NOT $13::boolean OR effort IS NOT DISTINCT FROM $12))
        FROM workout_sets WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3 AND id=$4`, editArgs...).Scan(&revision, &oldKind, &same)
	if errors.Is(err, pgx.ErrNoRows) {
		if (!open && !in.AddToFinished) || in.Revision != 0 {
			return nil, conflict("Reopen the workout to check this set.")
		}
		tag, err := r.tx.Exec(r.ctx, `INSERT INTO workout_sets(owner_id,workout_id,exercise_slug,id,weight_lb,reps,kind,note,duration_sec,distance_m,side,effort,tracking_type)
            SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13 WHERE NOT EXISTS (
                SELECT 1 FROM deleted_workout_sets WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3 AND id=$4
            )`, append(args, trackingType)...)
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, conflict("This set was deleted. Reload the workout before logging another set.")
		}
		if in.TargetID != "" {
			if err := r.bindTarget(in.TargetID, id, in.Kind); err != nil {
				return nil, err
			}
		}
		return gin.H{"id": id.String(), "revision": 1}, nil
	}
	if err != nil {
		return nil, err
	}
	if in.TargetID != "" {
		if err := r.checkSetTarget(in.TargetID, id, same && in.Kind == "warmup"); err != nil {
			return nil, err
		}
	}
	if !same {
		if revision != in.Revision {
			return nil, conflict("This set changed. Reload it before editing.")
		}
		err = r.tx.QueryRow(r.ctx, `UPDATE workout_sets SET weight_lb=$5,reps=$6,kind=$7,note=$8,duration_sec=$9,distance_m=$10,side=$11,
            effort=CASE WHEN $13::boolean THEN $12 ELSE effort END,revision=revision+1
            WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3 AND id=$4 RETURNING revision`, editArgs...).Scan(&revision)
		if err == nil && oldKind != in.Kind {
			if err = r.releaseWarmupSlots(); err == nil && open && in.Kind == "normal" {
				err = r.restoreWorkingSlot(id, in.Side)
			}
		}
	}
	return gin.H{"id": id.String(), "revision": revision}, err
}

func deleteSet(c *gin.Context, r request) (any, error) {
	id, err := uuid.FromString(c.Param("setId"))
	if err != nil {
		return nil, invalid("Invalid set ID.")
	}
	revision, err := strconv.Atoi(c.Query("revision"))
	if err != nil || revision < 1 {
		return nil, invalid("A saved set revision is required.")
	}
	if _, err := r.lock(); err != nil {
		return nil, err
	}
	var current int
	err = r.tx.QueryRow(r.ctx, `SELECT revision FROM workout_sets
        WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3 AND id=$4`, r.owner, r.id, r.slug, id).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return gin.H{"id": id}, nil
	}
	if err != nil {
		return nil, err
	}
	if current != revision {
		return nil, conflict("This set changed. Refresh the workout before deleting it.")
	}
	_, err = r.tx.Exec(r.ctx, `WITH removed AS (
            DELETE FROM workout_sets WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3 AND id=$4
            RETURNING owner_id,workout_id,exercise_slug,id
        ) INSERT INTO deleted_workout_sets(owner_id,workout_id,exercise_slug,id)
        SELECT owner_id,workout_id,exercise_slug,id FROM removed`, r.owner, r.id, r.slug, id)
	return gin.H{"id": id}, err
}
