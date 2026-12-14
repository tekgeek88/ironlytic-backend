package http_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestAskOnlyReferencesOwnedFinishedWorkingSets(t *testing.T) {
	call, register := newWorkoutTestAPI(t)
	a, b := register("ask@example.test"), register("other-ask@example.test")
	const path = "/planner/ask"
	const query = `{"question":"When did I last increase weight?","slug":"dumbbell-bench-press","today":"2025-01-30","useHistory":true}`
	call("POST", path, query, nil, 401)
	call("POST", path, strings.Replace(query, "true", "false", 1), a, 403)
	for _, bad := range []string{query + "{}", strings.Replace(query, "2025-01-30", "2025-02-29", 1), strings.Replace(query, "When", strings.Repeat("a", 301), 1), strings.Replace(query, `"slug"`, `"ownerId"`, 1)} {
		call("POST", path, bad, a, 400)
	}
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	session := func(day, weight int, slug string, finish bool) string {
		t.Helper()
		workout := "/workouts/" + id()
		call("PUT", workout, fmt.Sprintf(`{"title":"Private session","startedAt":"2025-01-%02dT12:00:00Z","timeZone":"UTC"}`, day), a, 200)
		ex := workout + "/exercises/" + slug
		call("PUT", ex, "{}", a, 200)
		call("PUT", ex+"/sets/"+id(), `{"kind":"warmup","reps":5,"weightLb":75}`, a, 200)
		setID := id()
		call("PUT", ex+"/sets/"+setID, fmt.Sprintf(`{"kind":"normal","weightLb":%d,"reps":9,"note":"Private note"}`, weight), a, 200)
		if finish {
			call("PUT", workout+"/finish", fmt.Sprintf(`{"endedAt":"2025-01-%02dT12:30:00Z"}`, day), a, 200)
		}
		return setID
	}
	curl := session(15, 10, "hammer-curl", true)
	first := session(24, 15, "dumbbell-bench-press", true)
	second := session(26, 20, "dumbbell-bench-press", true)
	session(27, 20, "dumbbell-bench-press", true)
	session(31, 50, "dumbbell-bench-press", true)
	session(29, 40, "dumbbell-bench-press", false)
	type answer struct {
		Answer  string
		Sources []struct{ Day, WorkoutID, SetID, Label string }
	}
	res := call("POST", path, query, a, 200)
	got := importResponse[answer](t, res)
	if strings.Contains(res.Body.String(), "Private") || len(got.Sources) != 2 || got.Sources[0].SetID != second || got.Sources[1].SetID != first ||
		got.Sources[0].Day != "2025-01-26" || !strings.Contains(got.Answer, "20 lb per hand") {
		t.Fatalf("wrong citations %+v", got)
	}
	other := importResponse[answer](t, call("POST", path, query, b, 200))
	if other.Sources == nil || len(other.Sources) != 0 {
		t.Fatalf("leaked private history %+v", other)
	}
	areas := importResponse[answer](t, call("POST", path, `{"question":"Which muscle groups have I missed?","today":"2025-01-30","useHistory":true}`, a, 200))
	if len(areas.Sources) != 1 || areas.Sources[0].SetID != curl || !strings.Contains(areas.Answer, "Biceps") {
		t.Fatalf("missing group %+v", areas)
	}
	call("PUT", "/account/ai-preferences", `{"plannerUseHistory":false}`, a, 200)
	call("POST", path, query, a, 403)
}
