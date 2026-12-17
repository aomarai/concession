package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aomarai/concession/internal/domain"
	"github.com/aomarai/concession/internal/testutil"
	"gorm.io/gorm"
)

// verifyTestDB migrates everything the verification and linking paths touch.
func verifyTestDB(t *testing.T) (*UserAuthService, *gorm.DB) {
	t.Helper()
	db := testutil.NewDB(t, &domain.User{}, &domain.EmailToken{}, &domain.OAuthAccount{}, &domain.Watchlist{})
	return NewUserAuthService(db), db
}

// seedVerifiedLocal registers a password account and proves its address.
func seedVerifiedLocal(t *testing.T, svc *UserAuthService) domain.User {
	t.Helper()
	user, err := svc.RegisterLocalUser(context.Background(), LocalUserRegistration{
		Email:       "ada@example.com",
		Username:    "ada.l",
		DisplayName: "Ada L",
		Password:    "verified password twelve",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DB.Model(&domain.User{}).Where("id = ?", user.ID).Update("is_email_verified", true).Error; err != nil {
		t.Fatal(err)
	}
	user.IsEmailVerified = true
	return *user
}

func TestCreateVerificationToken(t *testing.T) {
	svc, db := verifyTestDB(t)
	ctx := context.Background()
	u := seedResetUser(t, db)

	first, err := svc.CreateVerificationToken(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if first == "" {
		t.Fatal("no raw token returned")
	}
	var stored domain.EmailToken
	if err := db.Where("user_id = ?", u.ID).First(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Kind != domain.EmailTokenVerify || stored.TokenHash == first || stored.TokenHash != HashToken(first) {
		t.Errorf("unexpected stored token: %+v", stored)
	}
	if stored.ExpiresAt.Before(time.Now().Add(23*time.Hour)) || stored.ExpiresAt.After(time.Now().Add(25*time.Hour)) {
		t.Errorf("expiry = %v, want about a day out", stored.ExpiresAt)
	}

	// A resend retires the link nobody used and issues a fresh one.
	second, err := svc.CreateVerificationToken(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if second == first {
		t.Error("the resend returned the previous token")
	}
	var active int64
	if err := db.Model(&domain.EmailToken{}).Where("user_id = ? AND used_at IS NULL", u.ID).Count(&active).Error; err != nil {
		t.Fatal(err)
	}
	if active != 1 {
		t.Errorf("active tokens = %d, want exactly one live link", active)
	}
	var retired domain.EmailToken
	if err := db.Unscoped().Where("token_hash = ?", HashToken(first)).First(&retired).Error; err != nil {
		t.Fatal(err)
	}
	if !retired.DeletedAt.Valid {
		t.Error("the unused previous link was not retired")
	}

	// A link that was already used is history, not garbage: it stays.
	if err := svc.CompleteEmailVerification(ctx, second); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateVerificationToken(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	var total int64
	if err := db.Unscoped().Model(&domain.EmailToken{}).Where("user_id = ?", u.ID).Count(&total).Error; err != nil {
		t.Fatal(err)
	}
	if total != 3 {
		t.Errorf("unscoped token rows = %d, want the retired one plus the used one plus the live one", total)
	}
}

func TestCreateVerificationTokenErrors(t *testing.T) {
	cases := []struct {
		name string
		op   string
	}{
		{"retire fails", "delete"},
		{"create fails", "create"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, db := verifyTestDB(t)
			u := seedResetUser(t, db)
			testutil.FailOn(t, db, tc.op, "email_tokens")
			if _, err := svc.CreateVerificationToken(context.Background(), u.ID); !errors.Is(err, testutil.ErrInjected) {
				t.Fatalf("expected the injected error, got %v", err)
			}
		})
	}
}

func TestCompleteEmailVerification(t *testing.T) {
	svc, db := verifyTestDB(t)
	ctx := context.Background()
	u := seedResetUser(t, db)

	raw, err := svc.CreateVerificationToken(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.CompleteEmailVerification(ctx, raw); err != nil {
		t.Fatal(err)
	}
	var stored domain.User
	if err := db.First(&stored, "id = ?", u.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !stored.IsEmailVerified {
		t.Error("the address was not marked verified")
	}
	var token domain.EmailToken
	if err := db.Where("user_id = ?", u.ID).First(&token).Error; err != nil {
		t.Fatal(err)
	}
	if token.UsedAt == nil {
		t.Error("the verification token was not consumed")
	}

	// A second use of the same link fails and changes nothing.
	if err := svc.CompleteEmailVerification(ctx, raw); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for the used link, got %v", err)
	}
}

func TestCompleteEmailVerificationRejects(t *testing.T) {
	svc, db := verifyTestDB(t)
	ctx := context.Background()
	u := seedResetUser(t, db)

	// An unknown token.
	if err := svc.CompleteEmailVerification(ctx, "not-a-token"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for an unknown token, got %v", err)
	}

	// A password-reset token is not a verification link.
	resetRaw, err := CreateEmailToken(ctx, db, u.ID, domain.EmailTokenReset, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.CompleteEmailVerification(ctx, resetRaw); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for a reset token, got %v", err)
	}

	// An expired verification link.
	expiredRaw, err := CreateEmailToken(ctx, db, u.ID, domain.EmailTokenVerify, -time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.CompleteEmailVerification(ctx, expiredRaw); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for an expired token, got %v", err)
	}

	var stored domain.User
	if err := db.First(&stored, "id = ?", u.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.IsEmailVerified {
		t.Error("no rejection path may verify the address")
	}

	// The account went away while the link was in the mail.
	liveRaw, err := svc.CreateVerificationToken(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("DELETE FROM users WHERE id = ?", u.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.CompleteEmailVerification(ctx, liveRaw); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken when the account is gone, got %v", err)
	}
}

func TestCompleteEmailVerificationAtomicity(t *testing.T) {
	svc, db := verifyTestDB(t)
	ctx := context.Background()
	u := seedResetUser(t, db)
	raw, err := svc.CreateVerificationToken(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}

	// The user update fails: the whole transaction rolls back, so the token
	// stays unused and the address stays unverified.
	testutil.FailOn(t, db, "update", "users")
	if err := svc.CompleteEmailVerification(ctx, raw); !errors.Is(err, testutil.ErrInjected) {
		t.Fatalf("expected the injected error, got %v", err)
	}
	var token domain.EmailToken
	if err := db.Where("user_id = ?", u.ID).First(&token).Error; err != nil {
		t.Fatal(err)
	}
	if token.UsedAt != nil {
		t.Error("the consumed token was not rolled back")
	}
	var stored domain.User
	if err := db.First(&stored, "id = ?", u.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.IsEmailVerified {
		t.Error("the address was verified despite the failure")
	}
}

func TestCompleteEmailVerificationQueryFailure(t *testing.T) {
	svc, db := verifyTestDB(t)
	u := seedResetUser(t, db)
	raw, err := svc.CreateVerificationToken(context.Background(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	testutil.FailOn(t, db, "query", "email_tokens")
	if err := svc.CompleteEmailVerification(context.Background(), raw); !errors.Is(err, testutil.ErrInjected) {
		t.Fatalf("expected the injected error, got %v", err)
	}
}

func TestFindOrCreateGoogleUserLinksVerifiedLocalAccount(t *testing.T) {
	svc, db := verifyTestDB(t)
	ctx := context.Background()
	local := seedVerifiedLocal(t, svc)

	linked, err := svc.FindOrCreateGoogleUser(ctx, GoogleUserInfo{
		ID: "g-9", Email: "ada@example.com", VerifiedEmail: true, Name: "Ada L", Picture: "http://pic",
	})
	if err != nil {
		t.Fatal(err)
	}
	if linked.ID != local.ID {
		t.Errorf("the Google identity joined %v, want the verified local account %v", linked.ID, local.ID)
	}
	var accounts []domain.OAuthAccount
	if err := db.Where("user_id = ?", local.ID).Find(&accounts).Error; err != nil {
		t.Fatal(err)
	}
	if len(accounts) != 1 || accounts[0].ProviderUserID != "g-9" {
		t.Errorf("unexpected oauth accounts: %+v", accounts)
	}
	var users, lists int64
	db.Model(&domain.User{}).Count(&users)
	db.Model(&domain.Watchlist{}).Count(&lists)
	if users != 1 {
		t.Errorf("a second account was created (%d users)", users)
	}
	if lists != 2 {
		t.Errorf("starter lists should not be duplicated, found %d", lists)
	}

	// The linked identity signs in through the same account from now on.
	again, err := svc.FindOrCreateGoogleUser(ctx, GoogleUserInfo{
		ID: "g-9", Email: "ada@example.com", VerifiedEmail: true, Name: "Ada L", Picture: "http://pic",
	})
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != local.ID {
		t.Errorf("the linked identity resolved to %v again", again.ID)
	}
}

func TestFindOrCreateGoogleUserLinkIsCaseInsensitive(t *testing.T) {
	svc, _ := verifyTestDB(t)
	local := seedVerifiedLocal(t, svc)

	linked, err := svc.FindOrCreateGoogleUser(context.Background(), GoogleUserInfo{
		ID: "g-10", Email: "  Ada@Example.COM ", VerifiedEmail: true, Name: "Ada", Picture: "",
	})
	if err != nil {
		t.Fatal(err)
	}
	if linked.ID != local.ID {
		t.Error("a differently cased address did not link")
	}
}

func TestFindOrCreateGoogleUserDoesNotLinkUnprovable(t *testing.T) {
	google := GoogleUserInfo{ID: "g-11", Email: "ada@example.com", VerifiedEmail: true, Name: "Ada", Picture: ""}

	t.Run("local address unverified", func(t *testing.T) {
		svc, db := verifyTestDB(t)
		local := seedVerifiedLocal(t, svc)
		if err := db.Model(&domain.User{}).Where("id = ?", local.ID).Update("is_email_verified", false).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := svc.FindOrCreateGoogleUser(context.Background(), google); err == nil {
			t.Error("an unverified local account must not absorb the Google identity")
		}
		var users int64
		db.Model(&domain.User{}).Count(&users)
		if users != 1 {
			t.Errorf("unexpected user count %d", users)
		}
	})

	t.Run("google address unverified", func(t *testing.T) {
		svc, db := verifyTestDB(t)
		seedVerifiedLocal(t, svc)
		google.VerifiedEmail = false
		if _, err := svc.FindOrCreateGoogleUser(context.Background(), google); err == nil {
			t.Error("an unverified Google address must not link")
		}
		var accounts int64
		db.Model(&domain.OAuthAccount{}).Where("provider_user_id = ?", google.ID).Count(&accounts)
		if accounts != 0 {
			t.Error("the Google identity was linked without Google's proof")
		}
	})

	t.Run("google-only account with the same address", func(t *testing.T) {
		svc, db := verifyTestDB(t)
		ctx := context.Background()
		if _, err := svc.FindOrCreateGoogleUser(ctx, google); err != nil {
			t.Fatal(err)
		}
		// A second Google identity with the same verified address cannot join
		// the Google-only account (it proves nothing about a password account)
		// and cannot create a duplicate: the unique index refuses it.
		other := google
		other.ID = "g-12"
		if _, err := svc.FindOrCreateGoogleUser(ctx, other); err == nil {
			t.Error("expected the unique index to refuse the duplicate account")
		}
		var accounts int64
		db.Model(&domain.OAuthAccount{}).Where("user_id = (SELECT id FROM users WHERE email = ?)", google.Email).Count(&accounts)
		if accounts != 1 {
			t.Errorf("the original account gained links it should not have: %d", accounts)
		}
	})
}

func TestFindOrCreateGoogleUserLinkErrors(t *testing.T) {
	cases := []struct {
		name  string
		table string
	}{
		// The lookup that decides whether to link reads users.
		{"local lookup fails", "users"},
		// The link itself is written to the oauth accounts.
		{"link create fails", "o_auth_accounts"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, db := verifyTestDB(t)
			seedVerifiedLocal(t, svc)
			op := "query"
			if tc.name == "link create fails" {
				op = "create"
			}
			testutil.FailOn(t, db, op, tc.table)
			_, err := svc.FindOrCreateGoogleUser(context.Background(), GoogleUserInfo{
				ID: "g-21", Email: "ada@example.com", VerifiedEmail: true, Name: "Ada", Picture: "",
			})
			if !errors.Is(err, testutil.ErrInjected) {
				t.Fatalf("expected the injected error, got %v", err)
			}
		})
	}
}

func TestFindOrCreateGoogleUserNormalizesNewAddress(t *testing.T) {
	svc, db := verifyTestDB(t)
	created, err := svc.FindOrCreateGoogleUser(context.Background(), GoogleUserInfo{
		ID: "g-13", Email: "  New.User@Example.com ", VerifiedEmail: false, Name: "New", Picture: "",
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.Email != "new.user@example.com" || created.Username != "new.user@example.com" {
		t.Errorf("the new account was not normalized: %+v", created)
	}
	var users int64
	db.Model(&domain.User{}).Count(&users)
	if users != 1 {
		t.Fatalf("unexpected user count %d", users)
	}
}
