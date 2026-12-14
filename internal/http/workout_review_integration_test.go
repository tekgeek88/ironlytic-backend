package http_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid/v5"
)

func TestWorkoutFeedbackAndExercisePreferences(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	a, b := register("feedback-a@example.test"), register("feedback-b@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	const slug = "dumbbell-bench-press"
	const prefPath = "/exercises/" + slug + "/preferences"
	type pref struct {
		Slug           string
		Favorite       bool
		Aliases        []string
		LastWorkingSet *struct {
			WeightLb float64
			Reps     int
			Effort   string
		}
	}
	bench := func(owner *http.Cookie) pref {
		t.Helper()
		rows := importResponse[[]pref](t, request("GET", "/exercises?name=Dumbbell%20Bench%20Press", "", owner, 200))
		for _, row := range rows {
			if row.Slug == slug {
				return row
			}
		}
		t.Fatal("bench missing")
		return pref{}
	}
	const body = `{"favorite":true,"aliases":[" DB bench ","db BENCH","Flat"]}`
	request("PUT", prefPath, body, a, 200)
	request("PUT", prefPath, `{"favorite":true}`, a, 400)
	request("PUT", prefPath, `{"favorite":true,"aliases":[" "]}`, a, 400)
	custom := importResponse[pref](t, request("POST", "/exercises", `{"name":"Slow DB press","categoryId":"chest","trackingType":"weight_reps"}`, a, 200))
	request("PUT", "/exercises/"+custom.Slug+"/preferences", body, b, 404)
	request("PUT", "/exercises/"+custom.Slug+"/preferences", body, a, 200)
	if p := bench(a); !p.Favorite || !slices.Equal(p.Aliases, []string{"DB bench", "Flat"}) || p.LastWorkingSet != nil {
		t.Fatalf("unexpected preferences: %+v", p)
	}

	start := func(age time.Duration) string {
		path := "/workouts/" + id()
		request("PUT", path, fmt.Sprintf(`{"title":"Upper","timeZone":"UTC","startedAt":%q}`, time.Now().UTC().Add(-age).Format(time.RFC3339)), a, 200)
		request("PUT", path+"/exercises/"+slug, "{}", a, 200)
		return path
	}
	log := func(path, kind string, weight int) {
		request("PUT", path+"/exercises/"+slug+"/sets/"+id(), fmt.Sprintf(`{"kind":%q,"weightLb":%d,"reps":10,"effort":"easy"}`, kind, weight), a, 200)
	}
	old := start(72 * time.Hour)
	log(old, "normal", 40)
	request("PUT", old+"/finish", "{}", a, 200)
	path := start(48 * time.Hour)
	log(path, "normal", 20)
	log(path, "normal", 15)
	request("PUT", path+"/finish", `{"effort":"medium"}`, a, 400)
	request("PUT", path+"/finish", `{"note":"`+strings.Repeat("x", 1001)+`"}`, a, 400)
	request("PUT", path+"/finish", `{"effort":"just_right","note":"  Good session  "}`, a, 200)
	request("PUT", path+"/finish", `{"effort":"hard","note":"retry"}`, a, 200)
	warm := start(24 * time.Hour)
	log(warm, "warmup", 65)
	request("PUT", warm+"/finish", "{}", a, 200)
	log(start(time.Hour), "normal", 70)
	if p := bench(b); p.Favorite || len(p.Aliases) != 0 || p.LastWorkingSet != nil {
		t.Fatalf("another owner saw history: %+v", p)
	}
	check := func(owner *http.Cookie) {
		t.Helper()
		review := importResponse[struct{ Effort, Note string }](t, request("GET", path, "", owner, 200))
		if review.Effort != "just_right" || review.Note != "Good session" {
			t.Fatalf("feedback changed: %+v", review)
		}
		p := bench(owner)
		if !p.Favorite || len(p.Aliases) != 2 || p.LastWorkingSet == nil || p.LastWorkingSet.WeightLb != 20 || p.LastWorkingSet.Reps != 10 || p.LastWorkingSet.Effort != "easy" {
			t.Fatalf("wrong session or preferences: %+v %+v", p, p.LastWorkingSet)
		}
	}
	check(a)
	backup := request("GET", "/account/export", "", a, 200).Body.String()
	var report struct {
		Added, Skipped struct{ ExercisePreferences int }
	}
	for i := range 2 {
		if err := json.Unmarshal(request("POST", "/account/import", backup, b, 200).Body.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		if i == 0 && report.Added.ExercisePreferences != 2 || i == 1 && report.Skipped.ExercisePreferences != 2 {
			t.Fatalf("unexpected import: %+v", report)
		}
		check(b)
	}
	request("PUT", prefPath, `{"favorite":false,"aliases":["Different"]}`, b, 200)
	request("POST", "/account/import", backup, b, 409)
	request("PUT", prefPath, `{"favorite":false,"aliases":[]}`, b, 200)
	if p := bench(b); p.Favorite || len(p.Aliases) != 0 {
		t.Fatal("preferences did not clear")
	}
	check(a)
}

func TestBackupCannotRestoreMergedSource(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	a, b := register("merged-a@example.test"), register("merged-b@example.test")
	const dest = "dumbbell-bench-press"
	const body = `{"destinationSlug":"dumbbell-bench-press"}`
	type exercise struct{ Slug string }
	request("POST", "/exercises", `{"name":"DB flat","categoryId":"chest","trackingType":"weight_reps","loadLabel":"lb per hand"}`, a, 200)
	backup := request("GET", "/account/export", "", a, 200).Body.String()
	request("POST", "/account/import", backup, b, 200)
	for _, owner := range []*http.Cookie{a, b} {
		src := importResponse[[]exercise](t, request("GET", "/exercises?name=DB%20flat", "", owner, 200))[0]
		path := "/exercises/" + src.Slug + "/merge"
		plan := importResponse[struct{ PreviewToken string }](t, request("POST", path+"/preview", body, owner, 200))
		request("POST", path, fmt.Sprintf(`{"destinationSlug":%q,"previewToken":%q}`, dest, plan.PreviewToken), owner, 200)
		latest := request("GET", "/account/export", "", owner, 200).Body.String()
		if strings.Contains(latest, src.Slug) {
			t.Fatal("retired exercise in new backup")
		}
		result := importResponse[importReport](t, request("POST", "/account/import/preview", backup, owner, 200))
		if len(result.Conflicts) != 1 || !strings.Contains(result.Conflicts[0], "already been merged") {
			t.Fatalf("missing retired identity guard: %+v", result)
		}
		request("POST", "/account/import", backup, owner, 409)
		request("PATCH", "/exercises/"+src.Slug, `{"archived":false}`, owner, 404)
	}
}

func TestHistoryRanksTheRequestedSide(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner := register("side-chart@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	const lift = "/exercises/one-arm-dumbbell-row"
	path := "/workouts/" + id()
	request("PUT", path, "{}", owner, 200)
	request("PUT", path+lift, "{}", owner, 200)
	for side, reps := range map[string]int{"left": 8, "right": 11} {
		request("PUT", path+lift+"/sets/"+id(), fmt.Sprintf(`{"kind":"normal","weightLb":25,"side":%q,"reps":%d}`, side, reps), owner, 200)
	}
	request("PUT", path+"/finish", "{}", owner, 200)
	for query, reps := range map[string]int{"": 11, "?side=left": 8, "?side=right": 11} {
		chart := importResponse[struct{ Points []struct{ Reps int } }](t, request("GET", lift+"/history"+query, "", owner, 200))
		if len(chart.Points) != 1 || chart.Points[0].Reps != reps {
			t.Fatalf("wrong history for %q: %+v", query, chart)
		}
	}
	request("GET", lift+"/history?side=middle", "", owner, 400)
}
