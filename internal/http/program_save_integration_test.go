package http_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestProgramSaveAtomicRotation(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner, other := register("programs@example.test"), register("programs-other@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	oldID, pressID, curlID := id(), id(), id()
	days := fmt.Sprintf(`{"routines":[
		{"id":%q,"name":" Press ","exercises":[{"slug":"dumbbell-bench-press","targets":[{"repMin":8,"repMax":12}]}]},
		{"id":%q,"name":"Curl","exercises":[{"slug":"hammer-curl","targets":[{"reps":10}]}]}
	]}`, pressID, curlID)
	const path = "/routines/program"
	names := func(user *http.Cookie, expected ...string) {
		t.Helper()
		var data struct{ Routines []struct{ Name string } }
		if err := json.Unmarshal(request("GET", "/routines", "", user, 200).Body.Bytes(), &data); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range data.Routines {
			got = append(got, r.Name)
		}
		if !slices.Equal(got, expected) {
			t.Fatalf("expected rotation %v, got %v", expected, got)
		}
	}
	request("POST", path, days, nil, 401)
	request("PUT", "/routines/"+oldID, `{"name":"Original","exercises":[{"slug":"hammer-curl","targets":[]}]}`, owner, 200)
	request("POST", path, strings.Replace(days, curlID, pressID, 1), owner, 400)
	request("POST", path, strings.Replace(days, "Curl", "ORIGINAL", 1), owner, 409)
	request("POST", path, strings.Replace(days, `"reps":10`, `"reps":-1`, 1), owner, 400)
	request("POST", path, strings.Replace(days, "hammer-curl", "not-a-real-exercise", 1), owner, 404)
	names(owner, "Original")
	for range 2 {
		var saved struct{ IDs []string }
		if err := json.Unmarshal(request("POST", path, days, owner, 200).Body.Bytes(), &saved); err != nil || !slices.Equal(saved.IDs, []string{pressID, curlID}) {
			t.Fatalf("bad save: %+v, %v", saved, err)
		}
	}
	names(owner, "Original", "Press", "Curl")
	names(other)
	request("POST", path, strings.Replace(days, "Curl", "Changed", 1), owner, 409)
	request("PUT", "/routines/"+pressID+"/name", `{"previousName":"Press","name":"New name"}`, owner, 200)
	request("POST", path, days, owner, 200)
	names(owner, "Original", "New name", "Curl")
	request("DELETE", "/routines/"+curlID, "", owner, 200)
	request("POST", path, days, owner, 409)
	names(owner, "Original", "New name")
	request("POST", path, days, other, 200)
	names(other, "Press", "Curl")
}
