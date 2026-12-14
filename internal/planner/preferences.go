package planner

import (
	"slices"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/tekgeek88/ironlytic-backend/internal/domain"
	"github.com/tekgeek88/ironlytic-backend/internal/http/middleware"
	"github.com/tekgeek88/ironlytic-backend/internal/platform/db"
	"github.com/tekgeek88/ironlytic-backend/internal/workout"
)

// Only these defaults appear in the prompt UI. Exercise identifiers, which
// can include private lifts, stay on the server until matched to public choices.
type trainingDefaults struct {
	Revision       string   `json:"revision"`
	Goal           string   `json:"goal,omitempty"`
	Experience     string   `json:"experience,omitempty"`
	DaysPerWeek    int      `json:"daysPerWeek,omitempty"`
	Minutes        int      `json:"minutes,omitempty"`
	Equipment      []string `json:"equipment,omitempty"`
	PreferredCount int      `json:"preferredCount,omitempty"`
	AvoidCount     int      `json:"avoidCount,omitempty"`
}

func defaultsFor(p workout.TrainingPreferences) *trainingDefaults {
	if p.Goal == "" && p.Experience == "" && p.Minutes == 0 && len(p.Equipment) == 0 &&
		len(p.PreferredExercises) == 0 && len(p.AvoidExercises) == 0 {
		return nil
	}
	return &trainingDefaults{Revision: p.Revision(), Goal: p.Goal, Experience: p.Experience, Minutes: p.Minutes,
		Equipment: p.Equipment, PreferredCount: len(p.PreferredExercises), AvoidCount: len(p.AvoidExercises)}
}

// Release the scoped connection before waiting for a model response.
func (s service) preferences(c *gin.Context) (workout.TrainingPreferences, error) {
	var prefs workout.TrainingPreferences
	ctx := c.Request.Context()
	user := c.MustGet(middleware.CurrentUserKey).(*domain.User)
	err := db.WithScope(ctx, s.db, "ironlytic.owner_id", user.ID.String(), func(tx pgx.Tx) error {
		var err error
		prefs, err = workout.LoadTrainingPreferences(ctx, tx, user.ID)
		return err
	})
	return prefs, err
}

// The model uses null for an omitted value. An explicit [] means bodyweight only.
func (p *constraints) applyDefaults(prefs workout.TrainingPreferences) {
	if p.Minutes == 0 {
		p.Minutes = prefs.Minutes
		if p.Minutes == 0 {
			p.Minutes = 30
		}
	}
	if p.Equipment == nil {
		p.Equipment = append([]string{}, prefs.Equipment...)
	}
}

// Only the intersection with eligible shared choices can appear in the model's
// input or swap menu. Avoided lifts also fail validation if the model invents one.
func filterChoices(choices []exercise, prefs workout.TrainingPreferences) ([]exercise, []string) {
	var preferred []string
	choices = slices.DeleteFunc(choices, func(e exercise) bool {
		return slices.Contains(prefs.AvoidExercises, e.Slug)
	})
	for _, e := range choices {
		if slices.Contains(prefs.PreferredExercises, e.Slug) {
			preferred = append(preferred, e.Slug)
		}
	}
	return choices, preferred
}

func draftInput(prompt string, p constraints, choices []exercise, preferred []string, prefs workout.TrainingPreferences) gin.H {
	input := gin.H{"request": prompt, "constraints": p, "choices": choices}
	if prefs.Goal != "" {
		input["goal"] = prefs.Goal
	}
	if prefs.Experience != "" {
		input["experience"] = prefs.Experience
	}
	if len(preferred) != 0 {
		input["preferred"] = preferred
	}
	return input
}
