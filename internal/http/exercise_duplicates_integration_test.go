package http_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestExerciseDuplicateProtection(t *testing.T) {
	pool := newIsolatedRuntimeDB(t)
	router := newWorkoutTestRouter(pool)
	request, register := workoutTestClient(t, router)
	owner, other := register("duplicates@example.test"), register("duplicates-other@example.test")
	type exercise struct {
		Slug, Name, Scope string
		Archived          bool
	}
	create := func(name, requestID string) string {
		b, _ := json.Marshal(map[string]string{"name": name, "categoryId": "chest", "trackingType": "weight_reps", "requestId": requestID})
		return string(b)
	}
	for _, name := range []string{"Dumbbell Bench Press", " DUMBBELL  BENCH—PRESS ", "Dumbbell.Bench/Press", "Ｄｕｍｂｂｅｌｌ Bench Press"} {
		res := request("POST", "/exercises", create(name, ""), owner, 409)
		var conflict struct {
			Error   struct{ Code string }
			Matches []exercise
		}
		if err := json.Unmarshal(res.Body.Bytes(), &conflict); err != nil || conflict.Error.Code != "exercise_duplicate" || len(conflict.Matches) != 1 || conflict.Matches[0].Slug != "dumbbell-bench-press" || conflict.Matches[0].Scope != "shared" {
			t.Fatalf("missing canonical match: %s", res.Body.String())
		}
	}
	request("POST", "/exercises", create("---", ""), owner, 400)
	var matches []exercise
	res := request("GET", "/exercises?name="+url.QueryEscape("DUMBBELL--BENCH"), "", owner, 200)
	if err := json.Unmarshal(res.Body.Bytes(), &matches); err != nil || len(matches) != 1 || matches[0].Slug != "dumbbell-bench-press" {
		t.Fatalf("normalized suggestions: %s", res.Body.String())
	}
	requestID := uuid.Must(uuid.NewV4()).String()
	body := create("Dumbbell Bench Press Paused", requestID)
	var variation exercise
	if err := json.Unmarshal(request("POST", "/exercises", body, owner, 200).Body.Bytes(), &variation); err != nil {
		t.Fatal(err)
	}
	request("POST", "/exercises", create("Dumbbell-Bench Press Paused", ""), owner, 409)
	request("POST", "/exercises", body, other, 200)
	request("GET", "/exercises/"+variation.Slug, "", other, 404)
	request("PATCH", "/exercises/"+variation.Slug, `{"name":"Dumbbell Bench Press"}`, owner, 409)
	request("PATCH", "/exercises/"+variation.Slug, `{"archived":true,"name":"Paused dumbbell press"}`, owner, 200)
	request("POST", "/exercises", create("Paused dumbbell press", ""), owner, 409)
	var retry exercise
	if err := json.Unmarshal(request("POST", "/exercises", body, owner, 200).Body.Bytes(), &retry); err != nil || retry.Slug != variation.Slug || !retry.Archived || retry.Name != "Paused dumbbell press" {
		t.Fatalf("retry changed archived/renamed identity: %+v", retry)
	}
	res = request("GET", "/exercises?includeArchived=true&name=paused", "", owner, 200)
	if err := json.Unmarshal(res.Body.Bytes(), &matches); err != nil || len(matches) != 1 || matches[0].Slug != variation.Slug || !matches[0].Archived {
		t.Fatalf("archived suggestion: %s", res.Body.String())
	}

	const writers = 8
	var wg sync.WaitGroup
	results := make(chan *httptest.ResponseRecorder, writers)
	start := make(chan struct{})
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			req := httptest.NewRequest("POST", "/api/v1/exercises", strings.NewReader(create("Concurrent paused press", "")))
			req.Header.Set("Content-Type", "application/json")
			req.AddCookie(owner)
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			results <- res
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	success := 0
	for res := range results {
		if res.Code == 200 {
			success++
		} else if res.Code != 409 {
			t.Fatalf("concurrent create: %s", res.Body.String())
		}
	}
	if success != 1 {
		t.Fatalf("concurrent creates made %d exercises", success)
	}
}

func TestImportPreventsExerciseDuplicatesAndPreservesLegacyIdentity(t *testing.T) {
	pool := newIsolatedRuntimeDB(t)
	router := newWorkoutTestRouter(pool)
	request, register := workoutTestClient(t, router)
	source, target := register("legacy-source@example.test"), register("legacy-target@example.test")
	var ex struct{ Slug string }
	if err := json.Unmarshal(request("POST", "/exercises", `{"name":"Legacy private press","categoryId":"chest","trackingType":"weight_reps","loadLabel":"lb per hand"}`, source, 200).Body.Bytes(), &ex); err != nil {
		t.Fatal(err)
	}
	workout := "/workouts/" + uuid.Must(uuid.NewV4()).String()
	request("PUT", workout, "{}", source, 200)
	request("PUT", workout+"/exercises/"+ex.Slug, "{}", source, 200)
	request("PUT", workout+"/exercises/"+ex.Slug+"/sets/"+uuid.Must(uuid.NewV4()).String(), `{"kind":"normal","weightLb":20,"reps":18,"effort":"hard","note":"Keep this history"}`, source, 200)
	request("PUT", workout+"/finish", "{}", source, 200)
	seedLegacyWorkoutRow(t, pool, request("GET", "/auth/me", "", source, 200), "UPDATE exercise_catalog SET name='Dumbbell Bench Press' WHERE owner_id=$1 AND slug=$2", ex.Slug)
	backup := request("GET", "/account/export", "", source, 200).Body.String()
	self := importResponse[importReport](t, request("POST", "/account/import", backup, source, 200))
	if len(self.Conflicts) > 0 || self.Added != (importCounts{}) || self.Skipped.Sets != 1 {
		t.Fatalf("legacy identity retry changed: %+v", self)
	}
	preview := importResponse[importReport](t, request("POST", "/account/import/preview", backup, target, 200))
	if len(preview.Conflicts) == 0 {
		t.Fatal("shared collision not reported")
	}
	request("POST", "/account/import", backup, target, 409)
	if got := request("GET", "/workouts", "", target, 200).Body.String(); strings.TrimSpace(got) != "[]" {
		t.Fatalf("conflicting import partially saved workouts: %s", got)
	}
	if got := request("GET", "/exercises", "", target, 200).Body.String(); strings.Contains(got, "private-") {
		t.Fatal("conflicting import partially saved exercise")
	}

	var contents map[string]json.RawMessage
	if err := json.Unmarshal([]byte(backup), &contents); err != nil {
		t.Fatal(err)
	}
	var definitions []map[string]any
	if err := json.Unmarshal(contents["exercises"], &definitions); err != nil {
		t.Fatal(err)
	}
	definitions[0]["name"] = "Distinct imported press"
	contents["exercises"], _ = json.Marshal(definitions)
	valid, _ := json.Marshal(contents)
	imported := importResponse[importReport](t, request("POST", "/account/import", string(valid), target, 200))
	if len(imported.Conflicts) > 0 || imported.Added.Sets != 1 {
		t.Fatalf("distinct variation failed: %+v", imported)
	}
	repeat := importResponse[importReport](t, request("POST", "/account/import", string(valid), target, 200))
	if len(repeat.Conflicts) > 0 || repeat.Added != (importCounts{}) {
		t.Fatalf("repeat import changed data: %+v", repeat)
	}
	request("POST", "/exercises", `{"name":"DISTINCT--IMPORTED PRESS","categoryId":"chest","trackingType":"weight_reps"}`, target, 409)
	for _, field := range []string{"Keep this history", `"effort":"hard"`, `"weight_lb":20`, `"reps":18`} {
		if !strings.Contains(request("GET", "/account/export", "", target, 200).Body.String(), field) {
			t.Fatalf("export lost %s", field)
		}
	}

	// Race an import with creation of the same definition. Either operation may
	// win; both may report success through full-definition reuse, but only one
	// destination identity may be created.
	racing := register("import-create-race@example.test")
	results := make(chan *httptest.ResponseRecorder, 2)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, op := range []struct{ path, body string }{{"/account/import", string(valid)}, {"/exercises", `{"name":"Distinct imported press","categoryId":"chest","trackingType":"weight_reps","loadLabel":"lb per hand"}`}} {
		wg.Add(1)
		go func(path, body string) {
			defer wg.Done()
			<-start
			req := httptest.NewRequest("POST", "/api/v1"+path, bytes.NewBufferString(body))
			req.Header.Set("Content-Type", "application/json")
			req.AddCookie(racing)
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			results <- res
		}(op.path, op.body)
	}
	close(start)
	wg.Wait()
	close(results)
	for res := range results {
		if res.Code != 200 && res.Code != 409 {
			t.Fatalf("race: %d %s", res.Code, res.Body.String())
		}
	}
	var library []struct{ Name string }
	if err := json.Unmarshal(request("GET", "/exercises", "", racing, 200).Body.Bytes(), &library); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, row := range library {
		if row.Name == "Distinct imported press" {
			count++
		}
	}
	if count != 1 {
		t.Fatal(fmt.Sprintf("import/create race made %d definitions", count))
	}
}
