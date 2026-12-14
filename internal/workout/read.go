package workout

import (
	"encoding/json"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

const summaryJSON = `jsonb_build_object(
    'id',w.id, 'title',w.title, 'day',w.local_day, 'timeZone',w.time_zone, 'startedAt',w.started_at,
    'endedAt',w.ended_at, 'routineId',w.routine_id,
    'warmupCount',(SELECT count(*) FROM workout_sets s WHERE (s.owner_id,s.workout_id)=(w.owner_id,w.id) AND s.kind='warmup'),
    'setCount',(SELECT count(*) FROM workout_sets s WHERE (s.owner_id,s.workout_id)=(w.owner_id,w.id)))`

func (r request) readMany(sql string, args ...any) ([]json.RawMessage, error) {
	rows, err := r.tx.Query(r.ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
}

func list(_ *gin.Context, r request) (any, error) {
	return r.readMany("SELECT "+summaryJSON+" FROM workouts w WHERE w.owner_id=$1 ORDER BY w.started_at DESC,w.id", r.owner)
}

func detail(_ *gin.Context, r request) (any, error) {
	const sql = "SELECT " + summaryJSON + ` || jsonb_build_object(
        'sourceRoutine',(SELECT jsonb_build_object('id',rt.id,'name',rt.name,'revision',rt.revision) FROM routines rt WHERE (rt.owner_id,rt.id)=(w.owner_id,w.routine_id)),
        'effort',w.effort,'note',w.note,'timer',null,
        'exercises',COALESCE((
        SELECT jsonb_agg(` + exerciseJSON + ` || ` + exerciseTargetsJSON + ` || jsonb_build_object('slot',x.position::text,'sets',COALESCE((
            SELECT jsonb_agg(jsonb_build_object('id',s.id,'weightLb',s.weight_lb,'reps',s.reps,'durationSec',s.duration_sec,'distanceM',s.distance_m,'side',s.side,'kind',s.kind,'note',s.note,'effort',s.effort,'revision',s.revision,
                'timedStartedAt',s.timed_started_at,'loggedAt',s.logged_at,'restBeforeSec',s.rest_before_sec) ORDER BY s.position)
            FROM workout_sets s WHERE (s.owner_id,s.workout_id,s.exercise_slug)=(x.owner_id,x.workout_id,x.exercise_slug)
        ),'[]'::jsonb)) ORDER BY x.position)
        FROM workout_exercises x JOIN exercise_catalog e ON e.slug=x.exercise_slug AND (e.owner_id IS NULL OR e.owner_id=x.owner_id)
        JOIN exercise_categories c ON c.id=e.category_id
        WHERE (x.owner_id,x.workout_id)=(w.owner_id,w.id)
    ),'[]'::jsonb))
    FROM workouts w WHERE w.owner_id=$1 AND w.id=$2`
	var data json.RawMessage
	err := r.tx.QueryRow(r.ctx, sql, r.owner, r.id).Scan(&data)
	return data, err
}

func history(c *gin.Context, r request) (any, error) {
	side := c.Query("side")
	if side != "" && side != "left" && side != "right" {
		return nil, invalid("Choose the left or right side.")
	}
	exercise, err := r.exerciseDefinition(r.slug)
	if err != nil {
		return nil, err
	}
	points, err := r.readMany(`WITH working AS (
            SELECT w.id,w.title,w.local_day,w.started_at,CASE WHEN e.tracking_type<>'cardio' THEN s.id END AS set_id,s.weight_lb,s.reps,s.side,
                CASE WHEN e.tracking_type='cardio' THEN sum(s.duration_sec) OVER session ELSE s.duration_sec END AS seconds,
                CASE WHEN e.tracking_type='cardio' AND count(s.distance_m) OVER session = count(*) OVER session
                     THEN sum(s.distance_m) OVER session END AS meters,
                row_number() OVER (PARTITION BY w.id,s.weight_lb ORDER BY s.reps DESC NULLS LAST,s.duration_sec DESC NULLS LAST,s.position) AS rank
            FROM workout_sets s
            JOIN workouts w ON (w.owner_id,w.id)=(s.owner_id,s.workout_id)
            JOIN exercise_catalog e ON e.slug=s.exercise_slug
            WHERE w.owner_id=$1 AND s.exercise_slug=$2 AND w.ended_at IS NOT NULL AND s.kind='normal'
              AND ($3::text='' OR s.side=$3)
            WINDOW session AS (PARTITION BY w.id)
        )
        SELECT jsonb_build_object('workoutId',id,'setId',set_id,'title',title,'day',local_day,'weightLb',weight_lb,'reps',reps,
            'durationSec',seconds,'distanceM',meters,'side',side)
        FROM working WHERE rank=1 ORDER BY started_at,id,weight_lb DESC`, r.owner, r.slug, side)
	return gin.H{"exercise": exercise, "points": points}, err
}
