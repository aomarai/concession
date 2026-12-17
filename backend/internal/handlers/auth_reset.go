package handlers

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/aomarai/concession/internal/auth"
	"github.com/aomarai/concession/internal/logging"
	"github.com/aomarai/concession/internal/mail"
	"github.com/aomarai/concession/internal/svcerr"
	"github.com/gin-gonic/gin"
)

// passwordResetMessage is the answer to every reset request: whether or not
// an account matched, and whether or not the mail actually went out. The
// endpoint cannot be used to enumerate accounts or mailbox state.
const passwordResetMessage = "If an account exists for that address, a reset link is on its way."

// HandlePasswordReset serves POST /api/v1/auth/password-reset: e-mail a
// single-use reset link to a local account. It runs under the shared
// per-IP sign-in limit; the per-account cooldown lives in the service (a
// second request while a link is still valid sends no second mail).
func (h *AuthHandler) HandlePasswordReset(c *gin.Context) {
	logger := logging.FromContext(c.Request.Context())

	if h.Mailer == nil {
		// The whole flow is one e-mail; without a mailer there is nothing to
		// offer. Saying so is account-independent, so it leaks nothing.
		RespondError(c, http.StatusServiceUnavailable, "service_unavailable",
			"Password reset e-mail is not configured on this server")
		return
	}

	var req struct {
		Email string `json:"email"`
	}
	if !bindJSON(c, &req) {
		return
	}

	user, rawToken, err := h.user.BeginPasswordReset(c.Request.Context(), req.Email)
	if err != nil {
		logger.Error("failed to start password reset", "error", err)
		RespondError(c, http.StatusInternalServerError, "internal_error", "Internal error")
		return
	}
	if user != nil && rawToken != "" {
		link := strings.TrimRight(h.cfg.AppBaseURL, "/") + "/reset?token=" + url.QueryEscape(rawToken)
		if err := h.Mailer.Send(c.Request.Context(), mail.PasswordResetMessage(user.Email, user.DisplayName, link)); err != nil {
			// The request itself succeeded: the token exists and the person
			// can ask again once the current link expires.
			logger.Warn("failed to send password reset e-mail", "error", err)
		}
	}
	c.JSON(http.StatusOK, gin.H{"message": passwordResetMessage})
}

// HandlePasswordResetConfirm serves POST /api/v1/auth/password-reset/confirm:
// trade the token from the e-mail link for a new password. The password
// follows the registration policy; completing a reset revokes every session
// of the account. An unusable token is one answer, whatever the reason.
func (h *AuthHandler) HandlePasswordResetConfirm(c *gin.Context) {
	logger := logging.FromContext(c.Request.Context())

	var req struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if !bindJSON(c, &req) {
		return
	}

	if err := h.user.CompletePasswordReset(c.Request.Context(), req.Token, req.Password); err != nil {
		switch {
		case errors.Is(err, auth.ErrInvalidToken):
			RespondError(c, http.StatusBadRequest, "invalid_token",
				"That reset link is not valid, has expired or was already used")
		case errors.Is(err, svcerr.ErrInvalid):
			RespondServiceError(c, err)
		default:
			logger.Error("failed to complete password reset", "error", err)
			RespondError(c, http.StatusInternalServerError, "internal_error", "Internal error")
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Password updated. Sign in with your new password."})
}
