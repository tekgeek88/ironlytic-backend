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
