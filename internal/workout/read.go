package workout

import (
	"encoding/json"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

const exerciseJSON = "jsonb_build_object('slug',e.slug,'name',e.name,'category',e.category,'loadLabel',e.load_label)"
const summaryJSON = `jsonb_build_object(
    'id',w.id, 'title',w.title, 'day',w.local_day, 'timeZone',w.time_zone, 'startedAt',w.started_at,
    'endedAt',w.ended_at, 'bodyWeightLb',w.body_weight_lb,
    'setCount',(SELECT count(*) FROM workout_sets s WHERE (s.owner_id,s.workout_id)=(w.owner_id,w.id)))`

func (r request) readMany(sql string, args ...any) ([]json.RawMessage, error) {
	rows, err := r.tx.Query(r.ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
}

func catalog(_ *gin.Context, r request) (any, error) {
	return r.readMany("SELECT " + exerciseJSON + " FROM exercise_catalog e ORDER BY e.category,e.name")
}

func list(_ *gin.Context, r request) (any, error) {
	return r.readMany("SELECT "+summaryJSON+" FROM workouts w WHERE w.owner_id=$1 ORDER BY w.started_at DESC,w.id", r.owner)
}

func detail(_ *gin.Context, r request) (any, error) {
	const sql = "SELECT " + summaryJSON + ` || jsonb_build_object('exercises',COALESCE((
        SELECT jsonb_agg(` + exerciseJSON + ` || jsonb_build_object('sets',COALESCE((
            SELECT jsonb_agg(jsonb_build_object('id',s.id,'weightLb',s.weight_lb,'reps',s.reps,'kind',s.kind,'note',s.note,'revision',s.revision) ORDER BY s.position)
            FROM workout_sets s WHERE (s.owner_id,s.workout_id,s.exercise_slug)=(x.owner_id,x.workout_id,x.exercise_slug)
        ),'[]'::jsonb)) ORDER BY x.position)
        FROM workout_exercises x JOIN exercise_catalog e ON e.slug=x.exercise_slug
        WHERE (x.owner_id,x.workout_id)=(w.owner_id,w.id)
    ),'[]'::jsonb))
    FROM workouts w WHERE w.owner_id=$1 AND w.id=$2`
	var data json.RawMessage
	err := r.tx.QueryRow(r.ctx, sql, r.owner, r.id).Scan(&data)
	return data, err
}

func history(_ *gin.Context, r request) (any, error) {
	var exercise json.RawMessage
	err := r.tx.QueryRow(r.ctx, "SELECT "+exerciseJSON+" FROM exercise_catalog e WHERE e.slug=$1", r.slug).Scan(&exercise)
	if err != nil {
		return nil, err
	}
	points, err := r.readMany(`SELECT jsonb_build_object('workoutId',w.id,'title',w.title,'day',w.local_day,'weightLb',s.weight_lb,'reps',max(s.reps))
        FROM workout_sets s JOIN workouts w ON (w.owner_id,w.id)=(s.owner_id,s.workout_id)
        WHERE w.owner_id=$1 AND s.exercise_slug=$2 AND w.ended_at IS NOT NULL AND s.kind='normal'
        GROUP BY w.owner_id,w.id,s.weight_lb ORDER BY w.started_at,w.id,s.weight_lb DESC`, r.owner, r.slug)
	return gin.H{"exercise": exercise, "points": points}, err
}
