package domain

import (
	"time"

	"github.com/google/uuid"
)

// EmailTokenKind says what a one-time e-mail token unlocks.
type EmailTokenKind string

const (
	// EmailTokenVerify confirms that an address belongs to its account.
	EmailTokenVerify EmailTokenKind = "verify"
	// EmailTokenReset lets its account choose a new password.
	EmailTokenReset EmailTokenKind = "reset"
)

// EmailToken is a single-use, expiring token behind an e-mail link (address
// verification, password reset). Only the hash is stored; the raw token
// exists solely in the link that was e-mailed, so a database leak cannot be
// replayed. Rows belong to the account and go with it (PurgeUser).
type EmailToken struct {
	BaseUUID
	UserID    uuid.UUID      `json:"-" gorm:"type:uuid;not null;index"`
	Kind      EmailTokenKind `json:"-" gorm:"type:varchar(20);not null;index"`
	TokenHash string         `json:"-" gorm:"type:varchar(64);not null;uniqueIndex"`
	ExpiresAt time.Time      `json:"-" gorm:"not null;index"`
	UsedAt    *time.Time     `json:"-"`

	// Relationships
	User User `json:"user" gorm:"foreignKey:UserID"`
}
