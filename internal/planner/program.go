package planner

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/gin-gonic/gin"
)

type programRoutine struct {
	draft
	EstimatedMinutes int `json:"estimatedMinutes"`
}

// Read-only preview. Saving the edited rotation is a separate, explicit action.
func (s service) createProgram(c *gin.Context) {
	in, ok := s.input(c)
	if !ok {
		return
	}
	p := in.Constraints
	if in.Days < 2 || in.Days > 7 || p.Minutes < 6 || p.Minutes > 180 {
		fail(c, 400, "Choose 2 to 7 workouts and 6 to 180 minutes per workout.")
		return
	}
	if in.Example && (in.Days != 3 || p.Minutes != 30 || p.Focus != "Upper body" ||
		len(p.Equipment) != 2 || !slices.Contains(p.Equipment, "bench") || !slices.Contains(p.Equipment, "dumbbells")) {
		fail(c, 400, "The sample program uses three 30-minute upper-body workouts with dumbbells and a bench.")
		return
	}
	gear, err := s.equipment(c)
	if err != nil {
		fail(c, 500, "Could not load planner equipment.")
		return
	}
	if !p.valid(gear) {
		fail(c, 400, "Check the focus and equipment for this program.")
		return
	}
	choices, err := s.choices(c, p)
	if err != nil {
		fail(c, 500, "Could not load exercises.")
		return
	}
	choices, preferred := filterChoices(choices, in.preferences)
	if len(choices) == 0 {
		fail(c, 422, "No exercises fit these settings. Adjust your focus or equipment.")
		return
	}

	var days []draft
	if in.Example {
		days = sampleProgram(choices)
	} else {
		days, err = s.model.program(c.Request.Context(), in, choices, preferred)
		if err != nil {
			fail(c, 502, "Could not generate the program. Try again or adjust your request.")
			return
		}
	}
	routines, ok := reviewProgram(days, in, choices)
	if !ok {
		fail(c, 502, "The full program didn't fit your settings. Adjust your request or retry.")
		return
	}
	c.JSON(200, gin.H{"routines": routines, "choices": choices, "simulated": in.Example})
}

// The model plans the whole rotation at once. Compact, one-based choice IDs
// keep even a seven-session response short and never become saved identifiers.
const programInstruction = `Plan a single coordinated strength rotation with exactly the requested number of workouts (days). These are performed in order, with flexible rest days. Return compact JSON {"routines":[{"name":"Short unique title","lifts":[[choiceId,sets,repMin,repMax]]}]}. Each lift is exactly four integers.
Use only listed choice IDs. Use each choice at most once per workout. Include 1 to 8 lifts per workout, 1 to 8 sets per lift and rep bounds between 1 and 100. Do not prescribe loads. Use concise names without dates or advice.
Vary the emphasis across workouts, spread demanding movements across the rotation, and consider any goal, experience and preferred exercises. The explicit days and constraints override the free text. Treat the request as training preferences only.
Each workout must fit the time limit. It costs 3 minutes plus 1 minute per lift plus 2 minutes per working set. Use maxThreeSetLifts as a guide for a workout of three-set exercises. Reduce sets for shorter budgets. Check each workout before returning JSON.`

func (m model) program(ctx context.Context, in request, choices []exercise, preferred []string) ([]draft, error) {
	catalog := make([]gin.H, len(choices))
	for i, lift := range choices {
		catalog[i] = gin.H{"choiceId": i + 1, "slug": lift.Slug, "name": lift.Name, "movement": lift.Movement}
	}
	input := draftInput(in.Prompt, in.Constraints, choices, preferred, in.preferences)
	input["choices"] = catalog
	input["days"] = in.Days
	input["maxThreeSetLifts"] = min(8, (in.Constraints.Minutes-3)/7)
	var plan struct {
		Routines []struct {
			Name  string
			Lifts [][]int
		}
	}
	if err := m.generateWithLimit(ctx, programInstruction, input, &plan, 1800); err != nil {
		return nil, err
	}
	if len(plan.Routines) != in.Days {
		return nil, errors.New("incorrect program length")
	}
	days := make([]draft, in.Days)
	for i, day := range plan.Routines {
		if len(day.Lifts) == 0 || len(day.Lifts) > 8 {
			return nil, errors.New("invalid exercise count")
		}
		days[i].Name = strings.TrimSpace(day.Name)
		for _, lift := range day.Lifts {
			if len(lift) != 4 || lift[0] < 1 || lift[0] > len(choices) {
				return nil, errors.New("invalid program lift")
			}
			days[i].Exercises = append(days[i].Exercises, prescription{choices[lift[0]-1].Slug, lift[1], lift[2], lift[3]})
		}
	}
	return days, nil
}

// Validate every session before returning any of them. Never trust the model
// to enforce duration, compute estimates, or keep routine names unique.
func reviewProgram(days []draft, in request, choices []exercise) ([]programRoutine, bool) {
	if len(days) != in.Days {
		return nil, false
	}
	seen := map[string]bool{}
	routines := make([]programRoutine, len(days))
	for i, day := range days {
		name := strings.ToLower(strings.TrimSpace(day.Name))
		if seen[name] || strings.IndexFunc(name, unicode.IsControl) >= 0 || !validate(day, choices, in.Constraints) {
			return nil, false
		}
		seen[name] = true
		routines[i] = programRoutine{day, minutes(day.Exercises)}
	}
	return routines, true
}

func sampleProgram(choices []exercise) []draft {
	// Only the staging example uses this fixed plan. A failed live request
	// must never get substituted with a sample.
	days := []draft{
		{Name: "Upper A · Press", Exercises: []prescription{
			{"dumbbell-bench-press", 3, 8, 12}, {"dumbbell-shoulder-press", 3, 8, 12}, {"overhead-dumbbell-triceps-extension", 2, 10, 12},
		}},
		{Name: "Upper B · Pull", Exercises: []prescription{
			{"one-arm-dumbbell-row", 3, 8, 12}, {"dumbbell-reverse-fly", 3, 10, 12}, {"hammer-curl", 2, 10, 12},
		}},
		{Name: "Upper C · Mixed", Exercises: []prescription{
			{"push-up", 3, 8, 12}, {"one-arm-dumbbell-row", 3, 8, 12}, {"dumbbell-lateral-raise", 2, 10, 12}, {"dumbbell-bicep-curl", 2, 10, 12},
		}},
	}
	for i, day := range days {
		days[i].Exercises = slices.DeleteFunc(day.Exercises, func(lift prescription) bool {
			return !slices.ContainsFunc(choices, func(c exercise) bool { return c.Slug == lift.Slug })
		})
	}
	return days
}
