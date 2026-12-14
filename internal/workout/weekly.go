package workout

import (
	"encoding/json"
	"time"

	"github.com/gin-gonic/gin"
)

func weeklyReview(c *gin.Context, r request) (any, error) {
	today, err := time.Parse(time.DateOnly, c.DefaultQuery("today", time.Now().UTC().Format(time.DateOnly)))
	if err != nil || today.Year() == 0 {
		return nil, invalid("Use a valid local date for today.")
	}
	var data json.RawMessage
	err = r.tx.QueryRow(r.ctx, weeklyReviewSQL, r.owner, today).Scan(&data)
	return data, err
}

// Keep all completed history for the personal-record comparison, then narrow
// the reported results to the two seven-day windows. A rotation has no due
// dates. Only the profile supplies a weekly target, measured in distinct days.
const weeklyReviewSQL = `WITH finished AS (
    SELECT id,title,started_at,local_day,floor(extract(epoch FROM ended_at-started_at)) AS duration_sec
    FROM workouts WHERE owner_id=$1 AND ended_at IS NOT NULL AND local_day<=$2::date
)` + analyticsSQL + `,
attendance AS (
    SELECT count(*) FILTER (WHERE local_day>=$2::date-6) AS workouts,
           count(DISTINCT local_day) FILTER (WHERE local_day>=$2::date-6) AS active_days,
           COALESCE(sum(working_sets) FILTER (WHERE local_day>=$2::date-6),0) AS working_sets,
           sum(volume_lb) FILTER (WHERE local_day>=$2::date-6) AS volume_lb,
           sum(volume_lb) FILTER (WHERE local_day<$2::date-6) AS previous_volume_lb
    FROM finished f JOIN totals t ON t.workout_id=f.id
    WHERE local_day>=$2::date-13
), improvements AS (
    SELECT * FROM records WHERE local_day>=$2::date-6
), tracked AS (
    SELECT r.workout_id,r.local_day,r.slug,e.name,c.id AS category_id,c.name AS category
    FROM results r
    JOIN exercise_catalog e ON e.slug=r.slug AND (e.owner_id IS NULL OR e.owner_id=$1)
    JOIN exercise_categories c ON c.id=e.category_id AND (c.owner_id IS NULL OR c.owner_id=$1)
    WHERE r.kind='normal' AND r.local_day>=$2::date-13
), group_counts AS (
    SELECT category_id,category,count(*) FILTER (WHERE local_day>=$2::date-6) AS sets,
           count(*) FILTER (WHERE local_day<$2::date-6) AS previous_sets
    FROM tracked GROUP BY category_id,category
    HAVING bool_or(local_day>=$2::date-6)
), gaps AS (
    SELECT DISTINCT c.name
    FROM routine_exercises x
    JOIN exercise_catalog e ON e.slug=x.exercise_slug AND (e.owner_id IS NULL OR e.owner_id=$1)
    JOIN exercise_categories c ON c.id=e.category_id AND (c.owner_id IS NULL OR c.owner_id=$1)
    WHERE x.owner_id=$1 AND NOT e.archived AND NOT c.archived
      AND x.targets @> '[{"kind":"normal"}]'::jsonb
      AND NOT EXISTS (SELECT FROM group_counts g WHERE g.category_id=c.id)
    ORDER BY c.name LIMIT 80
), visits AS (
    SELECT t.category_id,t.slug,t.name,w.id,w.title,w.local_day,count(*) AS sets,
           row_number() OVER (PARTITION BY t.slug ORDER BY w.started_at DESC,w.id DESC) AS recency
    FROM tracked t JOIN finished w ON w.id=t.workout_id
    WHERE t.local_day>=$2::date-6
    GROUP BY t.category_id,t.slug,t.name,w.id,w.title,w.local_day,w.started_at
), lifts AS (
    SELECT category_id,slug,name,sum(sets) AS sets,
           row_number() OVER (PARTITION BY category_id ORDER BY sum(sets) DESC,name,slug) AS lift_rank,
           jsonb_agg(jsonb_build_object('workoutId',id,'day',local_day,'title',title,'workingSets',sets)
                     ORDER BY recency) FILTER (WHERE recency<=10) AS sessions
    FROM visits GROUP BY category_id,slug,name
), breakdown AS (
    SELECT g.*,jsonb_agg(jsonb_build_object(
        'slug',e.slug,'name',e.name,'workingSets',e.sets,'sessions',e.sessions)
        ORDER BY e.lift_rank) AS exercises
    FROM group_counts g JOIN lifts e ON e.category_id=g.category_id AND e.lift_rank<=25
    GROUP BY g.category_id,g.category,g.sets,g.previous_sets
    ORDER BY g.sets DESC,g.category,g.category_id LIMIT 80
)
SELECT jsonb_build_object(
    'start',$2::date-6,'end',$2::date,
    'workouts',a.workouts,'activeDays',a.active_days,'workingSets',a.working_sets,
    'plannedDays',(SELECT days_per_week FROM training_preferences WHERE owner_id=$1),
    'volumeLb',a.volume_lb,'previousVolumeLb',a.previous_volume_lb,
    'recordCount',(SELECT count(*) FROM improvements),
    'improvements',COALESCE((SELECT jsonb_agg(` + highlightJSON + `
        ORDER BY h.started_at DESC,h.workout_id DESC,h.position,h.metric)
        FROM (SELECT * FROM improvements ORDER BY started_at DESC,workout_id DESC,position,metric LIMIT 5) h
        JOIN exercise_catalog e ON e.slug=h.slug AND (e.owner_id IS NULL OR e.owner_id=$1)),'[]'::jsonb),
    'gaps',ARRAY(SELECT name FROM gaps ORDER BY name),
    'groups',COALESCE((SELECT jsonb_agg(jsonb_build_object(
        'categoryId',b.category_id,'category',b.category,'workingSets',b.sets,
        'previousWorkingSets',b.previous_sets,'exercises',b.exercises)
        ORDER BY b.sets DESC,b.category,b.category_id) FROM breakdown b),'[]'::jsonb)
) FROM attendance a`
