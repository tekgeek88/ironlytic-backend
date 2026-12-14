package planner

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/tekgeek88/ironlytic-backend/internal/workout"
)

func TestProgramCoordinatesDaysInOneRequest(t *testing.T) {
	in := request{
		Prompt: "Upper and lower rotation", Days: 2, Constraints: constraints{30, "Full body", []string{"dumbbells"}},
		TrainingRevision: "hidden-revision",
		preferences: workout.TrainingPreferences{
			Goal: "muscle", Experience: "beginner", DaysPerWeek: 5,
			PreferredExercises: []string{"hammer-curl", "private-lift"}, AvoidExercises: []string{"avoid-lift"},
		},
	}
	choices, preferred := filterChoices([]exercise{{Slug: "hammer-curl"}, {Slug: "avoid-lift"}, {Slug: "goblet-squat"}}, in.preferences)
	m := newModel("test-only", "fixture-model")
	calls := 0
	m.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		var sent struct {
			Store    bool
			Cap      int `json:"max_completion_tokens"`
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil || sent.Store || sent.Cap != 1800 || len(sent.Messages) != 2 {
			t.Fatalf("unexpected program request: %+v, %v", sent, err)
		}
		content := sent.Messages[1].Content
		for _, blocked := range []string{"private-lift", "avoid-lift", "hidden-revision", "daysPerWeek", "history", "notes"} {
			if strings.Contains(content, blocked) {
				t.Fatalf("unexpected model input %q", blocked)
			}
		}
		for _, required := range []string{in.Prompt, `"days":2`, `"choiceId":2`, `"preferred":["hammer-curl"]`, "goblet-squat", "muscle", "beginner"} {
			if !strings.Contains(content, required) {
				t.Fatalf("program request missing %q", required)
			}
		}
		program := `{"routines":[{"name":" Upper A ","lifts":[[1,3,8,12]]},{"name":"Lower B","lifts":[[2,2,10,12]]}]}`
		encoded, _ := json.Marshal(program)
		reply := `{"choices":[{"finish_reason":"stop","message":{"content":` + string(encoded) + `}}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})
	days, err := m.program(t.Context(), in, choices, preferred)
	if err != nil || calls != 1 {
		t.Fatalf("model calls %d, %v", calls, err)
	}
	routines, ok := reviewProgram(days, in, choices)
	if !ok || len(routines) != 2 || routines[0].Name != "Upper A" || routines[0].EstimatedMinutes != 10 ||
		routines[1].EstimatedMinutes != 8 || routines[1].Exercises[0].Slug != "goblet-squat" {
		t.Fatalf("unexpected rotation %+v", routines)
	}
}

func TestProgramRejectsPartialOrInvalidRotations(t *testing.T) {
	in := request{Days: 2, Constraints: constraints{15, "Upper body", []string{}}}
	choices := []exercise{{Slug: "push-up"}, {Slug: "pull-up"}}
	m := newModel("test-only", "fixture-model")
	for name, plan := range map[string]string{
		"missing day":            `{"routines":[{"name":"A","lifts":[[1,3,8,12]]}]}`,
		"invalid ID":             `{"routines":[{"name":"A","lifts":[[1,3,8,12]]},{"name":"B","lifts":[[3,3,8,12]]}]}`,
		"short tuple":            `{"routines":[{"name":"A","lifts":[[1,3,8,12]]},{"name":"B","lifts":[[2,3,8]]}]}`,
		"weight supplied":        `{"routines":[{"name":"A","lifts":[[1,3,8,12]]},{"name":"B","lifts":[[2,3,8,12,100]]}]}`,
		"duplicate workout name": `{"routines":[{"name":"A","lifts":[[1,3,8,12]]},{"name":" a ","lifts":[[2,3,8,12]]}]}`,
		"duplicate lift":         `{"routines":[{"name":"A","lifts":[[1,3,8,12]]},{"name":"B","lifts":[[2,1,8,12],[2,1,10,12]]}]}`,
		"bad reps":               `{"routines":[{"name":"A","lifts":[[1,3,8,12]]},{"name":"B","lifts":[[2,3,12,8]]}]}`,
		"too long":               `{"routines":[{"name":"A","lifts":[[1,3,8,12]]},{"name":"B","lifts":[[2,6,8,12]]}]}`,
		"malformed":              `{"routines":[`,
	} {
		t.Run(name, func(t *testing.T) {
			m.client.Transport = transportFunc(func(*http.Request) (*http.Response, error) {
				encoded, _ := json.Marshal(plan)
				reply := `{"choices":[{"finish_reason":"stop","message":{"content":` + string(encoded) + `}}]}`
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
			})
			days, err := m.program(t.Context(), in, choices, nil)
			if err == nil {
				if routines, ok := reviewProgram(days, in, choices); ok || routines != nil {
					t.Fatalf("invalid response yielded %+v", routines)
				}
			}
		})
	}
}

func TestProgramRejectsInvalidRequestsBeforeReadingCatalog(t *testing.T) {
	for _, tc := range []struct {
		days, minutes    int
		staging, example bool
		status           int
	}{
		{1, 30, false, false, 400}, {8, 30, false, false, 400},
		{3, 5, false, false, 400}, {3, 181, false, false, 400},
		{3, 30, false, true, 400}, {4, 30, true, true, 400},
	} {
		s := service{model: newModel("test-only", "fixture-model"), examples: tc.staging}
		res := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(res)
		body, _ := json.Marshal(request{Prompt: exampleRequest, Days: tc.days, Example: tc.example, Constraints: constraints{tc.minutes, "Upper body", []string{"dumbbells", "bench"}}})
		c.Request = httptest.NewRequest("POST", "/planner/program", bytes.NewReader(body))
		s.createProgram(c)
		if res.Code != tc.status {
			t.Fatalf("input %+v got %d", tc, res.Code)
		}
	}
}
