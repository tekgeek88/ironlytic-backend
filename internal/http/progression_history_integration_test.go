package http_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestPreviousWarmupsAndConsecutiveWorkingVisits(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner := register("progression-history@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	const slug = "one-arm-dumbbell-row"
	routine := id()
	request("PUT", "/routines/"+routine, `{"name":"Row","exercises":[{"slug":"one-arm-dumbbell-row","targets":[
		{"repMin":8,"repMax":12,"side":"left"},{"repMin":8,"repMax":12,"side":"right"}]}]}`, owner, 200)
	start := func(day int) string {
		path := "/workouts/" + id()
		request("PUT", path, fmt.Sprintf(`{"routineId":%q,"startedAt":"2025-12-%02dT08:00:00Z"}`, routine, day), owner, 200)
		return path
	}
	finish := func(path string, day int) {
		request("PUT", path+"/finish", fmt.Sprintf(`{"endedAt":"2025-12-%02dT08:30:00Z"}`, day), owner, 200)
	}
	log := func(path, body string) {
		request("PUT", path+"/exercises/"+slug+"/sets/"+id(), body, owner, 200)
	}

	first := start(1)
	log(first, `{"kind":"normal","side":"left","weightLb":30,"reps":12,"effort":"easy"}`)
	log(first, `{"kind":"warmup","side":"left","weightLb":5,"reps":6}`)
	log(first, `{"kind":"warmup","side":"right","weightLb":8,"reps":9}`)
	finish(first, 1)
	second := start(2)
	// Two extras from an incomplete visit must stay together as one prior visit.
	log(second, `{"kind":"normal","side":"left","weightLb":20,"reps":12,"effort":"easy"}`)
	log(second, `{"kind":"normal","side":"left","weightLb":20,"reps":11,"effort":"hard"}`)
	log(second, `{"kind":"warmup","side":"left","weightLb":10,"reps":8,"effort":"easy","note":"private"}`)
	log(second, `{"kind":"warmup","side":"left","weightLb":15,"reps":5}`)
	finish(second, 2)
	third := start(3)
	log(third, `{"kind":"normal","side":"left","weightLb":21,"reps":12,"effort":"easy"}`)
	log(third, `{"kind":"normal","side":"right","weightLb":18,"reps":12,"effort":"easy"}`)
	finish(third, 3)
	current := start(4)
	log(current, `{"kind":"warmup","side":"left","weightLb":40,"reps":3}`)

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
		LastWarmupSetsBySide         map[string][]set
		LastWorkingSessionBySide     map[string]session
		PreviousWorkingSessionBySide map[string]session
	}
	raw := request("GET", current+"/previous-sets", "", owner, 200).Body.Bytes()
	var batch map[string]comparison
	if err := json.Unmarshal(raw, &batch); err != nil {
		t.Fatal(err)
	}
	got := batch[slug]
	warmups := map[string][]set{
		"left":  {{10, 8, "left", ""}, {15, 5, "left", ""}},
		"right": {{8, 9, "right", ""}},
	}
	prior := map[string]session{
		"left": {"2025-12-02", false, []set{{20, 12, "left", "easy"}, {20, 11, "left", "hard"}}},
	}
	if !reflect.DeepEqual(got.LastWarmupSetsBySide, warmups) || bytes.Contains(raw, []byte("private")) ||
		!reflect.DeepEqual(got.PreviousWorkingSessionBySide, prior) || got.LastWorkingSessionBySide["left"].Day != "2025-12-03" {
		t.Fatalf("unexpected progression history: %s", raw)
	}
	var single comparison
	if err := json.Unmarshal(request("GET", current+"/exercises/"+slug+"/previous-sets", "", owner, 200).Body.Bytes(), &single); err != nil || !reflect.DeepEqual(single, got) {
		t.Fatalf("single and batch history disagree: %+v (%v)", single, err)
	}
}
