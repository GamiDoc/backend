package http

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gamidoc/backend/internal/activity"
	"github.com/gamidoc/backend/internal/aikey"
	"github.com/gamidoc/backend/internal/design"
	appmiddleware "github.com/gamidoc/backend/internal/http/middleware"
	"github.com/gamidoc/backend/internal/http/response"
	"github.com/gamidoc/backend/internal/pdf"
	"github.com/gamidoc/backend/internal/project"
	"github.com/gamidoc/backend/internal/session"
	"github.com/gamidoc/backend/internal/token"
	"github.com/go-chi/chi/v5"
)

type postgresReadyChecker interface {
	Ready(ctx context.Context) error
}

type redisReadyChecker interface {
	Ready(ctx context.Context) error
}

type Dependencies struct {
	Logger             *slog.Logger
	ActivityRecorder   activity.Recorder
	Postgres           postgresReadyChecker
	Redis              redisReadyChecker
	TokenManager       *token.Manager
	TokenBlacklist     *token.Blacklist
	ActivityHandler    http.Handler
	AuthHandler        http.Handler
	ProjectHandler     *project.Handler
	SessionHandler     *session.Handler
	DesignHandler      *design.Handler
	PDFHandler         *pdf.Handler
	// AIKeys: the users' own AI keys (nil: not available).
	AIKeys *aikey.Service
	PDFBaseURL         string
	MaxBodyBytes       int64
	CORSAllowedOrigins []string
	// StorageKeepAlive serves GET /health/storage (nil: the check answers 503).
	StorageKeepAlive *StorageKeepAlive
}

type healthResponse struct {
	Status string `json:"status"`
}

type readyResponse struct {
	Status   string `json:"status"`
	Postgres string `json:"postgres"`
	Redis    string `json:"redis"`
}

type pingResponse struct {
	Message string `json:"message"`
}

func NewRouter(deps Dependencies) http.Handler {
	r := chi.NewRouter()

	r.Use(appmiddleware.RequestID)
	r.Use(appmiddleware.Recovery(deps.Logger))
	r.Use(appmiddleware.Logging(deps.Logger))
	r.Use(appmiddleware.Activity(deps.ActivityRecorder, deps.TokenManager, deps.Logger))
	r.Use(appmiddleware.CORS(deps.CORSAllowedOrigins))
	r.Use(appmiddleware.BodyLimit(deps.MaxBodyBytes, design.IsImageUpload))
	if deps.AIKeys != nil {
		r.Use(aikey.Middleware(deps.AIKeys))
	}

	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		response.WriteJSON(w, http.StatusOK, healthResponse{
			Status: "ok",
		})
	})

	r.Get("/health/storage", storageHealthHandler(deps))

	r.Get("/ready", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		resp := readyResponse{
			Status:   "ok",
			Postgres: "ok",
			Redis:    "ok",
		}

		if deps.Postgres == nil || deps.Postgres.Ready(ctx) != nil {
			resp.Status = "error"
			resp.Postgres = "error"
		}

		if deps.Redis == nil || deps.Redis.Ready(ctx) != nil {
			resp.Status = "error"
			resp.Redis = "error"
		}

		if resp.Status != "ok" {
			response.WriteJSON(w, http.StatusServiceUnavailable, resp)
			return
		}

		response.WriteJSON(w, http.StatusOK, resp)
	})

	if deps.PDFHandler != nil {
		basePath := normalizeBasePath(deps.PDFBaseURL)
		r.Get(basePath+"/*", deps.PDFHandler.Download)
	}

	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/ping", func(w http.ResponseWriter, r *http.Request) {
			response.WriteJSON(w, http.StatusOK, pingResponse{
				Message: "pong",
			})
		})

		r.Get("/panic", func(w http.ResponseWriter, r *http.Request) {
			panic("panic route triggered")
		})

		r.Get("/error", func(w http.ResponseWriter, r *http.Request) {
			response.WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "Bad request", map[string]any{
				"path": r.URL.Path,
			})
		})

		if deps.AuthHandler != nil {
			r.Mount("/auth", deps.AuthHandler)
		}

		if deps.AIKeys != nil {
			r.With(appmiddleware.RequireAuth(deps.TokenManager, deps.TokenBlacklist)).Mount("/account/ai-key", aikey.NewHandler(deps.AIKeys).Routes())
		}

		if deps.ActivityHandler != nil {
			r.Mount("/activity", deps.ActivityHandler)
		}

		if deps.ProjectHandler != nil {
			r.With(appmiddleware.RequireAuth(deps.TokenManager, deps.TokenBlacklist)).Mount("/projects", deps.ProjectHandler.Routes())
		}

		if deps.SessionHandler != nil {
			r.Mount("/sessions", deps.SessionHandler.Routes())
			r.With(appmiddleware.RequireAuth(deps.TokenManager, deps.TokenBlacklist)).Post("/sessions/{sessionId}/convert", deps.SessionHandler.Convert)
			r.With(appmiddleware.RequireAuth(deps.TokenManager, deps.TokenBlacklist)).Post("/sessions/{sessionId}/convert-to-project", deps.SessionHandler.Convert)
		}

		if deps.PDFHandler != nil {
			r.With(appmiddleware.RequireAuth(deps.TokenManager, deps.TokenBlacklist)).Post("/projects/{projectId}/generate-pdf", deps.PDFHandler.ProjectGenerate)
			r.Post("/sessions/{sessionId}/generate-pdf", deps.PDFHandler.SessionGenerate)
			r.With(appmiddleware.RequireAuth(deps.TokenManager, deps.TokenBlacklist)).Get("/projects/{projectId}/download-pdf", deps.PDFHandler.ProjectDownload)
			r.With(appmiddleware.RequireAuth(deps.TokenManager, deps.TokenBlacklist)).Delete("/projects/{projectId}/pdf", deps.PDFHandler.ProjectDeletePDF)
			r.With(appmiddleware.RequireAuth(deps.TokenManager, deps.TokenBlacklist)).Patch("/projects/{projectId}/pdf", deps.PDFHandler.ProjectRenamePDF)
			r.Get("/sessions/{sessionId}/download-pdf", deps.PDFHandler.SessionDownload)
		}

		if deps.DesignHandler != nil {
			r.Mount("/sessions/{sessionId}/design", deps.DesignHandler.SessionRoutes())
			r.With(appmiddleware.RequireAuth(deps.TokenManager, deps.TokenBlacklist)).Mount("/projects/{projectId}/design", deps.DesignHandler.ProjectRoutes())
		}
	})

	return r
}

func normalizeBasePath(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "/files/pdfs"
	}
	if !strings.HasPrefix(value, "/") {
		value = "/" + value
	}
	if len(value) > 1 {
		value = strings.TrimRight(value, "/")
	}
	return value
}
