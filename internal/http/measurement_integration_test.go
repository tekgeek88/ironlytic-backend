package http_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func testWorkoutMeasurements(t *testing.T, request func(string, string, string, *http.Cookie, int) *httptest.ResponseRecorder, owner *http.Cookie) {
	type point struct {
		SetID       *string
		WeightLb    *float64
		Reps        *int
		DurationSec *int
		DistanceM   *float64
		Side        *string
	}
	remembered := func(slug string) []point {
		t.Helper()
		var response struct{ Points []point }
		if err := json.Unmarshal(request("GET", "/exercises/"+slug+"/history", "", owner, 200).Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		return response.Points
	}
	workout := "/workouts/" + uuid.Must(uuid.NewV4()).String()
	request("PUT", workout, `{"title":"Mixed session"}`, owner, 200)
	add := func(slug string) string {
		path := workout + "/exercises/" + slug
		request("PUT", path, "{}", owner, 200)
		return path + "/sets/"
	}
	repID := uuid.Must(uuid.NewV4()).String()
	reps := add("push-up") + repID
	request("PUT", reps, `{"kind":"normal","weightLb":20,"reps":8}`, owner, 400)
	request("PUT", reps, `{"kind":"normal","reps":8,"side":"left"}`, owner, 400)
	request("PUT", reps, `{"kind":"normal","reps":8}`, owner, 200)
	holds := add("side-plank")
	request("PUT", holds+uuid.Must(uuid.NewV4()).String(), `{"kind":"normal","durationSec":32,"side":"left"}`, owner, 200)
	request("PUT", holds+uuid.Must(uuid.NewV4()).String(), `{"kind":"normal","durationSec":41,"side":"right"}`, owner, 200)
	row := add("rowing-machine")
	interval := row + uuid.Must(uuid.NewV4()).String()
	valid := `{"kind":"normal","durationSec":120,"distanceM":500}`
	request("PUT", interval, `{"kind":"normal","durationSec":0,"distanceM":500}`, owner, 400)
	request("PUT", interval, `{"kind":"normal","distanceM":500}`, owner, 400)
	request("PUT", interval, valid, owner, 200)
	request("PUT", interval, valid, owner, 200)
	second := row + uuid.Must(uuid.NewV4()).String()
	request("PUT", second, `{"kind":"normal","durationSec":125}`, owner, 200)
	request("PUT", row+uuid.Must(uuid.NewV4()).String(), `{"kind":"warmup","durationSec":180,"distanceM":600}`, owner, 200)
	if len(remembered("rowing-machine")) != 0 {
		t.Fatal("open workout contributed to progress")
	}
	request("PUT", workout+"/finish", "{}", owner, 200)

	repsPoints := remembered("push-up")
	if len(repsPoints) != 1 || repsPoints[0].SetID == nil || *repsPoints[0].SetID != repID || repsPoints[0].WeightLb != nil || repsPoints[0].Reps == nil || *repsPoints[0].Reps != 8 {
		t.Fatalf("reps-only points: %+v", repsPoints)
	}
	holdPoints := remembered("side-plank")
	if len(holdPoints) != 1 || holdPoints[0].DurationSec == nil || *holdPoints[0].DurationSec != 41 || holdPoints[0].Side == nil || *holdPoints[0].Side != "right" {
		t.Fatalf("hold points: %+v", holdPoints)
	}
	cardio := remembered("rowing-machine")
	if len(cardio) != 1 || cardio[0].SetID != nil || cardio[0].DurationSec == nil || *cardio[0].DurationSec != 245 || cardio[0].DistanceM != nil {
		t.Fatalf("intervals with partially known distance: %+v", cardio)
	}
	update := `{"kind":"normal","durationSec":125,"distanceM":480,"revision":1}`
	request("PUT", second, update, owner, 200)
	request("PUT", second, update, owner, 200)
	cardio = remembered("rowing-machine")
	if cardio[0].DistanceM == nil || *cardio[0].DistanceM != 980 {
		t.Fatalf("corrected distance: %+v", cardio)
	}
	request("DELETE", interval+"?revision=1", "", owner, 200)
	request("PUT", interval, valid, owner, 409)
	cardio = remembered("rowing-machine")
	if len(cardio) != 1 || cardio[0].SetID != nil || cardio[0].DurationSec == nil || *cardio[0].DurationSec != 125 || cardio[0].DistanceM == nil || *cardio[0].DistanceM != 480 {
		t.Fatalf("deleted interval: %+v", cardio)
	}
}
