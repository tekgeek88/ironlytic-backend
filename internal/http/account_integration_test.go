package http_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestAccountPreferencesExportAndDeletion(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner, other := register("profile-owner@example.test"), register("profile-other@example.test")
	secondSession := request("POST", "/auth/login", `{"email":"profile-owner@example.test","password":"fixture-password"}`, nil, 200).Result().Cookies()[0]
	request("GET", "/account/export", "", nil, 401)
	request("PUT", "/account/units", `{"weightUnit":"stone","distanceUnit":"km"}`, owner, 400)
	request("PUT", "/account/units", `{"weightUnit":"kg","distanceUnit":"km"}`, owner, 200)
	if s := request("GET", "/auth/me", "", secondSession, 200).Body.String(); !strings.Contains(s, `"weightUnit":"kg"`) || !strings.Contains(s, `"distanceUnit":"km"`) {
		t.Fatal("a second session does not see saved units")
	}
	if s := request("GET", "/auth/me", "", other, 200).Body.String(); !strings.Contains(s, `"weightUnit":"lb"`) {
		t.Fatal("unit change affected another account")
	}
	workoutID := uuid.Must(uuid.NewV4()).String()
	w := "/workouts/" + workoutID
	// Cached clients may still submit the retired measurement.
	request("PUT", w, `{"title":"My session","bodyWeightLb":175}`, owner, 200)
	for _, path := range []string{w, "/workouts"} {
		if strings.Contains(request("GET", path, "", owner, 200).Body.String(), "bodyWeightLb") {
			t.Errorf("%s included retired body weight", path)
		}
	}
	request("PUT", w, `{"title":"Other user's session"}`, other, 200)
	var category struct{ ID string }
	var exercise struct{ Slug string }
	err := json.Unmarshal(request("POST", "/categories", `{"name":"My category"}`, owner, 200).Body.Bytes(), &category)
	if err != nil {
		t.Fatal(err)
	}
	err = json.Unmarshal(request("POST", "/exercises", fmt.Sprintf(`{"name":"My private exercise","categoryId":%q,"trackingType":"weight_reps"}`, category.ID), owner, 200).Body.Bytes(), &exercise)
	if err != nil {
		t.Fatal(err)
	}
	request("PUT", w+"/exercises/"+exercise.Slug, "{}", owner, 200)
	request("PUT", w+"/exercises/"+exercise.Slug+"/sets/"+uuid.Must(uuid.NewV4()).String(), `{"weightLb":20,"reps":5,"kind":"normal","note":"My set note"}`, owner, 200)
	request("PUT", w+"/finish", "{}", owner, 200)
	routineID := uuid.Must(uuid.NewV4()).String()
	request("PUT", "/routines/"+routineID, fmt.Sprintf(`{"sourceWorkoutId":%q,"name":"My own routine"}`, workoutID), owner, 200)
	repeated := "/workouts/" + uuid.Must(uuid.NewV4()).String()
	request("PUT", repeated, fmt.Sprintf(`{"routineId":%q}`, routineID), owner, 200)
	var details struct {
		Exercises []struct{ Targets []struct{ ID string } }
	}
	err = json.Unmarshal(request("GET", repeated, "", owner, 200).Body.Bytes(), &details)
	if err != nil || len(details.Exercises) != 1 || len(details.Exercises[0].Targets) != 1 {
		t.Fatalf("missing routine prescription: %+v, %v", details, err)
	}
	target := details.Exercises[0].Targets[0].ID
	request("PUT", repeated+"/exercises/"+exercise.Slug+"/sets/"+uuid.Must(uuid.NewV4()).String(),
		fmt.Sprintf(`{"weightLb":25,"reps":8,"kind":"normal","targetId":%q}`, target), owner, 200)
	result := request("GET", "/account/export", "", owner, 200)
	if result.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(result.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatal("missing private download headers")
	}
	export := result.Body.String()
	for _, fragment := range []string{`"schemaVersion":2`, "My session", "My category", "My private exercise", "My set note", "profile-owner@example.test", "My own routine", `"weight_lb":20`, target} {
		if !strings.Contains(export, fragment) {
			t.Errorf("export missing %q", fragment)
		}
	}
	for _, fragment := range []string{"Other user's session", "profile-other@example.test", "password_hash", "token_hash", "create_fingerprint", "body_weight_lb", "bodyWeightLb", owner.Value} {
		if strings.Contains(export, fragment) {
			t.Errorf("unexpected data included in export")
		}
	}
	request("DELETE", "/account", `{"password":"fixture-password"}`, owner, 400)
	request("DELETE", "/account", `{"confirmation":"DELETE","password":"wrong"}`, owner, 403)
	request("GET", w, "", secondSession, 200)
	response := request("DELETE", "/account", `{"confirmation":"DELETE","password":"fixture-password"}`, owner, 204)
	cookies := response.Result().Cookies()
	if len(cookies) == 0 || cookies[0].MaxAge >= 0 {
		t.Fatal("deleted session cookie still active")
	}
	request("GET", "/account/export", "", secondSession, 401)
	request("GET", w, "", owner, 401)
	request("GET", w, "", other, 200)
	request("GET", "/exercises/hammer-curl", "", other, 200)
	reborn := register("profile-owner@example.test")
	if s := request("GET", "/workouts", "", reborn, 200).Body.String(); strings.TrimSpace(s) != "[]" {
		t.Fatalf("re-registered account inherited workouts")
	}
	request("GET", "/exercises/"+exercise.Slug, "", reborn, 404)
}
