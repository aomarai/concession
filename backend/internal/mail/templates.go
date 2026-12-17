package mail

import (
	"fmt"
	"time"
)

// The transactional messages the app sends. Both are plain text carrying one
// link; url is a full absolute URL the caller builds from APP_BASE_URL.
const appName = "Concession"

const (
	// VerificationTTL is how long an address-verification link stays valid.
	// The verification tokens use the same duration.
	VerificationTTL = 24 * time.Hour
	// ResetTTL is how long a password-reset link stays valid. The reset
	// tokens use the same duration.
	ResetTTL = 1 * time.Hour
)

// VerificationMessage asks someone to confirm they own the address a new
// account was created with. displayName may be empty.
func VerificationMessage(to, displayName, url string) Message {
	return Message{
		To:      to,
		Subject: fmt.Sprintf("Verify your %s e-mail address", appName),
		Text: fmt.Sprintf(`Hi %s,

Welcome to %s! Please confirm that %s is your e-mail address:

%s

The link expires in %s and can be used once. If you did not create a %s account, you can ignore this message.
`, greeting(displayName), appName, to, url, expiresPhrase(VerificationTTL), appName),
	}
}

// PasswordResetMessage lets someone choose a new password after asking for a
// reset. displayName may be empty.
func PasswordResetMessage(to, displayName, url string) Message {
	return Message{
		To:      to,
		Subject: fmt.Sprintf("Reset your %s password", appName),
		Text: fmt.Sprintf(`Hi %s,

Someone asked to reset the password for your %s account. If that was you, choose a new one here:

%s

The link expires in %s and can be used once. If you did not request a reset, ignore this message — your password stays the same.
`, greeting(displayName), appName, url, expiresPhrase(ResetTTL)),
	}
}

// greeting renders the name in the "Hi …," line; an empty display name falls
// back to "Hi there,".
func greeting(displayName string) string {
	if displayName == "" {
		return "there"
	}
	return displayName
}

// expiresPhrase renders a TTL the way a person reads it ("24 hours"), falling
// back to Go's duration format for anything oddly shaped.
func expiresPhrase(d time.Duration) string {
	if d <= 0 {
		return "soon"
	}
	if d%time.Hour == 0 {
		if d == time.Hour {
			return "1 hour"
		}
		return fmt.Sprintf("%d hours", d/time.Hour)
	}
	return d.Round(time.Minute).String()
}
