package http_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofrs/uuid/v5"
	"github.com/jackc/pgx/v5"
	"github.com/tekgeek88/ironlytic-backend/internal/platform/db"
)

func TestExerciseMergePreservesHistory(t *testing.T) {
	pool := newIsolatedRuntimeDB(t)
	request, register := workoutTestClient(t, newWorkoutTestRouter(pool))
	owner := register("merge@example.test")
	other := register("merge-other@example.test")
	id := func() string { return uuid.Must(uuid.NewV4()).String() }
	decode := func(res *httptest.ResponseRecorder, out any) {
		t.Helper()
		if err := json.Unmarshal(res.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}

	// Reproduce a legacy AI-generated duplicate with the same display name.
	const dest = "dumbbell-bench-press"
	const destPath = "/exercises/" + dest
	const preview = `{"destinationSlug":"dumbbell-bench-press"}`
	var src struct{ Slug string }
	decode(request("POST", "/exercises", `{"name":"DB press","categoryId":"chest","trackingType":"weight_reps","loadLabel":"LB  Per Hand"}`, owner, 200), &src)
	me := request("GET", "/auth/me", "", owner, 200)
	seedLegacyWorkoutRow(t, pool, me, "UPDATE exercise_catalog SET name='Dumbbell Bench Press' WHERE owner_id=$1 AND slug=$2", src.Slug)
	srcPath := "/exercises/" + src.Slug
	path := srcPath + "/merge"
	request("PUT", srcPath+"/preferences", `{"favorite":true,"aliases":["flat DB","DB press"]}`, owner, 200)
	request("PUT", destPath+"/preferences", `{"favorite":false,"aliases":["db press"]}`, owner, 200)

	old := "/workouts/" + id()
	request("PUT", old, `{"startedAt":"2025-01-01T12:00:00Z"}`, owner, 200)
	request("PUT", old+destPath, "{}", owner, 200)
	request("PUT", old+destPath+"/sets/"+id(), `{"weightLb":15,"reps":10,"kind":"normal"}`, owner, 200)
	request("PUT", old+"/finish", `{"endedAt":"2025-01-01T13:00:00Z"}`, owner, 200)

	routine, session, set, deleted := id(), id(), id(), id()
	plan := fmt.Sprintf(`{"name":"Upper","exercises":[{"slug":%q,"targets":[{"repMin":8,"repMax":12}]}]}`, src.Slug)
	request("PUT", "/routines/"+routine, plan, owner, 200)
	w := "/workouts/" + session
	request("PUT", w, fmt.Sprintf(`{"routineId":%q,"startedAt":"2025-01-02T12:00:00Z"}`, routine), owner, 200)
	request("POST", path+"/preview", preview, owner, 409)
	type details struct {
		SourceRoutine struct{ Revision int }
		Exercises     []struct {
			Slug, Slot string
			Targets    []struct {
				ID, CompletedSetID string
				RepMin, RepMax     int
			}
			Sets []struct {
				ID, Note, Effort string
				WeightLb         float64
				Reps, Revision   int
			}
		}
	}
	var before, after details
	decode(request("GET", w, "", owner, 200), &before)
	target := before.Exercises[0].Targets[0].ID
	log := fmt.Sprintf(`{"kind":"normal","weightLb":20,"reps":9,"targetId":%q,"effort":"hard","note":"Slow descent"}`, target)
	prefix := w + srcPath + "/sets/"
	request("PUT", prefix+deleted, `{"kind":"warmup","weightLb":10,"reps":5}`, owner, 200)
	request("DELETE", prefix+deleted+"?revision=1", "", owner, 200)
	request("PUT", prefix+set, log, owner, 200)
	request("PUT", w+"/finish", `{"endedAt":"2025-01-02T13:00:00Z"}`, owner, 200)
	seedLegacyWorkoutRow(t, pool, me, `INSERT INTO workout_set_timers(owner_id,workout_id,exercise_slug,set_id,target_id,kind)
		VALUES($1,$2,$3,$4,$5,'normal')`, session, src.Slug, set, target)

	type summary struct {
		SourceSlug, DestinationSlug, PreviewToken string
		Workouts, Routines, Sets, Targets         int
		Merged                                    bool
	}
	confirm := func() string {
		t.Helper()
		var p summary
		decode(request("POST", path+"/preview", preview, owner, 200), &p)
		if p.Merged || p.SourceSlug != src.Slug || p.DestinationSlug != dest || p.PreviewToken == "" ||
			p.Workouts != 1 || p.Routines != 1 || p.Sets != 1 || p.Targets != 1 {
			t.Fatalf("preview: %+v", p)
		}
		return fmt.Sprintf(`{"destinationSlug":%q,"previewToken":%q}`, dest, p.PreviewToken)
	}
	stale := confirm()
	request("POST", path, stale, other, 404)
	request("POST", path, strings.Replace(stale, dest, "hammer-curl", 1), owner, 409)
	// A correction changes no counts, but still invalidates the old preview.
	request("PUT", prefix+set, strings.Replace(log, `"reps":9`, `"reps":10,"revision":1`, 1), owner, 200)
	request("POST", path, stale, owner, 409)
	fresh := confirm()
	var result summary
	decode(request("POST", path, fresh, owner, 200), &result)
	if !result.Merged || result.Sets != 1 || result.Workouts != 1 || result.Routines != 1 || result.Targets != 1 {
		t.Fatalf("merge: %+v", result)
	}
	request("POST", path, fresh, owner, 409)
	request("PATCH", srcPath, `{"archived":false}`, owner, 404)
	request("GET", srcPath, "", owner, 404)
	decode(request("GET", w, "", owner, 200), &after)
	if len(after.Exercises) != 1 || len(after.Exercises[0].Targets) != 1 || len(after.Exercises[0].Sets) != 1 {
		t.Fatalf("lost workout data: %+v", after)
	}
	ex := after.Exercises[0]
	gotSet, gotTarget := ex.Sets[0], ex.Targets[0]
	if after.SourceRoutine.Revision != 2 || ex.Slug != dest || ex.Slot != before.Exercises[0].Slot ||
		gotSet.ID != set || gotSet.Revision != 2 || gotSet.Effort != "hard" || gotSet.Note != "Slow descent" ||
		gotSet.WeightLb != 20 || gotSet.Reps != 10 || gotTarget.ID != target ||
		gotTarget.CompletedSetID != set || gotTarget.RepMin != 8 || gotTarget.RepMax != 12 {
		t.Fatalf("workout data changed: %+v", after)
	}
	var account struct{ User struct{ ID string } }
	decode(me, &account)
	err := db.WithScope(t.Context(), pool, "ironlytic.owner_id", account.User.ID, func(tx pgx.Tx) error {
		var retained bool
		err := tx.QueryRow(t.Context(), `SELECT EXISTS (
			SELECT FROM workout_set_timers t JOIN deleted_workout_sets d USING(owner_id,workout_id,exercise_slug)
			WHERE t.owner_id=$1 AND t.workout_id=$2 AND t.exercise_slug=$3 AND t.set_id=$4 AND t.target_id=$5 AND d.id=$6
		)`, account.User.ID, session, dest, set, target, deleted).Scan(&retained)
		if err == nil && !retained {
			return fmt.Errorf("lost a retired timer or deleted set marker")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	var history struct{ Points []struct{ WeightLb float64 } }
	decode(request("GET", destPath+"/history", "", owner, 200), &history)
	if len(history.Points) != 2 || history.Points[0].WeightLb != 15 || history.Points[1].WeightLb != 20 {
		t.Fatalf("shared history: %+v", history)
	}
	for _, who := range []*http.Cookie{owner, other} {
		var catalog []struct {
			Slug     string
			Favorite bool
			Aliases  []string
		}
		decode(request("GET", "/exercises?includeArchived=true&name=dumbbell%20bench%20press", "", who, 200), &catalog)
		if len(catalog) != 1 || catalog[0].Slug != dest || catalog[0].Favorite != (who == owner) ||
			(who == owner && strings.Join(catalog[0].Aliases, ",") != "db press,flat DB") ||
			(who == other && len(catalog[0].Aliases) != 0) {
			t.Fatalf("merged catalog: %+v", catalog)
		}
	}
	next := "/workouts/" + id()
	request("PUT", next, fmt.Sprintf(`{"routineId":%q}`, routine), owner, 200)
	var previous struct{ LastWorkingWeightLbBySide map[string]float64 }
	decode(request("GET", next+destPath+"/previous-sets", "", owner, 200), &previous)
	if previous.LastWorkingWeightLbBySide["unspecified"] != 20 {
		t.Fatalf("next workout lost prior maximum: %+v", previous)
	}
}

func TestExerciseMergeGuards(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner, other := register("merge-guard@example.test"), register("merge-foreign@example.test")
	create := func(who *http.Cookie, name string) string {
		t.Helper()
		var ex struct{ Slug string }
		res := request("POST", "/exercises", fmt.Sprintf(`{"name":%q,"categoryId":"chest","trackingType":"weight_reps","loadLabel":"lb per hand"}`, name), who, 200)
		if err := json.Unmarshal(res.Body.Bytes(), &ex); err != nil {
			t.Fatal(err)
		}
		return ex.Slug
	}
	src, dst, foreign := create(owner, "My DB press"), create(owner, "New DB press"), create(other, "Foreign DB press")
	path := "/exercises/" + src + "/merge"
	to := func(dest string) string { return fmt.Sprintf(`{"destinationSlug":%q}`, dest) }
	request("POST", path+"/preview", to(dst), nil, 401)
	request("POST", path+"/preview", to(src), owner, 400)
	request("POST", path+"/preview", "{}", owner, 400)
	request("POST", path, to(dst), owner, 400)
	request("POST", path+"/preview", to(foreign), owner, 404)
	request("POST", "/exercises/hammer-curl/merge/preview", to(dst), owner, 404)
	for _, slug := range []string{"bench-press", "concentration-curl", "crunch"} {
		request("POST", path+"/preview", to(slug), owner, 409)
	}
	request("PATCH", "/exercises/"+dst, `{"archived":true}`, owner, 200)
	request("POST", path+"/preview", to(dst), owner, 409)
	request("PATCH", "/exercises/"+dst, `{"archived":false}`, owner, 200)
	request("PUT", "/exercises/"+dst+"/preferences", `{"favorite":false,"aliases":["1","2","3","4","5","6","7","8","9","10","11","12"]}`, owner, 200)
	request("PUT", "/exercises/"+src+"/preferences", `{"favorite":true,"aliases":["13"]}`, owner, 200)
	request("POST", path+"/preview", to(dst), owner, 409)
	request("PUT", "/exercises/"+dst+"/preferences", `{"favorite":false,"aliases":[]}`, owner, 200)
	var p struct{ PreviewToken string }
	if err := json.Unmarshal(request("POST", path+"/preview", to(dst), owner, 200).Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	confirm := fmt.Sprintf(`{"destinationSlug":%q,"previewToken":%q}`, dst, p.PreviewToken)
	routine := "/routines/" + uuid.Must(uuid.NewV4()).String()
	request("PUT", routine, fmt.Sprintf(`{"name":"Overlap","exercises":[{"slug":%q},{"slug":%q}]}`, src, dst), owner, 200)
	request("POST", path+"/preview", to(dst), owner, 409)
	request("POST", path, confirm, owner, 409)
	request("DELETE", routine, "", owner, 200)
	w := "/workouts/" + uuid.Must(uuid.NewV4()).String()
	request("PUT", w, "{}", owner, 200)
	request("PUT", w+"/exercises/"+dst, "{}", owner, 200)
	request("POST", path, confirm, owner, 409)
	request("PUT", w+"/exercises/"+src, "{}", owner, 200)
	request("PUT", w+"/exercises/"+src+"/sets/"+uuid.Must(uuid.NewV4()).String(), `{"kind":"normal","weightLb":20,"reps":8}`, owner, 200)
	request("PUT", w+"/finish", "{}", owner, 200)
	request("POST", path+"/preview", to(dst), owner, 409)
	request("POST", path, confirm, owner, 409)
	request("GET", "/exercises/"+src, "", owner, 200)
}

func TestExerciseMergeConcurrentConfirmation(t *testing.T) {
	router := newWorkoutTestRouter(newIsolatedRuntimeDB(t))
	request, register := workoutTestClient(t, router)
	owner := register("merge-concurrent@example.test")
	create := func(name string) string {
		t.Helper()
		body := fmt.Sprintf(`{"name":%q,"categoryId":"chest","trackingType":"reps"}`, name)
		return importResponse[struct{ Slug string }](t, request("POST", "/exercises", body, owner, 200)).Slug
	}
	src, dst := create("My push ups"), create("New push ups")
	path := "/exercises/" + src + "/merge"
	body := fmt.Sprintf(`{"destinationSlug":%q}`, dst)
	p := importResponse[struct{ PreviewToken string }](t, request("POST", path+"/preview", body, owner, 200))
	body = fmt.Sprintf(`{"destinationSlug":%q,"previewToken":%q}`, dst, p.PreviewToken)
	start := make(chan struct{})
	results := make(chan int, 2)
	for range 2 {
		go func() {
			req := httptest.NewRequest("POST", "/api/v1"+path, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.AddCookie(owner)
			res := httptest.NewRecorder()
			<-start
			router.ServeHTTP(res, req)
			results <- res.Code
		}()
	}
	close(start)
	a, b := <-results, <-results
	if !((a == 200 && b == 409) || (a == 409 && b == 200)) {
		t.Fatalf("expected exactly one successful merge, got %d and %d", a, b)
	}
	request("GET", "/exercises/"+src, "", owner, 404)
	request("GET", "/exercises/"+dst, "", owner, 200)
}
