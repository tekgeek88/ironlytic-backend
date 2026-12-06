package http_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/tekgeek88/ironlytic-backend/internal/config"
	api "github.com/tekgeek88/ironlytic-backend/internal/http"
	"github.com/tekgeek88/ironlytic-backend/internal/platform/db"
	"github.com/tekgeek88/ironlytic-backend/internal/store"
)

type recoveryMail struct {
	From     string
	To       []string
	Template struct {
		ID        string
		Variables struct {
			URL     string `json:"RESET_URL"`
			Minutes int    `json:"EXPIRY_MINUTES"`
		}
	}
}

// Intercept the real sender's HTTP transport in this non-parallel test. The
// provider request is captured in memory, and no connection is opened.
type recoveryMailTransport struct{ sent chan recoveryMail }

func (m recoveryMailTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodPost || r.URL.String() != "https://api.resend.com/emails" || r.Header.Get("Authorization") != "Bearer fixture-reset-key" {
		return nil, fmt.Errorf("unexpected mail provider request")
	}
	defer r.Body.Close()
	var mail recoveryMail
	if err := json.NewDecoder(r.Body).Decode(&mail); err != nil {
		return nil, err
	}
	m.sent <- mail
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"id":"fixture-mail"}`)), Request: r}, nil
}

func (m recoveryMailTransport) tokenFor(t *testing.T, email string) string {
	t.Helper()
	select {
	case mail := <-m.sent:
		if mail.From != "Ironlytic <accounts@notify.ironlytic.com>" || len(mail.To) != 1 || mail.To[0] != email ||
			mail.Template.ID != "ironlytic-password-reset" || mail.Template.Variables.Minutes != 15 {
			t.Fatal("reset email has an unexpected sender, recipient, template, or lifetime")
		}
		link, err := url.Parse(mail.Template.Variables.URL)
		if err != nil || link.Scheme != "https" || link.Host != "staging.ironlytic.com" || link.Path != "/reset-password" ||
			link.User != nil || link.RawQuery != "" || !strings.HasPrefix(link.Fragment, "token=") {
			t.Fatal("reset email must link to the configured web origin with a fragment token")
		}
		token := strings.TrimPrefix(link.Fragment, "token=")
		raw, err := hex.DecodeString(token)
		if err != nil || len(raw) != 32 {
			t.Fatal("reset token must encode 32 random bytes")
		}
		return token
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the simulated email provider")
		return ""
	}
}

func TestPasswordRecovery(t *testing.T) {
	pool := newIsolatedRuntimeDB(t)
	transport := recoveryMailTransport{sent: make(chan recoveryMail, 16)}
	previous := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = previous })
	cfg := config.Config{
		SessionCookieName: "ironlytic_test", SessionTTLHours: 1, CORSAllowedOrigins: []string{"https://staging.ironlytic.com"},
		ResendAPIKey: "fixture-reset-key", PasswordResetWebOrigin: "https://staging.ironlytic.com",
	}
	router := api.NewRouter(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), &db.Postgres{Pool: pool})
	t.Cleanup(router.WaitForDeliveries)
	request, register := workoutTestClient(t, router)
	const email = "recover@example.test"
	const otherEmail = "other-recovery@example.test"
	const newPassword = "new-passphrase-for-test"
	old := register(email)
	other := register(otherEmail)
	login := func(email, password string, code int) *httptest.ResponseRecorder {
		t.Helper()
		return request("POST", "/auth/login", fmt.Sprintf(`{"email":%q,"password":%q}`, email, password), nil, code)
	}
	second := login(email, "fixture-password", http.StatusOK).Result().Cookies()[0]
	forgot := func(email string) string {
		t.Helper()
		return request("POST", "/auth/forgot-password", fmt.Sprintf(`{"email":%q}`, email), nil, http.StatusAccepted).Body.String()
	}
	confirm := func(token, password string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"token": token, "password": password})
		req := httptest.NewRequest("POST", "/api/v1/auth/reset-password", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res
	}
	expectError := func(res *httptest.ResponseRecorder, code string) {
		t.Helper()
		var response struct{ Error struct{ Code string } }
		if res.Code != http.StatusBadRequest || json.Unmarshal(res.Body.Bytes(), &response) != nil || response.Error.Code != code {
			t.Fatalf("expected reset error %s, got HTTP %d", code, res.Code)
		}
	}
	getID := func(cookie *http.Cookie) string {
		t.Helper()
		var response struct{ User struct{ ID string } }
		err := json.Unmarshal(request("GET", "/auth/me", "", cookie, http.StatusOK).Body.Bytes(), &response)
		if err != nil || response.User.ID == "" {
			t.Fatal("fixture account did not return its ID")
		}
		return response.User.ID
	}
	ctx := context.Background()
	ownerID, otherID := getID(old), getID(other)
	// Hold the credential a login could have verified immediately before a reset.
	// Session creation must recheck it in the write transaction.
	beforeReset, err := store.NewUserStore(pool).GetByEmail(ctx, email)
	if err != nil {
		t.Fatal("could not read fixture credential for session-race check")
	}

	// The same public response covers unknown addresses, existing accounts and cooldown.
	unknown := forgot("never-registered@example.test")
	known := forgot("  RECOVER@example.test  ")
	token := transport.tokenFor(t, email)
	if known != unknown || known != forgot(email) || strings.Contains(known, token) {
		t.Fatal("recovery requests must have the same generic public response")
	}
	// Identify the stored value and TTL as the restricted runtime login, including
	// the no-owner case, rather than relying on the privileged migrations role.
	var visible int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM password_resets").Scan(&visible); err != nil || visible != 0 {
		t.Fatal("an unscoped runtime read must hide reset records")
	}
	if err := db.WithScope(ctx, pool, "ironlytic.owner_id", ownerID, func(tx pgx.Tx) error {
		var stored string
		var ttl float64
		if err := tx.QueryRow(ctx, `SELECT token_hash, extract(epoch FROM expires_at-issued_at)::double precision
			FROM password_resets WHERE user_id=$1`, ownerID).Scan(&stored, &ttl); err != nil {
			return err
		}
		digest := sha256.Sum256([]byte(token))
		if stored != hex.EncodeToString(digest[:]) || ttl < 899 || ttl > 901 {
			return fmt.Errorf("unexpected reset digest or expiry")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	expectError(confirm(token, "short"), "validation_error")
	expectError(confirm(strings.Repeat("0", 64), newPassword), "invalid_reset_token")
	// Requesting a reset or submitting an invalid new password leaves prior sessions active.
	request("GET", "/auth/me", "", old, http.StatusOK)
	request("GET", "/auth/me", "", second, http.StatusOK)

	// Both submissions carry the same valid link. At most one may commit.
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { <-start; results <- confirm(token, newPassword) }()
	}
	close(start)
	success := 0
	for range 2 {
		res := <-results
		if res.Code == http.StatusNoContent {
			success++
			for _, cookie := range res.Result().Cookies() {
				if cookie.Value != "" && cookie.MaxAge >= 0 {
					t.Fatal("password reset must not log the user in")
				}
			}
		} else {
			expectError(res, "invalid_reset_token")
		}
	}
	if success != 1 {
		t.Fatalf("expected one successful concurrent confirmation, got %d", success)
	}
	expectError(confirm(token, "another-test-passphrase"), "invalid_reset_token")
	if _, err := store.NewSessionStore(pool).CreateForPassword(ctx, beforeReset.ID, beforeReset.PasswordHash, strings.Repeat("a", 64), time.Now().Add(time.Hour), nil, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("a login that verified the previous password could still create a session, or the credential check failed unexpectedly")
	}
	request("GET", "/auth/me", "", old, http.StatusUnauthorized)
	request("GET", "/auth/me", "", second, http.StatusUnauthorized)
	request("GET", "/auth/me", "", other, http.StatusOK)
	login(email, "fixture-password", http.StatusUnauthorized)
	current := login(email, newPassword, http.StatusOK).Result().Cookies()[0]
	request("GET", "/auth/me", "", current, http.StatusOK)

	// Simulate an expired independent link without slowing the suite down for 15 minutes.
	if got := forgot(otherEmail); got != known {
		t.Fatal("request response changed for the other account")
	}
	expired := transport.tokenFor(t, otherEmail)
	if expired == token {
		t.Fatal("different accounts received the same reset token")
	}
	if err := db.WithScope(ctx, pool, "ironlytic.owner_id", otherID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE password_resets SET issued_at=issued_at-interval '1 hour',expires_at=expires_at-interval '1 hour' WHERE user_id=$1`, otherID)
		if err == nil && tag.RowsAffected() != 1 {
			return fmt.Errorf("no expiry fixture row updated")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	expectError(confirm(expired, newPassword), "invalid_reset_token")
	request("GET", "/auth/me", "", other, http.StatusOK)
	login(otherEmail, "fixture-password", http.StatusOK)
	router.WaitForDeliveries()
	select {
	case <-transport.sent:
		t.Fatal("unexpected duplicate reset email")
	default:
	}
}
