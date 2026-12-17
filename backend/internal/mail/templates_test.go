package mail

import (
	"strings"
	"testing"
	"time"
)

func TestVerificationMessage(t *testing.T) {
	msg := VerificationMessage("alice@example.com", "Alice", "https://app.example.com/verify?token=abc")

	if msg.To != "alice@example.com" {
		t.Errorf("To = %q", msg.To)
	}
	if msg.Subject != "Verify your Concession e-mail address" {
		t.Errorf("Subject = %q", msg.Subject)
	}
	for _, want := range []string{
		"Hi Alice,",
		"alice@example.com",
		"https://app.example.com/verify?token=abc",
		"expires in 24 hours",
		"did not create a Concession account",
	} {
		if !strings.Contains(msg.Text, want) {
			t.Errorf("body missing %q:\n%s", want, msg.Text)
		}
	}
	if strings.Contains(msg.Text, "Hi ,") {
		t.Error("body has an empty greeting")
	}
}

func TestVerificationMessageWithoutDisplayName(t *testing.T) {
	msg := VerificationMessage("alice@example.com", "", "https://app.example.com/verify?token=abc")
	if !strings.Contains(msg.Text, "Hi there,") {
		t.Errorf("expected a fallback greeting:\n%s", msg.Text)
	}
}

func TestPasswordResetMessage(t *testing.T) {
	msg := PasswordResetMessage("alice@example.com", "Alice", "https://app.example.com/reset?token=xyz")

	if msg.To != "alice@example.com" {
		t.Errorf("To = %q", msg.To)
	}
	if msg.Subject != "Reset your Concession password" {
		t.Errorf("Subject = %q", msg.Subject)
	}
	for _, want := range []string{
		"Hi Alice,",
		"https://app.example.com/reset?token=xyz",
		"expires in 1 hour",
		"can be used once",
		"did not request a reset",
	} {
		if !strings.Contains(msg.Text, want) {
			t.Errorf("body missing %q:\n%s", want, msg.Text)
		}
	}
}

func TestExpiresPhrase(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{24 * time.Hour, "24 hours"},
		{time.Hour, "1 hour"},
		{90 * time.Minute, "1h30m0s"},
		{45 * time.Minute, "45m0s"},
		{0, "soon"},
		{-time.Hour, "soon"},
	}
	for _, tc := range cases {
		if got := expiresPhrase(tc.d); got != tc.want {
			t.Errorf("expiresPhrase(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}
