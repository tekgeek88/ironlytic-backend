package http_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid/v5"
)

type importCounts struct {
	Categories, Exercises, Routines, Workouts, Sets int
}

type importReport struct {
	Added, Skipped importCounts
	Conflicts      []string
}

func importResponse[T any](t *testing.T, res *httptest.ResponseRecorder) T {
	t.Helper()
	var result T
	if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

type importWorkout struct {
	ID, Title, RoutineID, StartedAt, EndedAt, Day, TimeZone string
	SetCount, WarmupCount                                   int
	Exercises                                               []struct {
		Name, Slug, Category, CategoryID string
		Targets                          []struct {
			ID, CompletedSetID, Kind, Side             string
			Reps, RepMin, RepMax, RestSec, DurationSec int
		}
		Sets []struct {
			ID, Kind, Note, TimedStartedAt, LoggedAt string
			Effort                                   *string
			WeightLb                                 float64
			Reps                                     int
			RestBeforeSec                            *int
		}
	}
}

func TestAccountImport(t *testing.T) {
	pool := newIsolatedRuntimeDB(t)
	router := newWorkoutTestRouter(pool)
	request, register := workoutTestClient(t, router)
	source := register("import-source@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	request("PUT", "/account/units", `{"weightUnit":"kg","distanceUnit":"km"}`, source, 200)
	category := importResponse[struct{ ID string }](t,
		request("POST", "/categories", `{"name":"My cables"}`, source, 200))
	exercise := importResponse[struct{ Slug string }](t, request("POST", "/exercises",
		fmt.Sprintf(`{"name":"My cable curl","categoryId":%q,"trackingType":"weight_reps"}`, category.ID), source, 200))
	routineID, workoutID := id(), id()
	routine := fmt.Sprintf(`{"name":"Workout A","exercises":[
		{"slug":%q,"targets":[{"kind":"warmup","reps":5},{"weightLb":27.5,"repMin":8,"repMax":12,"restSec":75}]},
		{"slug":"side-plank","targets":[{"durationSec":30,"side":"left"}]}]}`, exercise.Slug)
	request("PUT", "/routines/"+routineID, routine, source, 200)
	workoutPath := "/workouts/" + workoutID
	request("PUT", workoutPath, fmt.Sprintf(`{"routineId":%q,"startedAt":%q,"timeZone":"America/Los_Angeles"}`,
		routineID, time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)), source, 200)
	workout := func(t *testing.T, path string, who *http.Cookie) importWorkout {
		t.Helper()
		return importResponse[importWorkout](t, request("GET", path, "", who, 200))
	}
	planned := workout(t, workoutPath, source).Exercises[0].Targets
	sets := workoutPath + "/exercises/" + exercise.Slug + "/sets/"
	request("PUT", sets+id(), fmt.Sprintf(`{"targetId":%q,"kind":"warmup","weightLb":10,"reps":5}`, planned[0].ID), source, 200)
	timedSetID := id()
	request("PUT", sets+timedSetID, fmt.Sprintf(`{"targetId":%q,"kind":"normal","weightLb":27.5,"reps":9,"effort":"easy","note":"Increase next week"}`, planned[1].ID), source, 200)
	seedLegacyWorkoutRow(t, pool, request("GET", "/auth/me", "", source, 200), `UPDATE workout_sets
		SET timed_started_at=logged_at-interval '20 seconds', rest_before_sec=75
		WHERE owner_id=$1 AND workout_id=$2 AND exercise_slug=$3 AND id=$4`, workoutID, exercise.Slug, timedSetID)
	request("PUT", workoutPath+"/finish", "{}", source, 200)
	original := workout(t, workoutPath, source)
	if row := original.Exercises[0].Sets[1]; row.TimedStartedAt == "" || row.LoggedAt == "" || row.RestBeforeSec == nil {
		t.Fatal("source fixture lacks per-set timing")
	}
	if row := original.Exercises[0].Sets[1]; row.Effort == nil || *row.Effort != "easy" || row.Note != "Increase next week" || original.Exercises[0].Sets[0].Effort != nil {
		t.Fatal("source fixture must have an unrated warm-up and a rated working set with a note")
	}

	export := func(who *http.Cookie) string { return request("GET", "/account/export", "", who, 200).Body.String() }
	backup := export(source)
	snapshot := func(t *testing.T, who *http.Cookie) map[string]json.RawMessage {
		t.Helper()
		var parts map[string]json.RawMessage
		if err := json.Unmarshal([]byte(export(who)), &parts); err != nil {
			t.Fatal(err)
		}
		delete(parts, "exportedAt")
		return parts
	}
	sourceBefore := snapshot(t, source)
	const apply = "/account/import"
	const preview = "/account/import/preview"
	all := importCounts{Categories: 1, Exercises: 1, Routines: 1, Workouts: 1, Sets: 2}
	request("POST", preview, backup, nil, 401)
	request("POST", apply, backup, nil, 401)

	t.Run("round trip preserves the session and its chart point", func(t *testing.T) {
		dst := register("import-destination@example.test")
		before := snapshot(t, dst)
		report := importResponse[importReport](t, request("POST", preview, backup, dst, 200))
		if report.Added != all || report.Skipped != (importCounts{}) || len(report.Conflicts) != 0 {
			t.Fatalf("wrong preview: %+v", report)
		}
		if !reflect.DeepEqual(before, snapshot(t, dst)) {
			t.Fatal("preview changed the destination")
		}
		done := importResponse[importReport](t, request("POST", apply, backup, dst, 200))
		if !reflect.DeepEqual(report, done) {
			t.Fatalf("apply differs from preview: %+v", done)
		}
		after := snapshot(t, dst)
		if !reflect.DeepEqual(before["profile"], after["profile"]) {
			t.Fatal("import changed destination account identity or preferences")
		}
		list := importResponse[[]importWorkout](t, request("GET", "/workouts", "", dst, 200))
		if len(list) != 1 {
			t.Fatalf("got %d workouts", len(list))
		}
		got := workout(t, "/workouts/"+list[0].ID, dst)
		if got.Title != original.Title || got.StartedAt != original.StartedAt || got.EndedAt != original.EndedAt || got.Day != original.Day ||
			got.TimeZone != original.TimeZone || got.SetCount != 2 || got.WarmupCount != 1 || len(got.Exercises) != 2 {
			t.Fatalf("workout metadata or exercise count changed: %+v", got)
		}
		private, plank := got.Exercises[0], got.Exercises[1]
		if private.Name != "My cable curl" || private.Category != "My cables" || private.Slug == exercise.Slug || private.CategoryID == category.ID ||
			plank.Slug != "side-plank" || len(plank.Targets) != 1 || plank.Targets[0].Side != "left" || plank.Targets[0].DurationSec != 30 ||
			len(private.Targets) != 2 || len(private.Sets) != 2 || private.Targets[0].Kind != "warmup" ||
			private.Targets[1].RepMin != 8 || private.Targets[1].RepMax != 12 || private.Targets[1].RestSec != 75 {
			t.Fatalf("private library, exercise order or prescriptions changed: %+v", got.Exercises)
		}
		for i, row := range private.Sets {
			want := original.Exercises[0].Sets[i]
			if private.Targets[i].CompletedSetID != row.ID || row.ID == "" {
				t.Fatalf("set %d lost its planned target", i)
			}
			want.ID = row.ID // Compare measurements, feedback and timing independently of destination IDs.
			if !reflect.DeepEqual(row, want) {
				t.Fatalf("set %d changed: got %+v, want %+v", i, row, want)
			}
		}
		rs := importResponse[struct {
			Routines []struct {
				ID, Name  string
				Exercises []struct {
					Slug    string
					Targets []json.RawMessage
				}
			}
		}](t, request("GET", "/routines", "", dst, 200)).Routines
		if len(rs) != 1 || rs[0].ID != got.RoutineID || rs[0].Name != "Workout A" || len(rs[0].Exercises) != 2 ||
			rs[0].Exercises[0].Slug != private.Slug || len(rs[0].Exercises[0].Targets) != 2 || rs[0].Exercises[1].Slug != plank.Slug {
			t.Fatalf("routine and workout no longer share their exercises: %+v", rs)
		}
		hist := importResponse[struct {
			Points []struct {
				WorkoutID, Day string
				WeightLb       float64
				Reps           int
			}
		}](t,
			request("GET", "/exercises/"+private.Slug+"/history", "", dst, 200))
		if len(hist.Points) != 1 || hist.Points[0].WorkoutID != got.ID || hist.Points[0].Day != original.Day || hist.Points[0].WeightLb != 27.5 || hist.Points[0].Reps != 9 {
			t.Fatalf("expected the logged working set on the original date: %+v", hist)
		}
		request("GET", "/exercises/"+private.Slug, "", source, 404)
		request("GET", "/exercises/"+exercise.Slug, "", dst, 404)
		for _, endpoint := range []string{preview, apply} {
			again := importResponse[importReport](t, request("POST", endpoint, backup, dst, 200))
			if again.Added != (importCounts{}) || again.Skipped != all || len(again.Conflicts) != 0 {
				t.Fatalf("repeat %s: %+v", endpoint, again)
			}
		}
		changedEffort := strings.Replace(backup, `"easy"`, `"hard"`, 1)
		for endpoint, status := range map[string]int{preview: 200, apply: 409} {
			report := importResponse[importReport](t, request("POST", endpoint, changedEffort, dst, status))
			if len(report.Conflicts) == 0 {
				t.Fatalf("%s ignored a changed effort rating", endpoint)
			}
		}
		if !reflect.DeepEqual(after, snapshot(t, dst)) {
			t.Fatal("repeat or conflicting import changed training data")
		}
	})

	t.Run("identical definitions with different IDs are reused", func(t *testing.T) {
		dst := register("import-existing@example.test")
		existingCat := importResponse[struct{ ID string }](t,
			request("POST", "/categories", `{"name":"My cables"}`, dst, 200))
		existingEx := importResponse[struct{ Slug string }](t, request("POST", "/exercises",
			fmt.Sprintf(`{"name":"My cable curl","categoryId":%q,"trackingType":"weight_reps"}`, existingCat.ID), dst, 200))
		existingRoutine := id()
		request("PUT", "/routines/"+existingRoutine, strings.ReplaceAll(routine, exercise.Slug, existingEx.Slug), dst, 200)
		report := importResponse[importReport](t, request("POST", apply, backup, dst, 200))
		if report.Added != (importCounts{Workouts: 1, Sets: 2}) || report.Skipped != (importCounts{Routines: 1, Exercises: 1, Categories: 1}) || len(report.Conflicts) > 0 {
			t.Fatalf("equivalent definitions were not reused: %+v", report)
		}
		ws := importResponse[[]importWorkout](t, request("GET", "/workouts", "", dst, 200))
		if len(ws) != 1 || ws[0].RoutineID != existingRoutine {
			t.Fatalf("import did not attach the workout to the existing routine: %+v", ws)
		}
		got := workout(t, "/workouts/"+ws[0].ID, dst)
		if len(got.Exercises) != 2 || got.Exercises[0].Slug != existingEx.Slug || got.Exercises[0].CategoryID != existingCat.ID {
			t.Fatalf("workout did not reuse the existing private library: %+v", got.Exercises)
		}
	})

	t.Run("concurrent first imports create one graph", func(t *testing.T) {
		dst := register("import-concurrent@example.test")
		reports := make([]importReport, 2)
		t.Run("requests", func(t *testing.T) {
			for i := range reports {
				t.Run(fmt.Sprintf("apply-%d", i), func(t *testing.T) {
					t.Parallel()
					client, _ := workoutTestClient(t, router)
					reports[i] = importResponse[importReport](t, client("POST", apply, backup, dst, 200))
				})
			}
		})
		if reports[0].Added == (importCounts{}) {
			reports[0], reports[1] = reports[1], reports[0]
		}
		if reports[0].Added != all || reports[1].Added != (importCounts{}) || reports[1].Skipped != all {
			t.Fatalf("simultaneous imports did not behave like one import and one retry: %+v", reports)
		}
		if got := importResponse[[]importWorkout](t, request("GET", "/workouts", "", dst, 200)); len(got) != 1 || got[0].SetCount != 2 {
			t.Fatalf("concurrent imports duplicated workout data: %+v", got)
		}
	})

	t.Run("same-name conflict rolls everything back", func(t *testing.T) {
		dst := register("import-conflict@example.test")
		request("PUT", "/routines/"+id(), `{"name":"workout a","exercises":[{"slug":"crunch","targets":[{"reps":8}]}]}`, dst, 200)
		before := snapshot(t, dst)
		for endpoint, expected := range map[string]int{preview: 200, apply: 409} {
			result := importResponse[importReport](t, request("POST", endpoint, backup, dst, expected))
			if len(result.Conflicts) == 0 {
				t.Fatalf("%s omitted the same-name conflict", endpoint)
			}
			if !reflect.DeepEqual(before, snapshot(t, dst)) {
				t.Fatalf("%s partially imported data or overwrote the existing routine", endpoint)
			}
		}
	})

	t.Run("two source exercises cannot collapse into one existing exercise", func(t *testing.T) {
		src, dst := register("import-names-source@example.test"), register("import-names-dest@example.test")
		definition := `{"name":"Custom curl","categoryId":"biceps","trackingType":"weight_reps"}`
		slugs := make([]string, 2)
		for i := range slugs {
			// Model a pre-protection export without bypassing the new API guard.
			body := fmt.Sprintf(`{"name":"Legacy curl %d","categoryId":"biceps","trackingType":"weight_reps"}`, i)
			slugs[i] = importResponse[struct{ Slug string }](t, request("POST", "/exercises", body, src, 200)).Slug
			seedLegacyWorkoutRow(t, pool, request("GET", "/auth/me", "", src, 200), "UPDATE exercise_catalog SET name='Custom curl' WHERE owner_id=$1 AND slug=$2", slugs[i])
		}
		// Same display name, independent definitions, both referenced in a single routine.
		request("PUT", "/routines/"+id(), fmt.Sprintf(`{"name":"Both curls","exercises":[{"slug":%q,"targets":[{"reps":3}]},{"slug":%q,"targets":[{"reps":8}]}]}`, slugs[0], slugs[1]), src, 200)
		for range 2 {
			request("POST", "/categories", `{"name":"Cable work"}`, src, 200)
		}
		// A third exercise shares the name but has a different tracking type.
		third := importResponse[struct{ Slug string }](t, request("POST", "/exercises", `{"name":"Legacy unweighted curl","categoryId":"biceps","trackingType":"reps"}`, src, 200))
		seedLegacyWorkoutRow(t, pool, request("GET", "/auth/me", "", src, 200), "UPDATE exercise_catalog SET name='Custom curl' WHERE owner_id=$1 AND slug=$2", third.Slug)
		fresh := register("import-names-fresh@example.test")
		data := export(src)
		counts := importCounts{Categories: 2, Exercises: 3, Routines: 1}
		beforeFresh := snapshot(t, fresh)
		conflict := importResponse[importReport](t, request("POST", apply, data, fresh, 409))
		if len(conflict.Conflicts) == 0 || !reflect.DeepEqual(beforeFresh, snapshot(t, fresh)) {
			t.Fatal("fresh imports must report duplicate names without partial changes")
		}
		repeat := importResponse[importReport](t, request("POST", apply, data, src, 200))
		if repeat.Skipped != counts || repeat.Added != (importCounts{}) || len(repeat.Conflicts) > 0 {
			t.Fatalf("legacy identities must survive a same-account round trip: %+v", repeat)
		}
		plans := importResponse[struct {
			Routines []struct{ Exercises []struct{ Slug string } }
		}](t, request("GET", "/routines", "", src, 200))
		if len(plans.Routines) != 1 || len(plans.Routines[0].Exercises) != 2 || plans.Routines[0].Exercises[0].Slug == plans.Routines[0].Exercises[1].Slug {
			t.Fatalf("routine exercises collapsed during import: %+v", plans)
		}
		request("POST", "/exercises", definition, dst, 200)
		before := snapshot(t, dst)
		for endpoint, status := range map[string]int{preview: 200, apply: 409} {
			report := importResponse[importReport](t, request("POST", endpoint, data, dst, status))
			if len(report.Conflicts) == 0 {
				t.Fatalf("expected an ambiguous match for the two names: %+v", report)
			}
		}
		if !reflect.DeepEqual(before, snapshot(t, dst)) {
			t.Fatal("ambiguous import changed the destination")
		}
		catDst := register("import-names-category@example.test")
		request("POST", "/categories", `{"name":"Cable work"}`, catDst, 200)
		before = snapshot(t, catDst)
		request("POST", apply, data, catDst, 409)
		if !reflect.DeepEqual(before, snapshot(t, catDst)) {
			t.Fatal("ambiguous category changed the destination")
		}
	})

	t.Run("invalid backups cannot persist partial data", func(t *testing.T) {
		dst := register("import-malformed@example.test")
		before := snapshot(t, dst)
		invalidEffort := strings.Replace(backup, `"easy"`, `"unrecognized"`, 1)
		request("POST", preview, invalidEffort, dst, 400)
		request("POST", apply, invalidEffort, dst, 400)
		var document map[string]json.RawMessage
		if err := json.Unmarshal([]byte(backup), &document); err != nil {
			t.Fatal(err)
		}
		document["completedTargets"] = json.RawMessage(strings.ReplaceAll(string(document["completedTargets"]), planned[1].ID, id()))
		tampered, err := json.Marshal(document)
		if err != nil {
			t.Fatal(err)
		}
		request("POST", apply, string(tampered), dst, 400)
		if err := json.Unmarshal([]byte(backup), &document); err != nil {
			t.Fatal(err)
		}
		// Without its definition the slug refers only to the source user's private exercise.
		document["exercises"] = json.RawMessage("[]")
		foreignRef, err := json.Marshal(document)
		if err != nil {
			t.Fatal(err)
		}
		request("POST", apply, string(foreignRef), dst, 400)
		request("POST", apply, `{"schemaVersion":999}`, dst, 400)
		request("POST", preview, backup+" trailing data", dst, 400)
		request("POST", preview, strings.Repeat(" ", 8<<20)+backup, dst, 413)
		if !reflect.DeepEqual(before, snapshot(t, dst)) {
			t.Fatal("an invalid backup changed the destination")
		}
	})
	if !reflect.DeepEqual(sourceBefore, snapshot(t, source)) {
		t.Fatal("import changed the source account")
	}
}
