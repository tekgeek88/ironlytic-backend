package http_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestEquipmentAwareWorkoutSwap(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner := register("bench@example.test")
	other := register("other-bench@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	choices := func(query string) []string {
		t.Helper()
		var rows []struct{ Slug string }
		if err := json.Unmarshal(request("GET", "/exercises?"+query, "", owner, 200).Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		var result []string
		for _, row := range rows {
			result = append(result, row.Slug)
		}
		return result
	}
	if got := choices("equipment=dumbbells"); slices.Contains(got, "dumbbell-bench-press") || !slices.Contains(got, "goblet-squat") {
		t.Fatalf("dumbbells only: %v", got)
	}
	if got := choices("equipment=dumbbells&equipment=bench"); !slices.Contains(got, "dumbbell-bench-press") {
		t.Fatal("missing exercise with both required items")
	}
	if got := choices("equipment=kettlebell"); !slices.Contains(got, "goblet-squat") {
		t.Fatal("missing alternative equipment")
	}
	if got := choices("equipment=&substituteFor=dumbbell-bench-press"); !slices.Equal(got, []string{"push-up"}) {
		t.Fatalf("no-equipment substitute: %v", got)
	}

	routine := id()
	target := `{"kind":"normal","weightLb":25,"repMin":8,"repMax":12}`
	targets := strings.Join([]string{target, target, target}, ",")
	request("PUT", "/routines/"+routine, `{"name":"Bench day","exercises":[{"slug":"crunch","targets":[]},{"slug":"dumbbell-bench-press","targets":[`+targets+`]},{"slug":"hammer-curl","targets":[]}]}`, owner, 200)
	start := func() string {
		path := "/workouts/" + id()
		request("PUT", path, `{"routineId":"`+routine+`"}`, owner, 200)
		return path
	}
	type exercise struct {
		Slug, Slot string
		Targets    []struct {
			ID             string
			WeightLb       *float64
			RepMin, RepMax int
		}
	}
	workout := func(path string) []exercise {
		t.Helper()
		var body struct{ Exercises []exercise }
		if err := json.Unmarshal(request("GET", path, "", owner, 200).Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Exercises) != 3 {
			t.Fatalf("positions: %+v", body)
		}
		return body.Exercises
	}
	path := start()
	before := workout(path)
	url := path + "/exercises/dumbbell-bench-press/swap"
	swap := fmt.Sprintf(`{"replacement":"push-up","slot":%q,"equipment":[]}`, before[1].Slot)
	request("PUT", url, swap, other, 404)
	request("PUT", url, strings.Replace(swap, "push-up", "incline-dumbbell-press", 1), owner, 400)
	request("PUT", url, strings.Replace(swap, "push-up", "crunch", 1), owner, 400)
	request("PUT", url, swap, owner, 200)
	request("PUT", url, swap, owner, 200)
	after := workout(path)
	if after[0].Slug != "crunch" || after[1].Slug != "push-up" || after[1].Slot != before[1].Slot || after[2].Slug != "hammer-curl" || len(after[1].Targets) != 3 {
		t.Fatalf("swapped order: %+v", after)
	}
	for i, row := range after[1].Targets {
		if row.ID != before[1].Targets[i].ID || row.WeightLb != nil || row.RepMin != 8 || row.RepMax != 12 {
			t.Fatalf("swapped target: %+v", row)
		}
		request("PUT", path+"/exercises/push-up/sets/"+id(), fmt.Sprintf(`{"kind":"normal","targetId":%q,"reps":10}`, row.ID), owner, 200)
	}
	reverse := fmt.Sprintf(`{"replacement":"dumbbell-bench-press","slot":%q}`, before[1].Slot)
	request("PUT", path+"/exercises/push-up/swap", reverse, owner, 409)
	request("PUT", path+"/finish", "{}", owner, 200)
	request("PUT", url, swap, owner, 409)
	if !strings.Contains(request("GET", "/exercises/push-up/history", "", owner, 200).Body.String(), strings.TrimPrefix(path, "/workouts/")) {
		t.Fatal("missing completed push-up workout")
	}
	again := workout(start())[1]
	if again.Slug != "dumbbell-bench-press" || len(again.Targets) != 3 || again.Targets[0].WeightLb == nil || *again.Targets[0].WeightLb != 25 {
		t.Fatalf("saved routine changed: %+v", again)
	}
}
