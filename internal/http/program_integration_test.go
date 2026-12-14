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

func TestProgramPreviewUsesCurrentOwnerChoicesWithoutSaving(t *testing.T) {
	pool := newIsolatedRuntimeDB(t)
	cfg := config.Config{CORSAllowedOrigins: []string{"http://localhost"}, AppEnv: "staging", SessionCookieName: "ironlytic_test", SessionTTLHours: 1}
	router := api.NewRouter(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), &db.Postgres{Pool: pool})
	call, register := workoutTestClient(t, router)
	owner, other := register("program-preview@example.test"), register("program-peer@example.test")
	call("POST", "/planner/program", "{}", nil, 401)
	call("POST", "/exercises", `{"name":"My secret exercise","categoryId":"chest","trackingType":"weight_reps","loadLabel":"lb per hand"}`, owner, 200)
	call("PUT", "/training-preferences", `{"daysPerWeek":5,"equipment":["bench","dumbbells"],"avoidExercises":["dumbbell-bench-press"]}`, owner, 200)
	var options struct {
		ExampleRequest   string
		TrainingDefaults struct {
			Revision    string
			DaysPerWeek int
		}
	}
	if err := json.Unmarshal(call("GET", "/planner/options?program=true", "", owner, 200).Body.Bytes(), &options); err != nil ||
		options.TrainingDefaults.DaysPerWeek != 5 || options.TrainingDefaults.Revision == "" {
		t.Fatalf("program options %+v", options)
	}
	payload := map[string]any{
		"prompt": options.ExampleRequest, "days": 3, "example": true,
		"constraints": map[string]any{"minutes": 30, "equipment": []string{"dumbbells", "bench"}, "focus": "Upper body"},
	}
	body := func() string { raw, _ := json.Marshal(payload); return string(raw) }
	check := func(benchAllowed bool) {
		t.Helper()
		response := call("POST", "/planner/program", body(), owner, 200)
		var plan struct {
			Routines []struct {
				Name             string
				EstimatedMinutes int
				Exercises        []struct {
					Slug                 string
					Sets, RepMin, RepMax int
				}
			}
			Choices   []struct{ Slug, Name string }
			Simulated bool
		}
		if err := json.Unmarshal(response.Body.Bytes(), &plan); err != nil || len(plan.Routines) != 3 || !plan.Simulated || response.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected preview %v %+v", err, plan)
		}
		allowed := make(map[string]bool)
		for _, lift := range plan.Choices {
			if lift.Name == "My secret exercise" || lift.Slug == "bench-press" || lift.Slug == "goblet-squat" {
				t.Fatalf("ineligible lift %+v", lift)
			}
			allowed[lift.Slug] = true
		}
		if allowed["dumbbell-bench-press"] != benchAllowed {
			t.Fatal("preference not respected in exercise choices")
		}
		foundBench := false
		for _, routine := range plan.Routines {
			expected := 3
			for _, lift := range routine.Exercises {
				foundBench = foundBench || lift.Slug == "dumbbell-bench-press"
				if !allowed[lift.Slug] || lift.Sets < 1 || lift.RepMin < 1 || lift.RepMax < lift.RepMin {
					t.Fatalf("bad prescription %+v", lift)
				}
				expected += 1 + 2*lift.Sets
			}
			if len(routine.Exercises) == 0 || routine.Name == "" || routine.EstimatedMinutes != expected || expected > 30 {
				t.Fatalf("invalid session %+v", routine)
			}
		}
		if foundBench != benchAllowed {
			t.Fatal("preference not respected in rotation")
		}
	}
	check(true)
	payload["trainingRevision"] = options.TrainingDefaults.Revision
	check(false)
	call("POST", "/planner/program", body(), other, 409)
	call("PUT", "/training-preferences", `{"daysPerWeek":4}`, owner, 200)
	call("POST", "/planner/program", body(), owner, 409)
	var daysOnly struct {
		TrainingDefaults struct{ DaysPerWeek int }
	}
	if err := json.Unmarshal(call("GET", "/planner/options?program=true", "", owner, 200).Body.Bytes(), &daysOnly); err != nil || daysOnly.TrainingDefaults.DaysPerWeek != 4 {
		t.Fatalf("missing days-only default: %+v", daysOnly)
	}
	var single struct{ TrainingDefaults json.RawMessage }
	if err := json.Unmarshal(call("GET", "/planner/options", "", owner, 200).Body.Bytes(), &single); err != nil || len(single.TrainingDefaults) > 0 {
		t.Fatal("days-only preferences should not prompt for a single workout")
	}
	delete(payload, "trainingRevision")
	payload["example"] = false
	call("POST", "/planner/program", body(), owner, 503)
	var saved struct{ Routines []struct{ ID string } }
	if err := json.Unmarshal(call("GET", "/routines", "", owner, 200).Body.Bytes(), &saved); err != nil || len(saved.Routines) != 0 {
		t.Fatalf("preview changed saved routines: %+v", saved)
	}
}
