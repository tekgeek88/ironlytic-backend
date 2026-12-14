package planner

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Read only the fields needed for cited measurements. The ordering matches
// exercise progress. Never compare a warm-up, unfinished workout or other side.
const askSetsSQL = `WITH working AS (
 SELECT w.started_at,w.id AS workout_id,w.local_day,s.position,s.id AS set_id,s.exercise_slug AS slug,
        e.name,e.load_label,s.tracking_type,s.side,s.weight_lb,s.reps,
        CASE WHEN s.tracking_type='cardio' THEN sum(s.duration_sec) OVER visit ELSE s.duration_sec END AS seconds,
        c.id AS group_id,c.name AS category,
        count(*) FILTER (WHERE w.local_day >= $2::date-6) OVER (PARTITION BY c.id) AS this_week
 FROM workout_sets s
 JOIN workouts w ON (s.owner_id,s.workout_id)=(w.owner_id,w.id)
 JOIN exercise_catalog e ON e.slug=s.exercise_slug AND (e.owner_id IS NULL OR e.owner_id=$1)
 JOIN exercise_categories c ON c.id=e.category_id AND (c.owner_id IS NULL OR c.owner_id=$1)
 WHERE w.owner_id=$1 AND w.ended_at IS NOT NULL AND s.kind='normal'
   AND w.local_day BETWEEN $2::date-$5::int+1 AND $2::date
   AND ($3::text='' OR s.exercise_slug=$3) AND ($4::text='' OR s.side=$4)
 WINDOW visit AS (PARTITION BY w.id,s.exercise_slug,s.side)
), ranked AS (
 SELECT *,row_number() OVER (PARTITION BY workout_id,slug,side
        ORDER BY weight_lb DESC,reps DESC,seconds DESC,position) AS best
 FROM working
), visits AS (
 SELECT *,row_number() OVER (PARTITION BY group_id ORDER BY started_at DESC,workout_id DESC,position) AS latest
 FROM ranked WHERE best=1
)
SELECT workout_id::text,to_char(local_day,'YYYY-MM-DD'),set_id::text,slug,name,COALESCE(side,''),tracking_type,
       load_label,COALESCE(weight_lb,0)::float8,COALESCE(reps,0),COALESCE(seconds,0),category,this_week
FROM visits `

const askLiftsSQL = `ORDER BY started_at DESC,workout_id DESC,position LIMIT 600`
const askGroupsSQL = `WHERE latest=1 ORDER BY this_week,started_at DESC,group_id LIMIT 3`

type askVisit struct {
	WorkoutID, Day, SetID, Slug, Name, Side, Tracking, LoadLabel string
	Weight                                                       float64
	Reps, Seconds                                                int
	Category                                                     string
	ThisWeek                                                     int
}

func (v askVisit) lift() string {
	if v.Side != "" {
		return v.Name + " (" + v.Side + ")"
	}
	return v.Name
}

func (v askVisit) measurement(unit string) string {
	switch v.Tracking {
	case "weight_reps":
		weight := v.Weight
		if unit == "kg" {
			weight = math.Round(weight*0.45359237*100) / 100
		}
		return fmt.Sprintf("%s %s × %d", strconv.FormatFloat(weight, 'f', -1, 64), strings.ReplaceAll(v.LoadLabel, "lb", unit), v.Reps)
	case "reps":
		return fmt.Sprintf("%d reps", v.Reps)
	case "cardio":
		return fmt.Sprintf("%d sec total", v.Seconds)
	default:
		return fmt.Sprintf("%d sec hold", v.Seconds)
	}
}

func (r *askResponse) cite(v askVisit, unit string) {
	r.Sources = append(r.Sources, askSource{WorkoutID: v.WorkoutID, Day: v.Day, Slug: v.Slug, SetID: v.SetID,
		Label: v.lift() + " · " + v.measurement(unit)})
}

func (r *askResponse) groups(visits []askVisit, focus bool, unit string) {
	if len(visits) == 0 {
		r.Answer = "No finished working sets in the past 28 days. Log a few workouts to compare muscle groups."
		return
	}
	if focus {
		visits = visits[:1]
	}
	var names []string
	for _, v := range visits {
		if v.ThisWeek > 0 {
			break
		}
		names = append(names, v.Category)
		r.cite(v, unit)
	}
	if len(names) > 0 {
		r.Answer = "You trained these groups in the prior 3 weeks but logged no working sets for them in the last 7 days. " + strings.Join(names, ", ") + "."
	} else {
		v := visits[0]
		r.cite(v, unit)
		r.Answer = fmt.Sprintf("Every group trained in the last 28 days appears in the last 7. %s had the fewest working sets (%d).", v.Category, v.ThisWeek)
	}
	if focus {
		r.Answer += " Consider revisiting " + visits[0].Category + " if it fits your plan."
	}
}

// A text search can select a single lift. Ambiguous names never combine
// histories, even when a personal copy and a catalog entry share a name.
func matchLift(visits []askVisit, exercise string) (string, bool) {
	match := ""
	for _, v := range visits {
		name := " " + words(v.Name) + " "
		if !strings.Contains(name, " "+exercise+" ") {
			continue
		}
		if match != "" && match != v.Slug {
			return "", false
		}
		match = v.Slug
	}
	return match, match != ""
}

func (r *askResponse) compare(visits []askVisit, in askRequest, intent askIntent, unit string) {
	if len(visits) == 0 {
		r.Answer = "No matching working sets in finished workouts in the last 90 days."
		return
	}
	slug := in.Slug
	if intent.Exercise != "" {
		match, ok := matchLift(visits, intent.Exercise)
		if !ok || (slug != "" && slug != match) {
			r.Answer = "I couldn’t identify one matching lift. Open the exercise in Statistics and ask there."
			return
		}
		slug = match
	}
	// Link visits in reverse so the most recent increase wins, even
	// when different lifts were logged at very different frequencies.
	type key struct{ slug, side string }
	prior := map[key]*askVisit{}
	previous := make([]*askVisit, len(visits))
	for i := len(visits) - 1; i >= 0; i-- {
		k := key{visits[i].Slug, visits[i].Side}
		previous[i] = prior[k]
		prior[k] = &visits[i]
	}
	increase := intent.Intent == "increase"
	seen := map[key]bool{}
	var lines []string
	var sample *askVisit
	var unchanged bool
	for i, latest := range visits {
		if (slug != "" && latest.Slug != slug) || (increase && latest.Tracking != "weight_reps") {
			continue
		}
		if sample == nil {
			sample = &visits[i]
		}
		k := key{latest.Slug, latest.Side}
		v := previous[i]
		if v == nil || (!increase && seen[k]) {
			continue
		}
		seen[k] = true
		if increase && latest.Weight <= v.Weight {
			continue
		}
		improved := latest.Weight > v.Weight || (latest.Weight == v.Weight && (latest.Reps > v.Reps || latest.Seconds > v.Seconds))
		if slug == "" && ((intent.Intent == "stall" && improved) || (intent.Intent == "improving" && !improved)) {
			continue
		}
		line := fmt.Sprintf("%s went from %s to %s.", latest.lift(), v.measurement(unit), latest.measurement(unit))
		if increase {
			line = fmt.Sprintf("On %s, %s went from %s to %s.", latest.Day, latest.lift(), v.measurement(unit), latest.measurement(unit))
		} else if latest.measurement(unit) == v.measurement(unit) {
			line = fmt.Sprintf("%s held at %s in both sessions.", latest.lift(), latest.measurement(unit))
		}
		unchanged = unchanged || !improved
		lines = append(lines, line)
		r.cite(latest, unit)
		r.cite(*v, unit)
		if len(lines) == 2 || increase {
			break
		}
	}
	switch {
	case len(lines) > 0:
		if intent.Intent == "stall" && unchanged {
			lines = append(lines, "Two results alone don’t establish a plateau.")
		}
		r.Answer = strings.Join(lines, " ")
	case len(seen) == 0:
		r.Answer = "I need two finished sessions with working sets for the same exercise and side in the last 90 days."
	case increase:
		r.Answer = "I found no increase in heaviest working weight between consecutive visits in the last 90 days."
	default:
		r.Answer = "No matching change across the latest two sessions per exercise in the last 90 days."
	}
	if len(lines) == 0 && sample != nil {
		r.cite(*sample, unit)
	}
}
