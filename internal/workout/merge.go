package workout

import (
	"strings"

	"github.com/gin-gonic/gin"
)

type exerciseMerge struct {
	SourceSlug      string `json:"sourceSlug"`
	DestinationSlug string `json:"destinationSlug"`
	Workouts        int    `json:"workouts"`
	Routines        int    `json:"routines"`
	Sets            int    `json:"sets"`
	Targets         int    `json:"targets"`
	PreviewToken    string `json:"previewToken"`
	Merged          bool   `json:"merged"`
}

func registerExerciseMerge(route func(string, string, action)) {
	route("POST", "/exercises/:slug/merge/preview", exerciseMergeAction(false))
	route("POST", "/exercises/:slug/merge", exerciseMergeAction(true))
}

func exerciseMergeAction(confirm bool) action {
	return func(c *gin.Context, r request) (any, error) {
		var in struct{ DestinationSlug, PreviewToken string }
		if c.ShouldBindJSON(&in) != nil || strings.TrimSpace(in.DestinationSlug) == "" ||
			strings.ContainsRune(in.DestinationSlug, 0) || in.DestinationSlug == r.slug {
			return nil, invalid("Choose another exercise to merge into.")
		}
		if confirm {
			if in.PreviewToken == "" {
				return nil, invalid("Preview the merge before confirming it.")
			}
			if err := r.lockExerciseMerge(in.DestinationSlug); err != nil {
				return nil, err
			}
		}

		merge, err := r.previewExerciseMerge(in.DestinationSlug)
		if err != nil {
			return merge, err
		}
		if confirm && in.PreviewToken != merge.PreviewToken {
			return nil, conflict("These exercises or their history changed. Preview the merge again.")
		}
		if err = r.mergePreferences(r.slug, in.DestinationSlug, confirm); err != nil || !confirm {
			return merge, err
		}
		var workouts, routines, sets, targets, archived int
		err = r.tx.QueryRow(r.ctx, moveExerciseReferencesSQL, r.owner, r.slug, in.DestinationSlug).
			Scan(&workouts, &routines, &sets, &targets, &archived)
		if err != nil {
			return nil, err
		}
		if workouts != merge.Workouts || routines != merge.Routines || sets != merge.Sets || targets != merge.Targets || archived != 1 {
			return nil, conflict("The merge could not move every record. Preview it again.")
		}
		merge.Merged = true
		return merge, nil
	}
}

// The catalog lock excludes import, preference changes and new exercise
// assignments. Routine deletes/renames and set edits take the parent row
// locks below. Re-read the preview in a fresh snapshot after all waits.
func (r request) lockExerciseMerge(destination string) error {
	if err := r.lockCatalog(); err != nil {
		return err
	}
	if _, err := r.tx.Exec(r.ctx, `SELECT id FROM routines WHERE owner_id=$1 AND id IN
		(SELECT routine_id FROM routine_exercises WHERE owner_id=$1 AND exercise_slug IN ($2,$3))
		ORDER BY id FOR UPDATE`, r.owner, r.slug, destination); err != nil {
		return err
	}
	_, err := r.tx.Exec(r.ctx, `SELECT id FROM workouts WHERE owner_id=$1 AND id IN
		(SELECT workout_id FROM workout_exercises WHERE owner_id=$1 AND exercise_slug IN ($2,$3))
		ORDER BY id FOR UPDATE`, r.owner, r.slug, destination)
	return err
}

// Read the plan in one snapshot. The token binds confirmation to both
// definitions, preferences and ordered references including edit revisions.
// It is an optimistic concurrency check. Every request checks ownership.
const exerciseMergePreviewSQL = `
	WITH wx AS (
		SELECT x.workout_id,x.exercise_slug,w.ended_at IS NULL AS active
		FROM workout_exercises x JOIN workouts w ON (w.owner_id,w.id)=(x.owner_id,x.workout_id)
		WHERE x.owner_id=$1 AND x.exercise_slug IN ($2,$3)
	), rx AS (
		SELECT x.routine_id,x.exercise_slug,r.revision
		FROM routine_exercises x JOIN routines r ON (r.owner_id,r.id)=(x.owner_id,x.routine_id)
		WHERE x.owner_id=$1 AND x.exercise_slug IN ($2,$3)
	), sets AS (
		SELECT workout_id,id,revision FROM workout_sets WHERE owner_id=$1 AND exercise_slug=$2
	), targets AS (
		SELECT workout_id,id FROM workout_targets WHERE owner_id=$1 AND exercise_slug=$2
	)
	SELECT src.archived OR dst.archived OR src.merged_into IS NOT NULL OR dst.merged_into IS NOT NULL,
		src.tracking_type=dst.tracking_type AND src.supports_side=dst.supports_side,
		src.load_label,dst.load_label,
		EXISTS(SELECT FROM wx WHERE active),
		EXISTS(SELECT FROM wx GROUP BY workout_id HAVING count(*)>1),
		EXISTS(SELECT FROM rx GROUP BY routine_id HAVING count(*)>1),
		(SELECT count(*) FROM wx WHERE exercise_slug=$2),
		(SELECT count(*) FROM rx WHERE exercise_slug=$2),
		(SELECT count(*) FROM sets), (SELECT count(*) FROM targets),
		encode(sha256(convert_to(jsonb_build_array(src,dst,
			(SELECT jsonb_agg(p ORDER BY exercise_slug) FROM exercise_preferences p
			 WHERE p.owner_id=$1 AND p.exercise_slug IN ($2,$3)),
			(SELECT jsonb_agg(ch ORDER BY exercise_slug) FROM training_exercise_choices ch
			 WHERE ch.owner_id=$1 AND ch.exercise_slug IN ($2,$3)),
			(SELECT jsonb_agg(wx ORDER BY workout_id,exercise_slug) FROM wx),
			(SELECT jsonb_agg(rx ORDER BY routine_id,exercise_slug) FROM rx),
			(SELECT jsonb_agg(sets ORDER BY workout_id,id) FROM sets),
			(SELECT jsonb_agg(targets ORDER BY workout_id,id) FROM targets)
		)::text,'UTF8')),'hex')
	FROM exercise_catalog src CROSS JOIN exercise_catalog dst
	WHERE src.owner_id=$1 AND src.slug=$2 AND dst.slug=$3 AND (dst.owner_id IS NULL OR dst.owner_id=$1)`

func (r request) previewExerciseMerge(destination string) (exerciseMerge, error) {
	merge := exerciseMerge{SourceSlug: r.slug, DestinationSlug: destination}
	var archived, compatible, active, sameWorkout, sameRoutine bool
	var sourceLabel, destinationLabel string
	err := r.tx.QueryRow(r.ctx, exerciseMergePreviewSQL, r.owner, r.slug, destination).Scan(
		&archived, &compatible, &sourceLabel, &destinationLabel, &active, &sameWorkout, &sameRoutine,
		&merge.Workouts, &merge.Routines, &merge.Sets, &merge.Targets, &merge.PreviewToken)
	if err != nil {
		return merge, err
	}
	switch {
	case archived:
		return merge, conflict("Choose two active exercises to merge.")
	case !compatible || !sameLoadLabel(sourceLabel, destinationLabel):
		return merge, conflict("Choose exercises with the same tracking type, weight label and side settings.")
	case active:
		return merge, conflict("Finish or discard the active workout using these exercises before merging.")
	case sameWorkout:
		return merge, conflict("A workout already includes both exercises. Their histories cannot be merged.")
	case sameRoutine:
		return merge, conflict("A routine already includes both exercises. Edit the routine before merging.")
	}
	return merge, nil
}

func sameLoadLabel(a, b string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " "))
}

// Update every key in one statement so immediate foreign keys see the
// complete move. Positions, set identities,
// completions, timer records and deletion markers all follow the exercise.
const moveExerciseReferencesSQL = `
	WITH rx AS (
		UPDATE routine_exercises SET exercise_slug=$3 WHERE owner_id=$1 AND exercise_slug=$2 RETURNING routine_id
	), revised AS (
		UPDATE routines SET revision=revision+1,last_update_id=NULL
		WHERE owner_id=$1 AND id IN (SELECT routine_id FROM rx) RETURNING id
	), wx AS (
		UPDATE workout_exercises SET exercise_slug=$3 WHERE owner_id=$1 AND exercise_slug=$2 RETURNING workout_id
	), sets AS (
		UPDATE workout_sets SET exercise_slug=$3 WHERE owner_id=$1 AND exercise_slug=$2 RETURNING id
	), targets AS (
		UPDATE workout_targets SET exercise_slug=$3 WHERE owner_id=$1 AND exercise_slug=$2 RETURNING id
	), completions AS (
		UPDATE workout_target_completions SET exercise_slug=$3 WHERE owner_id=$1 AND exercise_slug=$2
	), timers AS (
		UPDATE workout_set_timers SET exercise_slug=$3 WHERE owner_id=$1 AND exercise_slug=$2
	), tombstones AS (
		UPDATE deleted_workout_sets SET exercise_slug=$3 WHERE owner_id=$1 AND exercise_slug=$2
	),
	-- A conflict must never silently turn an exclusion into a preference.
	moved_choice AS (
		DELETE FROM training_exercise_choices WHERE owner_id=$1 AND exercise_slug=$2 RETURNING owner_id,avoid
	), merged_choice AS (
		INSERT INTO training_exercise_choices(owner_id,exercise_slug,avoid)
		SELECT owner_id,$3,avoid FROM moved_choice
		ON CONFLICT (owner_id,exercise_slug) DO UPDATE SET avoid=training_exercise_choices.avoid OR excluded.avoid
	), archived AS (
		UPDATE exercise_catalog SET archived=true,merged_into=$3
		WHERE owner_id=$1 AND slug=$2 AND NOT archived AND merged_into IS NULL RETURNING slug
	)
	SELECT (SELECT count(*) FROM wx),(SELECT count(*) FROM revised),
		(SELECT count(*) FROM sets),(SELECT count(*) FROM targets),(SELECT count(*) FROM archived)`
