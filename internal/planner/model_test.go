package planner

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestModelContractAndValidation(t *testing.T) {
	choices := []exercise{{Slug: "push-up"}}
	p := constraints{30, "Upper body", []string{}}
	m := newModel("test-only", "fixture-model")
	m.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.openai.com" || r.Header.Get("Authorization") != "Bearer test-only" {
			t.Fatal("unexpected model destination")
		}
		var sent struct {
			Messages []struct{ Role, Content string }
			Model    string
		}
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil || len(sent.Messages) != 2 || sent.Model != "fixture-model" || !strings.Contains(sent.Messages[1].Content, "push-up") {
			t.Fatalf("invalid request: %v", err)
		}
		// This simulates provider JSON; it never makes a network call.
		reply := `{"choices":[{"finish_reason":"stop","message":{"content":"{\"name\":\"Upper body\",\"exercises\":[{\"slug\":\"push-up\",\"sets\":3,\"repMin\":8,\"repMax\":12}]}"}}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})
	var d draft
	if err := m.generate(context.Background(), "Use catalog JSON", choices, &d); err != nil || !validate(d, choices, p) {
		t.Fatalf("simulated model result: %v %+v", err, d)
	}
	for _, bad := range []prescription{{"unknown", 1, 8, 12}, {"push-up", 0, 8, 12}, {"push-up", 3, 15, 8}, {"push-up", 3, 0, 12}} {
		if validate(draft{"Plan", []prescription{bad}}, choices, p) {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if validate(d, choices, constraints{Minutes: 6}) || validate(draft{"Plan", append(d.Exercises, d.Exercises...)}, choices, p) {
		t.Fatal("accepted over-budget or duplicate exercises")
	}
}
