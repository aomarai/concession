package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aomarai/concession/internal/auth"
	"github.com/aomarai/concession/internal/domain"
	"github.com/aomarai/concession/internal/mail"
	"github.com/aomarai/concession/internal/testutil"
	"gorm.io/gorm"
)

// fakeMailer records the messages it was asked to send; fail makes every
// send error, like a dead SMTP relay.
type fakeMailer struct {
	mu   sync.Mutex
	sent []mail.Message
	fail bool
}

func (f *fakeMailer) Send(_ context.Context, msg mail.Message) error {
	if f.fail {
		return errors.New("smtp is down")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, msg)
	return nil
}

func (f *fakeMailer) messages() []mail.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]mail.Message(nil), f.sent...)
}

func newResetAuthHandler(t *testing.T) (*AuthHandler, *gorm.DB, *fakeMailer) {
	t.Helper()
	db := setupAuthHandlerTestDB(t)
	cfg := newTestConfig(false)
	cfg.AppBaseURL = "https://app.example.com"
	h := NewAuthHandler(db, cfg)
	fm := &fakeMailer{}
	h.Mailer = fm
	return h, db, fm
}

func seedResetUserRow(t *testing.T, db *gorm.DB) domain.User {
	t.Helper()
	hash, err := auth.HashPassword("old password twelve")
	if err != nil {
		t.Fatal(err)
	}
	u := domain.User{Username: "reset-me", Email: "reset@example.com", DisplayName: "Reset Me", PasswordHash: hash}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	return u
}

func resetTokenCount(t *testing.T, db *gorm.DB, userID string) int64 {
	t.Helper()
	var n int64
	if err := db.Model(&domain.EmailToken{}).Where("user_id = ?", userID).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

// tokenFromMail pulls the raw token back out of the e-mailed link.
func tokenFromMail(t *testing.T, text string) string {
	t.Helper()
	const marker = "https://app.example.com/reset?token="
	i := strings.Index(text, marker)
	if i < 0 {
		t.Fatalf("the mail carries no reset link: %q", text)
	}
	rest := text[i+len(marker):]
	if j := strings.IndexAny(rest, ")\n "); j >= 0 {
		rest = rest[:j]
	}
	if rest == "" {
		t.Fatalf("the link carries no token: %q", text)
	}
	if _, err := url.Parse(marker + rest); err != nil {
		t.Fatalf("the link is not a valid URL: %v", err)
	}
	return rest
}

func TestHandlePasswordResetNeedsMailer(t *testing.T) {
	db := setupAuthHandlerTestDB(t)
	h := NewAuthHandler(db, newTestConfig(false)) // Mailer stays nil

	w, _ := callAuth(t, h.HandlePasswordReset, http.MethodPost, "/auth/password-reset", `{"email":"reset@example.com"}`, nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", w.Code)
	}
	var body struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code != "service_unavailable" {
		t.Errorf("code = %q, want service_unavailable", body.Error.Code)
	}
	var tokens int64
	if err := db.Model(&domain.EmailToken{}).Count(&tokens).Error; err != nil {
		t.Fatal(err)
	}
	if tokens != 0 {
		t.Error("a request without a mailer must not create tokens")
	}
}

func TestHandlePasswordResetUniformResponse(t *testing.T) {
	const want = "If an account exists for that address, a reset link is on its way."

	t.Run("unknown address", func(t *testing.T) {
		h, db, fm := newResetAuthHandler(t)
		w, _ := callAuth(t, h.HandlePasswordReset, http.MethodPost, "/auth/password-reset", `{"email":"nobody@example.com"}`, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("body = %s, want the uniform message", w.Body.String())
		}
		if len(fm.messages()) != 0 {
			t.Error("no mail should go out for an unknown address")
		}
		var tokens int64
		db.Model(&domain.EmailToken{}).Count(&tokens)
		if tokens != 0 {
			t.Error("no token should exist for an unknown address")
		}
	})

	t.Run("known address", func(t *testing.T) {
		h, db, fm := newResetAuthHandler(t)
		u := seedResetUserRow(t, db)
		w, _ := callAuth(t, h.HandlePasswordReset, http.MethodPost, "/auth/password-reset", `{"email":"RESET@Example.com"}`, nil)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("status = %d body = %s, want the uniform message", w.Code, w.Body.String())
		}
		if n := resetTokenCount(t, db, u.ID.String()); n != 1 {
			t.Fatalf("tokens = %d, want 1", n)
		}
		msgs := fm.messages()
		if len(msgs) != 1 {
			t.Fatalf("messages = %d, want 1", len(msgs))
		}
		if msgs[0].To != u.Email {
			t.Errorf("To = %q, want %q", msgs[0].To, u.Email)
		}
		if msgs[0].Subject != "Reset your Concession password" {
			t.Errorf("Subject = %q", msgs[0].Subject)
		}
		if !strings.Contains(msgs[0].Text, "https://app.example.com/reset?token=") {
			t.Errorf("the mail does not carry the reset link: %q", msgs[0].Text)
		}
		tokenFromMail(t, msgs[0].Text)
	})

	t.Run("invalid body", func(t *testing.T) {
		h, _, _ := newResetAuthHandler(t)
		w, _ := callAuth(t, h.HandlePasswordReset, http.MethodPost, "/auth/password-reset", `{"email":`, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", w.Code)
		}
	})

	t.Run("database failure", func(t *testing.T) {
		h, db, _ := newResetAuthHandler(t)
		seedResetUserRow(t, db)
		testutil.FailOn(t, db, "query", "users")
		w, _ := callAuth(t, h.HandlePasswordReset, http.MethodPost, "/auth/password-reset", `{"email":"reset@example.com"}`, nil)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", w.Code)
		}
	})
}

func TestHandlePasswordResetCooldown(t *testing.T) {
	h, db, fm := newResetAuthHandler(t)
	u := seedResetUserRow(t, db)

	for range 2 {
		w, _ := callAuth(t, h.HandlePasswordReset, http.MethodPost, "/auth/password-reset", `{"email":"reset@example.com"}`, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
	}
	if n := resetTokenCount(t, db, u.ID.String()); n != 1 {
		t.Errorf("tokens = %d, want still 1 while the link is valid", n)
	}
	if len(fm.messages()) != 1 {
		t.Errorf("messages = %d, want exactly one mail per hour", len(fm.messages()))
	}
}

func TestHandlePasswordResetSendFailureStillSucceeds(t *testing.T) {
	h, db, fm := newResetAuthHandler(t)
	u := seedResetUserRow(t, db)
	fm.fail = true

	w, _ := callAuth(t, h.HandlePasswordReset, http.MethodPost, "/auth/password-reset", `{"email":"reset@example.com"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 — the request succeeded even though the mail did not", w.Code)
	}
	if !strings.Contains(w.Body.String(), "If an account exists") {
		t.Errorf("body = %s", w.Body.String())
	}
	if n := resetTokenCount(t, db, u.ID.String()); n != 1 {
		t.Errorf("tokens = %d, want 1 — the token exists for a later request", n)
	}
}

func TestHandlePasswordResetConfirm(t *testing.T) {
	newToken := func(t *testing.T, db *gorm.DB, u domain.User, ttl time.Duration) string {
		t.Helper()
		raw, err := auth.CreateEmailToken(context.Background(), db, u.ID, domain.EmailTokenReset, ttl)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	t.Run("completes the reset and revokes sessions", func(t *testing.T) {
		h, db, _ := newResetAuthHandler(t)
		u := seedResetUserRow(t, db)
		ctx := context.Background()
		oldSession, err := auth.CreateSession(ctx, db, u.ID, "ua", "ip")
		if err != nil {
			t.Fatal(err)
		}
		raw := newToken(t, db, u, time.Hour)

		body := `{"token":"` + raw + `","password":"brand new password"}`
		w, _ := callAuth(t, h.HandlePasswordResetConfirm, http.MethodPost, "/auth/password-reset/confirm", body, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d body = %s, want 200", w.Code, w.Body.String())
		}

		var reloaded domain.User
		if err := db.First(&reloaded, "id = ?", u.ID).Error; err != nil {
			t.Fatal(err)
		}
		if !auth.CheckPassword(reloaded.PasswordHash, "brand new password") {
			t.Error("the new password does not verify")
		}
		if auth.CheckPassword(reloaded.PasswordHash, "old password twelve") {
			t.Error("the old password still verifies")
		}
		if _, err := auth.ValidateSession(ctx, db, oldSession); err == nil {
			t.Error("the pre-reset session survived")
		}
		// Signing in works with the new password.
		loggedIn, err := h.user.AuthenticateLocal(ctx, u.Email, "brand new password")
		if err != nil || loggedIn.ID != u.ID {
			t.Errorf("sign-in with the new password failed: %v", err)
		}
	})

	t.Run("invalid token", func(t *testing.T) {
		h, _, _ := newResetAuthHandler(t)
		w, _ := callAuth(t, h.HandlePasswordResetConfirm, http.MethodPost, "/auth/password-reset/confirm",
			`{"token":"nope","password":"brand new password"}`, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", w.Code)
		}
		if !strings.Contains(w.Body.String(), "invalid_token") {
			t.Errorf("body = %s, want the invalid_token code", w.Body.String())
		}
	})

	t.Run("expired token", func(t *testing.T) {
		h, db, _ := newResetAuthHandler(t)
		u := seedResetUserRow(t, db)
		raw := newToken(t, db, u, -time.Hour)
		w, _ := callAuth(t, h.HandlePasswordResetConfirm, http.MethodPost, "/auth/password-reset/confirm",
			`{"token":"`+raw+`","password":"brand new password"}`, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", w.Code)
		}
	})

	t.Run("token is single use", func(t *testing.T) {
		h, db, _ := newResetAuthHandler(t)
		u := seedResetUserRow(t, db)
		raw := newToken(t, db, u, time.Hour)
		body := `{"token":"` + raw + `","password":"brand new password"}`
		if w, _ := callAuth(t, h.HandlePasswordResetConfirm, http.MethodPost, "/auth/password-reset/confirm", body, nil); w.Code != http.StatusOK {
			t.Fatalf("first confirm: status = %d", w.Code)
		}
		w, _ := callAuth(t, h.HandlePasswordResetConfirm, http.MethodPost, "/auth/password-reset/confirm", body, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("second confirm: status = %d, want 400", w.Code)
		}
	})

	t.Run("weak password keeps the token usable", func(t *testing.T) {
		h, db, _ := newResetAuthHandler(t)
		u := seedResetUserRow(t, db)
		raw := newToken(t, db, u, time.Hour)

		w, _ := callAuth(t, h.HandlePasswordResetConfirm, http.MethodPost, "/auth/password-reset/confirm",
			`{"token":"`+raw+`","password":"short"}`, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", w.Code)
		}
		if !strings.Contains(w.Body.String(), "at least") {
			t.Errorf("body = %s, want the policy message", w.Body.String())
		}
		// The token survived, so the real password still works.
		w, _ = callAuth(t, h.HandlePasswordResetConfirm, http.MethodPost, "/auth/password-reset/confirm",
			`{"token":"`+raw+`","password":"brand new password"}`, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
	})

	t.Run("invalid body", func(t *testing.T) {
		h, _, _ := newResetAuthHandler(t)
		w, _ := callAuth(t, h.HandlePasswordResetConfirm, http.MethodPost, "/auth/password-reset/confirm", `nope`, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", w.Code)
		}
	})

	t.Run("database failure", func(t *testing.T) {
		h, db, _ := newResetAuthHandler(t)
		u := seedResetUserRow(t, db)
		raw := newToken(t, db, u, time.Hour)
		testutil.FailOn(t, db, "update", "email_tokens")
		w, _ := callAuth(t, h.HandlePasswordResetConfirm, http.MethodPost, "/auth/password-reset/confirm",
			`{"token":"`+raw+`","password":"brand new password"}`, nil)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", w.Code)
		}
	})
}
