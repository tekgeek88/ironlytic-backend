package http_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/uuid/v5"
	"github.com/jackc/pgx/v5"
	"github.com/tekgeek88/ironlytic-backend/internal/auth"
	"github.com/tekgeek88/ironlytic-backend/internal/platform/db"
	"github.com/tekgeek88/ironlytic-backend/internal/store"
)

func TestAccountPreferencesExportAndDeletion(t *testing.T) {
	pool := newIsolatedRuntimeDB(t)
	request, register := workoutTestClient(t, newWorkoutTestRouter(pool))
	ctx := t.Context()
	users := store.NewUserStore(pool)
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
	request("DELETE", "/account", `{"confirmation":"DELETE","password":"fixture-password"}`, owner, 409)
	request("DELETE", "/account", `{"confirmation":"SOFT_DELETE","password":"wrong"}`, owner, 403)
	before, err := users.GetByEmail(ctx, "profile-owner@example.test")
	if err != nil {
		t.Fatal(err)
	}
	request("GET", w, "", secondSession, 200)
	response := request("DELETE", "/account", `{"confirmation":"SOFT_DELETE","password":"fixture-password"}`, owner, 204)
	cookies := response.Result().Cookies()
	if len(cookies) == 0 || cookies[0].MaxAge >= 0 {
		t.Fatal("deleted session cookie still active")
	}
	request("GET", "/account/export", "", secondSession, 401)
	request("GET", w, "", owner, 401)
	request("GET", w, "", other, 200)
	request("GET", "/exercises/hammer-curl", "", other, 200)
	// The deleted account and its data still belong to the original UUID.
	// Check again after the email has been reused.
	reborn := register("PROFILE-OWNER@example.test")
	after, err := users.GetByEmail(ctx, before.Email)
	if err != nil || after.ID == before.ID || after.WeightUnit != "lb" || after.DistanceUnit != "mi" {
		t.Fatal("re-registration did not create an independent account with default preferences")
	}
	err = db.WithScope(ctx, pool, "ironlytic.owner_id", before.ID.String(), func(tx pgx.Tx) error {
		var retained bool
		err := tx.QueryRow(ctx, `SELECT
			EXISTS (SELECT FROM users WHERE id=$1 AND deleted_at IS NOT NULL AND password_hash='')
			AND (SELECT count(*) FROM workouts WHERE owner_id=$1)=2
			AND (SELECT count(*) FROM workout_sets WHERE owner_id=$1)=2
			AND EXISTS (SELECT FROM workout_target_completions WHERE owner_id=$1)
			AND EXISTS (SELECT FROM routines WHERE owner_id=$1)
			AND EXISTS (SELECT FROM exercise_catalog WHERE owner_id=$1)
			AND EXISTS (SELECT FROM exercise_categories WHERE owner_id=$1)
			AND NOT EXISTS (SELECT FROM sessions WHERE user_id=$1 AND revoked_at IS NULL)`, before.ID).Scan(&retained)
		if err != nil {
			return err
		}
		if !retained {
			return errors.New("account closure lost training data or left credentials active")
		}
		tag, err := tx.Exec(ctx, "UPDATE users SET deleted_at=NULL WHERE id=$1", before.ID)
		if err == nil && tag.RowsAffected() != 0 {
			return errors.New("runtime role reopened a closed account")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	request("GET", "/auth/me", "", secondSession, 401)
	request("GET", w, "", reborn, 404)
	request("POST", "/auth/register", `{"email":"profile-owner@example.test","password":"fixture-password"}`, nil, 409)
	if s := request("GET", "/workouts", "", reborn, 200).Body.String(); strings.TrimSpace(s) != "[]" {
		t.Fatalf("re-registered account inherited workouts")
	}
	request("GET", "/exercises/"+exercise.Slug, "", reborn, 404)
}

func TestSoftDeleteInvalidatesRecoveryAndPendingLogin(t *testing.T) {
	pool := newIsolatedRuntimeDB(t)
	request, register := workoutTestClient(t, newWorkoutTestRouter(pool))
	ctx := t.Context()
	users := store.NewUserStore(pool)
	const email = "closed@example.test"
	const oldLogin = `{"email":"closed@example.test","password":"fixture-password"}`
	const newLogin = `{"email":"Closed@example.test","password":"replacement-password"}`
	const confirmation = `{"confirmation":"SOFT_DELETE","password":"fixture-password"}`
	oldSession := register(email)
	before, err := users.GetByEmail(ctx, email)
	if err != nil {
		t.Fatal(err)
	}
	oldDigest := auth.HashSessionToken("old-reset")
	if _, err = users.IssueReset(ctx, email, oldDigest, time.Minute); err != nil {
		t.Fatal(err)
	}
	request("DELETE", "/account", confirmation, oldSession, 204)
	request("POST", "/auth/login", oldLogin, nil, 401)
	missing := func(operation string, err error) {
		t.Helper()
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("%s should reject a closed account, got %v", operation, err)
		}
	}
	_, err = users.GetByEmail(ctx, email)
	missing("email lookup", err)
	_, err = users.GetByID(ctx, before.ID)
	missing("session lookup", err)
	_, err = users.IssueReset(ctx, email, auth.HashSessionToken("closed"), time.Minute)
	missing("reset issuance", err)
	_, err = users.ResetOwner(ctx, oldDigest)
	missing("reset lookup", err)

	request("POST", "/auth/register", newLogin, nil, 201)
	// These requests could have read the old credentials just before deletion.
	_, err = store.NewSessionStore(pool).CreateForPassword(ctx, before.ID, before.PasswordHash,
		auth.HashSessionToken("late-login"), time.Now().Add(time.Hour), nil, nil)
	missing("in-flight login", err)
	missing("in-flight reset", users.RedeemReset(ctx, before.ID, oldDigest, "invalid"))
	request("POST", "/auth/login", oldLogin, nil, 401)
	request("POST", "/auth/login", newLogin, nil, 200)
	request("GET", "/auth/me", "", oldSession, 401)

	current, err := users.GetByEmail(ctx, email)
	if err != nil || current.ID == before.ID {
		t.Fatal("email lookup did not resolve the new account")
	}
	digest := auth.HashSessionToken("new-reset")
	if _, err = users.IssueReset(ctx, email, digest, time.Minute); err != nil {
		t.Fatal(err)
	}
	if id, err := users.ResetOwner(ctx, digest); err != nil || id != current.ID {
		t.Fatal("reset link did not resolve the new account")
	}
	// Even a client without an explicit deleted_at filter must see one identity.
	err = db.WithScope(ctx, pool, "ironlytic.login_email", email, func(tx pgx.Tx) error {
		var count int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM users").Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			return fmt.Errorf("email lookup exposed %d identities", count)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
