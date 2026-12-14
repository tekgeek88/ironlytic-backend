package workout

import (
	"encoding/json"

	"github.com/gin-gonic/gin"
)

// Match each planned slot with its most recent prior session for this lift.
// The scalar subquery is correlated with the authenticated workout (cur) and
// exercise (x). Number skipped slots too so later results cannot move up.
const comparisonSQL = `(WITH previous AS (
		SELECT w.id,w.local_day FROM workouts w
		WHERE w.owner_id=$1 AND w.id<>$2 AND w.ended_at<=cur.started_at
			AND EXISTS (SELECT 1 FROM workout_sets s
				WHERE (s.owner_id,s.workout_id,s.exercise_slug)=(w.owner_id,w.id,x.exercise_slug))
		ORDER BY w.started_at DESC,w.id DESC LIMIT 1
	), working_weights AS (
		-- Match Statistics independently of the prescribed slots. A warm-up-only
		-- visit or a shorter new routine must not hide the last working maximum.
		SELECT DISTINCT ON (s.side) s.side,s.weight_lb,w.id,w.local_day
		FROM workouts w JOIN workout_sets s ON (s.owner_id,s.workout_id)=(w.owner_id,w.id)
		WHERE w.owner_id=$1 AND w.id<>$2 AND w.ended_at<=cur.started_at
			AND s.exercise_slug=x.exercise_slug AND s.kind='normal' AND s.weight_lb IS NOT NULL
		ORDER BY s.side,w.started_at DESC,w.id DESC,s.weight_lb DESC
	), slots AS (
		SELECT t.workout_id,t.id AS target_id,d.set_id,
			t.prescription->>'kind' AS kind,t.prescription->>'side' AS side,
			0 AS extra,t.position
		FROM workout_targets t LEFT JOIN workout_target_completions d
			ON (d.owner_id,d.workout_id,d.exercise_slug,d.target_id)=(t.owner_id,t.workout_id,t.exercise_slug,t.id)
		WHERE t.owner_id=$1 AND t.exercise_slug=x.exercise_slug AND (t.workout_id=$2 OR t.workout_id=(SELECT id FROM previous))
		UNION ALL
		-- Ad hoc sets follow any prescribed slots, just as in workout detail.
		SELECT s.workout_id,NULL,s.id,s.kind,s.side,1,s.position
		FROM workout_sets s JOIN previous p ON p.id=s.workout_id
		WHERE s.owner_id=$1 AND s.exercise_slug=x.exercise_slug AND NOT EXISTS (
			SELECT 1 FROM workout_target_completions d
			WHERE (d.owner_id,d.workout_id,d.exercise_slug,d.set_id)=(s.owner_id,s.workout_id,s.exercise_slug,s.id))
	), numbered AS (
		SELECT *,row_number() OVER (PARTITION BY workout_id,kind,side ORDER BY extra,position) AS ordinal
		FROM slots
	)
	SELECT jsonb_build_object('workoutId',p.id,'day',p.local_day,
		'lastWorkingWeightLbBySide',COALESCE((
			SELECT jsonb_object_agg(COALESCE(side,'unspecified'),weight_lb) FROM working_weights
		),'{}'::jsonb),
		-- A side's working session can predate the last visit. Preserve the
		-- actual sets in log order, but don't let extras stand in for skipped
		-- or reclassified working slots when deciding if the session is complete.
		'lastWorkingSessionBySide',COALESCE((
			SELECT jsonb_object_agg(COALESCE(w.side,'unspecified'),jsonb_build_object(
				'day',w.local_day,
				'complete',NOT EXISTS (
					SELECT 1 FROM workout_targets t
					LEFT JOIN workout_target_completions d
						ON (d.owner_id,d.workout_id,d.exercise_slug,d.target_id)=(t.owner_id,t.workout_id,t.exercise_slug,t.id)
					LEFT JOIN workout_sets s
						ON (s.owner_id,s.workout_id,s.exercise_slug,s.id)=(d.owner_id,d.workout_id,d.exercise_slug,d.set_id)
					WHERE (t.owner_id,t.workout_id,t.exercise_slug)=($1,w.id,x.exercise_slug)
						AND t.prescription->>'kind'='normal' AND t.prescription->>'side' IS NOT DISTINCT FROM w.side
						AND (s.kind IS DISTINCT FROM 'normal' OR s.side IS DISTINCT FROM w.side)
				),
				'sets',(
					SELECT jsonb_agg(jsonb_strip_nulls(jsonb_build_object(
						'weightLb',s.weight_lb,'reps',s.reps,'side',s.side,'effort',s.effort)) ORDER BY s.position)
					FROM workout_sets s WHERE (s.owner_id,s.workout_id,s.exercise_slug)=($1,w.id,x.exercise_slug)
						AND s.kind='normal' AND s.side IS NOT DISTINCT FROM w.side
				)
			)) FROM working_weights w
		),'{}'::jsonb),
		'byTargetId',COALESCE((
		SELECT jsonb_object_agg(cur.target_id,jsonb_strip_nulls(jsonb_build_object(
			'weightLb',s.weight_lb,'reps',s.reps,'durationSec',s.duration_sec,'distanceM',s.distance_m,'side',s.side,'effort',s.effort)))
		FROM numbered cur JOIN numbered prior ON prior.workout_id=p.id
			AND prior.kind=cur.kind AND prior.side IS NOT DISTINCT FROM cur.side AND prior.ordinal=cur.ordinal
		JOIN workout_sets s ON (s.owner_id,s.workout_id,s.exercise_slug,s.id)=($1,prior.workout_id,x.exercise_slug,prior.set_id)
		WHERE cur.workout_id=$2 AND s.kind=cur.kind AND s.side IS NOT DISTINCT FROM cur.side
	),'{}'::jsonb)) FROM (SELECT 1) anchor LEFT JOIN previous p ON true)`

func previousSets(_ *gin.Context, r request) (any, error) {
	const sql = "SELECT " + comparisonSQL + `
		FROM workouts cur JOIN workout_exercises x ON (x.owner_id,x.workout_id)=(cur.owner_id,cur.id)
		WHERE cur.owner_id=$1 AND cur.id=$2 AND x.exercise_slug=$3`
	var data json.RawMessage
	err := r.tx.QueryRow(r.ctx, sql, r.owner, r.id, r.slug).Scan(&data)
	return data, err
}

// Keep history separate from workout detail. A set refresh need not repeat
// the history query, and temporary history failures must never block logging.
func workoutPreviousSets(_ *gin.Context, r request) (any, error) {
	const sql = `SELECT COALESCE((
		SELECT jsonb_object_agg(x.exercise_slug, ` + comparisonSQL + `)
		FROM workout_exercises x
		WHERE (x.owner_id,x.workout_id)=(cur.owner_id,cur.id)
			AND EXISTS (SELECT 1 FROM workout_targets t
				WHERE (t.owner_id,t.workout_id,t.exercise_slug)=(x.owner_id,x.workout_id,x.exercise_slug))
	), '{}'::jsonb) FROM workouts cur WHERE cur.owner_id=$1 AND cur.id=$2`
	var data json.RawMessage
	err := r.tx.QueryRow(r.ctx, sql, r.owner, r.id).Scan(&data)
	return data, err
}
