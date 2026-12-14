package http_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/gofrs/uuid/v5"
)

func TestWeeklyReview(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	a, b := register("weekly@example.test"), register("other-weekly@example.test")
	const path = "/weekly-review?today=2025-01-30"
	request("GET", path, "", nil, 401)
	request("GET", "/weekly-review?today=2025-02-29", "", a, 400)
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	request("PUT", "/training-preferences", `{"daysPerWeek":5}`, a, 200)
	request("PUT", "/routines/"+id(), `{"name":"Upper","exercises":[
		{"slug":"dumbbell-bench-press","targets":[{"reps":8}]},
		{"slug":"hammer-curl","targets":[{"reps":8}]},
		{"slug":"lat-pulldown","targets":[{"kind":"warmup","reps":8}]}
	]}`, a, 200)

	// Started_at is UTC but attendance follows each workout's original local day.
	session := func(start time.Time, weight int, finish bool) (string, string) {
		t.Helper()
		wid, setID := id(), id()
		workout := "/workouts/" + wid
		req := fmt.Sprintf(`{"title":"Press","startedAt":%q,"timeZone":"America/Los_Angeles"}`, start.Format(time.RFC3339))
		request("PUT", workout, req, a, 200)
		ex := workout + "/exercises/dumbbell-bench-press"
		request("PUT", ex, "{}", a, 200)
		if weight == 0 {
			request("PUT", ex+"/sets/"+setID, `{"weightLb":80,"reps":5,"kind":"warmup"}`, a, 200)
		} else {
			body := fmt.Sprintf(`{"weightLb":%d,"reps":10,"kind":"normal"}`, weight)
			request("PUT", ex+"/sets/"+setID, body, a, 200)
		}
		if finish {
			request("PUT", workout+"/finish", fmt.Sprintf(`{"endedAt":%q}`, start.Add(time.Minute).Format(time.RFC3339)), a, 200)
		}
		return wid, setID
	}
	start := time.Date(2025, 1, 24, 14, 0, 0, 0, time.UTC)
	session(start.AddDate(0, 0, -8), 5, true) // Before both windows, still a prior best.
	session(start.AddDate(0, 0, -7), 1, true)
	session(start.AddDate(0, 0, -1), 3, true)
	session(start.Add(-time.Hour), 0, true) // Warm-up only, attendance but no working sets.
	var latest, lastSet string
	for i := range 14 {
		latest, lastSet = session(start.Add(time.Duration(i)*12*time.Hour), 4+i, true)
	}
	session(start.AddDate(0, 0, 7), 99, true) // Tomorrow.
	session(start.Add(time.Hour), 98, false)  // Still active.

	type review struct {
		Start, End                                     string
		ActiveDays, Workouts, WorkingSets, RecordCount int
		PlannedDays                                    *int
		VolumeLb, PreviousVolumeLb                     *float64
		Gaps                                           []string
		Improvements                                   []struct{ WorkoutID, SetID, Day, Metric string }
		Groups                                         []struct {
			CategoryID                       string
			WorkingSets, PreviousWorkingSets int
			Exercises                        []struct {
				Slug        string
				WorkingSets int
				Sessions    []struct {
					WorkoutID, Day, Title string
					WorkingSets           int
				}
			}
		}
	}
	got := importResponse[review](t, request("GET", path, "", a, 200))
	if got.Start != "2025-01-24" || got.End != "2025-01-30" || got.Workouts != 15 ||
		got.ActiveDays != 7 || got.PlannedDays == nil || *got.PlannedDays != 5 ||
		got.WorkingSets != 14 || got.VolumeLb == nil || *got.VolumeLb != 1470 ||
		got.PreviousVolumeLb == nil || *got.PreviousVolumeLb != 40 {
		t.Fatalf("wrong rolling totals: %+v", got)
	}
	if got.RecordCount != 12 || len(got.Improvements) != 5 || got.Improvements[0].WorkoutID != latest ||
		got.Improvements[0].SetID != lastSet || got.Improvements[0].Metric != "weight" ||
		got.Improvements[0].Day != got.End {
		t.Fatalf("incorrect record totals or evidence: %+v", got)
	}
	if !slices.Equal(got.Gaps, []string{"Biceps"}) || len(got.Groups) != 1 || got.Groups[0].CategoryID != "chest" ||
		got.Groups[0].WorkingSets != 14 || got.Groups[0].PreviousWorkingSets != 2 || len(got.Groups[0].Exercises) != 1 {
		t.Fatalf("incorrect planned gaps or groups: %+v", got)
	}
	lift := got.Groups[0].Exercises[0]
	if lift.Slug != "dumbbell-bench-press" || lift.WorkingSets != 14 || len(lift.Sessions) != 10 ||
		lift.Sessions[0].WorkoutID != latest || lift.Sessions[0].Day != got.End ||
		lift.Sessions[0].Title != "Press" || lift.Sessions[0].WorkingSets != 1 {
		t.Fatalf("incorrect exercise evidence: %+v", lift)
	}
	empty := importResponse[review](t, request("GET", path, "", b, 200))
	if empty.Workouts != 0 || empty.ActiveDays != 0 || empty.PlannedDays != nil || empty.RecordCount != 0 ||
		empty.WorkingSets != 0 || empty.VolumeLb != nil || empty.PreviousVolumeLb != nil ||
		empty.Gaps == nil || empty.Improvements == nil || empty.Groups == nil ||
		len(empty.Gaps)+len(empty.Improvements)+len(empty.Groups) != 0 {
		t.Fatalf("unexpected data for second account: %+v", empty)
	}
}
