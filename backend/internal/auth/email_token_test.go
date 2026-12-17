package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aomarai/concession/internal/domain"
	"github.com/aomarai/concession/internal/svcerr"
	"github.com/aomarai/concession/internal/testutil"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func tokenTestDB(t *testing.T) (*UserAuthService, *gorm.DB) {
	t.Helper()
	db := testutil.NewDB(t, &domain.User{}, &domain.EmailToken{}, &domain.Session{}, &domain.Watchlist{})
	return NewUserAuthService(db), db
}

func seedResetUser(t *testing.T, db *gorm.DB) domain.User {
	t.Helper()
	hash, err := HashPassword("old password twelve")
	if err != nil {
		t.Fatal(err)
	}
	u := domain.User{Username: "reset-me", Email: "reset@example.com", DisplayName: "Reset Me", PasswordHash: hash}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	return u
}

func countTokens(t *testing.T, db *gorm.DB, userID string) int64 {
	t.Helper()
	var n int64
	if err := db.Model(&domain.EmailToken{}).Where("user_id = ?", userID).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCreateEmailToken(t *testing.T) {
	db := testutil.NewDB(t, &domain.User{}, &domain.EmailToken{})
	ctx := context.Background()
	u := seedResetUser(t, db)

	raw, err := CreateEmailToken(ctx, db, u.ID, domain.EmailTokenReset, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if raw == "" {
		t.Fatal("no raw token returned")
	}
	var token domain.EmailToken
	if err := db.First(&token, "user_id = ?", u.ID).Error; err != nil {
		t.Fatal(err)
	}
	if token.TokenHash == raw {
		t.Error("the raw token was stored instead of its hash")
	}
	if token.TokenHash != HashToken(raw) {
		t.Error("stored hash does not match the raw token")
	}
	if token.Kind != domain.EmailTokenReset || token.UsedAt != nil {
		t.Errorf("unexpected token state: %+v", token)
	}
	if token.ExpiresAt.Before(time.Now().Add(50*time.Minute)) || token.ExpiresAt.After(time.Now().Add(70*time.Minute)) {
		t.Errorf("expiry = %v, want about an hour out", token.ExpiresAt)
	}
}

func TestCreateEmailTokenEntropyFailure(t *testing.T) {
	db := testutil.NewDB(t, &domain.User{}, &domain.EmailToken{})
	original := randRead
	randRead = func(b []byte) (int, error) { return 0, errors.New("boom") }
	t.Cleanup(func() { randRead = original })

	if _, err := CreateEmailToken(context.Background(), db, uuid.New(), domain.EmailTokenReset, time.Hour); err == nil {
		t.Fatal("expected the entropy failure to surface")
	}
}

func TestCreateEmailTokenCreateFails(t *testing.T) {
	db := testutil.NewDB(t, &domain.User{}, &domain.EmailToken{})
	testutil.FailOn(t, db, "create", "email_tokens")
	if _, err := CreateEmailToken(context.Background(), db, uuid.New(), domain.EmailTokenReset, time.Hour); err == nil {
		t.Fatal("expected the create failure to surface")
	}
}

func TestHasActiveEmailToken(t *testing.T) {
	db := testutil.NewDB(t, &domain.User{}, &domain.EmailToken{})
	ctx := context.Background()
	u := seedResetUser(t, db)

	active, err := HasActiveEmailToken(ctx, db, u.ID, domain.EmailTokenReset)
	if err != nil || active {
		t.Fatalf("no tokens: active=%v err=%v", active, err)
	}

	raw, err := CreateEmailToken(ctx, db, u.ID, domain.EmailTokenReset, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	active, err = HasActiveEmailToken(ctx, db, u.ID, domain.EmailTokenReset)
	if err != nil || !active {
		t.Fatalf("fresh reset token: active=%v err=%v", active, err)
	}
	// A verify token is not a reset token.
	if _, err := CreateEmailToken(ctx, db, u.ID, domain.EmailTokenVerify, time.Hour); err != nil {
		t.Fatal(err)
	}
	active, err = HasActiveEmailToken(ctx, db, u.ID, domain.EmailTokenVerify)
	if err != nil || !active {
		t.Fatalf("fresh verify token: active=%v err=%v", active, err)
	}

	// Used and expired tokens do not hold the cooldown.
	if err := db.Model(&domain.EmailToken{}).Where("token_hash = ?", HashToken(raw)).Update("used_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	active, err = HasActiveEmailToken(ctx, db, u.ID, domain.EmailTokenReset)
	if err != nil || active {
		t.Fatalf("used token: active=%v err=%v", active, err)
	}
	expired, err := CreateEmailToken(ctx, db, u.ID, domain.EmailTokenReset, -time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if expired == "" {
		t.Fatal("no raw token")
	}
	active, err = HasActiveEmailToken(ctx, db, u.ID, domain.EmailTokenReset)
	if err != nil || active {
		t.Fatalf("expired token: active=%v err=%v", active, err)
	}
}

func TestHasActiveEmailTokenQueryFails(t *testing.T) {
	db := testutil.NewDB(t, &domain.User{}, &domain.EmailToken{})
	testutil.FailOn(t, db, "query", "email_tokens")
	if _, err := HasActiveEmailToken(context.Background(), db, uuid.New(), domain.EmailTokenReset); err == nil {
		t.Fatal("expected the query failure to surface")
	}
}

func TestBeginPasswordReset(t *testing.T) {
	svc, db := tokenTestDB(t)
	ctx := context.Background()

	// An unknown address looks exactly like a suppressed one: no account, no
	// token, no error — the handler answers both the same way.
	user, raw, err := svc.BeginPasswordReset(ctx, "nobody@example.com")
	if err != nil || user != nil || raw != "" {
		t.Fatalf("unknown address: user=%v raw=%q err=%v", user, raw, err)
	}

	u := seedResetUser(t, db)
	// Mixed case and padding still find the lower-cased stored address.
	user, raw, err = svc.BeginPasswordReset(ctx, "  Reset@Example.com ")
	if err != nil {
		t.Fatal(err)
	}
	if user == nil || user.ID != u.ID {
		t.Fatalf("expected the seeded user, got %+v", user)
	}
	if raw == "" {
		t.Fatal("expected a fresh token")
	}
	if n := countTokens(t, db, u.ID.String()); n != 1 {
		t.Fatalf("tokens = %d, want 1", n)
	}

	// A second request while that link is valid sends nothing new.
	user, raw, err = svc.BeginPasswordReset(ctx, u.Email)
	if err != nil {
		t.Fatal(err)
	}
	if user == nil || raw != "" {
		t.Fatalf("suppressed request: user=%v raw=%q", user, raw)
	}
	if n := countTokens(t, db, u.ID.String()); n != 1 {
		t.Fatalf("tokens = %d, want still 1", n)
	}

	// Once the link expires, a fresh one is issued.
	if err := db.Model(&domain.EmailToken{}).Where("user_id = ?", u.ID).Update("expires_at", time.Now().Add(-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	user, raw, err = svc.BeginPasswordReset(ctx, u.Email)
	if err != nil || user == nil || raw == "" {
		t.Fatalf("after expiry: user=%v raw=%q err=%v", user, raw, err)
	}
	if n := countTokens(t, db, u.ID.String()); n != 2 {
		t.Fatalf("tokens = %d, want 2", n)
	}
}

func TestBeginPasswordResetFailures(t *testing.T) {
	cases := []struct {
		name  string
		op    string
		table string
	}{
		{"lookup fails", "query", "users"},
		{"cooldown check fails", "query", "email_tokens"},
		{"token create fails", "create", "email_tokens"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, db := tokenTestDB(t)
			u := seedResetUser(t, db)
			testutil.FailOn(t, db, tc.op, tc.table)
			if _, _, err := svc.BeginPasswordReset(context.Background(), u.Email); err == nil {
				t.Fatal("expected the injected failure to surface")
			}
		})
	}
}

func TestCompletePasswordReset(t *testing.T) {
	svc, db := tokenTestDB(t)
	ctx := context.Background()
	u := seedResetUser(t, db)

	// Two live sessions and one already revoked: a completed reset revokes
	// the live ones and leaves the revoked one alone.
	for range 2 {
		if _, err := CreateSession(ctx, db, u.ID, "ua", "ip"); err != nil {
			t.Fatal(err)
		}
	}
	revoked := domain.Session{UserID: u.ID, TokenHash: HashToken("already-revoked"), Revoked: true, ExpiresAt: time.Now().Add(time.Hour)}
	if err := db.Create(&revoked).Error; err != nil {
		t.Fatal(err)
	}

	raw, err := CreateEmailToken(ctx, db, u.ID, domain.EmailTokenReset, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.CompletePasswordReset(ctx, raw, "brand new password"); err != nil {
		t.Fatal(err)
	}

	var reloaded domain.User
	if err := db.First(&reloaded, "id = ?", u.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(reloaded.PasswordHash, "brand new password") {
		t.Error("the new password does not verify")
	}
	if CheckPassword(reloaded.PasswordHash, "old password twelve") {
		t.Error("the old password still verifies")
	}

	var sessions []domain.Session
	if err := db.Where("user_id = ?", u.ID).Find(&sessions).Error; err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 3 {
		t.Fatalf("sessions = %d, want 3", len(sessions))
	}
	for _, s := range sessions {
		if !s.Revoked {
			t.Errorf("session %s survived the reset", s.TokenHash[:8])
		}
	}

	var token domain.EmailToken
	if err := db.First(&token, "user_id = ?", u.ID).Error; err != nil {
		t.Fatal(err)
	}
	if token.UsedAt == nil {
		t.Error("the token was not marked used")
	}
}

func TestCompletePasswordResetRejects(t *testing.T) {
	newToken := func(t *testing.T, db *gorm.DB, userID uuid.UUID, kind domain.EmailTokenKind, ttl time.Duration) string {
		t.Helper()
		raw, err := CreateEmailToken(context.Background(), db, userID, kind, ttl)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	t.Run("unknown", func(t *testing.T) {
		svc, db := tokenTestDB(t)
		u := seedResetUser(t, db)
		newToken(t, db, u.ID, domain.EmailTokenReset, time.Hour)
		if err := svc.CompletePasswordReset(context.Background(), "not-a-real-token", "brand new password"); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("err = %v, want ErrInvalidToken", err)
		}
	})

	t.Run("expired", func(t *testing.T) {
		svc, db := tokenTestDB(t)
		u := seedResetUser(t, db)
		raw := newToken(t, db, u.ID, domain.EmailTokenReset, -time.Hour)
		if err := svc.CompletePasswordReset(context.Background(), raw, "brand new password"); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("err = %v, want ErrInvalidToken", err)
		}
	})

	t.Run("other kind", func(t *testing.T) {
		svc, db := tokenTestDB(t)
		u := seedResetUser(t, db)
		raw := newToken(t, db, u.ID, domain.EmailTokenVerify, time.Hour)
		if err := svc.CompletePasswordReset(context.Background(), raw, "brand new password"); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("err = %v, want ErrInvalidToken", err)
		}
	})

	t.Run("already used", func(t *testing.T) {
		svc, db := tokenTestDB(t)
		u := seedResetUser(t, db)
		raw := newToken(t, db, u.ID, domain.EmailTokenReset, time.Hour)
		if err := svc.CompletePasswordReset(context.Background(), raw, "brand new password"); err != nil {
			t.Fatal(err)
		}
		if err := svc.CompletePasswordReset(context.Background(), raw, "another new password"); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("second use: err = %v, want ErrInvalidToken", err)
		}
	})

	t.Run("weak password keeps the token", func(t *testing.T) {
		svc, db := tokenTestDB(t)
		u := seedResetUser(t, db)
		raw := newToken(t, db, u.ID, domain.EmailTokenReset, time.Hour)
		err := svc.CompletePasswordReset(context.Background(), raw, "short")
		if !errors.Is(err, svcerr.ErrInvalid) {
			t.Fatalf("err = %v, want the policy error", err)
		}
		active, err := HasActiveEmailToken(context.Background(), db, u.ID, domain.EmailTokenReset)
		if err != nil || !active {
			t.Fatalf("the token should survive a rejected password: active=%v err=%v", active, err)
		}
	})

	t.Run("user gone", func(t *testing.T) {
		svc, db := tokenTestDB(t)
		u := seedResetUser(t, db)
		raw := newToken(t, db, u.ID, domain.EmailTokenReset, time.Hour)
		if err := db.Unscoped().Delete(&domain.User{}, "id = ?", u.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := svc.CompletePasswordReset(context.Background(), raw, "brand new password"); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("err = %v, want ErrInvalidToken", err)
		}
	})
}

func TestCompletePasswordResetFailures(t *testing.T) {
	cases := []struct {
		name  string
		op    string
		table string
	}{
		{"lookup fails", "query", "email_tokens"},
		{"consume fails", "update", "email_tokens"},
		{"password update fails", "update", "users"},
		{"session revoke fails", "update", "sessions"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, db := tokenTestDB(t)
			u := seedResetUser(t, db)
			raw, err := CreateEmailToken(context.Background(), db, u.ID, domain.EmailTokenReset, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			testutil.FailOn(t, db, tc.op, tc.table)
			if err := svc.CompletePasswordReset(context.Background(), raw, "brand new password"); err == nil {
				t.Fatal("expected the injected failure to surface")
			} else if errors.Is(err, ErrInvalidToken) {
				t.Fatalf("a database failure must not look like an invalid token: %v", err)
			}
		})
	}
}
