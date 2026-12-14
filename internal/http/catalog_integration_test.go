package http_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestPersonalExerciseLibrary(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner, other := register("library@example.test"), register("second@example.test")
	type entity struct {
		ID, Slug, Name, Category, CategoryID, TrackingType, Scope, LoadLabel, MeasurementHint string
		RecentAt                                                                              *string
		Archived, SupportsSide                                                                bool
	}
	read := func(method, path, body string, cookie *http.Cookie) entity {
		t.Helper()
		var out entity
		if err := json.Unmarshal(request(method, path, body, cookie, 200).Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	list := func(path string, cookie *http.Cookie) []entity {
		t.Helper()
		var out []entity
		if err := json.Unmarshal(request("GET", path, "", cookie, 200).Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	request("GET", "/exercises", "", nil, 401)
	seeds := list("/exercises", owner)
	categories := list("/categories", owner)
	if len(seeds) != 57 || len(categories) != 8 {
		t.Fatalf("unexpected initial catalog size: %d exercises, %d categories", len(seeds), len(categories))
	}
	profiles := make(map[string]int)
	for _, e := range seeds {
		if e.Scope != "shared" || e.Category == "" || e.CategoryID == "" || e.MeasurementHint == "" || e.RecentAt != nil {
			t.Fatalf("incomplete shared definition: %+v", e)
		}
		profiles[e.TrackingType]++
	}
	for _, typ := range []string{"weight_reps", "reps", "duration", "cardio"} {
		if profiles[typ] == 0 {
			t.Fatalf("missing measurement type %s", typ)
		}
	}
	for _, key := range []string{"hammer-curl", "barbell-bicep-curl", "concentration-curl", "dumbbell-bicep-curl", "ez-bar-bicep-curl", "bench-press", "lat-pulldown", "goblet-squat", "dumbbell-shoulder-press"} {
		if e := read("GET", "/exercises/"+key, "", owner); e.Slug != key || e.TrackingType != "weight_reps" {
			t.Fatalf("legacy definition changed identity: %+v", e)
		}
	}
	catBody := fmt.Sprintf(`{"name":"Cable movements","requestId":%q}`, uuid.Must(uuid.NewV4()).String())
	category := read("POST", "/categories", catBody, owner)
	if category.ID == "" || category.Scope != "private" || category.ID != read("POST", "/categories", catBody, owner).ID {
		t.Fatalf("unstable category: %+v", category)
	}
	exBody := fmt.Sprintf(`{"name":"Cable Supinated Curls","categoryId":"biceps","trackingType":"weight_reps","requestId":%q}`, uuid.Must(uuid.NewV4()).String())
	ex := read("POST", "/exercises", exBody, owner)
	exPath := "/exercises/" + ex.Slug
	if ex.Slug == "" || ex.Scope != "private" || ex.Category != "Biceps" || ex.LoadLabel != "lb" || ex.Slug != read("POST", "/exercises", exBody, owner).Slug {
		t.Fatalf("unstable custom exercise: %+v", ex)
	}
	if len(list("/exercises", other)) != len(seeds) || len(list("/categories", other)) != len(categories) {
		t.Fatal("private library visible in another account")
	}
	request("GET", exPath, "", other, 404)
	request("GET", exPath+"/history", "", other, 404)
	request("PATCH", exPath, `{"archived":true}`, other, 404)
	request("PATCH", "/categories/"+category.ID, `{"name":"leak"}`, other, 404)
	request("PATCH", "/exercises/hammer-curl", `{"archived":true}`, owner, 404)
	request("POST", "/exercises", fmt.Sprintf(`{"name":"stranger","categoryId":%q,"trackingType":"reps"}`, category.ID), other, 404)
	if read("POST", "/exercises", exBody, other).Slug == ex.Slug {
		t.Fatal("duplicate names and client request IDs must be independent across accounts")
	}
	alienWorkout := "/workouts/" + uuid.Must(uuid.NewV4()).String()
	request("PUT", alienWorkout, "{}", other, 200)
	request("PUT", alienWorkout+exPath, "{}", other, 404)
	request("DELETE", alienWorkout, "", other, 200)
	w := "/workouts/" + uuid.Must(uuid.NewV4()).String()
	request("PUT", w, "{}", owner, 200)
	request("PUT", w+exPath, "{}", owner, 200)
	request("PUT", w+exPath+"/sets/"+uuid.Must(uuid.NewV4()).String(), `{"weightLb":25,"reps":8,"kind":"normal"}`, owner, 200)
	request("PUT", w+"/finish", "{}", owner, 200)
	renamed := read("PATCH", exPath, fmt.Sprintf(`{"name":"Supinated Cable Curls","categoryId":%q}`, category.ID), owner)
	if renamed.Slug != ex.Slug || renamed.Category != "Cable movements" {
		t.Fatalf("rename/move: %+v", renamed)
	}
	recent := false
	for _, e := range list("/exercises", owner) {
		if e.Slug == ex.Slug && e.RecentAt != nil {
			recent = true
		}
	}
	if !recent {
		t.Fatal("recent exercise missing")
	}
	request("PATCH", "/categories/"+category.ID, `{"archived":true}`, owner, 409)
	read("PATCH", exPath, `{"archived":true}`, owner)
	if len(list("/exercises", owner)) != len(seeds) || len(list("/exercises?includeArchived=true", owner)) != len(seeds)+1 {
		t.Fatal("archive did not update the available picker")
	}
	var hist struct {
		Exercise entity
		Points   []struct{ Reps int }
	}
	if err := json.Unmarshal(request("GET", exPath+"/history", "", owner, 200).Body.Bytes(), &hist); err != nil {
		t.Fatal(err)
	}
	if hist.Exercise.Name != renamed.Name || !hist.Exercise.Archived || len(hist.Points) != 1 || hist.Points[0].Reps != 8 {
		t.Fatalf("archive or rename lost history: %+v", hist)
	}
	read("PATCH", "/categories/"+category.ID, `{"archived":true}`, owner)
	request("PATCH", exPath, `{"archived":false}`, owner, 404)
	read("PATCH", "/categories/"+category.ID, `{"archived":false,"name":"Cable lifts"}`, owner)
	if restored := read("PATCH", exPath, `{"archived":false}`, owner); restored.Archived || restored.Category != "Cable lifts" {
		t.Fatalf("restore: %+v", restored)
	}
}
