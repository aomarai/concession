package handlers

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aomarai/concession/internal/auth"
	"github.com/aomarai/concession/internal/domain"
	"github.com/aomarai/concession/internal/ratelimit"
	"github.com/aomarai/concession/internal/testutil"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func newResetToken(t *testing.T, db *gorm.DB, u domain.User) (string, error) {
	t.Helper()
	return auth.CreateEmailToken(context.Background(), db, u.ID, domain.EmailTokenReset, time.Hour)
}

func newVerifyToken(t *testing.T, db *gorm.DB, u domain.User, ttl time.Duration) (string, error) {
	t.Helper()
	return auth.CreateEmailToken(context.Background(), db, u.ID, domain.EmailTokenVerify, ttl)
}

// withResendBudgets swaps the resend limiters for fresh ones with the given
// budgets, so every test starts clean and the package-wide defaults are never
// exhausted across tests.
func withResendBudgets(t *testing.T, perIP, perAccount int) {
	t.Helper()
	oldIP, oldAccount := verifyResendPerIP, verifyResendPerAccount
	verifyResendPerIP = ratelimit.New(perIP, time.Hour)
	verifyResendPerAccount = ratelimit.New(perAccount, time.Hour)
	t.Cleanup(func() {
		verifyResendPerIP, verifyResendPerAccount = oldIP, oldAccount
	})
}

const verifyLinkMarker = "https://app.example.com/verify?token="

func TestRegisterSendsVerificationMail(t *testing.T) {
	h, db, fm := newMailAuthHandler(t)

	w, _ := callAuth(t, h.HandleRegister, http.MethodPost, "/api/v1/auth/register", registrationBody, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("register = %d, want 201: %s", w.Code, w.Body.String())
	}

	msgs := fm.messages()
	if len(msgs) != 1 {
		t.Fatalf("sent %d messages, want the verification e-mail", len(msgs))
	}
	msg := msgs[0]
	if msg.To != "grace@example.com" {
		t.Errorf("address = %q, want the lower-cased registration address", msg.To)
	}
	if !strings.Contains(msg.Text, verifyLinkMarker) {
		t.Errorf("mail does not carry the verification link: %q", msg.Text)
	}

	var user domain.User
	if err := db.Where("email = ?", "grace@example.com").First(&user).Error; err != nil {
		t.Fatal(err)
	}
	if user.IsEmailVerified {
		t.Error("a fresh registration must not start verified")
	}
	var tokens int64
	if err := db.Model(&domain.EmailToken{}).
		Where("user_id = ? AND kind = ?", user.ID, domain.EmailTokenVerify).Count(&tokens).Error; err != nil {
		t.Fatal(err)
	}
	if tokens != 1 {
		t.Errorf("verification tokens = %d, want 1", tokens)
	}
}

func TestRegisterWithoutMailerSucceeds(t *testing.T) {
	h, db := newLocalAuthHandler(t)

	w, _ := callAuth(t, h.HandleRegister, http.MethodPost, "/api/v1/auth/register", registrationBody, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("register = %d, want 201: %s", w.Code, w.Body.String())
	}
	var tokens int64
	if err := db.Model(&domain.EmailToken{}).Count(&tokens).Error; err != nil {
		t.Fatal(err)
	}
	if tokens != 0 {
		t.Error("no verification link should exist when no mailer is configured")
	}
}

func TestRegisterMailFailureKeepsRegistration(t *testing.T) {
	h, _, fm := newMailAuthHandler(t)
	fm.fail = true

	w, _ := callAuth(t, h.HandleRegister, http.MethodPost, "/api/v1/auth/register", registrationBody, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("register = %d, want 201 even when the send fails: %s", w.Code, w.Body.String())
	}
}

func TestRegisterVerificationFailureKeepsRegistration(t *testing.T) {
	h, db, fm := newMailAuthHandler(t)
	testutil.FailOn(t, db, "create", "email_tokens")

	w, _ := callAuth(t, h.HandleRegister, http.MethodPost, "/api/v1/auth/register", registrationBody, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("register = %d, want 201 even when the token fails: %s", w.Code, w.Body.String())
	}
	if len(fm.messages()) != 0 {
		t.Error("no mail should be sent without a token")
	}
}

func TestHandleVerifyEmail(t *testing.T) {
	h, db, _ := newMailAuthHandler(t)
	u := seedResetUserRow(t, db)
	raw, err := h.user.CreateVerificationToken(context.Background(), u.ID)
	if err != nil {
		t.Fatal(err)
	}

	w, _ := callAuth(t, h.HandleVerifyEmail, http.MethodPost, "/api/v1/auth/verify-email", `{"token":"`+raw+`"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("verify = %d, want 200: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "verified") {
		t.Errorf("body = %s", w.Body.String())
	}
	var stored domain.User
	if err := db.First(&stored, "id = ?", u.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !stored.IsEmailVerified {
		t.Error("the address was not marked verified")
	}
}

func TestHandleVerifyEmailRejects(t *testing.T) {
	t.Run("unknown token", func(t *testing.T) {
		h, _, _ := newMailAuthHandler(t)
		w, _ := callAuth(t, h.HandleVerifyEmail, http.MethodPost, "/api/v1/auth/verify-email", `{"token":"nope"}`, nil)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_token") {
			t.Errorf("got %d %s, want 400 invalid_token", w.Code, w.Body.String())
		}
	})

	t.Run("password-reset token", func(t *testing.T) {
		h, db, _ := newMailAuthHandler(t)
		u := seedResetUserRow(t, db)
		raw, err := newResetToken(t, db, u)
		if err != nil {
			t.Fatal(err)
		}
		w, _ := callAuth(t, h.HandleVerifyEmail, http.MethodPost, "/api/v1/auth/verify-email", `{"token":"`+raw+`"}`, nil)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_token") {
			t.Errorf("got %d %s, want 400 invalid_token", w.Code, w.Body.String())
		}
	})

	t.Run("expired token", func(t *testing.T) {
		h, db, _ := newMailAuthHandler(t)
		u := seedResetUserRow(t, db)
		raw, err := newVerifyToken(t, db, u, -time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		w, _ := callAuth(t, h.HandleVerifyEmail, http.MethodPost, "/api/v1/auth/verify-email", `{"token":"`+raw+`"}`, nil)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_token") {
			t.Errorf("got %d %s, want 400 invalid_token", w.Code, w.Body.String())
		}
	})

	t.Run("invalid body", func(t *testing.T) {
		h, _, _ := newMailAuthHandler(t)
		w, _ := callAuth(t, h.HandleVerifyEmail, http.MethodPost, "/api/v1/auth/verify-email", `nope`, nil)
		if w.Code != http.StatusBadRequest {
			t.Errorf("got %d, want 400: %s", w.Code, w.Body.String())
		}
	})
}

func TestHandleVerifyEmailFailure(t *testing.T) {
	h, db, _ := newMailAuthHandler(t)
	u := seedResetUserRow(t, db)
	raw, err := newVerifyToken(t, db, u, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	testutil.FailOn(t, db, "query", "email_tokens")

	w, _ := callAuth(t, h.HandleVerifyEmail, http.MethodPost, "/api/v1/auth/verify-email", `{"token":"`+raw+`"}`, nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("got %d, want 500: %s", w.Code, w.Body.String())
	}
}

func TestHandleResendVerification(t *testing.T) {
	withResendBudgets(t, 10, 10)
	h, db, fm := newMailAuthHandler(t)
	u := seedResetUserRow(t, db)
	if _, err := h.user.CreateVerificationToken(context.Background(), u.ID); err != nil {
		t.Fatal(err)
	}
	uid := u.ID

	w, _ := callAuth(t, h.HandleResendVerification, http.MethodPost, "/me/verify-email", "", &uid)
	if w.Code != http.StatusOK {
		t.Fatalf("resend = %d, want 200: %s", w.Code, w.Body.String())
	}
	msgs := fm.messages()
	if len(msgs) != 1 || !strings.Contains(msgs[0].Text, verifyLinkMarker) {
		t.Fatalf("unexpected mail: %+v", msgs)
	}
	var active int64
	if err := db.Model(&domain.EmailToken{}).
		Where("user_id = ? AND used_at IS NULL", u.ID).Count(&active).Error; err != nil {
		t.Fatal(err)
	}
	if active != 1 {
		t.Errorf("live links = %d, want exactly one after the resend", active)
	}
}

func TestHandleResendVerificationBudgets(t *testing.T) {
	t.Run("per account", func(t *testing.T) {
		withResendBudgets(t, 10, 2)
		h, db, _ := newMailAuthHandler(t)
		u := seedResetUserRow(t, db)
		uid := u.ID
		for i := range 2 {
			w, _ := callAuth(t, h.HandleResendVerification, http.MethodPost, "/me/verify-email", "", &uid)
			if w.Code != http.StatusOK {
				t.Fatalf("resend %d = %d, want 200: %s", i+1, w.Code, w.Body.String())
			}
		}
		w, _ := callAuth(t, h.HandleResendVerification, http.MethodPost, "/me/verify-email", "", &uid)
		if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "rate_limited") {
			t.Fatalf("got %d %s, want 429 rate_limited", w.Code, w.Body.String())
		}
		if w.Header().Get("Retry-After") == "" {
			t.Error("the denial must carry a Retry-After header")
		}
	})

	t.Run("per IP", func(t *testing.T) {
		withResendBudgets(t, 1, 10)
		h, db, _ := newMailAuthHandler(t)
		u := seedResetUserRow(t, db)
		uid := u.ID
		w, _ := callAuth(t, h.HandleResendVerification, http.MethodPost, "/me/verify-email", "", &uid)
		if w.Code != http.StatusOK {
			t.Fatalf("first resend = %d, want 200: %s", w.Code, w.Body.String())
		}
		w, _ = callAuth(t, h.HandleResendVerification, http.MethodPost, "/me/verify-email", "", &uid)
		if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "rate_limited") {
			t.Fatalf("got %d %s, want 429 rate_limited", w.Code, w.Body.String())
		}
	})
}

func TestHandleResendVerificationFailures(t *testing.T) {
	withResendBudgets(t, 10, 10)

	t.Run("no session", func(t *testing.T) {
		h, _, _ := newMailAuthHandler(t)
		w, _ := callAuth(t, h.HandleResendVerification, http.MethodPost, "/me/verify-email", "", nil)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("got %d, want 500: %s", w.Code, w.Body.String())
		}
	})

	t.Run("no mailer", func(t *testing.T) {
		h, _ := newLocalAuthHandler(t)
		uid := seedResetUserRow(t, h.DB).ID
		w, _ := callAuth(t, h.HandleResendVerification, http.MethodPost, "/me/verify-email", "", &uid)
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "service_unavailable") {
			t.Errorf("got %d %s, want 503 service_unavailable", w.Code, w.Body.String())
		}
	})

	t.Run("account vanished", func(t *testing.T) {
		h, _, _ := newMailAuthHandler(t)
		uid := uuid.New()
		w, _ := callAuth(t, h.HandleResendVerification, http.MethodPost, "/me/verify-email", "", &uid)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("got %d, want 500: %s", w.Code, w.Body.String())
		}
	})

	t.Run("token create fails", func(t *testing.T) {
		h, db, _ := newMailAuthHandler(t)
		uid := seedResetUserRow(t, db).ID
		testutil.FailOn(t, db, "create", "email_tokens")
		w, _ := callAuth(t, h.HandleResendVerification, http.MethodPost, "/me/verify-email", "", &uid)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("got %d, want 500: %s", w.Code, w.Body.String())
		}
	})

	t.Run("mail send fails", func(t *testing.T) {
		h, db, fm := newMailAuthHandler(t)
		uid := seedResetUserRow(t, db).ID
		fm.fail = true
		w, _ := callAuth(t, h.HandleResendVerification, http.MethodPost, "/me/verify-email", "", &uid)
		if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "upstream_error") {
			t.Errorf("got %d %s, want 502 upstream_error", w.Code, w.Body.String())
		}
	})

	t.Run("account load fails", func(t *testing.T) {
		h, db, _ := newMailAuthHandler(t)
		seedResetUserRow(t, db)
		uid := uuid.New()
		testutil.FailOn(t, db, "query", "users")
		w, _ := callAuth(t, h.HandleResendVerification, http.MethodPost, "/me/verify-email", "", &uid)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("got %d, want 500: %s", w.Code, w.Body.String())
		}
	})
}
