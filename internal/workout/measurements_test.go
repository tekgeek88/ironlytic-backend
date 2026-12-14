package workout

import (
	"encoding/json"
	"testing"
)

func TestRepTargetValidation(t *testing.T) {
	tests := []struct {
		name, tracking, input string
		wantPlan, wantActual  bool
	}{
		{"unprescribed", "reps", `{}`, true, false},
		{"exact", "reps", `{"reps":8}`, true, true},
		{"weighted range", "weight_reps", `{"weightLb":20,"repMin":8,"repMax":12}`, true, false},
		{"reps-only range", "reps", `{"repMin":1,"repMax":999}`, true, false},
		{"equal bounds", "reps", `{"repMin":8,"repMax":8}`, true, false},
		{"missing maximum", "reps", `{"repMin":8}`, false, false},
		{"missing minimum", "reps", `{"repMax":12}`, false, false},
		{"reversed", "reps", `{"repMin":12,"repMax":8}`, false, false},
		{"below one", "reps", `{"repMin":0,"repMax":8}`, false, false},
		{"above 999", "reps", `{"repMin":8,"repMax":1000}`, false, false},
		{"fractional", "reps", `{"repMin":8.5,"repMax":12}`, false, false},
		{"mixed exact and range", "reps", `{"reps":8,"repMin":8,"repMax":12}`, false, false},
		{"duration range", "duration", `{"durationSec":15,"repMin":8,"repMax":12}`, false, false},
		{"cardio range", "cardio", `{"durationSec":15,"repMin":8,"repMax":12}`, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var m measurements
			err := json.Unmarshal([]byte(tc.input), &m)
			plan := err == nil && m.validFor(tc.tracking, false, false)
			actual := err == nil && m.validFor(tc.tracking, false, true)
			if plan != tc.wantPlan || actual != tc.wantActual {
				t.Fatalf("planned=%v, actual=%v; want %v, %v", plan, actual, tc.wantPlan, tc.wantActual)
			}
		})
	}
}

func TestValidEffort(t *testing.T) {
	if !ValidEffort(nil) {
		t.Fatal("a set can be unrated")
	}
	for _, value := range []string{"easy", "just_right", "hard"} {
		if !ValidEffort(&value) {
			t.Errorf("rejected valid effort %q", value)
		}
	}
	for _, value := range []string{"", "Easy", "just right", "medium", " hard", "hard "} {
		if ValidEffort(&value) {
			t.Errorf("accepted invalid effort %q", value)
		}
	}
}

func TestLegacyRoutineRetryEncoding(t *testing.T) {
	// Routine creation uses the encoded intent to recognize an identical retry.
	const previous = `{"name":"Curls","sourceWorkoutId":"","exercises":[{"slug":"hammer-curl","targets":[{"weightLb":20,"reps":8,"kind":"normal"}]}]}`
	var in routineInput
	if err := json.Unmarshal([]byte(previous), &in); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(in)
	if err != nil || string(encoded) != previous {
		t.Fatalf("encoding for a previously saved routine changed: %s, %v", encoded, err)
	}
}
