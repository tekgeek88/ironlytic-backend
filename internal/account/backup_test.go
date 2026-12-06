package account

import (
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid/v5"
)

func TestReadEmptyVersionTwoBackup(t *testing.T) {
	// Empty sections from previously downloaded v2 files can be null or [].
	const exported = `{"schemaVersion":2,"exportedAt":"2026-01-01T00:00:00Z","profile":{"email":"source@example.test"},"categories":null,"exercises":[],"routines":null,"routineExercises":[],"workouts":null,"workoutExercises":[],"plannedSets":null,"sets":[],"completedTargets":null}`
	parse := func(text string) error {
		data, err := decodeBackup([]byte(text))
		if err != nil {
			return err
		}
		return data.assemble(nil, nil)
	}
	if err := parse(exported); err != nil {
		t.Fatalf("valid empty v2 export: %v", err)
	}
	for _, test := range []struct{ name, input string }{
		{"missing section", strings.Replace(exported, `"sets":[],`, "", 1)},
		{"unsupported version", strings.Replace(exported, `"schemaVersion":2`, `"schemaVersion":1`, 1)},
		{"null row", strings.Replace(exported, `"workouts":null`, `"workouts":[null]`, 1)},
		{"trailing JSON", exported + "{}"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := parse(test.input); err == nil {
				t.Fatal("expected an invalid backup")
			}
		})
	}
}

func TestDistinctWorkoutsWithIdenticalStartAndContent(t *testing.T) {
	owner := uuid.Must(uuid.NewV4())
	start := time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC)
	end := start.Add(30 * time.Minute)
	reps := int32(8)
	newSession := func() session {
		workoutID := uuid.Must(uuid.NewV4()).String()
		ref := sessionRef{Workout: workoutID, Slug: "crunch"}
		return session{
			ID: workoutID, Title: "Workout A", Started: start, Ended: &end, Day: "2026-01-02", Zone: "UTC",
			Exercises: []*sessionExercise{{sessionRef: ref, Sets: []*loggedSet{{
				sessionRef: ref, ID: uuid.Must(uuid.NewV4()).String(), Tracking: "reps", Kind: "normal", Reps: &reps,
			}}}},
		}
	}
	src := &backup{Workouts: []session{newSession(), newSession()}}
	want := importCounts{Workouts: 2, Sets: 2}
	first := makePlan(owner, src, &backup{})
	if first.Added != want || len(first.workouts) != 2 || first.workouts[0].ID == first.workouts[1].ID || len(first.Conflicts) > 0 {
		t.Fatalf("fresh destination must retain both sessions: %+v", first.importSummary)
	}
	repeat := makePlan(owner, src, &backup{Workouts: first.workouts})
	if repeat.Skipped != want || repeat.Added != (importCounts{}) || len(repeat.Conflicts) > 0 {
		t.Fatalf("repeated import must identify each session separately: %+v", repeat.importSummary)
	}
	// This independent destination has a single session with matching content and no matching source ID.
	ambiguous := makePlan(owner, src, &backup{Workouts: []session{newSession()}})
	if len(ambiguous.Conflicts) == 0 || ambiguous.Skipped.Workouts > 1 {
		t.Fatalf("one existing session cannot account for two source sessions: %+v", ambiguous.importSummary)
	}
}
