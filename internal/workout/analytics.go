package workout

import (
	"encoding/json"
	"time"

	"github.com/gin-gonic/gin"
)

func registerAnalytics(route func(string, string, action)) {
	route("GET", "/workouts/:workoutId/summary", workoutSummary)
	route("GET", "/statistics", statistics)
}

func workoutSummary(_ *gin.Context, r request) (any, error) {
	var data json.RawMessage
	err := r.tx.QueryRow(r.ctx, workoutSummarySQL, r.owner, r.id).Scan(&data)
	return data, err
}

func statistics(c *gin.Context, r request) (any, error) {
	// Workouts already store the local day when they started, even when
	// the user has since changed time zone.
	today, err := time.Parse(time.DateOnly, c.DefaultQuery("today", time.Now().UTC().Format(time.DateOnly)))
	if err != nil || today.Year() == 0 {
		return nil, invalid("Use a valid local date for today.")
	}
	var data json.RawMessage
	err = r.tx.QueryRow(r.ctx, statisticsSQL, r.owner, today).Scan(&data)
	return data, err
}

// Both reads use the same owner-scoped finished sessions and working sets.
// A warmup-only session counts as attendance but contributes zero working
// sets. Volume is logged pounds times reps, without inventing multipliers for
// per-hand or per-side loads. It stays null without weighted working sets.
const analyticsSQL = `,
results AS (
    SELECT w.started_at,w.local_day,s.workout_id,s.exercise_slug AS slug,s.id AS set_id,
           s.position,s.kind,s.side,s.weight_lb,s.reps,s.duration_sec,s.tracking_type
    FROM workout_sets s JOIN finished w ON w.id=s.workout_id
    WHERE s.owner_id=$1
), totals AS (
    SELECT workout_id,
           count(*) FILTER (WHERE kind='normal') AS working_sets,
           count(DISTINCT slug) FILTER (WHERE kind='normal') AS exercise_count,
           sum(weight_lb*reps) FILTER (WHERE kind='normal') AS volume_lb,
           array_agg(DISTINCT (slug,side) ORDER BY (slug,side)) FILTER (WHERE kind='normal') AS lineup
    FROM results GROUP BY workout_id
), sessions AS (
    SELECT w.*,t.working_sets,t.lineup,
           jsonb_build_object('workoutId',w.id,'title',w.title,'day',w.local_day,
               'durationSec',w.duration_sec,'workingSets',COALESCE(t.working_sets,0),
               'exerciseCount',COALESCE(t.exercise_count,0),'volumeLb',t.volume_lb) AS info
    FROM finished w LEFT JOIN totals t ON t.workout_id=w.id
), bests AS (
    -- One best set per session, side and metric. A rep comparison requires
    -- the exact same load. A longer cardio interval is not a timed hold PR.
    SELECT DISTINCT ON (r.workout_id,r.slug,r.side,m.metric,m.load)
           r.workout_id,r.local_day,r.started_at,r.slug,r.side,r.set_id,r.position,r.weight_lb,
           m.metric,m.value,m.load
    FROM results r
    CROSS JOIN LATERAL (VALUES
        ('weight',r.weight_lb,NULL::numeric),
        ('reps',r.reps,r.weight_lb),
        ('duration',CASE WHEN r.tracking_type='duration' THEN r.duration_sec END,NULL)
    ) AS m(metric,value,load)
    WHERE r.kind='normal' AND m.value IS NOT NULL
    ORDER BY r.workout_id,r.slug,r.side,m.metric,m.load,m.value DESC,r.reps DESC,r.position
), compared AS (
    SELECT b.*,max(value) OVER (
        PARTITION BY slug,side,metric,load ORDER BY started_at
        GROUPS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING
    ) AS previous_best
    FROM bests b
), records AS (
    SELECT workout_id,local_day,started_at,slug,side,set_id,position,weight_lb,metric,value,previous_best
    FROM compared WHERE value>previous_best
)`

const highlightJSON = `jsonb_build_object(
    'workoutId',h.workout_id,'day',h.local_day,'slug',h.slug,'name',e.name,'setId',h.set_id,
    'loadLabel',e.load_label,'side',h.side,'metric',h.metric,'value',h.value,
    'previousBest',h.previous_best,'weightLb',h.weight_lb)`

// A comparable workout has the same working exercise/side combinations,
// independent of template, order, skipped slots, or number of sets.
const workoutSummarySQL = `WITH finished AS (
    SELECT w.id,w.title,w.started_at,w.ended_at,w.local_day,
           floor(extract(epoch FROM w.ended_at-w.started_at)) AS duration_sec
    FROM workouts w JOIN workouts target ON target.owner_id=w.owner_id AND target.id=$2
    WHERE w.owner_id=$1 AND w.ended_at IS NOT NULL AND target.ended_at IS NOT NULL
      AND (w.id=target.id OR w.started_at<target.started_at)
)` + analyticsSQL + `,
highlights AS (
    SELECT * FROM records WHERE workout_id=$2
    UNION ALL
    (SELECT DISTINCT ON (r.slug)
            r.workout_id,r.local_day,r.started_at,r.slug,r.side,r.set_id,r.position,r.weight_lb,
            'first',NULL,NULL
     FROM results r
     WHERE r.kind='normal' AND r.workout_id=$2
       AND NOT EXISTS (SELECT FROM results earlier WHERE earlier.slug=r.slug
                       AND earlier.kind='normal' AND earlier.workout_id<>$2)
     ORDER BY r.slug,r.position)
)
SELECT cur.info || jsonb_build_object(
    'previous',(SELECT prev.info FROM sessions prev
                WHERE prev.ended_at<=cur.started_at AND prev.id<>cur.id AND prev.lineup=cur.lineup
                ORDER BY prev.started_at DESC,prev.id DESC LIMIT 1),
    'recordCount',(SELECT count(*) FROM highlights WHERE metric<>'first'),
    'highlights',COALESCE((SELECT jsonb_agg(` + highlightJSON + ` ORDER BY h.position,h.metric)
                           FROM highlights h JOIN exercise_catalog e ON e.slug=h.slug
                           WHERE e.owner_id IS NULL OR e.owner_id=$1),'[]'::jsonb))
FROM sessions cur WHERE cur.id=$2`

// Rolling windows include the supplied local day. Count volume by working
// sets so groups can include load, rep, hold and cardio exercises together.
const statisticsSQL = `WITH finished AS (
    SELECT id,title,started_at,local_day,floor(extract(epoch FROM ended_at-started_at)) AS duration_sec
    FROM workouts WHERE owner_id=$1 AND ended_at IS NOT NULL AND local_day<=$2::date
)` + analyticsSQL + `,
logged AS (
    -- After deleting the last set a finished workout can still be reviewed,
    -- but no longer contributes to attendance or recent workouts.
    SELECT * FROM sessions WHERE working_sets IS NOT NULL
), windows AS (
    SELECT span,idx,$2::date-span*(idx+1)+1 AS first_day,$2::date-span*idx AS last_day
    FROM (VALUES (7,8),(30,2)) t(span,num) CROSS JOIN LATERAL generate_series(0,num-1) v(idx)
), group_counts AS (
    SELECT w.span,w.idx,c.id,c.name,count(*) AS sets
    FROM windows w JOIN results r ON r.local_day BETWEEN w.first_day AND w.last_day
    JOIN exercise_catalog e ON e.slug=r.slug AND (e.owner_id IS NULL OR e.owner_id=$1)
    JOIN exercise_categories c ON c.id=e.category_id AND (c.owner_id IS NULL OR c.owner_id=$1)
    WHERE r.kind='normal' GROUP BY w.span,w.idx,c.id,c.name
), periods AS (
    SELECT w.span,w.idx,jsonb_build_object(
        'start',w.first_day,'end',w.last_day,'workouts',count(s.id),'activeDays',count(DISTINCT s.local_day),
        'durationSec',COALESCE(sum(s.duration_sec),0),'workingSets',COALESCE(sum(s.working_sets),0),
        'groups',COALESCE((SELECT jsonb_agg(jsonb_build_object(
            'categoryId',g.id,'category',g.name,'workingSets',g.sets) ORDER BY g.sets DESC,g.name,g.id)
            FROM group_counts g WHERE g.span=w.span AND g.idx=w.idx),'[]'::jsonb)
    ) AS info,COALESCE(jsonb_agg(s.info ORDER BY s.started_at DESC,s.id DESC)
        FILTER (WHERE s.id IS NOT NULL AND w.span=7),'[]'::jsonb) AS sessions
    FROM windows w LEFT JOIN logged s ON s.local_day BETWEEN w.first_day AND w.last_day
    GROUP BY w.span,w.idx,w.first_day,w.last_day
)
SELECT jsonb_build_object(
    'week',jsonb_build_object('current',(SELECT info FROM periods WHERE span=7 AND idx=0),
                               'previous',(SELECT info FROM periods WHERE span=7 AND idx=1)),
    'month',jsonb_build_object('current',(SELECT info FROM periods WHERE span=30 AND idx=0),
                                'previous',(SELECT info FROM periods WHERE span=30 AND idx=1)),
    'weeks',(SELECT jsonb_agg(info || jsonb_build_object('sessions',sessions) ORDER BY idx DESC)
             FROM periods WHERE span=7),
    'records',COALESCE((SELECT jsonb_agg(` + highlightJSON + `
                            ORDER BY h.started_at DESC,h.workout_id DESC,h.position,h.metric)
        FROM (SELECT * FROM records ORDER BY started_at DESC,workout_id DESC,position,metric LIMIT 10) h
        JOIN exercise_catalog e ON e.slug=h.slug AND (e.owner_id IS NULL OR e.owner_id=$1)),'[]'::jsonb),
    'recent',COALESCE((SELECT jsonb_agg(info ORDER BY started_at DESC,id DESC)
        FROM (SELECT info,started_at,id FROM logged ORDER BY started_at DESC,id DESC LIMIT 5) s),'[]'::jsonb))`
