package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gofrs/uuid/v5"
)

const recoveryTemplate = "ironlytic-password-reset"
const recoveryFrom = "Ironlytic <accounts@notify.ironlytic.com>"

type ResetSender struct {
	key    string
	client *http.Client
}

func NewResendSender(key string, client *http.Client) *ResetSender {
	return &ResetSender{key: key, client: client}
}

func (s *ResetSender) Send(ctx context.Context, to, link string, minutes int) error {
	payload, err := json.Marshal(map[string]any{
		"from": recoveryFrom, "to": []string{to},
		"template": map[string]any{"id": recoveryTemplate, "variables": map[string]any{"RESET_URL": link, "EXPIRY_MINUTES": minutes}},
	})
	if err != nil {
		return err
	}
	key, err := uuid.NewV4()
	if err != nil {
		return err
	}
	// The idempotency key belongs to this issuance. Reuse it if Resend's
	// response was lost after it accepted the email.
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.resend.com/emails", bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+s.key)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "Ironlytic/PasswordRecovery")
		req.Header.Set("Idempotency-Key", "ironlytic-reset/"+key.String())
		response, err := s.client.Do(req)
		delay := time.Second
		if err == nil {
			// Resend may include submitted values in error bodies; never log them.
			_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 8192))
			_ = response.Body.Close()
			if response.StatusCode >= 200 && response.StatusCode < 300 {
				return nil
			}
			err = fmt.Errorf("Resend returned status %d", response.StatusCode)
			if response.StatusCode != http.StatusTooManyRequests && response.StatusCode < 500 {
				return err
			}
			if seconds, parseErr := strconv.Atoi(response.Header.Get("Retry-After")); parseErr == nil && seconds > 0 {
				if seconds > 5 {
					return err
				}
				delay = time.Duration(seconds) * time.Second
			}
		} else {
			err = errors.New("Resend connection failed")
		}
		if attempt >= 1 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}
