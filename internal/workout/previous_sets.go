package workout

import (
	"encoding/json"

	"github.com/gin-gonic/gin"
)

// Reuse the same last two working visits for in-workout history and pre-start
// suggestions. The caller supplies cur.id (NULL before start), cur.started_at
// and x.exercise_slug. No private notes are included.
const workingVisitsSQL = `visits AS (
		-- Rank whole visits separately for each kind and side. A warm-up-only
		-- visit must not obscure the latest working weight or turn two sets
		-- in one visit into evidence of progress over two sessions.
		SELECT s.kind,s.side,w.id,w.local_day,max(s.weight_lb) AS weight_lb,
			row_number() OVER (PARTITION BY s.kind,s.side ORDER BY w.started_at DESC,w.id DESC) AS recency
		FROM workouts w JOIN workout_sets s ON (s.owner_id,s.workout_id)=(w.owner_id,w.id)
		WHERE w.owner_id=$1 AND w.id IS DISTINCT FROM cur.id AND w.ended_at<=cur.started_at AND s.exercise_slug=x.exercise_slug
			AND (s.kind='warmup' OR (s.kind='normal' AND s.weight_lb IS NOT NULL))
		GROUP BY s.kind,s.side,w.id,w.started_at,w.local_day
	), working AS (
		-- Keep the latest two visits even if incomplete or unrated. Otherwise
		-- a skipped set could silently turn an older success into a streak.
		SELECT COALESCE(w.side,'unspecified') AS side_key,w.recency,w.weight_lb,w.id AS visit_id,
			jsonb_build_object(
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
						'weightLb',s.weight_lb,'reps',s.reps,'side',s.side,'effort',s.effort)) ORDER BY t.position NULLS LAST,s.position)
					-- Compare planned sets by slot, even when logged out of order.
					-- Extras follow in logging order.
					FROM workout_sets s
					LEFT JOIN workout_target_completions d
						ON (d.owner_id,d.workout_id,d.exercise_slug,d.set_id)=(s.owner_id,s.workout_id,s.exercise_slug,s.id)
					LEFT JOIN workout_targets t
						ON (t.owner_id,t.workout_id,t.exercise_slug,t.id)=(d.owner_id,d.workout_id,d.exercise_slug,d.target_id)
					WHERE (s.owner_id,s.workout_id,s.exercise_slug)=($1,w.id,x.exercise_slug)
						AND s.kind='normal' AND s.side IS NOT DISTINCT FROM w.side
				)
			) AS session_data
		FROM visits w WHERE w.kind='normal' AND w.recency<=2
	)`

// Match each planned slot with its most recent prior session for this lift.
// The scalar subquery is correlated with the authenticated workout (cur) and
// exercise (x). Number skipped slots too so later results cannot move up.
const comparisonSQL = `(WITH previous AS (
		SELECT w.id,w.local_day FROM workouts w
		WHERE w.owner_id=$1 AND w.id<>$2 AND w.ended_at<=cur.started_at
			AND EXISTS (SELECT 1 FROM workout_sets s
				WHERE (s.owner_id,s.workout_id,s.exercise_slug)=(w.owner_id,w.id,x.exercise_slug))
		ORDER BY w.started_at DESC,w.id DESC LIMIT 1
	), ` + workingVisitsSQL + `, slots AS (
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
			SELECT jsonb_object_agg(side_key,weight_lb) FROM working WHERE recency=1
		),'{}'::jsonb),
		'lastWorkingSessionBySide',COALESCE((
			SELECT jsonb_object_agg(side_key,session_data) FROM working WHERE recency=1
		),'{}'::jsonb),
		'previousWorkingSessionBySide',COALESCE((
			SELECT jsonb_object_agg(side_key,session_data) FROM working WHERE recency=2
		),'{}'::jsonb),
		-- Actual warm-ups, including extras, exist even for routines without
		-- warm-up slots. Never copy a working weight or effort into them.
		'lastWarmupSetsBySide',COALESCE((
			SELECT jsonb_object_agg(COALESCE(w.side,'unspecified'),(
				SELECT jsonb_agg(jsonb_strip_nulls(jsonb_build_object(
					'weightLb',s.weight_lb,'reps',s.reps,'durationSec',s.duration_sec,
					'distanceM',s.distance_m,'side',s.side)) ORDER BY s.position)
				FROM workout_sets s WHERE (s.owner_id,s.workout_id,s.exercise_slug)=($1,w.id,x.exercise_slug)
					AND s.kind='warmup' AND s.side IS NOT DISTINCT FROM w.side
			)) FROM visits w WHERE w.kind='warmup' AND w.recency=1
		),'{}'::jsonb),
		'byTargetId',COALESCE((
		SELECT jsonb_object_agg(cur.target_id,jsonb_strip_nulls(jsonb_build_object(
			'weightLb',s.weight_lb,'reps',s.reps,'durationSec',s.duration_sec,'distanceM',s.distance_m,'side',s.side,'effort',s.effort)))
		FROM numbered cur JOIN numbered prior ON prior.workout_id=p.id
			AND prior.kind=cur.kind AND prior.side IS NOT DISTINCT FROM cur.side AND prior.ordinal=cur.ordinal
		JOIN workout_sets s ON (s.owner_id,s.workout_id,s.exercise_slug,s.id)=($1,prior.workout_id,x.exercise_slug,prior.set_id)
		WHERE cur.workout_id=$2 AND s.kind=cur.kind AND s.side IS NOT DISTINCT FROM cur.side
	),'{}'::jsonb)) || jsonb_strip_nulls(jsonb_build_object(
		'progression',tp.progression,
		'incrementLb', CASE WHEN e.equipment_options @> '[["dumbbells"]]'::jsonb THEN tp.dumbbell_increment_lb END,
		'avoidProgression',tc.avoid
	)) FROM exercise_catalog e
	LEFT JOIN previous p ON true
	LEFT JOIN training_preferences tp ON tp.owner_id=$1
	LEFT JOIN training_exercise_choices tc ON tc.owner_id=$1 AND tc.exercise_slug=e.slug
	WHERE e.slug=x.exercise_slug AND (e.owner_id IS NULL OR e.owner_id=$1))`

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
	), '{}'::jsonb) FROM workouts cur WHERE cur.owner_id=$1 AND cur.id=$2`
	var data json.RawMessage
	err := r.tx.QueryRow(r.ctx, sql, r.owner, r.id).Scan(&data)
	return data, err
}
