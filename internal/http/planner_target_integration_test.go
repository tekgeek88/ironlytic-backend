package http_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestPlannerTargetsUseOnlyComparableCompletedWorkingSets(t *testing.T) {
	call, register := newWorkoutTestAPI(t)
	owner := register("history-planner@example.test")
	other := register("private-history@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	url := "/exercises/goblet-squat/planner-target"
	enabled := url + "?useHistory=true"
	type suggestion struct {
		Day, WorkoutID string
		WeightLb       *float64
		Reps, Sets     int
		Sources        []struct {
			ID     string
			Number int
		}
	}
	decode := func(b []byte) *suggestion {
		t.Helper()
		var result struct{ Suggestion *suggestion }
		if err := json.Unmarshal(b, &result); err != nil {
			t.Fatal(err)
		}
		return result.Suggestion
	}
	path := "/workouts/" + id()
	slugPath := path + "/exercises/goblet-squat"
	call("PUT", path, `{"title":"Evidence"}`, owner, 200)
	call("PUT", slugPath, "{}", owner, 200)
	add := func(path, kind string, weight, reps int) string {
		setID := id()
		call("PUT", path+"/sets/"+setID, fmt.Sprintf(`{"kind":%q,"weightLb":%d,"reps":%d}`, kind, weight, reps), owner, 200)
		return setID
	}
	add(slugPath, "warmup", 10, 12)
	ids := []string{add(slugPath, "normal", 20, 12), add(slugPath, "normal", 20, 12), add(slugPath, "normal", 20, 12)}
	if decode(call("GET", enabled, "", owner, 200).Body.Bytes()) != nil {
		t.Fatal("unfinished session used")
	}
	call("PUT", path+"/finish", "{}", owner, 200)
	if decode(call("GET", url, "", owner, 200).Body.Bytes()) != nil || decode(call("GET", enabled, "", other, 200).Body.Bytes()) != nil {
		t.Fatal("opt-out or ownership violated")
	}
	newer := "/workouts/" + id()
	call("PUT", newer, `{"title":"Warm-ups only"}`, owner, 200)
	call("PUT", newer+"/exercises/goblet-squat", "{}", owner, 200)
	add(newer+"/exercises/goblet-squat", "warmup", 30, 5)
	call("PUT", newer+"/finish", "{}", owner, 200)
	got := decode(call("GET", enabled, "", owner, 200).Body.Bytes())
	if got == nil || got.WeightLb == nil || *got.WeightLb != 20 || got.Reps != 12 || got.Sets != 3 || len(got.Sources) != 3 || got.Day == "" || "/workouts/"+got.WorkoutID != path {
		t.Fatalf("untraceable target: %+v", got)
	}
	for i, s := range got.Sources {
		if s.ID != ids[i] || s.Number != i+1 {
			t.Fatalf("source %+v", s)
		}
	}
	if decode(call("GET", "/exercises/bench-press/planner-target?useHistory=true", "", owner, 200).Body.Bytes()) != nil {
		t.Fatal("unrelated lift given a load")
	}
}
