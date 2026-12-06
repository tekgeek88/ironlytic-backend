package auth_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/tekgeek88/ironlytic-backend/internal/auth"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestResendResetDelivery(t *testing.T) {
	const providerBody = "fixture provider details should never be echoed"
	t.Run("retry keeps one idempotency key for the issued link", func(t *testing.T) {
		var keys []string
		sender := auth.NewResendSender("fixture", &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			status := http.StatusOK
			if len(keys) == 1 {
				status = http.StatusServiceUnavailable
			}
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
		})})
		if err := sender.Send(context.Background(), "reset@example.test", "https://example.test/reset-password#token=fixture", 15); err != nil {
			t.Fatal("could not send after a retryable failure")
		}
		if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
			t.Fatal("retry did not reuse the initial idempotency key")
		}
		if err := sender.Send(context.Background(), "reset@example.test", "https://example.test/reset-password#token=second", 15); err != nil {
			t.Fatal("could not send the next distinct reset")
		}
		if len(keys) != 3 || keys[2] == keys[0] || keys[2] == "" {
			t.Fatal("different resets must have different idempotency keys")
		}
	})
	t.Run("permanent failure returns without retrying or echoing provider data", func(t *testing.T) {
		count := 0
		sender := auth.NewResendSender("fixture", &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			count++
			return &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(providerBody))}, nil
		})})
		err := sender.Send(context.Background(), "reset@example.test", "https://example.test/reset-password#token=fixture", 15)
		if err == nil || strings.Contains(err.Error(), providerBody) || count != 1 {
			t.Fatal("permanent delivery failure handled incorrectly")
		}
	})
}
