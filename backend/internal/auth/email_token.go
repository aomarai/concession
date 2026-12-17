package auth

import (
	"context"
	"errors"
	"time"

	"github.com/aomarai/concession/internal/domain"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ErrInvalidToken is returned for a token that is unknown, already used,
// expired, or of another kind. Callers answer all of them the same way, so a
// confirm endpoint cannot probe which links exist.
var ErrInvalidToken = errors.New("invalid token")

// CreateEmailToken generates a fresh raw token for the account and stores only
// its hash, valid for ttl. The raw token is returned once — for the e-mail
// link — and can never be recovered afterwards.
func CreateEmailToken(ctx context.Context, db *gorm.DB, userID uuid.UUID, kind domain.EmailTokenKind, ttl time.Duration) (string, error) {
	raw, err := GenerateRandomToken(32)
	if err != nil {
		return "", err
	}
	token := domain.EmailToken{
		UserID:    userID,
		Kind:      kind,
		TokenHash: HashToken(raw),
		ExpiresAt: time.Now().Add(ttl),
	}
	if err := db.WithContext(ctx).Create(&token).Error; err != nil {
		return "", err
	}
	return raw, nil
}

// HasActiveEmailToken reports whether the account already holds an unused
// token of the kind that has not expired. Reset requests use it as the
// per-account cooldown: while one link is still valid, another request does
// not send a second mail.
func HasActiveEmailToken(ctx context.Context, db *gorm.DB, userID uuid.UUID, kind domain.EmailTokenKind) (bool, error) {
	var n int64
	err := db.WithContext(ctx).Model(&domain.EmailToken{}).
		Where("user_id = ? AND kind = ? AND used_at IS NULL AND expires_at > ?", userID, kind, time.Now()).
		Count(&n).Error
	return n > 0, err
}

// consumeEmailToken marks the raw token's row used, in the caller's
// transaction, and returns it. Checking validity and claiming the token are
// one conditional statement, so two concurrent confirms cannot both succeed:
// the loser's update matches no row, because the winner's write has already
// set used_at (the database resolves the race, not this code).
func consumeEmailToken(tx *gorm.DB, rawToken string, kind domain.EmailTokenKind) (*domain.EmailToken, error) {
	now := time.Now()
	hash := HashToken(rawToken)
	res := tx.Model(&domain.EmailToken{}).
		Where("token_hash = ? AND kind = ? AND used_at IS NULL AND expires_at > ?", hash, kind, now).
		Update("used_at", now)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrInvalidToken // unknown, used, expired, or another kind
	}
	var token domain.EmailToken
	if err := tx.Where("token_hash = ?", hash).First(&token).Error; err != nil {
		return nil, err
	}
	token.UsedAt = &now
	return &token, nil
}
