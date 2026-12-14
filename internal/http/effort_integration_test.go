package http_test

import (
	"encoding/json"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestSetEffort(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner := register("effort@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	workout := "/workouts/" + id()
	curl := workout + "/exercises/hammer-curl"
	set := curl + "/sets/" + id()
	request("PUT", workout, `{"startedAt":"2025-05-01T10:00:00Z"}`, owner, 200)
	request("PUT", curl, "{}", owner, 200)

	for _, bad := range []string{`""`, `"moderate"`, `"Hard"`, `1`, `false`, `[]`, `{}`} {
		request("PUT", set, `{"kind":"normal","weightLb":25,"reps":8,"effort":`+bad+"}", owner, 400)
	}
	save := func(body string, wantRevision int) {
		t.Helper()
		var result struct{ Revision int }
		response := request("PUT", set, body, owner, 200)
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.Revision != wantRevision {
			t.Fatalf("want revision %d, got %s (%v)", wantRevision, response.Body.String(), err)
		}
	}
	check := func(wantEffort, wantNote string, wantRevision int) {
		t.Helper()
		var detail struct {
			Exercises []struct {
				Sets []struct {
					Effort   json.RawMessage
					Note     string
					Revision int
				}
			}
		}
		response := request("GET", workout, "", owner, 200)
		if err := json.Unmarshal(response.Body.Bytes(), &detail); err != nil || len(detail.Exercises) != 1 || len(detail.Exercises[0].Sets) != 1 {
			t.Fatalf("expected one set, got %s (%v)", response.Body.String(), err)
		}
		got := detail.Exercises[0].Sets[0]
		if string(got.Effort) != wantEffort || got.Note != wantNote || got.Revision != wantRevision {
			t.Fatalf("unexpected set %s", response.Body.String())
		}
	}

	const legacy = `{"kind":"normal","weightLb":25,"reps":8}`
	save(legacy, 1)
	check("null", "", 1)
	request("DELETE", set+"?revision=1", "", owner, 200)
	set = curl + "/sets/" + id()
	const rated = `{"kind":"normal","weightLb":25,"reps":8,"note":"Slow descent","effort":"easy"}`
	save(rated, 1)
	save(rated, 1)
	check(`"easy"`, "Slow descent", 1)
	const corrected = `{"kind":"normal","weightLb":25,"reps":8,"note":"Slow descent","effort":"just_right","revision":1}`
	save(corrected, 2)
	save(corrected, 2)
	request("PUT", set, `{"kind":"normal","weightLb":25,"reps":8,"note":"Slow descent","effort":"hard","revision":1}`, owner, 409)
	check(`"just_right"`, "Slow descent", 2)

	// A cached client can change a note without knowing about the rating.
	save(`{"kind":"normal","weightLb":25,"reps":8,"note":"Control","revision":2}`, 3)
	check(`"just_right"`, "Control", 3)
	const clearRating = `{"kind":"normal","weightLb":25,"reps":8,"note":"Control","effort":null,"revision":3}`
	save(clearRating, 4)
	save(clearRating, 4)
	check("null", "Control", 4)
	request("PUT", workout+"/finish", `{"endedAt":"2025-05-01T10:30:00Z"}`, owner, 200)
	save(`{"kind":"normal","weightLb":25,"reps":8,"note":"Control","effort":"hard","revision":4}`, 5)
	check(`"hard"`, "Control", 5)
}
