package http_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestReviewRoutineAdjustments(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner, other := register("adaptive@example.test"), register("second-adaptive@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	routineID := id()
	route := "/routines/" + routineID
	preview := route + "/recommendations"
	request("PUT", route, `{"name":"Upper","exercises":[{"slug":"one-arm-dumbbell-row","targets":[
		{"kind":"warmup","weightLb":5,"reps":5,"side":"left"},
		{"repMin":8,"repMax":12,"side":"left"},{"repMin":8,"repMax":12,"side":"right"}
	]},{"slug":"hammer-curl","targets":[{"reps":10}]}]}`, owner, 200)
	request("GET", preview, "", nil, 401)
	request("GET", preview, "", other, 404)
	request("GET", "/routines/not-a-uuid/recommendations", "", owner, 400)
	request("PUT", "/training-preferences", `{"dumbbellIncrementLb":2}`, owner, 200)
	type adjustment struct {
		ID, Action, Side, Slug                    string
		WeightLb, IncrementLb, MaxIncreasePercent float64
		LastReps, NextReps                        []int
	}
	review := func() []adjustment {
		t.Helper()
		raw := request("GET", preview, "", owner, 200).Body.Bytes()
		var result struct{ Recommendations []adjustment }
		if err := json.Unmarshal(raw, &result); err != nil || result.Recommendations == nil || bytes.Contains(raw, []byte("private")) {
			t.Fatalf("bad preview: %s (%v)", raw, err)
		}
		return result.Recommendations
	}
	if got := review(); len(got) != 0 {
		t.Fatalf("adjustment without history: %+v", got)
	}
	routine := request("GET", "/routines", "", owner, 200).Body.String()
	for day := 1; day <= 2; day++ {
		workout := "/workouts/" + id()
		request("PUT", workout, fmt.Sprintf(`{"title":"Previous", "startedAt":"2025-12-%02dT09:00:00Z"}`, day), owner, 200)
		row := workout + "/exercises/one-arm-dumbbell-row"
		request("PUT", row, "{}", owner, 200)
		request("PUT", row+"/sets/"+id(), `{"kind":"warmup","weightLb":5,"reps":5,"side":"left","note":"private"}`, owner, 200)
		request("PUT", row+"/sets/"+id(), `{"kind":"normal","weightLb":15,"reps":9,"side":"left","effort":"easy","note":"private"}`, owner, 200)
		request("PUT", row+"/sets/"+id(), `{"kind":"normal","weightLb":20,"reps":12,"side":"right","effort":"just_right"}`, owner, 200)
		request("PUT", workout+"/finish", fmt.Sprintf(`{"endedAt":"2025-12-%02dT09:30:00Z","note":"private"}`, day), owner, 200)
	}

	got := review()
	if len(got) != 2 || got[0].Side != "left" || got[0].Action != "reps" || got[0].WeightLb != 15 ||
		!slices.Equal(got[0].LastReps, []int{9}) || !slices.Equal(got[0].NextReps, []int{10}) ||
		got[1].Action != "weight" || got[1].Side != "right" || got[1].WeightLb != 20 ||
		got[1].IncrementLb != 2 || got[1].MaxIncreasePercent != 10 || got[1].ID == "" || got[0].ID == got[1].ID {
		t.Fatalf("unexpected suggestions: %+v", got)
	}
	start := func(step int) string {
		return fmt.Sprintf(`{"routineId":%q,"recommendations":[{"id":%q},{"id":%q,"weightLb":%d}]}`, routineID, got[0].ID, got[1].ID, step)
	}
	path := "/workouts/" + id()
	request("PUT", path, `{"recommendations":[{"id":"bad"}]}`, owner, 400)
	request("PUT", path, start(23), owner, 400)
	request("GET", path, "", owner, 404) // Rejected start rolled back.
	request("PUT", "/training-preferences", `{"avoidExercises":["one-arm-dumbbell-row"]}`, owner, 200)
	if avoided := review(); len(avoided) != 0 {
		t.Fatalf("suggested avoided exercise: %+v", avoided)
	}
	request("PUT", path, start(22), owner, 409)
	request("PUT", "/training-preferences", `{"dumbbellIncrementLb":2}`, owner, 200)

	type target struct {
		ID, Side, Kind, CompletedSetID string
		Reviewed                       bool
		WeightLb                       float64
		Reps, RepMin, RepMax           int
	}
	detail := func() []target {
		t.Helper()
		body := request("GET", path, "", owner, 200).Body.Bytes()
		var result struct {
			SetCount  int
			Exercises []struct{ Targets []target }
		}
		if err := json.Unmarshal(body, &result); err != nil || len(result.Exercises) != 2 || len(result.Exercises[0].Targets) != 3 ||
			result.SetCount != 0 || len(result.Exercises[1].Targets) != 1 || result.Exercises[1].Targets[0].Reps != 10 {
			t.Fatalf("unexpected workout: %s (%v)", body, err)
		}
		return result.Exercises[0].Targets
	}
	request("PUT", path, start(22), owner, 200)
	targets := detail()
	if targets[0].Reviewed || !targets[1].Reviewed || !targets[2].Reviewed || targets[0].Kind != "warmup" || targets[0].WeightLb != 5 || targets[0].Reps != 5 ||
		targets[1].Side != "left" || targets[1].WeightLb != 15 || targets[1].Reps != 10 || targets[1].RepMax != 0 ||
		targets[2].Side != "right" || targets[2].WeightLb != 22 || targets[2].RepMin != 8 || targets[2].RepMax != 12 {
		t.Fatalf("wrong session adjustments: %+v", targets)
	}
	if saved := request("GET", "/routines", "", owner, 200).Body.String(); saved != routine {
		t.Fatal("adjustments modified the saved routine")
	}
	request("PUT", "/training-preferences", `{"progression":"conservative"}`, owner, 200)
	request("PUT", path, start(22), owner, 200)
	if !slices.Equal(detail(), targets) {
		t.Fatal("retry changed the session after preferences changed")
	}
	// A replacement inherits compatible measurements only. It has never
	// been reviewed and must still be valid in an account backup.
	view := importResponse[struct{ Exercises []struct{ Slot string } }](t, request("GET", path, "", owner, 200))
	swap := fmt.Sprintf(`{"replacement":"seated-cable-row","slot":%q,"equipment":["cable row machine"]}`, view.Exercises[0].Slot)
	request("PUT", path+"/exercises/one-arm-dumbbell-row/swap", swap, owner, 200)
	for _, slot := range detail() {
		if slot.Reviewed || slot.WeightLb != 0 {
			t.Fatal("a substitute kept a reviewed target or original load")
		}
	}
	backup := request("GET", "/account/export", "", owner, 200).Body.String()
	request("POST", "/account/import/preview", backup, other, 200)
	request("POST", "/account/import", backup, other, 200)
	request("DELETE", path, "", owner, 200)
	path = "/workouts/" + id()
	request("PUT", path, fmt.Sprintf(`{"routineId":%q}`, routineID), owner, 200)
	plain := detail()
	if plain[1].Reviewed || plain[2].Reviewed || plain[1].WeightLb != 0 || plain[2].WeightLb != 0 || plain[1].Reps != 0 || plain[1].RepMax != 12 {
		t.Fatal("a normal start unexpectedly applied adjustments")
	}
}

func TestRepSuggestionsFollowPlannedOrder(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner := register("ordered-sets@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	routine := id()
	path := "/workouts/" + id()
	request("PUT", "/routines/"+routine, `{"name":"Chest","exercises":[{"slug":"dumbbell-bench-press","targets":[
		{"repMin":8,"repMax":12},{"repMin":8,"repMax":12}
	]}]}`, owner, 200)
	request("PUT", path, fmt.Sprintf(`{"routineId":%q,"startedAt":"2025-11-01T10:00:00Z"}`, routine), owner, 200)
	body := importResponse[struct {
		Exercises []struct{ Targets []struct{ ID string } }
	}](t, request("GET", path, "", owner, 200))
	slots := body.Exercises[0].Targets
	for _, n := range []int{1, 0} {
		set := fmt.Sprintf(`{"kind":"normal","effort":"easy","targetId":%q,"weightLb":20,"reps":%d}`, slots[n].ID, 12-n*4)
		request("PUT", path+"/exercises/dumbbell-bench-press/sets/"+id(), set, owner, 200)
	}
	request("PUT", path+"/finish", `{"endedAt":"2025-11-01T10:30:00Z"}`, owner, 200)
	review := importResponse[struct {
		Recommendations []struct{ LastReps, NextReps []int }
	}](t, request("GET", "/routines/"+routine+"/recommendations", "", owner, 200))
	if len(review.Recommendations) != 1 || !slices.Equal(review.Recommendations[0].LastReps, []int{12, 8}) ||
		!slices.Equal(review.Recommendations[0].NextReps, []int{12, 9}) {
		t.Fatalf("recommendation followed tap order instead of planned positions: %+v", review)
	}
}
