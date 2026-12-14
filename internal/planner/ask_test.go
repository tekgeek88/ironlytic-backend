package planner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/tekgeek88/ironlytic-backend/internal/domain"
	"github.com/tekgeek88/ironlytic-backend/internal/http/middleware"
)

func TestAskInterpretationScope(t *testing.T) {
	const question = "Did my reverse fly change?"
	m := newModel("fixture", "test")
	calls := 0
	result := `{"intent":"progress","exercise":"reverse fly","answer":"Invented answer"}`
	m.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		var body struct {
			Messages []struct{ Content string }
			Store    bool
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) != 2 || body.Store ||
			body.Messages[1].Content != `{"question":"Did my reverse fly change?"}` {
			t.Fatalf("only the typed question may be shared, got %+v", body)
		}
		if result == "" {
			return nil, errors.New("unavailable")
		}
		raw := fmt.Sprintf(`{"choices":[{"finish_reason":"stop","message":{"content":%q}}]}`, result)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(raw))}, nil
	})
	for preset, want := range askPrompts {
		if intent, ok := m.questionIntent(t.Context(), preset+"?"); ok || intent.Intent != want {
			t.Errorf("preset %q: %+v", preset, intent)
		}
	}
	for _, allowUser := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Set(middleware.CurrentUserKey, &domain.User{PlannerUseHistory: allowUser})
		c.Request = httptest.NewRequest("POST", "/planner/ask", strings.NewReader(fmt.Sprintf(`{"question":%q,"useHistory":%t,"today":"2025-01-30"}`, question, !allowUser)))
		service{model: m}.ask(c)
		if w.Code != 403 {
			t.Fatalf("disallowed history returned %d", w.Code)
		}
	}
	if calls != 0 {
		t.Fatal("called provider for a preset or without permission")
	}
	got, ok := m.questionIntent(t.Context(), question)
	if !ok || got.Intent != "progress" || got.Exercise != "reverse fly" {
		t.Fatalf("unrecognised intent %+v", got)
	}
	for _, result = range []string{`{"intent":"execute"}`, `{"intent":"progress","exercise":"bench"}`, ""} {
		if _, ok := m.questionIntent(t.Context(), question); ok {
			t.Fatalf("trusted unsupported provider result %q", result)
		}
	}
}

func TestAskHistoryFacts(t *testing.T) {
	bench := askVisit{Slug: "dumbbell-bench-press", Name: "Dumbbell Bench Press", Tracking: "weight_reps", LoadLabel: "lb per hand", Weight: 20, Reps: 10, SetID: "new", Day: "2025-01-30"}
	before := bench
	before.Weight = 15
	before.SetID = "old"
	other := bench
	other.Slug = "other"
	other.Name = "Other press"
	other.SetID = "unrelated"
	last := other
	last.Weight = 5
	left := bench
	left.Side = "left"
	left.Weight = 500
	visits := []askVisit{bench, other, left, last, before}
	ask := func(q string) askResponse {
		intent, _ := model{}.questionIntent(context.Background(), q)
		var r askResponse
		r.compare(visits, askRequest{Question: q}, intent, "kg")
		return r
	}
	r := ask("When did I last increase the weight on my bench?")
	if !strings.Contains(r.Answer, "2025-01-30") || len(r.Sources) != 2 || r.Sources[0].SetID != "new" || r.Sources[1].SetID != "old" ||
		!strings.Contains(r.Answer, "9.07 kg per hand") {
		t.Fatalf("incorrect weight evidence %+v", r)
	}
	if r = ask("Why has my dumbbell reverse fly stalled?"); len(r.Sources) > 0 || !strings.Contains(r.Answer, "identify") {
		t.Fatalf("substituted an unrelated exercise %+v", r)
	}
	other.Name = "Bench Press"
	visits = append(visits, other)
	if r = ask("When did I last increase my bench?"); len(r.Sources) > 0 || !strings.Contains(r.Answer, "identify") {
		t.Fatalf("ambiguous exercise %+v", r)
	}
	visits = []askVisit{bench, bench}
	if r = ask("Which lifts are stalling?"); len(r.Sources) != 2 || !strings.Contains(r.Answer, "don’t establish") {
		t.Fatalf("unsupported cause %+v", r)
	}
	for _, kind := range []string{"reps", "duration", "cardio"} {
		visits = []askVisit{{Tracking: kind, Slug: "lift", Reps: 9, Seconds: 62}, {Tracking: kind, Slug: "lift", Reps: 7, Seconds: 58}}
		r = ask("Where am I improving?")
		if len(r.Sources) != 2 || strings.Contains(r.Answer, "kg") {
			t.Fatalf("non-weight progress %+v", r)
		}
	}
}
