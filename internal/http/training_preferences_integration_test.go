package http_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/tekgeek88/ironlytic-backend/internal/workout"
)

func TestTrainingPreferencesLifecycle(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	a, b := register("training-a@example.test"), register("training-b@example.test")
	const path = "/training-preferences"
	type view struct {
		workout.TrainingPreferences
		Revision string
	}
	get := func(who *http.Cookie) view {
		t.Helper()
		return importResponse[view](t, request("GET", path, "", who, 200))
	}
	request("GET", path, "", nil, 401)
	empty := get(a)
	if !empty.Empty() || empty.Revision == "" {
		t.Fatalf("unexpected defaults %+v", empty)
	}
	lift := importResponse[struct{ Slug string }](t, request("POST", "/exercises",
		`{"name":"Slow press","categoryId":"chest","trackingType":"weight_reps","loadLabel":"lb per hand"}`, a, 200))
	body := fmt.Sprintf(`{"revision":%q,"goal":"strength","experience":"beginner","progression":"conservative",
        "daysPerWeek":5,"minutes":45,"location":"home","dumbbellIncrementLb":2.75,
        "equipment":["dumbbells","bench"],"preferredExercises":[%q],"avoidExercises":["push-up"]}`, empty.Revision, lift.Slug)
	request("PUT", path, body, b, 400)
	request("PUT", path, `{"equipment":["unknown"]}`, a, 400)
	saved := importResponse[view](t, request("PUT", path, body, a, 200))
	request("PUT", path, body, a, 200) // A retry of a successful write is safe.
	request("PUT", path, fmt.Sprintf(`{"revision":%q,"goal":"muscle"}`, empty.Revision), a, 409)
	got := get(a)
	if got.Revision != saved.Revision || got.Revision != got.TrainingPreferences.Revision() || got.Minutes != 45 || got.Goal != "strength" ||
		!slices.Equal(got.Equipment, []string{"bench", "dumbbells"}) || !slices.Equal(got.PreferredExercises, []string{lift.Slug}) ||
		!slices.Equal(got.AvoidExercises, []string{"push-up"}) || !get(b).Empty() {
		t.Fatalf("profile changed or leaked: %+v", got)
	}

	backup := request("GET", "/account/export", "", a, 200).Body.String()
	if !strings.Contains(backup, `"trainingPreferences"`) || strings.Contains(backup, saved.Revision) {
		t.Fatal("backup missing profile or leaking its edit token")
	}
	request("POST", "/account/import/preview", strings.Replace(backup, `"bench"`, `"unknown-gear"`, 1), b, 400)
	type counts struct{ TrainingPreferences int }
	type report struct {
		Added, Skipped counts
		Conflicts      []string
	}
	const apply = "/account/import"
	preview := importResponse[report](t, request("POST", apply+"/preview", backup, b, 200))
	if preview.Added.TrainingPreferences != 1 || len(preview.Conflicts) > 0 || !get(b).Empty() {
		t.Fatal("wrong preview", preview)
	}
	request("POST", apply, backup, b, 200)
	imported := get(b)
	if imported.DumbbellIncrementLb != 2.75 || len(imported.PreferredExercises) != 1 || imported.PreferredExercises[0] == lift.Slug {
		t.Fatalf("private slug did not follow import: %+v", imported)
	}
	again := importResponse[report](t, request("POST", apply, backup, b, 200))
	if again.Skipped.TrainingPreferences != 1 || len(again.Conflicts) > 0 {
		t.Fatal("repeat import changed preferences", again)
	}
	request("PUT", path, `{"minutes":30}`, b, 200)
	request("POST", apply, backup, b, 409)
	if get(b).Minutes != 30 {
		t.Fatal("conflicting import overwrote preferences")
	}

	// Changing an exercise choice invalidates an old merge preview. On
	// confirmation the exclusion takes precedence over the preferred source.
	merge := "/exercises/" + lift.Slug + "/merge"
	token := func() string {
		return importResponse[struct{ PreviewToken string }](t, request("POST", merge+"/preview",
			`{"destinationSlug":"dumbbell-bench-press"}`, a, 200)).PreviewToken
	}
	const confirmation = `{"destinationSlug":"dumbbell-bench-press","previewToken":%q}`
	old := token()
	request("PUT", path, fmt.Sprintf(`{"preferredExercises":[%q],"avoidExercises":["dumbbell-bench-press"]}`, lift.Slug), a, 200)
	request("POST", merge, fmt.Sprintf(confirmation, old), a, 409)
	request("POST", merge, fmt.Sprintf(confirmation, token()), a, 200)
	if linked := get(a); len(linked.PreferredExercises) > 0 || !slices.Equal(linked.AvoidExercises, []string{"dumbbell-bench-press"}) {
		t.Fatal("merge lost exclusion", linked)
	}
	request("PUT", path, fmt.Sprintf(`{"preferredExercises":[%q]}`, lift.Slug), a, 400)
	request("PUT", path, `{}`, a, 200)
	if !get(a).Empty() || get(b).Minutes != 30 {
		t.Fatal("reset failed or affected another owner")
	}
}
