package auth

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	appmiddleware "github.com/gamidoc/backend/internal/http/middleware"
	"github.com/gamidoc/backend/internal/http/response"
	"github.com/gamidoc/backend/internal/token"
	"github.com/gamidoc/backend/internal/user"
	"github.com/go-chi/chi/v5"
)

const refreshCookieName = "refresh_token"

type Handler struct {
	service      *Service
	tokenManager *token.Manager
	blacklist    *token.Blacklist
	refreshTTL   time.Duration
	secureCookie bool
}

func NewHandler(service *Service, tokenManager *token.Manager, blacklist *token.Blacklist, refreshTTL time.Duration, secureCookie bool) *Handler {
	return &Handler{
		service:      service,
		tokenManager: tokenManager,
		blacklist:    blacklist,
		refreshTTL:   refreshTTL,
		secureCookie: secureCookie,
	}
}

func (h *Handler) Routes() chi.Router {
	r := chi.NewRouter()

	r.Post("/register", h.register)
	r.Post("/login", h.login)
	r.Post("/refresh", h.refresh)
	r.Post("/logout", h.logout)
	r.Get("/google/config", h.googleConfig)
	r.Post("/google", h.googleLogin)
	r.Post("/verify-email", h.verifyEmail)
	r.Post("/resend-verification", h.resendVerification)
	r.Post("/forgot-password", h.forgotPassword)
	r.Post("/reset-password/check", h.checkResetToken)
	r.Post("/reset-password", h.resetPassword)
	r.With(appmiddleware.RequireAuth(h.tokenManager, h.blacklist)).Get("/me", h.me)
	r.With(appmiddleware.RequireAuth(h.tokenManager, h.blacklist)).Delete("/me", h.deleteAccount)
	r.With(appmiddleware.RequireAuth(h.tokenManager, h.blacklist)).Post("/me/password", h.changePassword)
	r.With(appmiddleware.RequireAuth(h.tokenManager, h.blacklist)).Post("/me/sessions/end-others", h.endOtherSessions)

	return r
}

func (h *Handler) register(w http.ResponseWriter, r *http.Request) {
	var input RegisterInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}

	result, err := h.service.Register(r.Context(), input)
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidEmail):
			response.WriteError(w, http.StatusBadRequest, "INVALID_EMAIL", "Invalid email", map[string]any{"field": "email"})
		case errors.Is(err, ErrInvalidPassword):
			response.WriteError(w, http.StatusBadRequest, "INVALID_PASSWORD", PasswordRulesText, map[string]any{"field": "password"})
		case errors.Is(err, ErrEmailAlreadyExists):
			response.WriteError(w, http.StatusBadRequest, "EMAIL_ALREADY_EXISTS", "Email already registered", map[string]any{"field": "email"})
		default:
			response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		}
		return
	}

	if result.VerificationRequired {
		response.WriteJSON(w, http.StatusCreated, map[string]any{
			"verification_required": true,
			"email":                 result.User.Email,
		})
		return
	}

	h.setRefreshCookie(w, result.RefreshToken)
	response.WriteJSON(w, http.StatusCreated, map[string]any{
		"access_token": result.AccessToken,
		"user":         result.User,
	})
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	var input LoginInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}

	result, err := h.service.Login(r.Context(), input)
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidCredentials), errors.Is(err, user.ErrUserNotFound):
			response.WriteError(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "Invalid credentials", nil)
		case errors.Is(err, ErrEmailNotVerified):
			response.WriteError(w, http.StatusForbidden, "EMAIL_NOT_VERIFIED", "Confirm your email address before logging in", map[string]any{"field": "email"})
		default:
			response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		}
		return
	}

	h.setRefreshCookie(w, result.RefreshToken)
	response.WriteJSON(w, http.StatusOK, map[string]any{
		"access_token": result.AccessToken,
		"user":         result.User,
	})
}

func (h *Handler) refresh(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(refreshCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		response.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing refresh token", nil)
		return
	}

	result, err := h.service.Refresh(r.Context(), cookie.Value)
	if err != nil {
		h.clearRefreshCookie(w)
		response.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Invalid or expired refresh token", nil)
		return
	}

	h.setRefreshCookie(w, result.RefreshToken)
	response.WriteJSON(w, http.StatusOK, map[string]any{
		"access_token": result.AccessToken,
		"user":         result.User,
	})
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	// Extract access token from Authorization header
	accessToken := ""
	if header := r.Header.Get("Authorization"); header != "" {
		parts := strings.SplitN(header, " ", 2)
		if len(parts) == 2 && parts[0] == "Bearer" {
			accessToken = parts[1]
		}
	}

	// Extract refresh token from cookie
	refreshToken := ""
	if cookie, err := r.Cookie(refreshCookieName); err == nil {
		refreshToken = cookie.Value
	}

	_ = h.service.Logout(r.Context(), accessToken, refreshToken)

	h.clearRefreshCookie(w)
	response.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	userID := appmiddleware.GetAuthUserID(r.Context())
	if userID == "" {
		response.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", nil)
		return
	}

	currentUser, err := h.service.Me(r.Context(), userID)
	if err != nil {
		if errors.Is(err, user.ErrUserNotFound) {
			response.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", nil)
			return
		}
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}

	response.WriteJSON(w, http.StatusOK, currentUser)
}

func (h *Handler) setRefreshCookie(w http.ResponseWriter, tokenValue string) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    tokenValue,
		Path:     "/api/v1/auth",
		HttpOnly: true,
		Secure:   h.secureCookie,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(h.refreshTTL.Seconds()),
	})
}

func (h *Handler) clearRefreshCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     refreshCookieName,
		Value:    "",
		Path:     "/api/v1/auth",
		HttpOnly: true,
		Secure:   h.secureCookie,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
}

type tokenInput struct {
	Token    string `json:"token"`
	Password string `json:"password"`
}

type emailInput struct {
	Email string `json:"email"`
}

func (h *Handler) verifyEmail(w http.ResponseWriter, r *http.Request) {
	var input tokenInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil || strings.TrimSpace(input.Token) == "" {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}
	result, err := h.service.VerifyEmail(r.Context(), input.Token)
	if err != nil {
		h.writeTokenError(w, err)
		return
	}
	h.writeAuth(w, result)
}

func (h *Handler) resendVerification(w http.ResponseWriter, r *http.Request) {
	var input emailInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}
	if err := h.service.ResendVerification(r.Context(), input.Email); err != nil {
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}
	response.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (h *Handler) forgotPassword(w http.ResponseWriter, r *http.Request) {
	var input emailInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}
	if err := h.service.ForgotPassword(r.Context(), input.Email); err != nil {
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}
	response.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (h *Handler) checkResetToken(w http.ResponseWriter, r *http.Request) {
	var input tokenInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil || strings.TrimSpace(input.Token) == "" {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}
	if err := h.service.CheckResetToken(r.Context(), input.Token); err != nil {
		h.writeTokenError(w, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (h *Handler) resetPassword(w http.ResponseWriter, r *http.Request) {
	var input tokenInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil || strings.TrimSpace(input.Token) == "" {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}
	result, err := h.service.ResetPassword(r.Context(), input.Token, input.Password)
	if err != nil {
		if errors.Is(err, ErrInvalidPassword) {
			response.WriteError(w, http.StatusBadRequest, "INVALID_PASSWORD", PasswordRulesText, map[string]any{"field": "password"})
			return
		}
		h.writeTokenError(w, err)
		return
	}
	h.writeAuth(w, result)
}

func (h *Handler) writeTokenError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrInvalidToken) {
		response.WriteError(w, http.StatusBadRequest, "INVALID_TOKEN", "This link is invalid or has expired", nil)
		return
	}
	response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
}

func (h *Handler) writeAuth(w http.ResponseWriter, result AuthResult) {
	h.setRefreshCookie(w, result.RefreshToken)
	response.WriteJSON(w, http.StatusOK, map[string]any{
		"access_token": result.AccessToken,
		"user":         result.User,
	})
}

type deleteAccountInput struct {
	Password string `json:"password"`
	// Email confirms the deletion for a user without password (Google sign-in only).
	Email string `json:"email"`
}

// deleteAccount removes the logged-in user's account and everything in it, after
// checking their password.
func (h *Handler) deleteAccount(w http.ResponseWriter, r *http.Request) {
	userID := appmiddleware.GetAuthUserID(r.Context())
	if userID == "" {
		response.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", nil)
		return
	}
	var input deleteAccountInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}
	accessToken := ""
	if header := r.Header.Get("Authorization"); header != "" {
		if parts := strings.SplitN(header, " ", 2); len(parts) == 2 && parts[0] == "Bearer" {
			accessToken = parts[1]
		}
	}
	refreshToken := ""
	if cookie, err := r.Cookie(refreshCookieName); err == nil {
		refreshToken = cookie.Value
	}

	confirmation := input.Password
	if confirmation == "" {
		confirmation = input.Email
	}
	if err := h.service.DeleteAccount(r.Context(), userID, confirmation, accessToken, refreshToken); err != nil {
		switch {
		case errors.Is(err, ErrInvalidCredentials):
			// 403, not 401: the client would take a 401 for an expired session.
			response.WriteError(w, http.StatusForbidden, "WRONG_PASSWORD", "The password is not correct", map[string]any{"field": "password"})
		case errors.Is(err, user.ErrUserNotFound):
			response.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", nil)
		default:
			response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		}
		return
	}
	h.clearRefreshCookie(w)
	response.WriteJSON(w, http.StatusOK, map[string]any{"status": "deleted"})
}

type changePasswordInput struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

// changePassword sets a new password for the logged-in user, who confirms the current one.
func (h *Handler) changePassword(w http.ResponseWriter, r *http.Request) {
	userID := appmiddleware.GetAuthUserID(r.Context())
	var input changePasswordInput
	if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}
	err := h.service.ChangePassword(r.Context(), userID, input.CurrentPassword, input.NewPassword, refreshCookieValue(r))
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, ErrInvalidCredentials):
		// 403, not 401: the client would take a 401 for an expired session.
		response.WriteError(w, http.StatusForbidden, "WRONG_PASSWORD", "The current password is not correct", map[string]any{"field": "current_password"})
	case errors.Is(err, ErrInvalidPassword):
		response.WriteError(w, http.StatusBadRequest, "INVALID_PASSWORD", PasswordRulesText, map[string]any{"field": "new_password"})
	case errors.Is(err, ErrSamePassword):
		response.WriteError(w, http.StatusBadRequest, "SAME_PASSWORD", "The new password must be different from the current one", map[string]any{"field": "new_password"})
	case errors.Is(err, user.ErrUserNotFound):
		response.WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Unauthorized", nil)
	default:
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
	}
}

// endOtherSessions logs the user out of every other device and browser.
func (h *Handler) endOtherSessions(w http.ResponseWriter, r *http.Request) {
	if err := h.service.EndSessions(r.Context(), appmiddleware.GetAuthUserID(r.Context()), refreshCookieValue(r)); err != nil {
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func refreshCookieValue(r *http.Request) string {
	if cookie, err := r.Cookie(refreshCookieName); err == nil {
		return cookie.Value
	}
	return ""
}

// googleConfig tells the client whether to show "Sign in with Google", and its client id.
func (h *Handler) googleConfig(w http.ResponseWriter, r *http.Request) {
	response.WriteJSON(w, http.StatusOK, map[string]any{"client_id": h.service.GoogleClientID()})
}

type googleLoginInput struct {
	Credential string `json:"credential"`
}

// googleLogin signs in (or up) with the ID token given by Google Identity Services.
func (h *Handler) googleLogin(w http.ResponseWriter, r *http.Request) {
	var input googleLoginInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&input); err != nil || input.Credential == "" {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}
	result, err := h.service.LoginWithGoogle(r.Context(), input.Credential)
	switch {
	case err == nil:
		h.writeAuth(w, result)
	case errors.Is(err, ErrGoogleDisabled):
		response.WriteError(w, http.StatusNotFound, "GOOGLE_DISABLED", "Sign in with Google is not available", nil)
	case errors.Is(err, ErrGoogleUnverified):
		response.WriteError(w, http.StatusForbidden, "GOOGLE_EMAIL_UNVERIFIED", "Your Google account email is not verified", nil)
	case errors.Is(err, ErrGoogleToken):
		// 400, not 401: the client would take a 401 for an expired session.
		response.WriteError(w, http.StatusBadRequest, "INVALID_GOOGLE_TOKEN", "Google sign-in failed: try again", nil)
	default:
		response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
	}
}
