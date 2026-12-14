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
		LastSets       []struct {
			ID           string
			WeightLb     float64
			Number, Reps int
		}
		Sources []struct {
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
	last := add(slugPath, "normal", 25, 9)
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
	if len(got.LastSets) != 4 || got.LastSets[0].ID != ids[0] || got.LastSets[3].ID != last || got.LastSets[3].WeightLb != 25 || got.LastSets[3].Reps != 9 || got.LastSets[3].Number != 4 {
		t.Fatalf("ordered working results should include varied weights and reps only: %+v", got.LastSets)
	}
	for i, s := range got.Sources {
		if s.ID != ids[i] || s.Number != i+1 {
			t.Fatalf("source %+v", s)
		}
	}
	// The persistent account preference also applies to older clients that explicitly request history.
	checkPreference := func(path string, enabled bool) {
		t.Helper()
		var result struct{ PlannerUseHistory *bool }
		body := call("GET", path, "", owner, 200).Body.Bytes()
		if path == "/auth/me" {
			var wrapped struct{ User json.RawMessage }
			if err := json.Unmarshal(body, &wrapped); err != nil {
				t.Fatal(err)
			}
			body = wrapped.User
		}
		if err := json.Unmarshal(body, &result); err != nil || result.PlannerUseHistory == nil || *result.PlannerUseHistory != enabled {
			t.Fatalf("unexpected preference for %s: %s", path, body)
		}
	}
	checkPreference("/planner/options", true)
	call("PUT", "/account/ai-preferences", "{}", owner, 400)
	call("PUT", "/account/ai-preferences", `{"plannerUseHistory":false}`, owner, 200)
	checkPreference("/auth/me", false)
	checkPreference("/planner/options", false)
	if decode(call("GET", enabled, "", owner, 200).Body.Bytes()) != nil {
		t.Fatal("client overrode the disabled profile preference")
	}
	var otherPrefs struct{ PlannerUseHistory bool }
	if err := json.Unmarshal(call("GET", "/planner/options", "", other, 200).Body.Bytes(), &otherPrefs); err != nil || !otherPrefs.PlannerUseHistory {
		t.Fatal("changing history preferences affected another account")
	}
	call("PUT", "/account/ai-preferences", `{"plannerUseHistory":true}`, owner, 200)
	if decode(call("GET", enabled, "", owner, 200).Body.Bytes()) == nil {
		t.Fatal("re-enabled history preference did not restore the target")
	}
	if decode(call("GET", "/exercises/bench-press/planner-target?useHistory=true", "", owner, 200).Body.Bytes()) != nil {
		t.Fatal("unrelated lift given a load")
	}
}
