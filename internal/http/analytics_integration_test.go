package http_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestWorkoutAnalytics(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner, other := register("analytics@example.test"), register("other-analytics@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	read := func(path string, result any) {
		t.Helper()
		res := request("GET", path, "", owner, 200)
		if err := json.Unmarshal(res.Body.Bytes(), result); err != nil {
			t.Fatal(err)
		}
	}
	start := func(hour string) string {
		t.Helper()
		path := "/workouts/" + id()
		body := fmt.Sprintf(`{"startedAt":"%s:00:00Z","timeZone":"America/Los_Angeles"}`, hour)
		request("PUT", path, body, owner, 200)
		return path
	}
	finish := func(path, hour string) {
		t.Helper()
		request("PUT", path+"/finish", `{"endedAt":"`+hour+`:15:00Z"}`, owner, 200)
	}
	exercise := func(path, slug string, sets ...string) []string {
		t.Helper()
		ex := path + "/exercises/" + slug
		request("PUT", ex, "{}", owner, 200)
		var ids []string
		for _, body := range sets {
			setID := id()
			request("PUT", ex+"/sets/"+setID, body, owner, 200)
			ids = append(ids, setID)
		}
		return ids
	}
	type session struct {
		WorkoutID, Day                          string
		DurationSec, WorkingSets, ExerciseCount int
		VolumeLb                                *float64
	}
	type highlight struct {
		WorkoutID, Slug, SetID, Side, LoadLabel, Metric string
		Value, PreviousBest, WeightLb                   float64
	}
	type summary struct {
		session
		Previous    *session
		RecordCount int
		Highlights  []highlight
	}
	type group struct {
		CategoryID, Category string
		WorkingSets          int
	}
	type period struct {
		Start, End                                     string
		ActiveDays, Workouts, DurationSec, WorkingSets int
		Groups                                         []group
		Sessions                                       []session
	}
	type stats struct {
		Week, Month struct{ Current, Previous period }
		Weeks       []period
		Recent      []session
		Records     []highlight
	}

	const bench = "dumbbell-bench-press"
	const holdRight = `{"durationSec":40,"side":"right","kind":"normal"}`
	first := start("2024-12-31T09")
	exercise(first, bench, `{"weightLb":20,"reps":8,"kind":"normal"}`)
	exercise(first, "side-plank", `{"durationSec":30,"side":"left","kind":"normal"}`, holdRight)
	finish(first, "2024-12-31T09")

	// A more recent session skips a side. Its lighter performance should
	// neither replace the all-time best nor become the comparison session.
	partial := start("2025-01-23T09")
	exercise(partial, bench, `{"weightLb":20,"reps":7,"kind":"normal"}`)
	exercise(partial, "side-plank", holdRight)
	finish(partial, "2025-01-23T09")

	warmup := start("2025-01-24T09")
	exercise(warmup, bench, `{"weightLb":99,"reps":10,"kind":"warmup"}`)
	finish(warmup, "2025-01-24T09")

	target := start("2025-01-30T09")
	press := exercise(target, bench,
		`{"weightLb":20,"reps":9,"kind":"normal"}`,
		`{"weightLb":20,"reps":10,"kind":"normal"}`,
		`{"weightLb":25,"reps":4,"kind":"normal"}`)
	plank := exercise(target, "side-plank", `{"durationSec":32,"side":"left","kind":"normal"}`, holdRight)
	exercise(target, "hammer-curl") // planned but never logged
	finish(target, "2025-01-30T09")

	// Still January 30 in Los Angeles.
	late := start("2025-01-31T02")
	pushup := exercise(late, "push-up", `{"reps":10,"kind":"normal"}`)
	finish(late, "2025-01-31T02")
	future := start("2025-01-31T09")
	exercise(future, bench, `{"weightLb":200,"reps":10,"kind":"normal"}`)
	finish(future, "2025-01-31T09")
	active := start("2025-01-30T12")
	exercise(active, bench, `{"weightLb":90,"reps":5,"kind":"normal"}`)

	var initial, warm, got summary
	read(first+"/summary", &initial)
	if initial.Previous != nil || initial.RecordCount != 0 || len(initial.Highlights) != 2 ||
		initial.Highlights[0].Metric != "first" || initial.Highlights[1].Metric != "first" {
		t.Fatalf("expected one first per exercise and no PRs: %+v", initial)
	}
	read(warmup+"/summary", &warm)
	if warm.Previous != nil || warm.VolumeLb != nil || warm.WorkingSets != 0 || warm.Highlights == nil || len(warm.Highlights) != 0 {
		t.Fatalf("warmups should have no working results: %+v", warm)
	}
	read(target+"/summary", &got)
	if got.DurationSec != 900 || got.ExerciseCount != 2 || got.WorkingSets != 5 || got.VolumeLb == nil || *got.VolumeLb != 480 ||
		got.Previous == nil || "/workouts/"+got.Previous.WorkoutID != first || got.Previous.VolumeLb == nil || *got.Previous.VolumeLb != 160 {
		t.Fatalf("unexpected totals or comparison: %+v", got)
	}
	want := []highlight{
		{got.WorkoutID, bench, press[1], "", "lb per hand", "reps", 10, 8, 20},
		{got.WorkoutID, bench, press[2], "", "lb per hand", "weight", 25, 20, 25},
		{got.WorkoutID, "side-plank", plank[0], "left", "", "duration", 32, 30, 0},
	}
	if got.RecordCount != len(want) || !reflect.DeepEqual(got.Highlights, want) {
		t.Fatalf("expected the winning set for each comparable record: %+v", got.Highlights)
	}

	const overview = "/statistics?today=2025-01-30"
	var s stats
	read(overview, &s)
	current := s.Week.Current
	if current.Start != "2025-01-24" || current.End != "2025-01-30" || current.ActiveDays != 2 ||
		current.Workouts != 3 || current.DurationSec != 2700 || current.WorkingSets != 6 || current.Sessions != nil ||
		s.Week.Previous.Workouts != 1 || s.Month.Current.Workouts != 4 || s.Month.Previous.Workouts != 1 {
		t.Fatalf("incorrect rolling date boundaries or attendance: %+v", s)
	}
	if !reflect.DeepEqual(current.Groups, []group{{"chest", "Chest", 4}, {"abs-core", "Abs & Core", 2}}) ||
		len(s.Weeks) != 8 || len(s.Weeks[7].Sessions) != 3 || s.Weeks[0].Sessions == nil ||
		len(s.Recent) != 5 || "/workouts/"+s.Recent[0].WorkoutID != late || s.Recent[0].Day != current.End ||
		!reflect.DeepEqual(s.Records, want) {
		t.Fatalf("unexpected groups, weeks, recent sessions, or records: %+v", s)
	}
	request("GET", active+"/summary", "", owner, 404)
	request("GET", target+"/summary", "", other, 404)
	request("GET", target+"/summary", "", nil, 401)
	request("GET", overview, "", nil, 401)
	request("GET", "/statistics?today=2025-02-30", "", owner, 400)
	var empty stats
	if err := json.Unmarshal(request("GET", overview, "", other, 200).Body.Bytes(), &empty); err != nil {
		t.Fatal(err)
	}
	if empty.Month.Current.Workouts != 0 || empty.Week.Current.Groups == nil || len(empty.Week.Current.Groups) != 0 ||
		empty.Recent == nil || len(empty.Recent) != 0 || empty.Records == nil || len(empty.Records) != 0 {
		t.Fatalf("unexpected analytics for another account: %+v", empty)
	}

	// Recompute from the corrected sets. Even a completely emptied workout
	// remains readable without counting as a completed session in Statistics.
	request("PUT", target+"/exercises/"+bench+"/sets/"+press[2],
		`{"revision":1,"weightLb":15,"reps":12,"kind":"normal"}`, owner, 200)
	request("DELETE", late+"/exercises/push-up/sets/"+pushup[0]+"?revision=1", "", owner, 200)
	var cleared summary
	read(late+"/summary", &cleared)
	if cleared.WorkingSets != 0 || cleared.Previous != nil || cleared.Highlights == nil || len(cleared.Highlights) != 0 {
		t.Fatalf("unexpected cleared workout: %+v", cleared)
	}
	var corrected stats
	read(overview, &corrected)
	if corrected.Week.Current.Workouts != 2 || len(corrected.Recent) != 4 ||
		!reflect.DeepEqual(corrected.Records, []highlight{want[0], want[2]}) {
		t.Fatalf("stale statistics after correcting sets: %+v", corrected)
	}
}
