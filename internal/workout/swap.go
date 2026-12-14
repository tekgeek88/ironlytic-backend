package workout

import (
	"strconv"

	"github.com/gin-gonic/gin"
)

func swapExercise(c *gin.Context, r request) (any, error) {
	var in struct {
		Replacement, Slot string
		Equipment         []string
	}
	if c.ShouldBindJSON(&in) != nil || in.Replacement == "" || in.Replacement == r.slug {
		return nil, invalid("Choose a different exercise.")
	}
	position, err := strconv.ParseInt(in.Slot, 10, 64)
	if err != nil || position < 1 {
		return nil, invalid("Select a workout exercise.")
	}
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
	// Position survives a swap. It distinguishes a retry from a replacement
	// that was already present elsewhere in the workout.
	var current string
	err = r.tx.QueryRow(r.ctx, `SELECT exercise_slug FROM workout_exercises
        WHERE owner_id=$1 AND workout_id=$2 AND position=$3`, r.owner, r.id, position).Scan(&current)
	if err != nil {
		return nil, err
	}
	result := gin.H{"slug": in.Replacement}
	if current == in.Replacement {
		return result, nil
	}
	if current != r.slug {
		return nil, conflict("This exercise changed. Reopen the workout.")
	}
	var allowed, alreadyAdded, started bool
	err = r.tx.QueryRow(r.ctx, `SELECT EXISTS(
        SELECT FROM exercise_catalog src JOIN exercise_catalog dest ON dest.movement=src.movement
        WHERE src.slug=$3 AND dest.slug=$4 AND NOT dest.archived
            AND (src.owner_id IS NULL OR src.owner_id=$1) AND (dest.owner_id IS NULL OR dest.owner_id=$1)
            AND equipment_matches(dest.equipment_options,$5::text[])),
        EXISTS(SELECT FROM workout_exercises WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$4),
        EXISTS(SELECT FROM workout_sets WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3
            UNION ALL SELECT FROM deleted_workout_sets WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3)`,
		r.owner, r.id, r.slug, in.Replacement, in.Equipment).Scan(&allowed, &alreadyAdded, &started)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, invalid("Choose a substitute that matches the movement and equipment.")
	}
	if alreadyAdded {
		return nil, conflict("That exercise is already in this workout.")
	}
	if started {
		return nil, conflict("Swap before logging the first set of this exercise.")
	}

	_, err = r.tx.Exec(r.ctx, `INSERT INTO workout_exercises(owner_id,workout_id,exercise_slug,position)
        OVERRIDING SYSTEM VALUE VALUES($1,$2,$3,$4)`, r.owner, r.id, in.Replacement, position)
	if err != nil {
		return nil, err
	}
	// A load and its review belong to the original lift. Keep compatible targets and their
	// identities so that the lifter can immediately log the same planned set.
	_, err = r.tx.Exec(r.ctx, `UPDATE workout_targets t SET exercise_slug=e.slug, prescription=
        t.prescription - 'weightLb' - 'reviewed'
        - CASE WHEN e.supports_side THEN ARRAY[]::text[] ELSE ARRAY['side'] END
        - CASE WHEN e.tracking_type IN ('reps','weight_reps') THEN ARRAY['durationSec','distanceM']
               WHEN e.tracking_type='duration' THEN ARRAY['reps','repMin','repMax','distanceM']
               ELSE ARRAY['reps','repMin','repMax'] END
        FROM exercise_catalog e WHERE t.owner_id=$1 AND t.workout_id=$2 AND t.exercise_slug=$3 AND e.slug=$4`,
		r.owner, r.id, r.slug, in.Replacement)
	if err != nil {
		return nil, err
	}
	_, err = r.tx.Exec(r.ctx, `DELETE FROM workout_exercises WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3`, r.owner, r.id, r.slug)
	return result, err
}
