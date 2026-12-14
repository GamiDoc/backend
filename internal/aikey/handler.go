package aikey

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gamidoc/backend/internal/ai"
	appmiddleware "github.com/gamidoc/backend/internal/http/middleware"
	"github.com/gamidoc/backend/internal/http/response"
	"github.com/go-chi/chi/v5"
)

/* The user's own OpenRouter key (/api/v1/account/ai-key, logged-in users only):
   GET status · GET /usage (asks OpenRouter) · GET /shared-usage (the server key) · PUT {key, model} save ·
   PATCH {paused?, model?} · DELETE remove.
   The key travels only in the PUT body; no response ever contains it. */

type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

// Routes must be mounted behind RequireAuth.
func (h *Handler) Routes() chi.Router {
	r := chi.NewRouter()
	r.Get("/", h.get)
	r.Get("/usage", h.usage)
	r.Get("/shared-usage", h.sharedUsage)
	r.Put("/", h.save)
	r.Patch("/", h.update)
	r.Delete("/", h.delete)
	return r
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	status, err := h.service.Status(r.Context(), appmiddleware.GetAuthUserID(r.Context()))
	if err != nil {
		internalError(w)
		return
	}
	response.WriteJSON(w, http.StatusOK, status)
}

func (h *Handler) usage(w http.ResponseWriter, r *http.Request) {
	usage, err := h.service.Usage(r.Context(), appmiddleware.GetAuthUserID(r.Context()))
	if err != nil {
		writeKeyError(w, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, usage)
}

func (h *Handler) sharedUsage(w http.ResponseWriter, r *http.Request) {
	usage, err := h.service.SharedUsage(r.Context())
	switch {
	case err == nil:
		response.WriteJSON(w, http.StatusOK, usage)
	case errors.Is(err, ErrNoSharedKey):
		response.WriteError(w, http.StatusNotFound, "NO_SHARED_KEY", "The server key usage is not available", nil)
	default:
		// The server key itself is never described: only that the check failed.
		response.WriteError(w, http.StatusBadGateway, "KEY_CHECK_FAILED", "OpenRouter could not be asked about the GamiDoc key", nil)
	}
}

type saveInput struct {
	Key   string `json:"key"`
	Model string `json:"model"`
}

func (h *Handler) save(w http.ResponseWriter, r *http.Request) {
	var input saveInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}
	status, err := h.service.Save(r.Context(), appmiddleware.GetAuthUserID(r.Context()), input.Key, input.Model)
	if err != nil {
		writeKeyError(w, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, status)
}

type updateInput struct {
	Paused *bool   `json:"paused"`
	Model  *string `json:"model"`
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	var input updateInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input); err != nil {
		response.WriteError(w, http.StatusBadRequest, "INVALID_INPUT", "Invalid request body", nil)
		return
	}
	status, err := h.service.Update(r.Context(), appmiddleware.GetAuthUserID(r.Context()), input.Paused, input.Model)
	if err != nil {
		writeKeyError(w, err)
		return
	}
	response.WriteJSON(w, http.StatusOK, status)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) {
	if err := h.service.Delete(r.Context(), appmiddleware.GetAuthUserID(r.Context())); err != nil && !errors.Is(err, ErrNotFound) {
		internalError(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeKeyError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNoSecret):
		response.WriteError(w, http.StatusServiceUnavailable, "AI_KEYS_UNAVAILABLE", "Personal keys are not enabled on this server", nil)
	case errors.Is(err, ErrKeyFormat):
		response.WriteError(w, http.StatusBadRequest, "INVALID_KEY_FORMAT", "This does not look like an OpenRouter key (it starts with sk-or-)", map[string]any{"field": "key"})
	case errors.Is(err, ErrInvalidKey):
		response.WriteError(w, http.StatusUnprocessableEntity, "INVALID_KEY", "OpenRouter refused this key", map[string]any{"field": "key"})
	case errors.Is(err, ErrModelInvalid):
		response.WriteError(w, http.StatusBadRequest, "INVALID_MODEL", "This model is not available", map[string]any{"field": "model"})
	case errors.Is(err, ErrCheckFailed):
		response.WriteError(w, http.StatusBadGateway, "KEY_CHECK_FAILED", "OpenRouter could not be reached to check the key: try again", nil)
	case errors.Is(err, ErrUnreadable):
		response.WriteError(w, http.StatusConflict, "KEY_UNREADABLE", "The saved key can no longer be read: enter it again", nil)
	case errors.Is(err, ErrNotFound):
		response.WriteError(w, http.StatusNotFound, "NOT_FOUND", "No key saved", nil)
	default:
		internalError(w)
	}
}

func internalError(w http.ResponseWriter) {
	response.WriteError(w, http.StatusInternalServerError, "INTERNAL_SERVER_ERROR", "Internal server error", nil)
}

// Middleware lets the AI calls of a request (and of the background jobs it starts) use the
// logged-in user's own key. The key is looked up when a call is sent, so the user id set
// later by RequireAuth is seen, and a key paused or removed meanwhile is not used.
func Middleware(service *Service) func(http.Handler) http.Handler {
	source := func(ctx context.Context) (ai.Credentials, bool) {
		return service.Credentials(ctx, appmiddleware.GetAuthUserID(ctx))
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(ai.WithCredentialSource(r.Context(), source)))
		})
	}
}
