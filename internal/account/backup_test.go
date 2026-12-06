package account

import (
	"strings"
	"testing"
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
