package http_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gofrs/uuid/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tekgeek88/ironlytic-backend/internal/config"
	api "github.com/tekgeek88/ironlytic-backend/internal/http"
	"github.com/tekgeek88/ironlytic-backend/internal/platform/db"
)

// Set IRONLYTIC_TEST_DATABASE_URL to a disposable PostgreSQL database to exercise
// the actual router, session cookies, versioned migrations, and workout queries.
func newIsolatedRuntimeDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("IRONLYTIC_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a PostgreSQL test database")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	key := strings.ReplaceAll(uuid.Must(uuid.NewV4()).String(), "-", "")
	schemaName := "workout_test_" + key
	schema := pgx.Identifier{schemaName}.Sanitize()
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	settings, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	settings.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, settings)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	migrations, err := filepath.Glob("../../migrations/*.up.sql")
	if err != nil || len(migrations) < 3 {
		t.Fatalf("migrations: %v %v", migrations, err)
	}
	for _, path := range migrations {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = pool.Exec(ctx, string(body)); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	// Provision and connect using a distinct login to exercise schema grants,
	// real session credentials, and forced owner policies throughout HTTP tests.
	role := "ironlytic_test_" + key
	quotedRole := pgx.Identifier{role}.Sanitize()
	secret := uuid.Must(uuid.NewV4()).String()
	t.Cleanup(func() {
		var exists bool
		if err := admin.QueryRow(ctx, "SELECT EXISTS(SELECT FROM pg_roles WHERE rolname=$1)", role).Scan(&exists); err != nil {
			t.Error(err)
			return
		}
		if !exists {
			return
		}
		if _, err := admin.Exec(ctx, "DROP OWNED BY "+quotedRole+"; DROP ROLE "+quotedRole); err != nil {
			t.Error(err)
		}
	})
	conn := settings.ConnConfig
	cmd := exec.Command("python3", "../../scripts/database.py", "provision")
	cmd.Env = append(os.Environ(), "DB_HOST="+conn.Host, "DB_PORT="+strconv.Itoa(int(conn.Port)), "DB_NAME="+conn.Database,
		"DB_SCHEMA="+schemaName, "DB_USER="+role, "DB_PASSWORD="+secret, "DB_ADMIN_USER="+conn.User, "DB_ADMIN_PASSWORD="+conn.Password)
	if conn.TLSConfig == nil {
		cmd.Env = append(cmd.Env, "DB_SSLMODE=disable")
	} else {
		cmd.Env = append(cmd.Env, "DB_SSLMODE=require")
	}
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("provision disposable runtime login: %v: %s", err, output)
	}
	runtimeCfg := settings.Copy()
	runtimeCfg.ConnConfig.User, runtimeCfg.ConnConfig.Password = role, secret
	runtimePool, err := pgxpool.NewWithConfig(ctx, runtimeCfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runtimePool.Close)
	if err := db.CheckRuntimeRole(ctx, runtimePool); err != nil {
		t.Fatal(err)
	}
	return runtimePool
}

func newWorkoutTestRouter(pool *pgxpool.Pool) http.Handler {
	return api.NewRouter(config.Config{SessionCookieName: "ironlytic_test", SessionTTLHours: 1, CORSAllowedOrigins: []string{"http://localhost"}}, slog.New(slog.NewTextHandler(io.Discard, nil)), &db.Postgres{Pool: pool})
}

func newWorkoutTestAPI(t *testing.T) (func(string, string, string, *http.Cookie, int) *httptest.ResponseRecorder, func(string) *http.Cookie) {
	t.Helper()
	return workoutTestClient(t, newWorkoutTestRouter(newIsolatedRuntimeDB(t)))
}

// Seed records that were created by a previous release using the same owner
// and runtime grants as the application. Each fixture must affect one row.
func seedLegacyWorkoutRow(t *testing.T, pool *pgxpool.Pool, me *httptest.ResponseRecorder, sql string, args ...any) {
	t.Helper()
	var account struct{ User struct{ ID string } }
	if err := json.Unmarshal(me.Body.Bytes(), &account); err != nil || account.User.ID == "" {
		t.Fatalf("read fixture account: %v", err)
	}
	err := db.WithScope(t.Context(), pool, "ironlytic.owner_id", account.User.ID, func(tx pgx.Tx) error {
		result, err := tx.Exec(t.Context(), sql, append([]any{account.User.ID}, args...)...)
		if err == nil && result.RowsAffected() != 1 {
			return fmt.Errorf("expected one legacy row, got %d", result.RowsAffected())
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func workoutTestClient(t *testing.T, router http.Handler) (func(string, string, string, *http.Cookie, int) *httptest.ResponseRecorder, func(string) *http.Cookie) {
	t.Helper()
	request := func(method, path, body string, cookie *http.Cookie, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("%s %s: expected %d, got %d: %s", method, path, status, res.Code, res.Body.String())
		}
		return res
	}
	register := func(email string) *http.Cookie {
		res := request("POST", "/auth/register", fmt.Sprintf(`{"email":%q,"password":"fixture-password","displayName":"Test lifter"}`, email), nil, 201)
		cookies := res.Result().Cookies()
		if len(cookies) == 0 {
			t.Fatal("registration returned no cookie")
		}
		return cookies[0]
	}
	return request, register
}

func TestWorkoutHistoryPersistence(t *testing.T) {
	request, register := newWorkoutTestAPI(t)
	owner, other := register("lifter@example.test"), register("second@example.test")
	t.Run("measured sets and progress", func(t *testing.T) {
		testWorkoutMeasurements(t, request, register("measurements@example.test"))
	})
	request("GET", "/workouts", "", nil, 401)
	if res := request("GET", "/workouts", "", owner, 200); strings.TrimSpace(res.Body.String()) != "[]" {
		t.Fatalf("new account log: %s", res.Body.String())
	}
	type details struct {
		SetCount  int
		Exercises []struct {
			Sets []struct{ Reps, Revision int }
		}
	}
	var urls, sets []string
	weights := []int{25, 25, 30}
	reps := []int{8, 10, 8}
	for i := range reps {
		workout := "/workouts/" + uuid.Must(uuid.NewV4()).String()
		urls = append(urls, workout)
		request("PUT", workout, fmt.Sprintf(`{"title":"Upper","startedAt":"2025-05-%02dT14:00:00Z","timeZone":"America/Los_Angeles"}`, 1+i*7), owner, 200)
		exercise := workout + "/exercises/hammer-curl"
		request("PUT", exercise, "{}", owner, 200)
		set := exercise + "/sets/" + uuid.Must(uuid.NewV4()).String()
		sets = append(sets, set)
		body := fmt.Sprintf(`{"weightLb":%d,"reps":%d,"kind":"normal"}`, weights[i], reps[i])
		request("PUT", set, body, owner, 200)
		request("PUT", set, body, owner, 200)
		var reopened details
		if err := json.Unmarshal(request("GET", workout, "", owner, 200).Body.Bytes(), &reopened); err != nil {
			t.Fatal(err)
		}
		if reopened.SetCount != 1 || len(reopened.Exercises) != 1 || len(reopened.Exercises[0].Sets) != 1 || reopened.Exercises[0].Sets[0].Reps != reps[i] {
			t.Fatalf("reopened workout: %+v", reopened)
		}
		if i == 0 {
			request("PUT", exercise+"/sets/"+uuid.Must(uuid.NewV4()).String(), `{"weightLb":60,"reps":2,"kind":"warmup"}`, owner, 200)
		}
		request("PUT", workout+"/finish", fmt.Sprintf(`{"endedAt":"2025-05-%02dT14:30:00Z"}`, 1+i*7), owner, 200)
	}
	readPoints := func(cookie *http.Cookie) []struct {
		WeightLb float64
		Reps     int
		Day      string
	} {
		var out struct {
			Points []struct {
				WeightLb float64
				Reps     int
				Day      string
			}
		}
		if err := json.Unmarshal(request("GET", "/exercises/hammer-curl/history", "", cookie, 200).Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Points
	}
	points := readPoints(owner)
	if len(points) != 3 {
		t.Fatalf("expected three workouts, got %+v", points)
	}
	for i, p := range points {
		if p.WeightLb != float64(weights[i]) || p.Reps != reps[i] || p.Day != fmt.Sprintf("2025-05-%02d", 1+i*7) {
			t.Fatalf("unexpected point %d: %+v", i, p)
		}
	}
	if len(readPoints(other)) != 0 {
		t.Fatal("personal history visible to another account")
	}
	request("GET", urls[0], "", other, 404)
	request("PUT", sets[0], `{"weightLb":25,"reps":9,"kind":"normal","revision":1}`, other, 404)
	request("PUT", sets[0], `{"weightLb":25,"reps":9,"kind":"normal","revision":1}`, owner, 200)
	request("PUT", sets[0], `{"weightLb":25,"reps":12,"kind":"normal","revision":1}`, owner, 409)
	request("DELETE", urls[0], "", owner, 409)
	if readPoints(owner)[0].Reps != 9 {
		t.Fatal("correction did not reach progress")
	}
	request("DELETE", sets[0]+"?revision=2", "", nil, 401)
	request("DELETE", sets[0]+"?revision=2", "", other, 404)
	request("DELETE", sets[0]+"?revision=1", "", owner, 409)
	if readPoints(owner)[0].Reps != 9 {
		t.Fatal("rejected deletion changed the set")
	}
	request("DELETE", sets[0]+"?revision=2", "", owner, 200)
	request("DELETE", sets[0]+"?revision=2", "", owner, 200)
	points = readPoints(owner)
	if len(points) != 2 || points[0].Day != "2025-05-08" {
		t.Fatalf("deleted working set still affects progress: %+v", points)
	}
	var corrected details
	if err := json.Unmarshal(request("GET", urls[0], "", owner, 200).Body.Bytes(), &corrected); err != nil {
		t.Fatal(err)
	}
	if corrected.SetCount != 1 || len(corrected.Exercises) != 1 || len(corrected.Exercises[0].Sets) != 1 || corrected.Exercises[0].Sets[0].Reps != 2 {
		t.Fatalf("expected only the warm-up to remain: %+v", corrected)
	}
	fresh := "/workouts/" + uuid.Must(uuid.NewV4()).String()
	request("PUT", fresh, fmt.Sprintf(`{"repeatId":%q,"title":"Upper"}`, strings.TrimPrefix(urls[0], "/workouts/")), owner, 200)
	var repeated details
	if err := json.Unmarshal(request("GET", fresh, "", owner, 200).Body.Bytes(), &repeated); err != nil {
		t.Fatal(err)
	}
	if repeated.SetCount != 0 || len(repeated.Exercises) != 1 || len(repeated.Exercises[0].Sets) != 0 {
		t.Fatalf("repeat: %+v", repeated)
	}
	set := fresh + "/exercises/hammer-curl/sets/" + uuid.Must(uuid.NewV4()).String()
	body := `{"weightLb":35,"reps":8,"kind":"normal"}`
	request("PUT", set, body, owner, 200)
	request("DELETE", set, "", owner, 400)
	request("DELETE", set+"?revision=1", "", owner, 200)
	request("PUT", set, body, owner, 409)
	request("PUT", fresh+"/finish", "{}", owner, 400)
	request("DELETE", fresh, "", owner, 200)
	request("DELETE", fresh, "", owner, 200)
	request("GET", fresh, "", owner, 404)
}
