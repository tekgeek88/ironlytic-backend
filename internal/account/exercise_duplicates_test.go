package account

import (
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestImportExerciseNameConflicts(t *testing.T) {
	owner := uuid.Must(uuid.NewV4())
	definition := exercise{Slug: "private-first", Name: "Custom Paused Press", Category: "chest", Tracking: "weight_reps", Load: "lb per hand"}
	other := definition
	other.Slug = "private-second"
	other.Name = "CUSTOM--PAUSED PRESS"
	plan := makePlan(owner, &backup{Exercises: []exercise{definition, other}}, &backup{})
	if len(plan.Conflicts) == 0 {
		t.Fatal("normalized duplicates within a backup must not be imported together")
	}
	other.Name = definition.Name
	other.Load = "lb total"
	plan = makePlan(owner, &backup{Exercises: []exercise{definition}}, &backup{Exercises: []exercise{other}})
	if len(plan.Conflicts) == 0 || plan.Skipped.Exercises != 0 {
		t.Fatal("matching name alone must never merge different measurements")
	}
	other.Load = definition.Load
	plan = makePlan(owner, &backup{Exercises: []exercise{definition}}, &backup{Exercises: []exercise{other}})
	if len(plan.Conflicts) != 0 || plan.Skipped.Exercises != 1 || plan.Added.Exercises != 0 {
		t.Fatal("complete identical definitions must retain import compatibility")
	}
	other.Name = "Custom Paused Press Incline"
	plan = makePlan(owner, &backup{Exercises: []exercise{definition, other}}, &backup{})
	if len(plan.Conflicts) != 0 || plan.Added.Exercises != 2 {
		t.Fatal("distinct named variations must remain importable")
	}
}
