package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/aomarai/concession/internal/auth"
	"github.com/aomarai/concession/internal/config"
	"github.com/aomarai/concession/internal/logging"
	"github.com/aomarai/concession/internal/mail"
	"github.com/aomarai/concession/internal/ratelimit"
	"github.com/gin-gonic/gin"
	"golang.org/x/oauth2"
	"gorm.io/gorm"
)

type AuthHandler struct {
	DB   *gorm.DB
	cfg  *config.Config
	user *auth.UserAuthService

	// Mailer sends the transactional e-mail (password reset links). Nil when
	// the mailer is disabled; the flows that need it say so instead of
	// pretending to have sent something.
	Mailer mail.Sender

	// newState generates the OAuth CSRF state; overridable in tests.
	newState func() (string, error)

	// loginLockout throttles failed sign-in attempts per identifier; nil
	// when the limit is switched off (see ratelimit.Lockout).
	loginLockout *ratelimit.Lockout
}

func NewAuthHandler(db *gorm.DB, cfg *config.Config) *AuthHandler {
	return &AuthHandler{
		DB:   db,
		cfg:  cfg,
		user: auth.NewUserAuthService(db),
		newState: func() (string, error) {
			return auth.GenerateRandomToken(32)
		},
		loginLockout: ratelimit.NewLockout(cfg.RateLimitLoginPerAccountPerHour, time.Hour),
	}
}

func (h *AuthHandler) HandleGoogleLogin(c *gin.Context) {
	logger := logging.FromContext(c.Request.Context())

	state, err := h.newState()
	if err != nil {
		logger.Error("failed to generate oauth state", "error", err)
		RespondError(c, http.StatusInternalServerError, "internal_error", "Internal error")
		return
	}

	cookieCfg := h.cfg.OAuthStateCookie()
	cookie := &http.Cookie{
		Name:     cookieCfg.Name,
		Value:    state,
		Path:     cookieCfg.Path,
		HttpOnly: cookieCfg.HTTPOnly,
		Secure:   cookieCfg.Secure,
		SameSite: cookieCfg.SameSite,
		MaxAge:   cookieCfg.MaxAge,
		Domain:   cookieCfg.Domain,
	}
	http.SetCookie(c.Writer, cookie)

	cfg := config.GetGoogleOAuthConfig(h.cfg)
	url := cfg.AuthCodeURL(state, oauth2.AccessTypeOffline)
	c.Redirect(http.StatusTemporaryRedirect, url)
}

type googleUserInfo struct {
	ID            string `json:"id"`
	Email         string `json:"email"`
	VerifiedEmail bool   `json:"verified_email"`
	Name          string `json:"name"`
	Picture       string `json:"picture"`
}

func (h *AuthHandler) HandleGoogleCallback(c *gin.Context) {
	logger := logging.FromContext(c.Request.Context())

	// 1. Verify state to prevent CSRF
	if !validateState(c, h.cfg) {
		return
	}

	code := c.Query("code")
	if code == "" {
		logger.Warn("missing oauth code")
		RespondError(c, http.StatusBadRequest, "bad_request", "Missing code")
		return
	}

	// 2. Exchange code for a Google access token
	cfg := config.GetGoogleOAuthConfig(h.cfg)
	token, err := cfg.Exchange(c.Request.Context(), code)
	if err != nil {
		logger.Error("oauth code exchange failed", "error", err)
		RespondError(c, http.StatusInternalServerError, "internal_error", "Authentication failed")
		return
	}

	// 3. Fetch the user's Google profile
	info, err := fetchGoogleUserInfo(c.Request.Context(), cfg, token)
	if err != nil {
		RespondError(c, http.StatusInternalServerError, "internal_error", "Authentication failed")
		return
	}

	// 4. Find or create the local user + oauth link
	user, err := h.user.FindOrCreateGoogleUser(c.Request.Context(), auth.GoogleUserInfo(info))
	if err != nil {
		logger.Error("failed to resolve user", "error", err)
		RespondError(c, http.StatusInternalServerError, "internal_error", "Authentication failed")
		return
	}

	// 5. Issue a session
	if !h.startSession(c, user) {
		return
	}

	c.Redirect(http.StatusTemporaryRedirect, "/")
}

func (h *AuthHandler) HandleLogout(c *gin.Context) {
	logger := logging.FromContext(c.Request.Context())

	cookie, err := c.Cookie(h.cfg.SessionCookieName)
	if err == nil {
		if revokeErr := auth.RevokeSession(c.Request.Context(), h.DB, cookie); revokeErr != nil {
			logger.Error("failed to revoke session", "error", revokeErr)
		}
	}
	clearSessionCookie(c, h.cfg)
	c.Status(http.StatusOK)
}

// clearSessionCookie clears an invalid/expired session cookie to avoid repeated errors
// and to keep auth behavior predictable.
func clearSessionCookie(c *gin.Context, cfg *config.Config) {
	http.SetCookie(c.Writer, auth.NewClearedSessionCookie(cfg))
}

func setSessionCookie(c *gin.Context, cfg *config.Config, rawToken string) {
	http.SetCookie(c.Writer, auth.NewSessionCookie(rawToken, cfg))
}

func validateState(c *gin.Context, cfg *config.Config) bool {
	ctxLogger := logging.FromContext(c.Request.Context())
	stateCookie, err := c.Cookie(cfg.OAuthStateCookieName)
	if err != nil || c.Query("state") != stateCookie {
		ctxLogger.Warn("oauth state mismatch or missing")
		RespondError(c, http.StatusBadRequest, "bad_request", "Invalid request")
		return false
	}
	// Clear oauth_state cookie while preserving original attributes
	http.SetCookie(c.Writer, auth.NewClearedOAuthStateCookie(cfg))
	return true
}

func fetchGoogleUserInfo(ctx context.Context, cfg *oauth2.Config, token *oauth2.Token) (googleUserInfo, error) {
	ctxLogger := logging.FromContext(ctx)
	client := cfg.Client(ctx, token)

	resp, err := client.Get("https://www.googleapis.com/oauth2/v2/userinfo")
	if err != nil {
		ctxLogger.Error("failed to fetch google userinfo", "error", err)
		return googleUserInfo{}, err
	}
	defer func() {
		if err := resp.Body.Close(); err != nil {
			ctxLogger.Error("failed to close body", "error", err)
		}
	}()

	var info googleUserInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		ctxLogger.Error("failed to decode google userinfo", "error", err)
		return googleUserInfo{}, err
	}
	return info, nil
}
