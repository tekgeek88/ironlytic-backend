package handlers

import (
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/tekgeek88/ironlytic-backend/internal/auth"
	"github.com/tekgeek88/ironlytic-backend/internal/config"
	"github.com/tekgeek88/ironlytic-backend/internal/store"
)

const resetLifetime = 15 * time.Minute
const resetBodyLimit = 4096

type PasswordRecovery struct {
	users          *store.UserStore
	sender         *auth.ResetSender
	resetPage      string
	logger         *slog.Logger
	deliveries     chan struct{}
	inFlight       sync.WaitGroup
	passwordHashes chan struct{}
	budgetMu       sync.Mutex
	windowEnd      time.Time
	totalRequests  int
	requestsByIP   map[string]int
}

func NewPasswordRecovery(users *store.UserStore, cfg config.Config, logger *slog.Logger) *PasswordRecovery {
	h := &PasswordRecovery{users: users, logger: logger, deliveries: make(chan struct{}, 8), passwordHashes: make(chan struct{}, 2)}
	origin, err := url.Parse(cfg.PasswordResetWebOrigin)
	if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil || (origin.Path != "" && origin.Path != "/") || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" {
		return h
	}
	if cfg.AppEnv == "staging" && origin.Host != "staging.ironlytic.com" || cfg.AppEnv == "production" && origin.Host != "app.ironlytic.com" {
		return h
	}
	if cfg.ResendAPIKey != "" {
		h.resetPage = "https://" + origin.Host + "/reset-password"
		h.sender = auth.NewResendSender(cfg.ResendAPIKey, &http.Client{Transport: http.DefaultTransport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }})
	}
	return h
}

func resetError(c *gin.Context, status int, code, msg string) {
	c.JSON(status, gin.H{"error": gin.H{"code": code, "message": msg}})
}

func (h *PasswordRecovery) Forgot(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, resetBodyLimit)
	var input struct{ Email string }
	if err := c.ShouldBindJSON(&input); err != nil {
		validationError(c, "Enter a valid email address.")
		return
	}
	email := strings.ToLower(strings.TrimSpace(input.Email))
	addr, err := mail.ParseAddress(email)
	if err != nil || len(email) > 254 || addr.Address != email {
		validationError(c, "Enter a valid email address.")
		return
	}
	if h.sender == nil {
		resetError(c, 503, "reset_unavailable", "Password recovery is temporarily unavailable. Please try again later.")
		return
	}
	if !h.allowRequest(c.ClientIP(), time.Now()) {
		c.Header("Retry-After", "60")
		resetError(c, 429, "rate_limited", "Too many requests. Please try again in a minute.")
		return
	}
	select {
	case h.deliveries <- struct{}{}:
		// Queue the entire lookup, including missing accounts, so the HTTP
		// response does not wait for account-specific queries or mail delivery.
		h.inFlight.Add(1)
		go h.issue(email)
	default:
		c.Header("Retry-After", "5")
		resetError(c, 503, "reset_unavailable", "Password recovery is busy. Please try again shortly.")
		return
	}
	c.JSON(202, gin.H{"message": "If an account exists for that email, we’ll send a password reset link."})
}

func (h *PasswordRecovery) allowRequest(ip string, now time.Time) bool {
	h.budgetMu.Lock()
	defer h.budgetMu.Unlock()
	if !now.Before(h.windowEnd) {
		h.windowEnd = now.Add(time.Minute)
		h.totalRequests = 0
		h.requestsByIP = make(map[string]int)
	}
	// The per-account quota is enforced in PostgreSQL across all replicas.
	// This bound also limits memory if a proxy supplies arbitrary client IPs.
	if h.totalRequests >= 60 || h.requestsByIP[ip] >= 10 {
		return false
	}
	h.totalRequests++
	h.requestsByIP[ip]++
	return true
}

func (h *PasswordRecovery) issue(email string) {
	defer h.inFlight.Done()
	defer func() { <-h.deliveries }()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	token, err := auth.GenerateSessionToken()
	if err != nil {
		h.logger.Error("could not generate password reset token")
		return
	}
	to, err := h.users.IssueReset(ctx, email, auth.HashSessionToken(token), resetLifetime)
	if errors.Is(err, store.ErrNotFound) {
		return
	}
	if err != nil {
		h.logger.Error("could not issue password reset")
		return
	}
	if err = h.sender.Send(ctx, to, h.resetPage+"#token="+token, int(resetLifetime.Minutes())); err != nil {
		// The sender's errors do not contain addresses, URLs or response bodies.
		h.logger.Error("could not deliver password reset", "error", err)
	}
}

func (h *PasswordRecovery) Reset(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, resetBodyLimit)
	var input struct{ Token, Password string }
	if c.ShouldBindJSON(&input) != nil {
		validationError(c, "Enter the reset link and your new password.")
		return
	}
	invalid := func() {
		resetError(c, 400, "invalid_reset_token", "This reset link is invalid or has expired. Request a new one.")
	}
	if len(input.Token) != 64 {
		invalid()
		return
	}
	if _, err := hex.DecodeString(input.Token); err != nil {
		invalid()
		return
	}
	if n := utf8.RuneCountInString(input.Password); n < 8 || n > 128 {
		validationError(c, "Use a password between 8 and 128 characters.")
		return
	}
	ctx := c.Request.Context()
	digest := auth.HashSessionToken(input.Token)
	id, err := h.users.ResetOwner(ctx, digest)
	if errors.Is(err, store.ErrNotFound) {
		invalid()
		return
	}
	if err != nil {
		resetError(c, 503, "reset_unavailable", "Could not reset the password. Try again.")
		return
	}
	select {
	case h.passwordHashes <- struct{}{}:
		defer func() { <-h.passwordHashes }()
	default:
		c.Header("Retry-After", "2")
		resetError(c, 503, "reset_unavailable", "Password recovery is busy. Please try again shortly.")
		return
	}
	hash, err := auth.HashPassword(input.Password, auth.DefaultArgonParams)
	if err == nil {
		err = h.users.RedeemReset(ctx, id, digest, hash)
	}
	if errors.Is(err, store.ErrNotFound) {
		invalid()
		return
	}
	if err != nil {
		resetError(c, 503, "reset_unavailable", "Could not reset the password. Try again.")
		return
	}
	c.Status(204)
}

// WaitForDeliveries is called after HTTP shutdown, when no new requests can
// enqueue work. Each accepted delivery already has a finite deadline.
func (h *PasswordRecovery) WaitForDeliveries() { h.inFlight.Wait() }
