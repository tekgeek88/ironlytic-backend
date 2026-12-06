package http_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestRoutineRotationAndPerformedTargets(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner, other := register("routine-owner@example.test"), register("routine-other@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	decode := func(res *httptest.ResponseRecorder, v any) {
		t.Helper()
		if err := json.Unmarshal(res.Body.Bytes(), v); err != nil {
			t.Fatal(err)
		}
	}
	type target struct {
		ID, CompletedSetID, Kind          string
		WeightLb                          float64
		Reps, RepMin, RepMax, DurationSec int
		DistanceM                         float64
	}
	type exercise struct {
		Slug    string
		Targets []target
		Sets    []struct{ ID string }
	}
	type routine struct {
		ID, Name  string
		Exercises []exercise
	}
	routines := func(who *http.Cookie) (string, []routine) {
		t.Helper()
		var got struct {
			NextRoutineID string
			Routines      []routine
		}
		decode(request("GET", "/routines", "", who, 200), &got)
		return got.NextRoutineID, got.Routines
	}
	workout := func(path string) (int, []exercise) {
		t.Helper()
		var got struct {
			SetCount  int
			Exercises []exercise
		}
		decode(request("GET", path, "", owner, 200), &got)
		return got.SetCount, got.Exercises
	}
	upperID, cardioID := id(), id()
	upper := `{"name":"Upper","exercises":[{"slug":"hammer-curl","targets":[{"kind":"normal","weightLb":25,"repMin":8,"repMax":12},{"kind":"normal","weightLb":25,"reps":8},{"kind":"normal","weightLb":25,"reps":8}]}]}`
	isRange := func(s target) bool { return s.RepMin == 8 && s.RepMax == 12 && s.Reps == 0 }
	cardio := `{"name":"Cardio","exercises":[{"slug":"rowing-machine","targets":[{"kind":"normal","durationSec":90,"distanceM":250}]},{"slug":"side-plank","targets":[{"durationSec":30,"side":"left"}]}]}`
	request("GET", "/routines", "", nil, 401)
	request("PUT", "/routines/"+upperID, strings.Replace(upper, `"repMax":12`, `"repMax":6`, 1), owner, 400)
	request("PUT", "/routines/"+upperID, upper, owner, 200)
	request("PUT", "/routines/"+upperID, upper, owner, 200)
	request("PUT", "/routines/"+upperID, strings.Replace(upper, `"repMax":12`, `"repMax":13`, 1), owner, 409)
	request("PUT", "/routines/"+upperID, cardio, owner, 409)
	request("PUT", "/routines/"+cardioID, cardio, owner, 200)
	request("PUT", "/routines/"+id(), `{"name":"Bad","exercises":[{"slug":"crunch","targets":[{"weightLb":25}]}]}`, owner, 400)
	if next, rs := routines(owner); next != upperID || len(rs) != 2 || len(rs[0].Exercises[0].Targets) != 3 || !isRange(rs[0].Exercises[0].Targets[0]) {
		t.Fatalf("unexpected initial rotation: %s %+v", next, rs)
	}
	if _, rs := routines(other); len(rs) != 0 {
		t.Fatal("other account saw routines")
	}
	startRoutine := func(routineID string) string { return fmt.Sprintf(`{"routineId":%q}`, routineID) }
	path := "/workouts/" + id()
	request("PUT", path, startRoutine(upperID), other, 404)
	request("PUT", path, startRoutine(upperID), owner, 200)
	request("PUT", path, startRoutine(upperID), owner, 200)
	request("PUT", path, startRoutine(cardioID), owner, 409)
	request("PUT", "/workouts/"+id(), startRoutine(cardioID), owner, 409)
	request("PUT", path+"/finish", "{}", owner, 400)
	n, ex := workout(path)
	if n != 0 || len(ex) != 1 || len(ex[0].Targets) != 3 || !isRange(ex[0].Targets[0]) || len(ex[0].Sets) != 0 {
		t.Fatalf("expected 3 planned and zero recorded: %d %+v", n, ex)
	}
	actual := func(targetID string, reps int) string {
		return fmt.Sprintf(`{"targetId":%q,"weightLb":25,"reps":%d,"kind":"normal"}`, targetID, reps)
	}
	first, second := id(), id()
	prefix := path + "/exercises/hammer-curl/sets/"
	request("PUT", prefix+first, `{"kind":"normal","weightLb":25,"reps":7,"repMin":8,"repMax":12}`, owner, 400)
	request("PUT", prefix+first, actual(ex[0].Targets[0].ID, 7), owner, 200)
	request("PUT", prefix+first, actual(ex[0].Targets[0].ID, 7), owner, 200)
	request("PUT", prefix+id(), actual(ex[0].Targets[0].ID, 8), owner, 409)
	request("PUT", prefix+first, actual(ex[0].Targets[1].ID, 8), owner, 409)
	request("PUT", prefix+id(), actual(id(), 8), owner, 409)
	request("PUT", prefix+second, actual(ex[0].Targets[1].ID, 6), owner, 200)
	request("DELETE", prefix+second+"?revision=1", "", owner, 200)
	request("PUT", prefix+second, actual(ex[0].Targets[1].ID, 6), owner, 409)
	second = id()
	request("PUT", prefix+second, actual(ex[0].Targets[1].ID, 6), owner, 200)
	n, ex = workout(path)
	if n != 2 || ex[0].Targets[0].CompletedSetID != first || ex[0].Targets[1].CompletedSetID != second || ex[0].Targets[2].CompletedSetID != "" {
		t.Fatalf("unexpected completions: %d %+v", n, ex)
	}
	request("PUT", path+"/finish", "{}", owner, 200)
	var history struct{ Points []struct{ Reps int } }
	decode(request("GET", "/exercises/hammer-curl/history", "", owner, 200), &history)
	if len(history.Points) != 1 || history.Points[0].Reps != 7 {
		t.Fatalf("expected progress to reflect the 7 actual reps: %+v", history)
	}
	var export struct {
		PlannedSets []struct{ Prescription target }
		Sets        []struct{ Reps int }
	}
	decode(request("GET", "/account/export", "", owner, 200), &export)
	if len(export.PlannedSets) != 3 || !isRange(export.PlannedSets[0].Prescription) || len(export.Sets) != 2 || export.Sets[0].Reps != 7 {
		t.Fatalf("expected range and recorded reps in export: %+v", export)
	}
	if next, rs := routines(owner); next != cardioID || rs[0].Exercises[0].Targets[1].Reps != 8 {
		t.Fatalf("finished routine changed blueprint or rotation: %s %+v", next, rs)
	}
	// Finishing an independent session doesn't advance the routine rotation.
	independent := "/workouts/" + id()
	request("PUT", independent, `{"title":"Bonus"}`, owner, 200)
	request("PUT", independent+"/exercises/crunch", "{}", owner, 200)
	request("PUT", independent+"/exercises/crunch/sets/"+id(), `{"reps":10,"kind":"normal"}`, owner, 200)
	request("PUT", independent+"/finish", "{}", owner, 200)
	if next, _ := routines(owner); next != cardioID {
		t.Fatalf("independent session unexpectedly advanced rotation to %s", next)
	}
	cardioWorkout := "/workouts/" + id()
	request("PUT", cardioWorkout, startRoutine(cardioID), owner, 200)
	_, ex = workout(cardioWorkout)
	if len(ex) != 2 || ex[0].Slug != "rowing-machine" || ex[0].Targets[0].DurationSec != 90 || ex[0].Targets[0].DistanceM != 250 || ex[1].Slug != "side-plank" {
		t.Fatalf("wrong typed planned exercise order: %+v", ex)
	}
	request("PUT", cardioWorkout+"/exercises/rowing-machine/sets/"+id(), fmt.Sprintf(`{"kind":"normal","targetId":%q,"durationSec":88,"distanceM":255}`, ex[0].Targets[0].ID), owner, 200)
	request("PUT", cardioWorkout+"/finish", "{}", owner, 200)
	if next, _ := routines(owner); next != upperID {
		t.Fatal("rotation failed to wrap")
	}
	// Copy actual performed values, excluding the skipped third row.
	sourceID := path[len("/workouts/"):]
	copyID := id()
	source := fmt.Sprintf(`{"sourceWorkoutId":%q}`, sourceID)
	request("PUT", "/routines/"+copyID, source, other, 404)
	request("PUT", "/routines/"+copyID, source, owner, 409)
	source = fmt.Sprintf(`{"name":"Upper copy","sourceWorkoutId":%q}`, sourceID)
	request("PUT", "/routines/"+copyID, source, owner, 200)
	request("PUT", "/routines/"+copyID, source, owner, 200)
	_, rs := routines(owner)
	if len(rs) != 3 || rs[2].Name != "Upper copy" || len(rs[2].Exercises[0].Targets) != 2 || rs[2].Exercises[0].Targets[1].Reps != 6 {
		t.Fatalf("copied targets: %+v", rs)
	}
	if copied := rs[2].Exercises[0].Targets[0]; copied.Reps != 7 || copied.RepMin != 0 || copied.RepMax != 0 {
		t.Fatalf("expected a copy of the performed set: %+v", copied)
	}
	again := "/workouts/" + id()
	request("PUT", again, startRoutine(upperID), owner, 200)
	n, ex = workout(again)
	if n != 0 || len(ex[0].Targets) != 3 || !isRange(ex[0].Targets[0]) || ex[0].Targets[1].Reps != 8 || ex[0].Targets[0].CompletedSetID != "" {
		t.Fatalf("unexpected repeated routine: %d %+v", n, ex)
	}
}

func TestRoutinePrivateDefinitionsAndArchivedStarts(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner, other := register("routines-archive@example.test"), register("routines-foreign@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	var ex struct{ Slug string }
	res := request("POST", "/exercises", `{"name":"Cable Supinated Curls","categoryId":"biceps","trackingType":"weight_reps"}`, owner, 200)
	if err := json.Unmarshal(res.Body.Bytes(), &ex); err != nil || ex.Slug == "" {
		t.Fatalf("invalid private definition: %+v, %v", ex, err)
	}
	routineID := id()
	path := "/routines/" + routineID
	body := fmt.Sprintf(`{"name":"Custom curls","exercises":[{"slug":%q,"targets":[{"reps":8}]}]}`, ex.Slug)
	request("PUT", path, body, other, 404)
	request("PUT", path, body, owner, 200)
	request("PATCH", "/exercises/"+ex.Slug, `{"archived":true}`, owner, 200)
	workoutPath := "/workouts/" + id()
	start := fmt.Sprintf(`{"routineId":%q}`, routineID)
	request("PUT", workoutPath, start, owner, 409)
	request("GET", workoutPath, "", owner, 404)
	request("PATCH", "/exercises/"+ex.Slug, `{"archived":false}`, owner, 200)
	request("PUT", workoutPath, start, owner, 200)
}

func TestTimedSetsAndRoutineMaintenance(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner, other := register("timer-owner@example.test"), register("timer-other@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	routineID, workoutID := id(), id()
	rt, w := "/routines/"+routineID, "/workouts/"+workoutID
	plan := `{"name":"A","exercises":[{"slug":"hammer-curl","targets":[{"kind":"warmup","reps":5},{"repMin":8,"repMax":12,"restSec":75}]}]}`
	request("PUT", rt, plan, owner, 200)
	request("PUT", "/routines/"+id(), strings.Replace(plan, `"A"`, `" a "`, 1), owner, 409)
	request("PUT", "/routines/"+id(), plan, other, 200)
	request("PUT", w, fmt.Sprintf(`{"routineId":%q}`, routineID), owner, 200)
	type detail struct {
		Timer         *struct{ SetID, StartedAt, StoppedAt string }
		SourceRoutine *struct{ Revision int }
		Exercises     []struct {
			Targets []struct {
				ID                      string
				RepMin, RepMax, RestSec int
			}
			Sets []struct {
				TimedStartedAt, LoggedAt string
				RestBeforeSec            *int
			}
		}
	}
	read := func() detail {
		var d detail
		if err := json.Unmarshal(request("GET", w, "", owner, 200).Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	targets := read().Exercises[0].Targets
	sets := w + "/exercises/hammer-curl/sets/"
	warm, work := sets+id(), sets+id()
	logWarm := fmt.Sprintf(`{"weightLb":10,"reps":5,"kind":"warmup","targetId":%q}`, targets[0].ID)
	logWork := fmt.Sprintf(`{"weightLb":25,"reps":9,"kind":"normal","targetId":%q}`, targets[1].ID)
	request("PUT", warm, logWarm, owner, 200)
	timer := work + "/timer"
	start := fmt.Sprintf(`{"kind":"normal","targetId":%q}`, targets[1].ID)
	request("PUT", timer, start, other, 404)
	request("PUT", timer, start, owner, 200)
	started := read().Timer
	if started == nil || started.StartedAt == "" || started.StoppedAt != "" {
		t.Fatalf("bad start: %+v", started)
	}
	request("PUT", timer, start, owner, 200)
	if read().Timer.StartedAt != started.StartedAt {
		t.Fatal("retry restarted timer")
	}
	request("PUT", sets+id()+"/timer", start, owner, 409)
	request("PUT", w+"/finish", "{}", owner, 409)
	request("PUT", timer+"/stop", "{}", owner, 200)
	stopped := read().Timer.StoppedAt
	if stopped == "" {
		t.Fatal("timer did not stop")
	}
	request("PUT", timer+"/stop", "{}", owner, 200)
	request("PUT", work, logWork, owner, 200)
	request("PUT", work, logWork, owner, 200)
	recorded := read()
	actual := recorded.Exercises[0].Sets[1]
	if recorded.Timer != nil || len(recorded.Exercises[0].Sets) != 2 || actual.TimedStartedAt != started.StartedAt || actual.LoggedAt != stopped || actual.RestBeforeSec == nil {
		t.Fatalf("wrong timing: %+v", recorded)
	}
	extra := sets + id() + "/timer"
	request("PUT", extra, `{"kind":"warmup"}`, owner, 200)
	request("DELETE", extra, "", owner, 200)
	request("DELETE", extra, "", owner, 200)
	request("PUT", w+"/finish", "{}", owner, 200)
	update := fmt.Sprintf(`{"sourceWorkoutId":%q,"revision":1,"updateId":%q}`, workoutID, id())
	request("PATCH", rt, update, other, 404)
	request("PATCH", rt, update, owner, 200)
	request("PATCH", rt, update, owner, 200)
	if read().SourceRoutine.Revision != 2 {
		t.Fatal("routine update replay was applied twice")
	}
	request("PATCH", rt, fmt.Sprintf(`{"sourceWorkoutId":%q,"revision":1,"updateId":%q}`, workoutID, id()), owner, 409)
	next := "/workouts/" + id()
	request("PUT", next, fmt.Sprintf(`{"routineId":%q}`, routineID), owner, 200)
	var updated detail
	if err := json.Unmarshal(request("GET", next, "", owner, 200).Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if target := updated.Exercises[0].Targets[1]; target.RepMin != 8 || target.RepMax != 12 || target.RestSec != 75 {
		t.Fatalf("lost target range or rest: %+v", target)
	}
	rename := rt + "/name"
	renameBody := `{"previousName":"A","name":"  Renamed A  "}`
	request("PUT", rename, renameBody, other, 404)
	request("PUT", rename, `{"previousName":"A","name":" "}`, owner, 400)
	request("PUT", "/routines/"+id(), strings.Replace(plan, `"A"`, `"Taken"`, 1), owner, 200)
	request("PUT", rename, `{"previousName":"A","name":" taken "}`, owner, 409)
	request("PUT", rename, renameBody, owner, 200)
	request("PUT", rename, renameBody, owner, 200)
	request("PUT", rename, `{"previousName":"A","name":"Stale edit"}`, owner, 409)
	if history := request("GET", w, "", owner, 200).Body.String(); !strings.Contains(history, `"title":"A"`) || !strings.Contains(history, `"name":"Renamed A"`) {
		t.Fatal("renaming should preserve the logged workout title and update its linked routine name")
	}
	request("DELETE", rt, "", other, 200)
	request("DELETE", rt, "", owner, 200)
	if remaining := read(); remaining.SourceRoutine != nil || len(remaining.Exercises[0].Sets) != 2 || len(remaining.Exercises[0].Targets) != 2 {
		t.Fatalf("delete lost history: %+v", remaining)
	}
	request("GET", next, "", owner, 200)
	request("PUT", "/routines/"+id(), plan, owner, 200)
}

func TestEditRoutinePlanInPlace(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner, other := register("plan-editor@example.test"), register("other-plan-editor@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	routineID := id()
	path := "/routines/" + routineID
	original := `{"name":"Workout A","exercises":[{"slug":"hammer-curl","targets":[{"kind":"warmup","weightLb":15,"reps":8},{"weightLb":25,"reps":8}]},{"slug":"crunch","targets":[]}]}`
	request("PUT", path, original, owner, 200)
	start := func() string {
		w := "/workouts/" + id()
		request("PUT", w, fmt.Sprintf(`{"routineId":%q}`, routineID), owner, 200)
		return w
	}
	w := start()
	read := func(path string) string { return request("GET", path, "", owner, 200).Body.String() }
	before := read(w)
	plan := `{"revision":1,"name":"Revised A","exercises":[{"slug":"crunch","targets":[{"reps":12}]},{"slug":"hammer-curl","targets":[{"kind":"warmup","weightLb":15,"reps":8},{"weightLb":30,"repMin":8,"repMax":12,"restSec":75}]},{"slug":"side-plank","targets":[{"durationSec":30,"side":"left"}]}]}`
	request("PUT", path+"/plan", plan, other, 404)
	request("PUT", path+"/plan", strings.Replace(plan, "side-plank", "unknown-slug", 1), owner, 404)
	if got := read("/routines"); !strings.Contains(got, `"revision":1`) || strings.Contains(got, "Revised A") {
		t.Fatal("invalid plan partially modified the routine")
	}
	request("PUT", path+"/plan", plan, owner, 200)
	request("PUT", path+"/plan", plan, owner, 200)
	request("PUT", path+"/plan", strings.Replace(plan, "Revised A", "Stale edit", 1), owner, 409)
	exercises := func(body string) json.RawMessage {
		var result struct{ Exercises json.RawMessage }
		if err := json.Unmarshal([]byte(body), &result); err != nil {
			t.Fatal(err)
		}
		return result.Exercises
	}
	if string(exercises(before)) != string(exercises(read(w))) {
		t.Fatal("editing changed the active workout snapshot")
	}
	request("PUT", w+"/exercises/hammer-curl/sets/"+id(), `{"weightLb":25,"reps":8,"kind":"normal"}`, owner, 200)
	request("PUT", w+"/finish", "{}", owner, 200)
	finished := string(exercises(read(w)))
	next := start()
	var detail struct {
		Exercises []struct {
			Slug    string
			Targets []struct{ RepMax, RestSec, WeightLb int }
		}
	}
	if err := json.Unmarshal([]byte(read(next)), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Exercises) != 3 || detail.Exercises[0].Slug != "crunch" || detail.Exercises[1].Slug != "hammer-curl" || detail.Exercises[2].Slug != "side-plank" || len(detail.Exercises[1].Targets) != 2 {
		t.Fatalf("wrong exercise order or sets: %+v", detail)
	}
	if target := detail.Exercises[1].Targets[1]; target.WeightLb != 30 || target.RepMax != 12 || target.RestSec != 75 {
		t.Fatalf("wrong prescription: %+v", target)
	}
	request("PUT", path+"/plan", `{"revision":2,"name":"Revised A","exercises":[{"slug":"crunch","targets":[]}]}`, owner, 200)
	if string(exercises(read(w))) != finished || !strings.Contains(read("/routines"), `"revision":3`) {
		t.Fatal("removing exercises changed a finished workout or skipped the revision check")
	}
}
