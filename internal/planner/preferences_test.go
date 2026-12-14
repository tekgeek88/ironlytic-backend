package planner

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/tekgeek88/ironlytic-backend/internal/workout"
)

func TestTrainingDefaultsRespectExplicitTimeAndEquipment(t *testing.T) {
	prefs := workout.TrainingPreferences{Minutes: 45, Equipment: []string{"dumbbells", "bench"}}
	for _, test := range []struct {
		modelJSON string
		minutes   int
		equipment []string
	}{
		{`{"minutes":null,"equipment":null}`, 45, prefs.Equipment},
		{`{"minutes":30,"equipment":[]}`, 30, []string{}},
		{`{"minutes":null,"equipment":["bench"]}`, 45, []string{"bench"}},
		{`{"minutes":15,"equipment":null}`, 15, prefs.Equipment},
	} {
		var p constraints
		if err := json.Unmarshal([]byte(test.modelJSON), &p); err != nil {
			t.Fatal(err)
		}
		p.applyDefaults(prefs)
		if p.Minutes != test.minutes || p.Equipment == nil || !slices.Equal(p.Equipment, test.equipment) {
			t.Errorf("model result %s yielded %+v", test.modelJSON, p)
		}
	}
	var empty constraints
	empty.applyDefaults(workout.TrainingPreferences{})
	if empty.Minutes != 30 || empty.Equipment == nil || len(empty.Equipment) != 0 {
		t.Fatal("missing profile should use normal defaults")
	}
}

func TestOnlyEligiblePublicPreferencesEnterDraft(t *testing.T) {
	prefs := workout.TrainingPreferences{
		Goal: "muscle", Experience: "beginner", Location: "home", DaysPerWeek: 4, Progression: "conservative",
		PreferredExercises: []string{"row", "private-lift", "incompatible"},
		AvoidExercises:     []string{"bench", "private-avoid"},
	}
	if defaultsFor(workout.TrainingPreferences{Progression: "conservative", DaysPerWeek: 3}) != nil {
		t.Fatal("irrelevant preferences should not show a prompt")
	}
	defaults, err := json.Marshal(defaultsFor(prefs))
	if err != nil || strings.Contains(string(defaults), "private") {
		t.Fatalf("defaults leaked identifiers: %s", defaults)
	}
	choices, preferred := filterChoices([]exercise{{Slug: "row"}, {Slug: "bench"}, {Slug: "curl"}}, prefs)
	if !slices.Equal(preferred, []string{"row"}) || len(choices) != 2 {
		t.Fatalf("unexpected exercise filter %+v %v", choices, preferred)
	}
	p := constraints{30, "Upper body", []string{"dumbbells"}}
	if validate(draft{"Test", []prescription{{"bench", 3, 8, 12}}}, choices, p) {
		t.Fatal("model returned a lift marked to avoid")
	}
	input := draftInput("Upper body", p, choices, preferred, prefs)
	if len(input) != 6 || input["goal"] != "muscle" || input["experience"] != "beginner" {
		t.Fatalf("missing or unexpected model inputs: %+v", input)
	}
	b, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	for _, blocked := range []string{"bench", "private", "incompatible", "location", "home", "daysPerWeek", "progression", prefs.Revision()} {
		if strings.Contains(string(b), blocked) {
			t.Fatalf("model input included %s", blocked)
		}
	}
	if len(draftInput("Upper body", p, choices, nil, workout.TrainingPreferences{})) != 3 {
		t.Fatal("opted-out draft should contain request, constraints and eligible shared choices only")
	}
}
