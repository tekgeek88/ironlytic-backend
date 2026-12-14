package workout

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type routineTarget struct {
	measurements
	// Set only on a workout snapshot. Do not compare last session against a
	// newly accepted rep target as though the lifter had already missed it.
	Reviewed bool   `json:"reviewed,omitempty"`
	Kind     string `json:"kind"`
	RestSec  *int   `json:"restSec,omitempty"`
}

type routineExercise struct {
	Slug    string          `json:"slug"`
	Targets []routineTarget `json:"targets"`
}

type routineInput struct {
	Name            string            `json:"name"`
	SourceWorkoutID string            `json:"sourceWorkoutId"`
	Exercises       []routineExercise `json:"exercises"`
}

// Older clients could link warm-ups to working targets. Show those targets
// as pending immediately, even before the next write repairs the old link.
const exerciseTargetsJSON = `jsonb_build_object('targets',COALESCE((
	SELECT jsonb_agg(t.prescription || jsonb_build_object('id',t.id,'completedSetId',done.set_id) ORDER BY t.position)
	FROM workout_targets t
	LEFT JOIN workout_target_completions done ON
		(done.owner_id,done.workout_id,done.exercise_slug,done.target_id)=(t.owner_id,t.workout_id,t.exercise_slug,t.id)
		AND NOT (t.prescription->>'kind'='normal' AND EXISTS (
			SELECT 1 FROM workout_sets s WHERE (s.owner_id,s.workout_id,s.exercise_slug,s.id)=
				(done.owner_id,done.workout_id,done.exercise_slug,done.set_id) AND s.kind='warmup'))
	WHERE (t.owner_id,t.workout_id,t.exercise_slug)=(x.owner_id,x.workout_id,x.exercise_slug)
),'[]'::jsonb))`

func listRoutines(_ *gin.Context, r request) (any, error) {
	const sql = `WITH previous AS (
		SELECT rt.position FROM workouts w JOIN routines rt ON (rt.owner_id,rt.id)=(w.owner_id,w.routine_id)
		WHERE w.owner_id=$1 AND w.ended_at IS NOT NULL
		ORDER BY w.ended_at DESC,w.started_at DESC,w.id DESC LIMIT 1
	), mine AS (
		SELECT id,name,position,revision FROM routines WHERE owner_id=$1
	)
	SELECT jsonb_build_object('routines',COALESCE((
		SELECT jsonb_agg(jsonb_build_object('id',rt.id,'name',rt.name,'revision',rt.revision,'exercises',COALESCE((
			SELECT jsonb_agg(jsonb_build_object('slug',e.slug,'name',e.name,'trackingType',e.tracking_type,
				'loadLabel',e.load_label,'supportsSide',e.supports_side,'archived',e.archived,'targets',rx.targets) ORDER BY rx.position)
			FROM routine_exercises rx JOIN exercise_catalog e ON e.slug=rx.exercise_slug
			WHERE rx.owner_id=$1 AND rx.routine_id=rt.id AND (e.owner_id IS NULL OR e.owner_id=rx.owner_id)
		),'[]'::jsonb)) ORDER BY rt.position) FROM mine rt
	),'[]'::jsonb),'nextRoutineId',(
		SELECT id FROM mine ORDER BY (position <= COALESCE((SELECT position FROM previous),0)),position LIMIT 1
	))`
	var payload json.RawMessage
	err := r.tx.QueryRow(r.ctx, sql, r.owner).Scan(&payload)
	return payload, err
}

func createRoutine(c *gin.Context, r request) (any, error) {
	id, err := uuid.FromString(c.Param("routineId"))
	if err != nil {
		return nil, invalid("Invalid routine ID.")
	}
	var in routineInput
	if c.ShouldBindJSON(&in) != nil {
		return nil, invalid("Enter a routine name and exercises.")
	}
	in.Name = strings.TrimSpace(in.Name)
	// Compare retries to the submitted intent, even when the source workout has since been corrected.
	intent, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	fingerprint := sha256.Sum256(intent)
	// Serialize assignments with exercise merges before locking any workouts.
	if err = r.lockCatalog(); err != nil {
		return nil, err
	}
	if in.SourceWorkoutID != "" {
		source, err := uuid.FromString(in.SourceWorkoutID)
		if err != nil || len(in.Exercises) != 0 {
			return nil, invalid("Choose a finished workout or provide exercises.")
		}
		var title string
		err = r.tx.QueryRow(r.ctx, "SELECT title FROM workouts WHERE owner_id=$1 AND id=$2 AND ended_at IS NOT NULL FOR UPDATE", r.owner, source).Scan(&title)
		if err != nil {
			return nil, err
		}
		if in.Name == "" {
			in.Name = title
		}
	} else if len(in.Exercises) == 0 || len(in.Exercises) > 100 {
		return nil, invalid("Choose between one and 100 exercises.")
	}
	if err = validateRoutineName(in.Name); err != nil {
		return nil, err
	}
	inserted, err := r.insertRoutine(id, in.Name, fingerprint)
	if err != nil || !inserted {
		return gin.H{"id": id}, err
	}
	if in.SourceWorkoutID != "" {
		err = r.copyPerformedRoutine(id, in.SourceWorkoutID, false)
	} else {
		err = r.writeRoutineExercises(id, in.Exercises)
	}
	return gin.H{"id": id}, err
}

// A matching retry acknowledges the original creation without replacing later edits.
func (r request) insertRoutine(id uuid.UUID, name string, fingerprint [sha256.Size]byte) (bool, error) {
	inserted, err := r.tx.Exec(r.ctx, `INSERT INTO routines(owner_id,id,name,create_fingerprint)
		VALUES ($1,$2,$3,$4) ON CONFLICT (owner_id,id) DO NOTHING`, r.owner, id, name, fingerprint[:])
	if err != nil {
		return false, routineNameError(err)
	}
	if inserted.RowsAffected() == 1 {
		return true, nil
	}
	var same bool
	err = r.tx.QueryRow(r.ctx, "SELECT create_fingerprint=$3 FROM routines WHERE owner_id=$1 AND id=$2 FOR UPDATE", r.owner, id, fingerprint[:]).Scan(&same)
	if err == nil && !same {
		return false, conflict("A different routine was already saved with this ID.")
	}
	return false, err
}

func (r request) writeRoutineExercises(id uuid.UUID, exercises []routineExercise) error {
	seen := make(map[string]bool)
	for i, exercise := range exercises {
		if seen[exercise.Slug] || len(exercise.Targets) > 100 {
			return invalid("Choose each exercise once, with up to 100 planned sets.")
		}
		seen[exercise.Slug] = true
		var trackingType string
		var supportsSide bool
		err := r.tx.QueryRow(r.ctx, `SELECT tracking_type,supports_side FROM exercise_catalog
			WHERE slug=$1 AND (owner_id IS NULL OR owner_id=$2) AND NOT archived`, exercise.Slug, r.owner).Scan(&trackingType, &supportsSide)
		if err != nil {
			return err
		}
		if exercise.Targets == nil {
			exercise.Targets = []routineTarget{}
		}
		for j := range exercise.Targets {
			target := &exercise.Targets[j]
			if target.Kind == "" {
				target.Kind = "normal"
			}
			if target.RestSec != nil && (*target.RestSec < 0 || *target.RestSec > 3600) {
				return invalid("Use a rest time between 0 and 3600 seconds.")
			}
			if target.Reviewed || (target.Kind != "normal" && target.Kind != "warmup") || !target.validFor(trackingType, supportsSide, false) {
				return invalid("Check the planned measurements and set type for this exercise.")
			}
		}
		targets, err := json.Marshal(exercise.Targets)
		if err != nil {
			return err
		}
		if _, err = r.tx.Exec(r.ctx, `INSERT INTO routine_exercises(owner_id,routine_id,exercise_slug,position,targets)
			VALUES($1,$2,$3,$4,$5::jsonb)`, r.owner, id, exercise.Slug, i+1, targets); err != nil {
			return err
		}
	}
	return r.checkRoutineAvailable(id)
}

func (r request) copyPerformedRoutine(id uuid.UUID, source string, keepRanges bool) error {
	// Template updates retain a prescribed rep range when the logged reps met it.
	tag, err := r.tx.Exec(r.ctx, `INSERT INTO routine_exercises(owner_id,routine_id,exercise_slug,position,targets)
		SELECT x.owner_id,$2,x.exercise_slug,row_number() OVER (ORDER BY x.position),COALESCE((
			SELECT jsonb_agg(jsonb_strip_nulls(jsonb_build_object('kind',s.kind,'weightLb',s.weight_lb,
				'durationSec',s.duration_sec,'distanceM',s.distance_m,'side',s.side,'restSec',t.prescription->'restSec'
			) || CASE WHEN $4 AND s.reps BETWEEN (t.prescription->>'repMin')::int AND (t.prescription->>'repMax')::int
				THEN jsonb_build_object('repMin',t.prescription->'repMin','repMax',t.prescription->'repMax')
				ELSE jsonb_build_object('reps',s.reps) END) ORDER BY s.position)
			FROM workout_sets s
			LEFT JOIN workout_target_completions d ON (d.owner_id,d.workout_id,d.exercise_slug,d.set_id)=(s.owner_id,s.workout_id,s.exercise_slug,s.id)
			LEFT JOIN workout_targets t ON (t.owner_id,t.workout_id,t.exercise_slug,t.id)=(d.owner_id,d.workout_id,d.exercise_slug,d.target_id)
			WHERE (s.owner_id,s.workout_id,s.exercise_slug)=(x.owner_id,x.workout_id,x.exercise_slug)
		),'[]'::jsonb)
		FROM workout_exercises x JOIN exercise_catalog e ON e.slug=x.exercise_slug
		WHERE x.owner_id=$1 AND x.workout_id=$3 AND (e.owner_id IS NULL OR e.owner_id=x.owner_id)
		ORDER BY x.position`, r.owner, id, source, keepRanges)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return invalid("Choose a workout that includes an exercise.")
	}
	return r.checkRoutineAvailable(id)
}

func (r request) checkRoutineAvailable(id uuid.UUID) error {
	// Personal definitions can be archived concurrently; take a share lock before snapshotting.
	// Shared definitions are read-only for the app role, so row locking uses only owner rows.
	rows, err := r.tx.Query(r.ctx, `SELECT e.archived FROM routine_exercises rx JOIN exercise_catalog e ON e.slug=rx.exercise_slug
		WHERE rx.owner_id=$1 AND rx.routine_id=$2 AND e.owner_id=rx.owner_id
		ORDER BY e.slug FOR SHARE OF e`, r.owner, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var archived bool
		if err = rows.Scan(&archived); err != nil {
			return err
		}
		if archived {
			return conflict("This routine includes an archived exercise. Restore it in Profile to use the routine.")
		}
	}
	return rows.Err()
}

func (r request) startRoutine(id uuid.UUID, created bool, startedAt time.Time, selections []recommendationSelection) (any, error) {
	if !created {
		var same bool
		err := r.tx.QueryRow(r.ctx, "SELECT routine_id IS NOT DISTINCT FROM $3 FROM workouts WHERE owner_id=$1 AND id=$2", r.owner, r.id, id).Scan(&same)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, conflict("Finish or discard your active workout before starting a routine.")
		}
		if err != nil {
			return nil, err
		}
		if !same {
			return nil, conflict("A different workout already uses this ID.")
		}
		return gin.H{"id": r.id}, nil
	}
	if err := r.checkRoutineAvailable(id); err != nil {
		return nil, err
	}
	// Only the initial insert accepts adjustments. A retried start must never
	// recalculate or overwrite targets after logging has begun.
	var adjusted map[string][]routineTarget
	if len(selections) > 0 {
		options, err := r.recommendations(id, startedAt)
		if err != nil {
			return nil, err
		}
		adjusted, err = selectedTargets(options, selections)
		if err != nil {
			return nil, err
		}
	}
	_, err := r.tx.Exec(r.ctx, `INSERT INTO workout_exercises(owner_id,workout_id,exercise_slug)
		SELECT owner_id,$2,exercise_slug FROM routine_exercises WHERE owner_id=$1 AND routine_id=$3 ORDER BY position`, r.owner, r.id, id)
	if err != nil {
		return nil, err
	}
	_, err = r.tx.Exec(r.ctx, `INSERT INTO workout_targets(owner_id,workout_id,exercise_slug,position,prescription)
		SELECT rx.owner_id,$2,rx.exercise_slug,t.ord,t.prescription
		FROM routine_exercises rx CROSS JOIN LATERAL jsonb_array_elements(COALESCE($4::jsonb->rx.exercise_slug,rx.targets)) WITH ORDINALITY AS t(prescription,ord)
		WHERE rx.owner_id=$1 AND rx.routine_id=$3`, r.owner, r.id, id, adjusted)
	return gin.H{"id": r.id}, err
}

// A changed set is still recorded, but a warm-up can't take the place
// of a working target. Only clear links for the current workout and lift.
func (r request) releaseWarmupSlots() error {
	_, err := r.tx.Exec(r.ctx, `DELETE FROM workout_target_completions d
		USING workout_sets s, workout_targets t
		WHERE (d.owner_id,d.workout_id,d.exercise_slug)=($1,$2,$3)
			AND (s.owner_id,s.workout_id,s.exercise_slug,s.id)=(d.owner_id,d.workout_id,d.exercise_slug,d.set_id)
			AND (t.owner_id,t.workout_id,t.exercise_slug,t.id)=(d.owner_id,d.workout_id,d.exercise_slug,d.target_id)
			AND s.kind='warmup' AND t.prescription->>'kind'='normal'`, r.owner, r.id, r.slug)
	return err
}

// When an extra warm-up is corrected back to normal, use the first pending
// working target on this side, without overwriting an existing completion.
func (r request) restoreWorkingSlot(set uuid.UUID, side *string) error {
	_, err := r.tx.Exec(r.ctx, `INSERT INTO workout_target_completions(owner_id,workout_id,exercise_slug,target_id,set_id)
		SELECT t.owner_id,t.workout_id,t.exercise_slug,t.id,$4 FROM workout_targets t
		WHERE (t.owner_id,t.workout_id,t.exercise_slug)=($1,$2,$3)
			AND t.prescription->>'kind'='normal' AND t.prescription->>'side' IS NOT DISTINCT FROM $5
			AND NOT EXISTS (SELECT 1 FROM workout_target_completions d
				WHERE (d.owner_id,d.workout_id,d.exercise_slug,d.target_id)=(t.owner_id,t.workout_id,t.exercise_slug,t.id))
		ORDER BY t.position LIMIT 1 ON CONFLICT DO NOTHING`, r.owner, r.id, r.slug, set, side)
	return err
}

// The caller holds the workout lock and has inserted the actual set in this transaction.
func (r request) bindTarget(target string, set uuid.UUID, kind string) error {
	targetID, err := uuid.FromString(target)
	if err != nil {
		return invalid("Invalid planned set ID.")
	}
	if kind == "warmup" {
		// Cached clients may send the original working target after switching
		// the entry to warm-up. Validate the target but leave it open.
		var working bool
		err = r.tx.QueryRow(r.ctx, `SELECT prescription->>'kind'='normal' FROM workout_targets
			WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3 AND id=$4`, r.owner, r.id, r.slug, targetID).Scan(&working)
		if err != nil || working {
			return err
		}
	}
	// Repair old mismatches only on a conflict. The usual working set
	// still needs a single insert and never replaces another working set.
	tag, err := r.tx.Exec(r.ctx, `INSERT INTO workout_target_completions AS d(owner_id,workout_id,exercise_slug,target_id,set_id)
		SELECT owner_id,workout_id,exercise_slug,id,$5 FROM workout_targets
		WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3 AND id=$4
		ON CONFLICT (owner_id,workout_id,exercise_slug,target_id) DO UPDATE SET set_id=EXCLUDED.set_id
		WHERE EXISTS (SELECT FROM workout_sets s, workout_targets t
			WHERE (s.owner_id,s.workout_id,s.exercise_slug,s.id)=(d.owner_id,d.workout_id,d.exercise_slug,d.set_id)
				AND (t.owner_id,t.workout_id,t.exercise_slug,t.id)=(d.owner_id,d.workout_id,d.exercise_slug,d.target_id)
				AND s.kind='warmup' AND t.prescription->>'kind'='normal')`, r.owner, r.id, r.slug, targetID, set)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return conflict("This planned set is unavailable or already completed. Refresh the workout.")
	}
	return nil
}

func (r request) checkSetTarget(target string, set uuid.UUID, retryWarmup bool) error {
	targetID, err := uuid.FromString(target)
	if err != nil {
		return invalid("Invalid planned set ID.")
	}
	var matches bool
	err = r.tx.QueryRow(r.ctx, `SELECT EXISTS (SELECT 1 FROM workout_targets t
		LEFT JOIN workout_target_completions d ON (d.owner_id,d.workout_id,d.exercise_slug,d.set_id)=($1,$2,$3,$5)
		WHERE (t.owner_id,t.workout_id,t.exercise_slug,t.id)=($1,$2,$3,$4)
			AND (d.target_id=t.id OR ($6 AND d.target_id IS NULL AND t.prescription->>'kind'='normal')))`,
		r.owner, r.id, r.slug, targetID, set, retryWarmup).Scan(&matches)
	if err != nil {
		return err
	}
	if !matches {
		return conflict("This recorded set belongs to a different entry. Refresh the workout.")
	}
	return nil
}

func updateRoutine(c *gin.Context, r request) (any, error) {
	id, err := uuid.FromString(c.Param("routineId"))
	var in struct {
		SourceWorkoutID, UpdateID uuid.UUID
		Revision                  int
	}
	if err != nil || c.ShouldBindJSON(&in) != nil || in.UpdateID == uuid.Nil || in.SourceWorkoutID == uuid.Nil || in.Revision < 1 {
		return nil, invalid("Select a finished workout and the routine to update.")
	}
	if err = r.lockCatalog(); err != nil {
		return nil, err
	}
	var revision int
	var retried bool
	err = r.tx.QueryRow(r.ctx, `SELECT rt.revision,rt.last_update_id IS NOT DISTINCT FROM $4
        FROM routines rt JOIN workouts w ON (w.owner_id,w.routine_id)=(rt.owner_id,rt.id)
        WHERE rt.owner_id=$1 AND rt.id=$2 AND w.id=$3 AND w.ended_at IS NOT NULL FOR UPDATE OF rt,w`,
		r.owner, id, in.SourceWorkoutID, in.UpdateID).Scan(&revision, &retried)
	if err != nil {
		return nil, err
	}
	if retried {
		return gin.H{"id": id}, nil
	}
	if revision != in.Revision {
		return nil, conflict("This routine changed. Reload the workout before updating it.")
	}
	if _, err = r.tx.Exec(r.ctx, "DELETE FROM routine_exercises WHERE owner_id=$1 AND routine_id=$2", r.owner, id); err != nil {
		return nil, err
	}
	if err = r.copyPerformedRoutine(id, in.SourceWorkoutID.String(), true); err != nil {
		return nil, err
	}
	_, err = r.tx.Exec(r.ctx, "UPDATE routines SET revision=revision+1,last_update_id=$3 WHERE owner_id=$1 AND id=$2", r.owner, id, in.UpdateID)
	return gin.H{"id": id}, err
}

func editRoutinePlan(c *gin.Context, r request) (any, error) {
	id, err := uuid.FromString(c.Param("routineId"))
	var in struct {
		Name      string
		Revision  int
		Exercises []routineExercise
	}
	if err != nil || c.ShouldBindJSON(&in) != nil || in.Revision < 1 {
		return nil, invalid("Select a saved routine to edit.")
	}
	in.Name = strings.TrimSpace(in.Name)
	if err := validateRoutineName(in.Name); err != nil {
		return nil, err
	}
	if len(in.Exercises) == 0 || len(in.Exercises) > 100 {
		return nil, invalid("Choose between one and 100 exercises.")
	}
	// An identical retry after a lost response succeeds without rewriting the plan.
	intent, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	updateID := uuid.NewV5(id, string(intent))
	if err = r.lockCatalog(); err != nil {
		return nil, err
	}
	var revision int
	var retried bool
	err = r.tx.QueryRow(r.ctx, `SELECT revision,last_update_id IS NOT DISTINCT FROM $3
		FROM routines WHERE owner_id=$1 AND id=$2 FOR UPDATE`, r.owner, id, updateID).Scan(&revision, &retried)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, problem{404, "not_found", "This routine could not be found."}
	}
	if err != nil {
		return nil, err
	}
	if retried {
		return gin.H{"id": id, "revision": revision}, nil
	}
	if revision != in.Revision {
		return nil, conflict("This routine changed. Close the editor and reopen it to load the latest plan.")
	}
	_, err = r.tx.Exec(r.ctx, `UPDATE routines SET name=$3,revision=revision+1,last_update_id=$4
		WHERE owner_id=$1 AND id=$2`, r.owner, id, in.Name, updateID)
	if err != nil {
		return nil, routineNameError(err)
	}
	if _, err = r.tx.Exec(r.ctx, "DELETE FROM routine_exercises WHERE owner_id=$1 AND routine_id=$2", r.owner, id); err != nil {
		return nil, err
	}
	return gin.H{"id": id, "revision": revision + 1}, r.writeRoutineExercises(id, in.Exercises)
}

func validateRoutineName(name string) error {
	if name == "" || len([]rune(name)) > 120 {
		return invalid("Use a routine name between 1 and 120 characters.")
	}
	return nil
}

func routineNameError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.ConstraintName == "routines_owner_name" {
		return conflict("You already have a routine with that name. Choose another name.")
	}
	return err
}

func renameRoutine(c *gin.Context, r request) (any, error) {
	id, err := uuid.FromString(c.Param("routineId"))
	var in struct{ Name, PreviousName string }
	if err != nil || c.ShouldBindJSON(&in) != nil || in.PreviousName == "" {
		return nil, invalid("Select a routine and enter its new name.")
	}
	in.Name = strings.TrimSpace(in.Name)
	if err := validateRoutineName(in.Name); err != nil {
		return nil, err
	}
	var current string
	err = r.tx.QueryRow(r.ctx, "SELECT name FROM routines WHERE owner_id=$1 AND id=$2 FOR UPDATE", r.owner, id).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, problem{404, "not_found", "This routine could not be found."}
	}
	if err != nil {
		return nil, err
	}
	if current == in.Name {
		return gin.H{"id": id}, nil
	}
	if current != in.PreviousName {
		return nil, conflict("This routine was renamed. Reload Routines to see its current name.")
	}
	_, err = r.tx.Exec(r.ctx, "UPDATE routines SET name=$3,revision=revision+1,last_update_id=NULL WHERE owner_id=$1 AND id=$2", r.owner, id, in.Name)
	return gin.H{"id": id}, routineNameError(err)
}

func deleteRoutine(c *gin.Context, r request) (any, error) {
	id, err := uuid.FromString(c.Param("routineId"))
	if err != nil {
		return nil, invalid("Invalid routine ID.")
	}
	_, err = r.tx.Exec(r.ctx, "DELETE FROM routines WHERE owner_id=$1 AND id=$2", r.owner, id)
	return gin.H{"id": id}, err
}
