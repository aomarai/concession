package handlers

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aomarai/concession/internal/auth"
	"github.com/aomarai/concession/internal/domain"
	"github.com/aomarai/concession/internal/logging"
	"github.com/aomarai/concession/internal/mail"
	"github.com/aomarai/concession/internal/ratelimit"
	"github.com/gin-gonic/gin"
)

// Resend budgets for the verification e-mail: far above what a real person
// needs, tight enough that hammering the endpoint — per client IP as well as
// per account — cannot use the mailer as an amplifier.
var (
	verifyResendPerIP      = ratelimit.New(10, time.Hour)
	verifyResendPerAccount = ratelimit.New(3, time.Hour)
)

// sendVerificationMail e-mails the verification link for a freshly
// registered account. It never fails the request: without a mailer there is
// no link to send, and a failed send leaves the resend endpoint.
func (h *AuthHandler) sendVerificationMail(c *gin.Context, user *domain.User) {
	if h.Mailer == nil {
		return
	}
	logger := logging.FromContext(c.Request.Context())
	ctx := c.Request.Context()

	raw, err := h.user.CreateVerificationToken(ctx, user.ID)
	if err != nil {
		logger.Warn("failed to create verification token", "error", err)
		return
	}
	link := strings.TrimRight(h.cfg.AppBaseURL, "/") + "/verify?token=" + url.QueryEscape(raw)
	if err := h.Mailer.Send(ctx, mail.VerificationMessage(user.Email, user.DisplayName, link)); err != nil {
		logger.Warn("failed to send verification e-mail", "error", err)
	}
}

// HandleVerifyEmail serves POST /api/v1/auth/verify-email: consume the token
// from the e-mailed link and mark the account's address verified. The link
// may be opened on a device without the app session, so this is public, under
// the shared per-IP sign-in limit.
func (h *AuthHandler) HandleVerifyEmail(c *gin.Context) {
	logger := logging.FromContext(c.Request.Context())

	var req struct {
		Token string `json:"token"`
	}
	if !bindJSON(c, &req) {
		return
	}

	if err := h.user.CompleteEmailVerification(c.Request.Context(), req.Token); err != nil {
		switch {
		case errors.Is(err, auth.ErrInvalidToken):
			RespondError(c, http.StatusBadRequest, "invalid_token", "That verification link is not valid, has expired or was already used")
		default:
			logger.Error("failed to verify e-mail", "error", err)
			RespondError(c, http.StatusInternalServerError, "internal_error", "Internal error")
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "E-mail address verified."})
}

// HandleResendVerification serves POST /api/v1/me/verify-email (authenticated):
// issue a fresh verification link for the signed-in account. The previous
// unused link is retired, and the endpoint is budgeted per client IP and per
// account so it cannot be used to hammer the mailer.
func (h *AuthHandler) HandleResendVerification(c *gin.Context) {
	logger := logging.FromContext(c.Request.Context())

	userID, ok := currentUserID(c)
	if !ok {
		return
	}
	if h.Mailer == nil {
		RespondError(c, http.StatusServiceUnavailable, "service_unavailable", "Verification e-mail is not configured on this server")
		return
	}
	if ok, retry := verifyResendPerIP.Allow(ClientIPKey(c)); !ok {
		respondRateLimited(c, retry)
		return
	}
	if ok, retry := verifyResendPerAccount.Allow(UserKey(c)); !ok {
		respondRateLimited(c, retry)
		return
	}

	var user domain.User
	if err := h.DB.First(&user, "id = ?", userID).Error; err != nil {
		logger.Error("failed to load account for verification resend", "error", err)
		RespondError(c, http.StatusInternalServerError, "internal_error", "Internal error")
		return
	}

	ctx := c.Request.Context()
	raw, err := h.user.CreateVerificationToken(ctx, user.ID)
	if err != nil {
		logger.Error("failed to create verification token", "error", err)
		RespondError(c, http.StatusInternalServerError, "internal_error", "Internal error")
		return
	}
	link := strings.TrimRight(h.cfg.AppBaseURL, "/") + "/verify?token=" + url.QueryEscape(raw)
	if err := h.Mailer.Send(ctx, mail.VerificationMessage(user.Email, user.DisplayName, link)); err != nil {
		logger.Warn("failed to send verification e-mail", "error", err)
		RespondError(c, http.StatusBadGateway, "upstream_error", "The verification e-mail could not be sent. Try again later.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Verification e-mail sent."})
}
