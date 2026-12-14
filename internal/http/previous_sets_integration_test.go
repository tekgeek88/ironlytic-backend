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
		WorkoutID, Day            *string
		ByTargetID                map[string]measured
		LastWorkingWeightLbBySide map[string]float64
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
	if got := previous(adhoc, "hammer-curl"); got.WorkoutID != nil || got.Day != nil || got.ByTargetID == nil || len(got.ByTargetID) != 0 || len(got.LastWorkingWeightLbBySide) != 0 {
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
	if got.LastWorkingWeightLbBySide["unspecified"] != 27.5 {
		t.Fatalf("expected the previous working maximum even after a skipped first set: %+v", got)
	}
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
	if len(empty) != 1 || !reflect.DeepEqual(empty["hammer-curl"], previous(adhoc, "hammer-curl")) {
		t.Fatalf("unexpected ad hoc comparisons: %+v", empty)
	}
	request("GET", current+"/exercises/hammer-curl/previous-sets", "", other, 404)
	request("GET", current+"/exercises/hammer-curl/previous-sets", "", nil, 401)
	request("GET", current+"/exercises/bench-press/previous-sets", "", owner, 404)
}

func TestStartingWeightsAcrossRoutines(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner := register("new-routine@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	start := func(day string) string {
		path := "/workouts/" + id()
		request("PUT", path, `{"startedAt":"2025-12-`+day+`T08:00:00Z"}`, owner, 200)
		request("PUT", path+"/exercises/dumbbell-bench-press", "{}", owner, 200)
		return path
	}
	log := func(path, exercise, body string) {
		request("PUT", path+"/exercises/"+exercise+"/sets/"+id(), body, owner, 200)
	}
	older := start("05")
	log(older, "dumbbell-bench-press", `{"kind":"normal","weightLb":35,"reps":5}`)
	request("PUT", older+"/finish", `{"endedAt":"2025-12-05T08:20:00Z"}`, owner, 200)
	last := start("11")
	for _, weight := range []int{15, 20, 17} {
		log(last, "dumbbell-bench-press", fmt.Sprintf(`{"kind":"normal","weightLb":%d,"reps":10}`, weight))
	}
	request("PUT", last+"/exercises/one-arm-dumbbell-row", "{}", owner, 200)
	log(last, "one-arm-dumbbell-row", `{"kind":"normal","weightLb":15,"reps":8,"side":"left"}`)
	log(last, "one-arm-dumbbell-row", `{"kind":"normal","weightLb":25,"reps":8,"side":"right"}`)
	request("PUT", last+"/finish", `{"endedAt":"2025-12-11T08:20:00Z"}`, owner, 200)
	warmup := start("12")
	log(warmup, "dumbbell-bench-press", `{"kind":"warmup","weightLb":30,"reps":3}`)
	request("PUT", warmup+"/finish", `{"endedAt":"2025-12-12T08:20:00Z"}`, owner, 200)

	routine := id()
	request("PUT", "/routines/"+routine, `{"name":"New upper body","exercises":[
		{"slug":"dumbbell-bench-press","targets":[{"repMin":8,"repMax":12}]},
		{"slug":"one-arm-dumbbell-row","targets":[{"reps":8,"side":"left"},{"reps":8,"side":"right"}]}]}`, owner, 200)
	current := "/workouts/" + id()
	request("PUT", current, fmt.Sprintf(`{"routineId":%q,"startedAt":"2025-12-13T08:00:00Z"}`, routine), owner, 200)
	var batch map[string]struct {
		ByTargetID                map[string]json.RawMessage
		LastWorkingWeightLbBySide map[string]float64
	}
	if err := json.Unmarshal(request("GET", current+"/previous-sets", "", owner, 200).Body.Bytes(), &batch); err != nil {
		t.Fatal(err)
	}
	bench := batch["dumbbell-bench-press"]
	if len(bench.ByTargetID) != 0 || bench.LastWorkingWeightLbBySide["unspecified"] != 20 {
		t.Fatalf("expected 20 lb per hand without inventing a matching set: %+v", bench)
	}
	if sides := batch["one-arm-dumbbell-row"].LastWorkingWeightLbBySide; !reflect.DeepEqual(sides, map[string]float64{"left": 15, "right": 25}) {
		t.Fatalf("starting weights crossed sides: %+v", sides)
	}
}

func TestScratchAndRepeatWorkoutValues(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner := register("repeating@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	firstID := id()
	first := "/workouts/" + firstID
	slug := "dumbbell-reverse-fly"
	for day, path := range []string{first, "/workouts/" + id(), "/workouts/" + id()} {
		request("PUT", path, fmt.Sprintf(`{"startedAt":"2025-02-0%dT08:00:00Z"}`, day+1), owner, 200)
		request("PUT", path+"/exercises/"+slug, "{}", owner, 200)
		if day == 2 {
			var history map[string]struct {
				LastWorkingWeightLbBySide                              map[string]float64
				LastWorkingSessionBySide, PreviousWorkingSessionBySide map[string]struct {
					Complete bool
					Sets     []struct {
						Reps   int
						Effort string
					}
				}
			}
			if err := json.Unmarshal(request("GET", path+"/previous-sets", "", owner, 200).Body.Bytes(), &history); err != nil {
				t.Fatal(err)
			}
			h := history[slug]
			recent, older := h.LastWorkingSessionBySide["unspecified"], h.PreviousWorkingSessionBySide["unspecified"]
			if h.LastWorkingWeightLbBySide["unspecified"] != 15 || !recent.Complete || !older.Complete ||
				len(recent.Sets) != 2 || len(older.Sets) != 2 || older.Sets[1].Reps != 9 || recent.Sets[0].Effort != "easy" {
				t.Fatalf("scratch history lost sessions: %+v", h)
			}
			request("DELETE", path, "", owner, 200)
			break
		}
		for _, set := range []string{
			`{"kind":"normal","weightLb":10,"reps":12,"effort":"easy","note":"do not repeat"}`,
			`{"kind":"warmup","weightLb":5,"reps":6}`,
			fmt.Sprintf(`{"kind":"normal","weightLb":%d,"reps":9}`, 14+day),
		} {
			request("PUT", path+"/exercises/"+slug+"/sets/"+id(), set, owner, 200)
		}
		request("PUT", path+"/finish", fmt.Sprintf(`{"endedAt":"2025-02-0%dT08:15:00Z"}`, day+1), owner, 200)
	}
	repeat := "/workouts/" + id()
	for range 2 {
		request("PUT", repeat, fmt.Sprintf(`{"repeatId":%q}`, firstID), owner, 200)
	}
	var fresh struct {
		SetCount  int
		Exercises []struct {
			Sets    []json.RawMessage
			Targets []struct {
				ID, Kind                     string
				WeightLb                     float64
				Reps                         int
				Note, Effort, CompletedSetID *string
			}
		}
	}
	if err := json.Unmarshal(request("GET", repeat, "", owner, 200).Body.Bytes(), &fresh); err != nil {
		t.Fatal(err)
	}
	if fresh.SetCount != 0 || len(fresh.Exercises) != 1 || len(fresh.Exercises[0].Sets) != 0 {
		t.Fatalf("copied actual sets: %+v", fresh)
	}
	targets := fresh.Exercises[0].Targets
	if len(targets) != 3 || targets[0].Kind != "warmup" || targets[0].WeightLb != 5 || targets[0].Reps != 6 ||
		targets[1].Kind != "normal" || targets[1].WeightLb != 10 || targets[1].Reps != 12 ||
		targets[2].WeightLb != 14 || targets[2].Reps != 9 {
		t.Fatalf("wrong repeated targets: %+v", targets)
	}
	for _, target := range targets {
		if target.ID == "" || target.CompletedSetID != nil || target.Note != nil || target.Effort != nil {
			t.Fatalf("copied feedback or completion: %+v", target)
		}
	}
}

func TestPreviousSetsApplyOnlyRelevantTrainingPreferences(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner := register("progression-profile@example.test")
	request("PUT", "/training-preferences", `{"goal":"strength","progression":"conservative","dumbbellIncrementLb":2.5,"avoidExercises":["hammer-curl"]}`, owner, 200)
	path := "/workouts/" + uuid.Must(uuid.NewV4()).String()
	request("PUT", path, "{}", owner, 200)
	for _, slug := range []string{"hammer-curl", "side-plank"} {
		request("PUT", path+"/exercises/"+slug, "{}", owner, 200)
	}
	var batch map[string]map[string]any
	if err := json.Unmarshal(request("GET", path+"/previous-sets", "", owner, 200).Body.Bytes(), &batch); err != nil {
		t.Fatal(err)
	}
	curl, plank := batch["hammer-curl"], batch["side-plank"]
	if curl["progression"] != "conservative" || curl["incrementLb"] != 2.5 || curl["avoidProgression"] != true ||
		curl["goal"] != nil || plank["incrementLb"] != nil || plank["avoidProgression"] != nil {
		t.Fatalf("unexpected training hints: %+v", batch)
	}
}
