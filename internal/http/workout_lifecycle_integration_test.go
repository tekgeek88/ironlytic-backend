package http_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestDiscardActiveWorkout(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner, other := register("discard@example.test"), register("other-discard@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	routine, path := id(), "/workouts/"+id()
	request("PUT", "/routines/"+routine, `{"name":"Upper","exercises":[{"slug":"hammer-curl","targets":[{"reps":8}]}]}`, owner, 200)
	start := fmt.Sprintf(`{"routineId":%q}`, routine)
	request("PUT", path, start, owner, 200)
	target := importResponse[importWorkout](t, request("GET", path, "", owner, 200)).Exercises[0].Targets[0].ID
	sets := path + "/exercises/hammer-curl/sets/"
	request("PUT", sets+id(), fmt.Sprintf(`{"targetId":%q,"kind":"normal","weightLb":25,"reps":8}`, target), owner, 200)
	request("DELETE", path, "", owner, 409)
	confirm := path + "/discard"
	const one = `{"expectedSetCount":1}`
	request("PUT", confirm, one, nil, 401)
	request("PUT", confirm, one, other, 200) // Same idempotent result as an already-absent workout.
	for _, body := range []string{"{}", `{"expectedSetCount":null}`, `{"expectedSetCount":-1}`, `{"expectedSetCount":1.5}`} {
		request("PUT", confirm, body, owner, 400)
	}
	request("PUT", confirm, `{"expectedSetCount":0}`, owner, 409)

	// A second device logs another set while the confirmation is visible.
	extra := sets + id()
	request("PUT", extra, `{"kind":"warmup","weightLb":10,"reps":8}`, owner, 200)
	request("PUT", confirm, one, owner, 409)
	if d := importResponse[importWorkout](t, request("GET", path, "", owner, 200)); d.SetCount != 2 {
		t.Fatalf("stale confirmation removed sets: %+v", d)
	}
	request("DELETE", extra+"?revision=1", "", owner, 200)
	request("PUT", confirm, one, owner, 200)
	request("PUT", confirm, one, owner, 200)
	request("GET", path, "", owner, 404)
	backup := importResponse[struct {
		Workouts, WorkoutExercises, PlannedSets, CompletedTargets, Sets []any
		Routines, RoutineExercises                                      []any
	}](t, request("GET", "/account/export", "", owner, 200))
	if len(backup.Workouts)+len(backup.WorkoutExercises)+len(backup.PlannedSets)+len(backup.CompletedTargets)+len(backup.Sets) != 0 ||
		len(backup.Routines) != 1 || len(backup.RoutineExercises) != 1 {
		t.Fatalf("discard should remove just the workout and its data: %+v", backup)
	}
	again := "/workouts/" + id()
	request("PUT", again, start, owner, 200)
	if d := importResponse[importWorkout](t, request("GET", again, "", owner, 200)); d.SetCount != 0 || len(d.Exercises[0].Targets) != 1 {
		t.Fatalf("discard changed the routine: %+v", d)
	}
}

func TestFinishedWorkoutExtraSet(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner, other := register("missed@example.test"), register("other-missed@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	path := "/workouts/" + id()
	curl := path + "/exercises/hammer-curl"
	request("PUT", path, `{"startedAt":"2025-06-02T08:00:00Z"}`, owner, 200)
	request("PUT", curl, "{}", owner, 200)
	original, extra := curl+"/sets/"+id(), curl+"/sets/"+id()
	const body = `{"kind":"normal","weightLb":20,"reps":10}`
	const missed = `{"kind":"normal","weightLb":25,"reps":8,"addToFinished":true,"effort":"hard","note":"Forgot this one"}`
	request("PUT", original, body, owner, 200)
	request("PUT", extra, missed, owner, 409)
	request("PUT", path+"/finish", `{"endedAt":"2025-06-02T08:30:00Z","effort":"easy","note":"Good session"}`, owner, 200)
	before := importResponse[importWorkout](t, request("GET", path, "", owner, 200))
	request("PUT", path+"/discard", `{"expectedSetCount":1}`, owner, 409)
	request("PUT", extra, body, owner, 409) // An ordinary late save cannot append after finish.
	request("PUT", extra, missed, nil, 401)
	request("PUT", extra, missed, other, 404)
	request("PUT", path+"/exercises/bench-press/sets/"+id(), missed, owner, 404)
	request("PUT", extra, strings.Replace(missed, "{", `{"revision":1,`, 1), owner, 400)
	request("PUT", extra, strings.Replace(missed, "{", fmt.Sprintf(`{"targetId":%q,`, id()), 1), owner, 400)
	request("PUT", original, missed, owner, 409)
	request("PUT", extra, missed, owner, 200)
	request("PUT", extra, missed, owner, 200)
	request("PUT", extra, strings.Replace(missed, `"reps":8`, `"reps":9`, 1), owner, 409)
	request("PUT", path+"/discard", `{"expectedSetCount":2}`, owner, 409)
	res := request("GET", path, "", owner, 200)
	after := importResponse[importWorkout](t, res)
	if after.StartedAt != before.StartedAt || after.EndedAt != before.EndedAt || after.Day != before.Day ||
		after.SetCount != 2 || after.Exercises[0].Sets[1].Note != "Forgot this one" ||
		!strings.Contains(res.Body.String(), "Good session") {
		t.Fatalf("missed set changed session or duplicated: %+v", after)
	}
	summary := importResponse[struct {
		WorkingSets, DurationSec int
		VolumeLb                 float64
	}](t, request("GET", path+"/summary", "", owner, 200))
	if summary.WorkingSets != 2 || summary.DurationSec != 1800 || summary.VolumeLb != 400 {
		t.Fatalf("missed set missing from summary: %+v", summary)
	}
	points := importResponse[struct {
		Points []struct {
			WeightLb float64
			Day      string
		}
	}](t,
		request("GET", "/exercises/hammer-curl/history", "", owner, 200)).Points
	if len(points) != 2 || points[0].WeightLb != 25 || points[0].Day != before.Day {
		t.Fatalf("missed set missing from original day's history: %+v", points)
	}
	backup := request("GET", "/account/export", "", owner, 200).Body.String()
	report := importResponse[importReport](t, request("POST", "/account/import", backup, other, 200))
	if report.Added.Workouts != 1 || report.Added.Sets != 2 {
		t.Fatalf("could not import completed session: %+v", report)
	}
	request("DELETE", extra+"?revision=1", "", owner, 200)
	request("PUT", extra, missed, owner, 409) // A late retry cannot restore a deleted set.
}

func TestWorkingTargetWarmupCorrections(t *testing.T) {
	pool := newIsolatedRuntimeDB(t)
	request, register := workoutTestClient(t, newWorkoutTestRouter(pool))
	owner := register("warmup-correction@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	routine, workout := id(), id()
	path := "/workouts/" + workout
	request("PUT", "/routines/"+routine, `{"name":"Upper","exercises":[{"slug":"one-arm-dumbbell-row","targets":[
		{"repMin":8,"repMax":12,"side":"left"},{"repMin":8,"repMax":12,"side":"right"},{"repMin":8,"repMax":12,"side":"right"}]}]}`, owner, 200)
	request("PUT", path, fmt.Sprintf(`{"routineId":%q}`, routine), owner, 200)
	read := func() importWorkout {
		t.Helper()
		return importResponse[importWorkout](t, request("GET", path, "", owner, 200))
	}
	check := func(warmups, total int, right1, right2 string) {
		t.Helper()
		d := read()
		planned := d.Exercises[0].Targets
		if d.WarmupCount != warmups || d.SetCount != total || len(planned) != 3 || planned[0].CompletedSetID != "" ||
			planned[1].CompletedSetID != right1 || planned[2].CompletedSetID != right2 || planned[1].RepMin != 8 || planned[1].RepMax != 12 {
			t.Fatalf("wrong working targets or counts: %+v", d)
		}
	}
	targets := read().Exercises[0].Targets
	sets := path + "/exercises/one-arm-dumbbell-row/sets/"
	warm, first, second := id(), id(), id()
	legacy := fmt.Sprintf(`{"targetId":%q,"kind":"warmup","weightLb":10,"reps":8,"side":"right"}`, targets[1].ID)
	request("PUT", sets+warm, legacy, owner, 200)
	request("PUT", sets+warm, legacy, owner, 200)
	check(1, 1, "", "")
	// Simulate an active workout created before the fix. Its first working
	// target should appear available immediately and accept a working set.
	seedLegacyWorkoutRow(t, pool, request("GET", "/auth/me", "", owner, 200), `INSERT INTO workout_target_completions
		(owner_id,workout_id,exercise_slug,target_id,set_id) VALUES($1,$2,'one-arm-dumbbell-row',$3,$4)`, workout, targets[1].ID, warm)
	check(1, 1, "", "")
	working := fmt.Sprintf(`{"targetId":%q,"kind":"normal","weightLb":20,"reps":10,"side":"right"}`, targets[1].ID)
	request("PUT", sets+first, working, owner, 200)
	request("PUT", sets+warm, legacy, owner, 200)
	request("PUT", sets+id(), working, owner, 409)
	check(1, 2, first, "")

	asWarmup := strings.Replace(legacy, "{", `{"revision":1,`, 1)
	request("PUT", sets+first, asWarmup, owner, 200)
	request("PUT", sets+first, asWarmup, owner, 200)
	check(2, 2, "", "")
	request("PUT", sets+second, working, owner, 200)
	const reverse = `{"revision":2,"kind":"normal","weightLb":20,"reps":10,"side":"right"}`
	request("PUT", sets+first, reverse, owner, 200)
	request("PUT", sets+first, reverse, owner, 200)
	// Left is still unfilled, and the other right set must keep its own target.
	check(1, 3, second, first)
	request("PUT", sets+first, asWarmup, owner, 409)
	check(1, 3, second, first)
}
