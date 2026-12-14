package http_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestPreviousSetsByTarget(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner, other := register("previous-owner@example.test"), register("previous-other@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	decode := func(res *httptest.ResponseRecorder, value any) {
		t.Helper()
		if err := json.Unmarshal(res.Body.Bytes(), value); err != nil {
			t.Fatal(err)
		}
	}
	type measured struct {
		Reps, DurationSec int
		WeightLb          float64
		Side, Effort      string
	}
	type comparison struct {
		WorkoutID, Day *string
		ByTargetID     map[string]measured
	}
	previous := func(path, slug string) comparison {
		t.Helper()
		var result comparison
		decode(request("GET", path+"/exercises/"+slug+"/previous-sets", "", owner, 200), &result)
		return result
	}
	targets := func(path string) map[string][]string {
		t.Helper()
		var detail struct {
			Exercises []struct {
				Slug    string
				Targets []struct{ ID string }
			}
		}
		decode(request("GET", path, "", owner, 200), &detail)
		result := map[string][]string{}
		for _, ex := range detail.Exercises {
			for _, target := range ex.Targets {
				result[ex.Slug] = append(result[ex.Slug], target.ID)
			}
		}
		return result
	}
	log := func(path, slug, body string) {
		t.Helper()
		request("PUT", path+"/exercises/"+slug+"/sets/"+id(), body, owner, 200)
	}

	adhocID := id()
	adhoc := "/workouts/" + adhocID
	request("PUT", adhoc, `{"startedAt":"2025-04-01T08:00:00Z"}`, owner, 200)
	request("PUT", adhoc+"/exercises/hammer-curl", "{}", owner, 200)
	if got := previous(adhoc, "hammer-curl"); got.WorkoutID != nil || got.Day != nil || got.ByTargetID == nil || len(got.ByTargetID) != 0 {
		t.Fatalf("unexpected empty history: %+v", got)
	}
	log(adhoc, "hammer-curl", `{"weightLb":25,"reps":8,"kind":"normal"}`)
	log(adhoc, "hammer-curl", `{"weightLb":10,"reps":3,"kind":"warmup","effort":"easy"}`)
	log(adhoc, "hammer-curl", `{"weightLb":25,"reps":7,"kind":"normal","effort":"hard"}`)
	request("PUT", adhoc+"/finish", `{"endedAt":"2025-04-01T08:15:00Z"}`, owner, 200)

	routineID := id()
	request("PUT", "/routines/"+routineID, `{"name":"Upper","exercises":[
		{"slug":"hammer-curl","targets":[{"kind":"warmup","weightLb":10,"reps":5},{"weightLb":25,"reps":8},{"weightLb":25,"reps":8}]},
		{"slug":"side-plank","targets":[{"durationSec":30,"side":"left"},{"durationSec":30,"side":"right"},{"durationSec":30,"side":"left"},{"durationSec":30}]}]}`, owner, 200)
	startRoutine := func(workoutID, start string) string {
		t.Helper()
		path := "/workouts/" + workoutID
		request("PUT", path, fmt.Sprintf(`{"routineId":%q,"startedAt":%q}`, routineID, start), owner, 200)
		return path
	}
	lastID := id()
	last := startRoutine(lastID, "2025-04-01T09:00:00Z")
	lastTargets := targets(last)
	curl := lastTargets["hammer-curl"]
	if got := previous(last, "hammer-curl"); got.WorkoutID == nil || *got.WorkoutID != adhocID ||
		len(got.ByTargetID) != 3 || got.ByTargetID[curl[0]] != (measured{WeightLb: 10, Reps: 3, Effort: "easy"}) ||
		got.ByTargetID[curl[1]] != (measured{WeightLb: 25, Reps: 8}) || got.ByTargetID[curl[2]] != (measured{WeightLb: 25, Reps: 7, Effort: "hard"}) {
		t.Fatalf("ad hoc actual sets should keep order within their kind: %+v", got)
	}
	log(last, "hammer-curl", fmt.Sprintf(`{"weightLb":27.5,"reps":6,"kind":"normal","effort":"just_right","targetId":%q}`, curl[2]))
	// An extra set must not fill either of the two skipped slots.
	log(last, "hammer-curl", `{"weightLb":20,"reps":10,"kind":"normal"}`)
	plank := lastTargets["side-plank"]
	log(last, "side-plank", fmt.Sprintf(`{"durationSec":22,"side":"left","kind":"normal","effort":"hard","targetId":%q}`, plank[2]))
	log(last, "side-plank", fmt.Sprintf(`{"durationSec":29,"side":"right","kind":"normal","targetId":%q}`, plank[1]))
	log(last, "side-plank", fmt.Sprintf(`{"durationSec":31,"side":"right","kind":"normal","targetId":%q}`, plank[3]))
	request("PUT", last+"/finish", `{"endedAt":"2025-04-01T09:15:00Z"}`, owner, 200)

	current := startRoutine(id(), "2025-04-01T10:00:00Z")
	currentTargets := targets(current)
	log(current, "hammer-curl", `{"weightLb":50,"reps":12,"kind":"normal"}`)
	got := previous(current, "hammer-curl")
	if got.WorkoutID == nil || *got.WorkoutID != lastID || got.Day == nil || *got.Day != "2025-04-01" ||
		len(got.ByTargetID) != 1 || got.ByTargetID[currentTargets["hammer-curl"][2]] != (measured{WeightLb: 27.5, Reps: 6, Effort: "just_right"}) {
		t.Fatalf("expected only last session's second working set: %+v", got)
	}
	got = previous(current, "side-plank")
	plank = currentTargets["side-plank"]
	if len(got.ByTargetID) != 2 || got.ByTargetID[plank[1]] != (measured{DurationSec: 29, Side: "right"}) ||
		got.ByTargetID[plank[2]] != (measured{DurationSec: 22, Side: "left", Effort: "hard"}) {
		t.Fatalf("expected matching performed sides, preserving skipped slots: %+v", got)
	}
	var batch map[string]comparison
	decode(request("GET", current+"/previous-sets", "", owner, 200), &batch)
	if len(batch) != 2 || !reflect.DeepEqual(batch["side-plank"], got) || !reflect.DeepEqual(batch["hammer-curl"], previous(current, "hammer-curl")) {
		t.Fatalf("batch should match separate queries: %+v", batch)
	}
	request("GET", current+"/previous-sets", "", other, 404)
	request("GET", current+"/previous-sets", "", nil, 401)
	var empty map[string]comparison
	decode(request("GET", adhoc+"/previous-sets", "", owner, 200), &empty)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("unexpected ad hoc comparisons: %+v", empty)
	}
	request("GET", current+"/exercises/hammer-curl/previous-sets", "", other, 404)
	request("GET", current+"/exercises/hammer-curl/previous-sets", "", nil, 401)
	request("GET", current+"/exercises/bench-press/previous-sets", "", owner, 404)
}
