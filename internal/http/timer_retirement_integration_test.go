package http_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gofrs/uuid/v5"
)

func TestRetiredTimersDoNotBlockWorkouts(t *testing.T) {
	pool := newIsolatedRuntimeDB(t)
	request, register := workoutTestClient(t, newWorkoutTestRouter(pool))
	for _, state := range []string{"running", "stopped"} {
		t.Run(state, func(t *testing.T) {
			owner := register(state + "@example.test")
			workoutID := uuid.Must(uuid.NewV4()).String()
			timerSetID := uuid.Must(uuid.NewV4()).String()
			workout := "/workouts/" + workoutID
			request("PUT", workout, "{}", owner, 200)
			request("PUT", workout+"/exercises/hammer-curl", "{}", owner, 200)
			request("PUT", workout+"/exercises/side-plank", "{}", owner, 200)
			weightSet := workout + "/exercises/hammer-curl/sets/" + timerSetID
			timer := weightSet + "/timer"
			request("PUT", timer, `{"kind":"normal"}`, owner, http.StatusGone)

			// A previous server persisted the timer before this user's tab was refreshed.
			seedLegacyWorkoutRow(t, pool, request("GET", "/auth/me", "", owner, 200), `
				INSERT INTO workout_set_timers(owner_id,workout_id,exercise_slug,set_id,kind,stopped_at)
				VALUES($1,$2,'hammer-curl',$3,'normal',CASE WHEN $4::boolean THEN clock_timestamp() END)`,
				workoutID, timerSetID, state == "stopped")
			request("PUT", timer+"/stop", "{}", owner, http.StatusGone)
			request("DELETE", timer, "", owner, http.StatusGone)
			var detail struct {
				Timer     json.RawMessage
				SetCount  int
				EndedAt   string
				Exercises []struct {
					Sets []struct {
						Reps, DurationSec int
						TimedStartedAt    *string
						RestBeforeSec     *int
					}
				}
			}
			read := func() {
				t.Helper()
				if err := json.Unmarshal(request("GET", workout, "", owner, 200).Body.Bytes(), &detail); err != nil {
					t.Fatal(err)
				}
				if string(detail.Timer) != "null" {
					t.Fatalf("a cached client would see a timer: %s", detail.Timer)
				}
			}
			read()
			request("PUT", workout+"/finish", "{}", owner, 400) // a timer is not a recorded set
			durationSet := workout + "/exercises/side-plank/sets/" + uuid.Must(uuid.NewV4()).String()
			request("PUT", durationSet, `{"kind":"normal","durationSec":25}`, owner, 200)
			// A cached client may submit the retired timed flag. Measurements
			// and the write ID still identify an ordinary performed set.
			body := `{"kind":"normal","weightLb":25,"reps":8,"timed":true}`
			request("PUT", weightSet, body, owner, 200)
			request("PUT", weightSet, body, owner, 200)
			request("PUT", weightSet, `{"kind":"normal","weightLb":25,"reps":9,"revision":1}`, owner, 200)
			request("PUT", workout+"/finish", "{}", owner, 200)
			read()
			if detail.EndedAt == "" || detail.SetCount != 2 || len(detail.Exercises) != 2 ||
				len(detail.Exercises[0].Sets) != 1 || len(detail.Exercises[1].Sets) != 1 {
				t.Fatalf("expected finished workout with both sets: %+v", detail)
			}
			weight := detail.Exercises[0].Sets[0]
			if weight.Reps != 9 || weight.TimedStartedAt != nil || weight.RestBeforeSec != nil ||
				detail.Exercises[1].Sets[0].DurationSec != 25 {
				t.Fatalf("legacy timer affected manually entered measurements: %+v", detail)
			}
		})
	}
}
