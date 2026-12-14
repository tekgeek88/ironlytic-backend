package http_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"testing"

	"github.com/tekgeek88/ironlytic-backend/internal/config"
	api "github.com/tekgeek88/ironlytic-backend/internal/http"
	"github.com/tekgeek88/ironlytic-backend/internal/platform/db"
)

func TestStagingPlannerExample(t *testing.T) {
	pool := newIsolatedRuntimeDB(t)
	router := api.NewRouter(config.Config{CORSAllowedOrigins: []string{"http://localhost"}, AppEnv: "staging", SessionCookieName: "ironlytic_test", SessionTTLHours: 1}, slog.New(slog.NewTextHandler(io.Discard, nil)), &db.Postgres{Pool: pool})
	call, register := workoutTestClient(t, router)
	owner := register("planner@example.test")
	// Legacy same-name private definitions must never replace canonical shared
	// identifiers selected by the AI planner.
	var legacy struct{ Slug string }
	if err := json.Unmarshal(call("POST", "/exercises", `{"name":"Legacy planner press","categoryId":"chest","trackingType":"weight_reps","loadLabel":"lb per hand"}`, owner, 200).Body.Bytes(), &legacy); err != nil {
		t.Fatal(err)
	}
	seedLegacyWorkoutRow(t, pool, call("GET", "/auth/me", "", owner, 200), "UPDATE exercise_catalog SET name='Dumbbell Bench Press' WHERE owner_id=$1 AND slug=$2", legacy.Slug)
	call("GET", "/planner/options", "", nil, 401)
	var options struct {
		Live, Example  bool
		ExampleRequest string
	}
	if err := json.Unmarshal(call("GET", "/planner/options", "", owner, 200).Body.Bytes(), &options); err != nil || options.Live || !options.Example {
		t.Fatal("unexpected staging options")
	}
	payload := map[string]any{"prompt": options.ExampleRequest, "example": true}
	body := func() string { b, _ := json.Marshal(payload); return string(b) }
	var interpreted struct {
		Simulated   bool
		Constraints struct {
			Minutes   int
			Focus     string
			Equipment []string
		}
	}
	if err := json.Unmarshal(call("POST", "/planner/interpret", body(), owner, 200).Body.Bytes(), &interpreted); err != nil || !interpreted.Simulated || interpreted.Constraints.Minutes != 30 || interpreted.Constraints.Focus != "Upper body" {
		t.Fatalf("interpretation %+v", interpreted)
	}
	payload["constraints"] = interpreted.Constraints
	var d struct {
		Simulated        bool
		EstimatedMinutes int
		Exercises        []struct {
			Slug                 string
			Sets, RepMin, RepMax int
		}
	}
	if err := json.Unmarshal(call("POST", "/planner/draft", body(), owner, 200).Body.Bytes(), &d); err != nil || !d.Simulated || len(d.Exercises) < 2 || d.EstimatedMinutes > 30 || d.Exercises[0].Slug != "dumbbell-bench-press" {
		t.Fatalf("invalid draft %+v", d)
	}
	interpreted.Constraints.Equipment = []string{}
	payload["constraints"] = interpreted.Constraints
	call("POST", "/planner/draft", body(), owner, 200)
	payload["example"] = false
	call("POST", "/planner/draft", body(), owner, 503)
}

func TestPlannerUsesOnlyOptedInCurrentTrainingPreferences(t *testing.T) {
	pool := newIsolatedRuntimeDB(t)
	router := api.NewRouter(config.Config{CORSAllowedOrigins: []string{"http://localhost"}, AppEnv: "staging", SessionCookieName: "ironlytic_test", SessionTTLHours: 1}, slog.New(slog.NewTextHandler(io.Discard, nil)), &db.Postgres{Pool: pool})
	call, register := workoutTestClient(t, router)
	owner := register("planned-lifts@example.test")
	other := register("other-lifts@example.test")
	call("PUT", "/training-preferences", `{"minutes":45,"preferredExercises":["hammer-curl"],"avoidExercises":["dumbbell-bench-press"]}`, owner, 200)
	var options struct {
		ExampleRequest   string
		TrainingDefaults struct {
			Revision                            string
			Minutes, PreferredCount, AvoidCount int
		}
	}
	if err := json.Unmarshal(call("GET", "/planner/options", "", owner, 200).Body.Bytes(), &options); err != nil {
		t.Fatal(err)
	}
	saved := options.TrainingDefaults
	if saved.Revision == "" || saved.Minutes != 45 || saved.PreferredCount != 1 || saved.AvoidCount != 1 {
		t.Fatalf("unexpected planner settings %+v", saved)
	}
	payload := map[string]any{"prompt": options.ExampleRequest, "example": true,
		"constraints": map[string]any{"minutes": 30, "focus": "Upper body", "equipment": []string{"dumbbells", "bench"}}}
	body := func() string { b, _ := json.Marshal(payload); return string(b) }
	checkDraft := func(wantFirst string, expectBench bool) {
		t.Helper()
		var d struct {
			Exercises, Choices []struct{ Slug string }
		}
		if err := json.Unmarshal(call("POST", "/planner/draft", body(), owner, 200).Body.Bytes(), &d); err != nil || len(d.Exercises) == 0 || d.Exercises[0].Slug != wantFirst {
			t.Fatalf("invalid draft %+v", d)
		}
		hasBench := false
		for _, choice := range d.Choices {
			if choice.Slug == "dumbbell-bench-press" {
				hasBench = true
			}
		}
		if hasBench != expectBench {
			t.Fatal("swap menu ignored exercise preferences")
		}
	}
	checkDraft("dumbbell-bench-press", true)
	payload["trainingRevision"] = saved.Revision
	checkDraft("hammer-curl", false)
	call("POST", "/planner/interpret", body(), other, 409)
	call("POST", "/planner/draft", body(), other, 409)
	call("PUT", "/training-preferences", "{}", owner, 200)
	call("POST", "/planner/draft", body(), owner, 409)
}
