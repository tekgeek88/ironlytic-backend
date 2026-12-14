package http_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/url"
	"slices"
	"testing"

	"github.com/tekgeek88/ironlytic-backend/internal/config"
	api "github.com/tekgeek88/ironlytic-backend/internal/http"
	"github.com/tekgeek88/ironlytic-backend/internal/platform/db"
)

func TestHomeGymEquipmentInCatalogAndPlanner(t *testing.T) {
	pool := newIsolatedRuntimeDB(t)
	cfg := config.Config{CORSAllowedOrigins: []string{"http://localhost"}, AppEnv: "staging", SessionCookieName: "ironlytic_test", SessionTTLHours: 1}
	router := api.NewRouter(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), &db.Postgres{Pool: pool})
	call, register := workoutTestClient(t, router)
	owner := register("home-gym@example.test")
	call("PUT", "/training-preferences", `{"equipment":["smith machine","dip station","functional trainer"]}`, owner, 200)
	type options struct {
		ExampleRequest   string
		Equipment        []string
		TrainingDefaults struct{ Equipment []string }
	}
	opts := importResponse[options](t, call("GET", "/planner/options?program=true", "", owner, 200))
	gear := []string{"dip station", "functional trainer", "smith machine"}
	if !slices.Equal(opts.TrainingDefaults.Equipment, gear) {
		t.Fatalf("saved equipment changed: %v", opts.TrainingDefaults.Equipment)
	}
	for _, item := range gear {
		if !slices.Contains(opts.Equipment, item) {
			t.Fatalf("missing equipment option %q", item)
		}
	}

	// Check the complete eligible set, independent of which lifts the draft selects.
	type lift struct{ Slug string }
	type draft struct{ Choices []lift }
	check := func(items, want, exclude []string) {
		t.Helper()
		query := url.Values{"equipment": items}
		catalog := importResponse[[]lift](t, call("GET", "/exercises?"+query.Encode(), "", owner, 200))
		body, err := json.Marshal(map[string]any{
			"prompt": opts.ExampleRequest, "example": true,
			"constraints": map[string]any{"minutes": 30, "focus": "Full body", "equipment": items},
		})
		if err != nil {
			t.Fatal(err)
		}
		plan := importResponse[draft](t, call("POST", "/planner/draft", string(body), owner, 200))
		for source, choices := range map[string][]lift{"catalog": catalog, "planner": plan.Choices} {
			for _, slug := range want {
				if !slices.Contains(choices, lift{slug}) {
					t.Errorf("%s missing %s with %v", source, slug, items)
				}
			}
			for _, slug := range exclude {
				if slices.Contains(choices, lift{slug}) {
					t.Errorf("%s offered %s with only %v", source, slug, items)
				}
			}
		}
	}
	cables := []string{"cable-bicep-curl", "cable-lateral-raise", "cable-woodchop", "single-arm-cable-row", "cable-chest-fly"}
	rope := []string{"cable-face-pull", "cable-pull-through", "cable-overhead-triceps-extension", "rope-triceps-pushdown", "kneeling-cable-crunch"}
	check([]string{"cable machine"}, cables, append(rope, "cable-chest-press"))
	check([]string{"cable machine", "rope attachment"}, rope, []string{"cable-chest-press"})
	check([]string{"rope attachment"}, nil, rope)
	check([]string{"functional trainer"}, append(cables, "cable-chest-press"),
		append(rope, "seated-cable-row", "lat-pulldown", "dip", "smith-machine-squat"))
	check([]string{"functional trainer", "rope attachment"}, rope, []string{"lat-pulldown"})
	check([]string{"smith machine"}, []string{"smith-machine-squat", "smith-machine-romanian-deadlift"},
		[]string{"smith-machine-bench-press", "barbell-back-squat", "cable-chest-press", "dip"})
	check(append(gear, "adjustable bench", "lat pulldown machine", "cable row machine"),
		[]string{"smith-machine-bench-press", "smith-machine-shoulder-press", "dip", "lat-pulldown", "seated-cable-row"},
		[]string{"bench-press", "barbell-back-squat", "pull-up"})
}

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
