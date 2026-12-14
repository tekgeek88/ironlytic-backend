package workout

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestTrainingPreferencesValidation(t *testing.T) {
	empty, _, err := DecodeTrainingPreferences([]byte("{}"))
	if err != nil || !empty.Empty() || empty.Revision() == "" {
		t.Fatal("an empty profile must be supported", err)
	}
	const body = `{"goal":"muscle","experience":"beginner","daysPerWeek":5,"minutes":45,"location":"home",
      "equipment":["dumbbells","bench"],"progression":"conservative","dumbbellIncrementLb":5.511556554621939,
      "preferredExercises":["push-up","dumbbell-bench-press"],"avoidExercises":["pull-up"],"revision":"last"}`
	prefs, rev, err := DecodeTrainingPreferences([]byte(body))
	if err != nil || rev != "last" || prefs.Empty() || prefs.Goal != "muscle" || prefs.Experience != "beginner" ||
		prefs.DaysPerWeek != 5 || prefs.Minutes != 45 || prefs.Location != "home" || prefs.DumbbellIncrementLb != 5.511556554621939 ||
		prefs.Progression != "conservative" || !slices.Equal(prefs.Equipment, []string{"bench", "dumbbells"}) ||
		!slices.Equal(prefs.PreferredExercises, []string{"dumbbell-bench-press", "push-up"}) || !slices.Equal(prefs.AvoidExercises, []string{"pull-up"}) {
		t.Fatalf("incorrect preferences %+v, revision %q, error %v", prefs, rev, err)
	}
	encoded, err := json.Marshal(prefs)
	if err != nil {
		t.Fatal(err)
	}
	normalized, revision, err := DecodeTrainingPreferences(encoded)
	if err != nil || revision != "" || normalized.Revision() != prefs.Revision() || normalized.Revision() == empty.Revision() {
		t.Fatal("revision must cover normalized data only", err)
	}
	for _, invalid := range []string{
		`null`, `{}` + `{}`, `{"owner":"foreign"}`, `{"plannerUseHistory":true}`, `{"goal":"other"}`, `{"experience":"expert"}`,
		`{"location":"park"}`, `{"progression":"rapid"}`, `{"daysPerWeek":0}`, `{"daysPerWeek":8}`, `{"minutes":4}`, `{"minutes":181}`,
		`{"dumbbellIncrementLb":0}`, `{"dumbbellIncrementLb":-1}`, `{"dumbbellIncrementLb":101}`, `{"dumbbellIncrementLb":1e500}`,
		`{"equipment":["bench","bench"]}`, `{"preferredExercises":["bad\u0000"]}`, `{"avoidExercises":["x","x"]}`,
		`{"preferredExercises":["foo"],"avoidExercises":["foo"]}`,
		`{"equipment":[` + strings.Repeat(`"x",`, 100) + `"y"]}`,
		`{"goal":"` + strings.Repeat("x", maxTrainingPreferencesBytes) + `"}`,
	} {
		if _, _, err := DecodeTrainingPreferences([]byte(invalid)); err == nil {
			t.Errorf("accepted invalid preferences %.100q", invalid)
		}
	}
}
