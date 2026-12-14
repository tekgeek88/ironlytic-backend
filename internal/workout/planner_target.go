package workout

import (
	"encoding/json"

	"github.com/gin-gonic/gin"
	"github.com/tekgeek88/ironlytic-backend/internal/domain"
	"github.com/tekgeek88/ironlytic-backend/internal/http/middleware"
)

// Draft sets have no explicit left/right assignment. Compare the same exercise,
// tracking mode and side convention. Choose the most repeated exact working
// result for older clients. The routine editor uses lastSets instead, so a
// different rep count never hides a working set or changes the routine.
func plannerTarget(c *gin.Context, r request) (any, error) {
	user := c.MustGet(middleware.CurrentUserKey).(*domain.User)
	if !user.PlannerUseHistory || c.Query("useHistory") != "true" {
		return gin.H{"suggestion": nil}, nil
	}
	const sql = `WITH previous AS (
    SELECT w.id,w.local_day FROM workouts w
    WHERE w.owner_id=$1 AND w.ended_at IS NOT NULL AND EXISTS (
        SELECT FROM workout_sets s JOIN exercise_catalog e ON s.exercise_slug=e.slug
        WHERE s.owner_id=$1 AND s.workout_id=w.id AND s.exercise_slug=$2 AND s.kind='normal'
        AND s.side IS NULL AND s.tracking_type=e.tracking_type AND e.tracking_type IN ('weight_reps','reps')
        AND s.reps BETWEEN 1 AND 100)
    ORDER BY w.ended_at DESC,w.started_at DESC,w.id DESC LIMIT 1
 ), numbered AS (
    SELECT s.*,row_number() OVER(ORDER BY s.position) AS ordinal
    FROM workout_sets s JOIN previous p ON p.id=s.workout_id
    WHERE s.owner_id=$1 AND s.exercise_slug=$2 AND s.kind='normal'
 ), comparable AS (
    SELECT n.* FROM numbered n JOIN exercise_catalog e ON e.slug=n.exercise_slug
    WHERE n.side IS NULL AND n.tracking_type=e.tracking_type AND n.reps BETWEEN 1 AND 100
 ), common AS (
    SELECT weight_lb,reps FROM comparable GROUP BY weight_lb,reps
    ORDER BY count(*) DESC,min(position) LIMIT 1
 ), evidence AS (
    SELECT c.* FROM comparable c JOIN common g ON c.weight_lb IS NOT DISTINCT FROM g.weight_lb AND c.reps=g.reps
    ORDER BY c.position LIMIT 8
 )
 SELECT jsonb_build_object('suggestion',(SELECT jsonb_build_object(
    'day',p.local_day,'workoutId',p.id,'reps',g.reps,'weightLb',g.weight_lb,
    'sets',(SELECT count(*) FROM evidence),
    'lastSets',(SELECT jsonb_agg(jsonb_build_object('id',id,'number',ordinal,'reps',reps,'weightLb',weight_lb) ORDER BY position) FROM comparable),
    'sources',(SELECT jsonb_agg(jsonb_build_object('id',id,'number',ordinal,'reps',reps,'weightLb',weight_lb) ORDER BY position) FROM evidence))
    FROM previous p CROSS JOIN common g))`
	var result json.RawMessage
	err := r.tx.QueryRow(r.ctx, sql, r.owner, r.slug).Scan(&result)
	return result, err
}
