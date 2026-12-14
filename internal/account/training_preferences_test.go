package account

import (
	"fmt"
	"slices"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestTrainingPreferencesImport(t *testing.T) {
	owner := uuid.Must(uuid.NewV4())
	slug := "private-" + uuid.Must(uuid.NewV4()).String()
	const frame = `{"schemaVersion":2,"profile":{},"categories":null,"routines":null,"routineExercises":[],"workouts":null,
        "workoutExercises":[],"plannedSets":null,"sets":[],"completedTargets":null,
        "exercises":[{"slug":%q,"name":"My lift","category_id":"chest","tracking_type":"weight_reps"}],
        "trainingPreferences":%s}`
	decode := func(prefs string) (*backup, error) {
		b, err := decodeBackup([]byte(fmt.Sprintf(frame, slug, prefs)))
		if err != nil {
			return nil, err
		}
		return b, b.assemble(map[string]bool{"chest": true}, map[string]exercise{"bench-press": {Slug: "bench-press"}})
	}
	source, err := decode(fmt.Sprintf(`{"minutes":45,"preferredExercises":[%q],"avoidExercises":["bench-press"]}`, slug))
	if err != nil {
		t.Fatal(err)
	}
	plan := makePlan(owner, source, &backup{})
	if len(plan.Conflicts) > 0 || plan.Added.Training != 1 || plan.training == nil || len(plan.exercises) != 1 || plan.exercises[0].Slug == slug ||
		!slices.Equal(plan.training.PreferredExercises, []string{plan.exercises[0].Slug}) || !slices.Equal(plan.training.AvoidExercises, []string{"bench-press"}) {
		t.Fatalf("private references should follow import IDs: %+v", plan)
	}
	dest := &backup{Exercises: plan.exercises, Training: plan.training}
	if again := makePlan(owner, source, dest); again.Skipped.Training != 1 || again.training != nil || len(again.Conflicts) > 0 {
		t.Fatalf("retry would overwrite preferences: %+v", again)
	}
	dest.Training.Minutes = 30
	if conflict := makePlan(owner, source, dest); len(conflict.Conflicts) == 0 || conflict.training != nil {
		t.Fatalf("different preferences must not overwrite the destination: %+v", conflict)
	}
	if older := makePlan(owner, &backup{}, dest); older.training != nil || len(older.Conflicts) > 0 {
		t.Fatal("legacy backup should keep existing preferences")
	}
	for _, bad := range []string{`{"preferredExercises":["unknown"]}`, `{"minutes":200}`, `{"avoidExercises":["bench-press"],"preferredExercises":["bench-press"]}`} {
		if _, err := decode(bad); err == nil {
			t.Errorf("accepted invalid training preferences %s", bad)
		}
	}
}
