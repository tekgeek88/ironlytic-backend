package http_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestPreviousWorkingSessionBySide(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner := register("working-session@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	const lift = "one-arm-dumbbell-row"
	routine := id()
	request("PUT", "/routines/"+routine, `{"name":"Row","exercises":[{"slug":"one-arm-dumbbell-row","targets":[
		{"repMin":8,"repMax":12,"side":"left"},{"repMin":8,"repMax":12,"side":"left"},
		{"repMin":8,"repMax":12,"side":"right"}]}]}`, owner, 200)
	start := func(day int) string {
		path := "/workouts/" + id()
		request("PUT", path, fmt.Sprintf(`{"routineId":%q,"startedAt":"2025-12-%02dT08:00:00Z"}`, routine, day), owner, 200)
		return path
	}
	finish := func(path string, day int) {
		request("PUT", path+"/finish", fmt.Sprintf(`{"endedAt":"2025-12-%02dT08:30:00Z"}`, day), owner, 200)
	}
	target := func(path string, index int) string {
		t.Helper()
		var detail struct {
			Exercises []struct{ Targets []struct{ ID string } }
		}
		if err := json.Unmarshal(request("GET", path, "", owner, 200).Body.Bytes(), &detail); err != nil {
			t.Fatal(err)
		}
		return detail.Exercises[0].Targets[index].ID
	}
	log := func(path, body string) {
		request("PUT", path+"/exercises/"+lift+"/sets/"+id(), body, owner, 200)
	}

	first := start(10)
	log(first, fmt.Sprintf(`{"kind":"normal","side":"left","weightLb":15,"reps":11,"effort":"easy","note":"private","targetId":%q}`, target(first, 0)))
	// An extra set brings the count to two but the second left slot was skipped.
	log(first, `{"kind":"normal","side":"left","weightLb":12.5,"reps":9}`)
	log(first, `{"kind":"normal","side":"right","weightLb":40,"reps":5}`)
	finish(first, 10)
	last := start(11)
	log(last, `{"kind":"warmup","side":"left","weightLb":35,"reps":5}`)
	log(last, fmt.Sprintf(`{"kind":"normal","side":"right","weightLb":20,"reps":12,"effort":"just_right","targetId":%q}`, target(last, 2)))
	finish(last, 11)
	current := start(12)
	log(current, `{"kind":"normal","side":"left","weightLb":50,"reps":3}`)

	type set struct {
		WeightLb     float64
		Reps         int
		Side, Effort string
	}
	type session struct {
		Day      string
		Complete bool
		Sets     []set
	}
	type comparison struct {
		LastWorkingSessionBySide map[string]session
	}
	raw := request("GET", current+"/previous-sets", "", owner, 200).Body.Bytes()
	var batch map[string]comparison
	if err := json.Unmarshal(raw, &batch); err != nil {
		t.Fatal(err)
	}
	want := map[string]session{
		"left":  {"2025-12-10", false, []set{{15, 11, "left", "easy"}, {12.5, 9, "left", ""}}},
		"right": {"2025-12-11", true, []set{{20, 12, "right", "just_right"}}},
	}
	if !reflect.DeepEqual(batch[lift].LastWorkingSessionBySide, want) || bytes.Contains(raw, []byte("private")) {
		t.Fatalf("unexpected history: %s", raw)
	}
	var single comparison
	if err := json.Unmarshal(request("GET", current+"/exercises/"+lift+"/previous-sets", "", owner, 200).Body.Bytes(), &single); err != nil || !reflect.DeepEqual(single, batch[lift]) {
		t.Fatalf("single and batch history disagree: %+v (%v)", single, err)
	}
}
