package workout

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid/v5"
	"github.com/jackc/pgx/v5"
)

type routineTarget struct {
	measurements
	Kind string `json:"kind"`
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

const exerciseTargetsJSON = `jsonb_build_object('targets',COALESCE((
	SELECT jsonb_agg(t.prescription || jsonb_build_object('id',t.id,'completedSetId',done.set_id) ORDER BY t.position)
	FROM workout_targets t
	LEFT JOIN workout_target_completions done ON
		(done.owner_id,done.workout_id,done.exercise_slug,done.target_id)=(t.owner_id,t.workout_id,t.exercise_slug,t.id)
	WHERE (t.owner_id,t.workout_id,t.exercise_slug)=(x.owner_id,x.workout_id,x.exercise_slug)
),'[]'::jsonb))`

func listRoutines(_ *gin.Context, r request) (any, error) {
	const sql = `WITH previous AS (
		SELECT rt.position FROM workouts w JOIN routines rt ON (rt.owner_id,rt.id)=(w.owner_id,w.routine_id)
		WHERE w.owner_id=$1 AND w.ended_at IS NOT NULL
		ORDER BY w.ended_at DESC,w.started_at DESC,w.id DESC LIMIT 1
	), mine AS (
		SELECT id,name,position FROM routines WHERE owner_id=$1
	)
	SELECT jsonb_build_object('routines',COALESCE((
		SELECT jsonb_agg(jsonb_build_object('id',rt.id,'name',rt.name,'exercises',COALESCE((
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
	if in.Name == "" || len([]rune(in.Name)) > 120 {
		return nil, invalid("Use a routine name between 1 and 120 characters.")
	}
	inserted, err := r.tx.Exec(r.ctx, `INSERT INTO routines(owner_id,id,name,create_fingerprint)
		VALUES ($1,$2,$3,$4) ON CONFLICT (owner_id,id) DO NOTHING`, r.owner, id, in.Name, fingerprint[:])
	if err != nil {
		return nil, err
	}
	if inserted.RowsAffected() == 0 {
		var same bool
		err := r.tx.QueryRow(r.ctx, "SELECT create_fingerprint=$3 FROM routines WHERE owner_id=$1 AND id=$2", r.owner, id, fingerprint[:]).Scan(&same)
		if err != nil {
			return nil, err
		}
		if !same {
			return nil, conflict("A different routine was already saved with this ID.")
		}
		return gin.H{"id": id}, nil
	}
	if in.SourceWorkoutID != "" {
		err = r.copyPerformedRoutine(id, in.SourceWorkoutID)
	} else {
		err = r.writeRoutineExercises(id, in.Exercises)
	}
	return gin.H{"id": id}, err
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
			if (target.Kind != "normal" && target.Kind != "warmup") || !target.validFor(trackingType, supportsSide, false) {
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

func (r request) copyPerformedRoutine(id uuid.UUID, source string) error {
	// Only measured set values become repeatable targets. Notes and body weight stay with the workout.
	tag, err := r.tx.Exec(r.ctx, `INSERT INTO routine_exercises(owner_id,routine_id,exercise_slug,position,targets)
		SELECT x.owner_id,$2,x.exercise_slug,row_number() OVER (ORDER BY x.position),COALESCE((
			SELECT jsonb_agg(jsonb_strip_nulls(jsonb_build_object('kind',s.kind,'weightLb',s.weight_lb,
				'reps',s.reps,'durationSec',s.duration_sec,'distanceM',s.distance_m,'side',s.side)) ORDER BY s.position)
			FROM workout_sets s WHERE (s.owner_id,s.workout_id,s.exercise_slug)=(x.owner_id,x.workout_id,x.exercise_slug)
		),'[]'::jsonb)
		FROM workout_exercises x JOIN exercise_catalog e ON e.slug=x.exercise_slug
		WHERE x.owner_id=$1 AND x.workout_id=$3 AND (e.owner_id IS NULL OR e.owner_id=x.owner_id)
		ORDER BY x.position`, r.owner, id, source)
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

func (r request) startRoutine(id uuid.UUID, created bool) (any, error) {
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
	_, err := r.tx.Exec(r.ctx, `INSERT INTO workout_exercises(owner_id,workout_id,exercise_slug)
		SELECT owner_id,$2,exercise_slug FROM routine_exercises WHERE owner_id=$1 AND routine_id=$3 ORDER BY position`, r.owner, r.id, id)
	if err != nil {
		return nil, err
	}
	_, err = r.tx.Exec(r.ctx, `INSERT INTO workout_targets(owner_id,workout_id,exercise_slug,position,prescription)
		SELECT rx.owner_id,$2,rx.exercise_slug,t.ord,t.prescription
		FROM routine_exercises rx CROSS JOIN LATERAL jsonb_array_elements(rx.targets) WITH ORDINALITY AS t(prescription,ord)
		WHERE rx.owner_id=$1 AND rx.routine_id=$3`, r.owner, r.id, id)
	return gin.H{"id": r.id}, err
}

// The caller holds the workout lock and has inserted the actual set in this transaction.
func (r request) bindTarget(target string, set uuid.UUID) error {
	if target == "" {
		return nil
	}
	targetID, err := uuid.FromString(target)
	if err != nil {
		return invalid("Invalid planned set ID.")
	}
	tag, err := r.tx.Exec(r.ctx, `INSERT INTO workout_target_completions(owner_id,workout_id,exercise_slug,target_id,set_id)
		SELECT owner_id,workout_id,exercise_slug,id,$5 FROM workout_targets
		WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3 AND id=$4
		ON CONFLICT DO NOTHING`, r.owner, r.id, r.slug, targetID, set)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return conflict("This planned set is unavailable or already completed. Refresh the workout.")
	}
	return nil
}

func (r request) checkSetTarget(target string, set uuid.UUID) error {
	if target == "" {
		return nil
	}
	targetID, err := uuid.FromString(target)
	if err != nil {
		return invalid("Invalid planned set ID.")
	}
	var matches bool
	err = r.tx.QueryRow(r.ctx, `SELECT EXISTS (SELECT 1 FROM workout_target_completions
		WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3 AND target_id=$4 AND set_id=$5)`,
		r.owner, r.id, r.slug, targetID, set).Scan(&matches)
	if err != nil {
		return err
	}
	if !matches {
		return conflict("This recorded set belongs to a different entry. Refresh the workout.")
	}
	return nil
}
