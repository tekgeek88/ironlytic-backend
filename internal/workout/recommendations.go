package workout

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gofrs/uuid/v5"
)

type recommendationSelection struct {
	ID       string   `json:"id"`
	WeightLb *float64 `json:"weightLb,omitempty"`
}

type recommendation struct {
	ID                 string  `json:"id"`
	Slug               string  `json:"slug"`
	Name               string  `json:"name"`
	Side               string  `json:"side"`
	LoadLabel          string  `json:"loadLabel"`
	Action             string  `json:"action"`
	Reason             string  `json:"reason"`
	WeightLb           float64 `json:"weightLb"`
	LastReps           []int   `json:"lastReps"`
	NextReps           []int   `json:"nextReps,omitempty"`
	MaxIncreasePercent float64 `json:"maxIncreasePercent"`
	IncrementLb        float64 `json:"incrementLb,omitempty"`

	// The server retains the original prescription, including individual rest
	// settings, and only accepts selections against freshly computed options.
	targets []routineTarget
	unit    string
}

type workingVisit struct {
	ID       string
	Complete bool
	Sets     []workingSet
}

type workingSet struct {
	WeightLb float64
	Reps     int
	Effort   string
}

func routineRecommendations(c *gin.Context, r request) (any, error) {
	id, err := uuid.FromString(c.Param("routineId"))
	if err != nil {
		return nil, invalid("Invalid routine ID.")
	}
	options, err := r.recommendations(id, time.Now())
	return gin.H{"recommendations": options}, err
}

// A preview is a read-only operation. Rank visits by the same rules as the
// active workout using a virtual start time, without creating a draft workout.
func (r request) recommendations(id uuid.UUID, at time.Time) ([]recommendation, error) {
	var revision int
	var unit string
	err := r.tx.QueryRow(r.ctx, `SELECT rt.revision,u.weight_unit FROM routines rt JOIN users u ON u.id=rt.owner_id
		WHERE rt.owner_id=$1 AND rt.id=$2`, r.owner, id).Scan(&revision, &unit)
	if err != nil {
		return nil, err
	}
	prefs, err := r.trainingPreferences()
	if err != nil {
		return nil, err
	}
	const sql = `SELECT x.exercise_slug,e.name,e.load_label,COALESCE(e.movement,''),
		COALESCE(e.equipment_options @> '[["dumbbells"]]'::jsonb,false),x.targets,
		(WITH ` + workingVisitsSQL + `
		 SELECT jsonb_object_agg(side_key,sessions) FROM (
			SELECT side_key,jsonb_agg(session_data || jsonb_build_object('id',visit_id) ORDER BY recency) AS sessions
			FROM working GROUP BY side_key
		 ) AS by_side)
		FROM routine_exercises x JOIN exercise_catalog e ON e.slug=x.exercise_slug
		CROSS JOIN (SELECT NULL::uuid AS id,$3::timestamptz AS started_at) cur
		WHERE x.owner_id=$1 AND x.routine_id=$2 AND (e.owner_id IS NULL OR e.owner_id=x.owner_id)
			AND NOT e.archived AND e.tracking_type='weight_reps' ORDER BY x.position`
	rows, err := r.tx.Query(r.ctx, sql, r.owner, id, at)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []recommendation{}
	for rows.Next() {
		var base recommendation
		var movement string
		var dumbbells bool
		var visits map[string][]workingVisit
		if err := rows.Scan(&base.Slug, &base.Name, &base.LoadLabel, &movement, &dumbbells, &base.targets, &visits); err != nil {
			return nil, err
		}
		if slices.Contains(prefs.AvoidExercises, base.Slug) {
			continue
		}
		base.unit = unit
		if dumbbells {
			base.IncrementLb = prefs.DumbbellIncrementLb
		}
		for _, side := range []string{"unspecified", "left", "right"} {
			base.Side = side
			option, ok := recommend(base, movement, prefs.Progression == "conservative", visits[side])
			if !ok {
				continue
			}
			// Invalidate a previous review on a routine revision, a new working
			// visit, an edit to its evidence or a change to the displayed option.
			data, err := json.Marshal([]any{r.owner, id, revision, unit, option, visits[side]})
			if err != nil {
				return nil, err
			}
			hash := sha256.Sum256(data)
			option.ID = hex.EncodeToString(hash[:])
			out = append(out, option)
		}
	}
	return out, rows.Err()
}

func matchesSide(t routineTarget, side string) bool {
	return t.Kind == "normal" && ((t.Side == nil && side == "unspecified") || (t.Side != nil && *t.Side == side))
}

// Only uniform working prescriptions are comparable. A deliberate weight,
// mixed rep scheme, warm-up or different side must not be silently replaced.
func (s recommendation) repBounds(count int) (int, int, bool) {
	var low, high, n int
	for _, t := range s.targets {
		if !matchesSide(t, s.Side) {
			continue
		}
		if t.WeightLb != nil && *t.WeightLb != s.WeightLb {
			return 0, 0, false
		}
		var minReps, maxReps int
		switch {
		case t.RepMin != nil && t.RepMax != nil:
			minReps, maxReps = *t.RepMin, *t.RepMax
		case t.Reps != nil:
			minReps, maxReps = *t.Reps, *t.Reps
		default:
			return 0, 0, false
		}
		if n > 0 && (low != minReps || high != maxReps) {
			return 0, 0, false
		}
		low, high = minReps, maxReps
		n++
	}
	return low, high, n == count && low > 0 && low <= high
}

func recommend(s recommendation, movement string, conservative bool, visits []workingVisit) (recommendation, bool) {
	if len(visits) == 0 || !visits[0].Complete || len(visits[0].Sets) == 0 {
		return s, false
	}
	sets := visits[0].Sets
	s.WeightLb = sets[0].WeightLb
	low, high, ok := s.repBounds(len(sets))
	if !ok || s.WeightLb <= 0 {
		return s, false
	}
	s.MaxIncreasePercent = 5
	switch movement {
	case "horizontal-press", "horizontal-pull", "vertical-press", "vertical-pull",
		"squat", "hip-hinge", "lunge", "hip-thrust":
		s.MaxIncreasePercent = 10
	}
	if conservative {
		s.MaxIncreasePercent /= 2
	}

	fewest := 0
	hard, allEasy, aboveRange := false, true, false
	for i, set := range sets {
		if set.WeightLb != s.WeightLb || set.Reps < low || set.Effort == "" || !ValidEffort(&set.Effort) {
			return s, false
		}
		hard = hard || set.Effort == "hard"
		allEasy = allEasy && set.Effort == "easy"
		aboveRange = aboveRange || set.Reps > high
		s.LastReps = append(s.LastReps, set.Reps)
		if set.Reps < sets[fewest].Reps {
			fewest = i
		}
	}

	s.Action = "hold"
	switch {
	case hard:
		s.Reason = "A working set felt hard. Keep your current target."
	case conservative && !allEasy:
		s.Reason = "Conservative progression waits until every set feels easy."
	case sets[fewest].Reps < high:
		if aboveRange {
			// An exact prescription must not carry over reps above the range.
			return s, false
		}
		s.Action = "reps"
		s.NextReps = slices.Clone(s.LastReps)
		s.NextReps[fewest]++
		s.Reason = "Try one more rep at the same weight."
	case len(visits) < 2 || !visits[1].Complete || len(visits[1].Sets) != len(sets) ||
		!metTarget(visits[1].Sets, s.WeightLb, high, conservative):
		s.Reason = "Repeat this result before increasing the weight."
	default:
		s.Action = "weight"
		s.Reason = "You reached your rep target two sessions in a row."
	}
	return s, true
}

func metTarget(sets []workingSet, weight float64, reps int, conservative bool) bool {
	for _, set := range sets {
		if set.WeightLb != weight || set.Reps < reps || !(set.Effort == "easy" || (!conservative && set.Effort == "just_right")) {
			return false
		}
	}
	return true
}

// The device knows the local equipment increment and personal limit. Enforce
// the progression ceiling in the account's display unit, including kg rounding.
func (s recommendation) validStep(next float64) bool {
	if next <= s.WeightLb || next > 9999.99 || math.Round(next*100)/100 != next {
		return false
	}
	scale := 100.0
	if s.unit == "kg" {
		scale *= 0.45359237
	}
	base, proposed := math.Round(s.WeightLb*scale), math.Round(next*scale)
	return proposed > base && (proposed-base)*100 <= base*s.MaxIncreasePercent
}

func selectedTargets(options []recommendation, selections []recommendationSelection) (map[string][]routineTarget, error) {
	byID := make(map[string]recommendation, len(options))
	for _, option := range options {
		byID[option.ID] = option
	}
	adjusted := make(map[string][]routineTarget)
	for _, selection := range selections {
		s, ok := byID[selection.ID]
		if !ok {
			return nil, conflict("Your adjustments changed. Review them again or start without changes.")
		}
		delete(byID, selection.ID)
		switch s.Action {
		case "weight":
			if selection.WeightLb == nil || !s.validStep(*selection.WeightLb) {
				return nil, invalid("Choose an available weight within the suggested increase.")
			}
		case "reps":
			if selection.WeightLb != nil {
				return nil, invalid("Keep the same weight for a rep increase.")
			}
		default:
			return nil, invalid("Only choose a suggested weight or rep increase.")
		}

		targets := adjusted[s.Slug]
		if targets == nil {
			targets = slices.Clone(s.targets)
		}
		n := 0
		for i, t := range targets {
			if !matchesSide(t, s.Side) {
				continue
			}
			targets[i].Reviewed = true
			if s.Action == "weight" {
				targets[i].WeightLb = selection.WeightLb
			} else {
				targets[i].WeightLb = &s.WeightLb
				targets[i].Reps = &s.NextReps[n]
				targets[i].RepMin, targets[i].RepMax = nil, nil
			}
			n++
		}
		adjusted[s.Slug] = targets
	}
	return adjusted, nil
}
