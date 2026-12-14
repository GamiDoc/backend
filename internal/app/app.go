package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gamidoc/backend/config"
	"github.com/gamidoc/backend/internal/activity"
	"github.com/gamidoc/backend/internal/aikey"
	"github.com/gamidoc/backend/internal/auth"
	"github.com/gamidoc/backend/internal/bootstrap"
	"github.com/gamidoc/backend/internal/design"
	apphttp "github.com/gamidoc/backend/internal/http"
	"github.com/gamidoc/backend/internal/migrate"
	"github.com/gamidoc/backend/internal/pdf"
	"github.com/gamidoc/backend/internal/project"
	"github.com/gamidoc/backend/internal/recommendation"
	"github.com/gamidoc/backend/internal/session"
	"github.com/gamidoc/backend/internal/storage/postgres"
	rediscache "github.com/gamidoc/backend/internal/storage/redis"
	"github.com/gamidoc/backend/internal/token"
	"github.com/gamidoc/backend/internal/wizard"
)

type App struct {
	config config.Config
	logger *slog.Logger
	router http.Handler
	pg     *postgres.DB
	redis  *rediscache.Client
}

func New(cfg config.Config) (*App, error) {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	pg, err := postgres.New(cfg.PostgresDSN())
	if err != nil {
		return nil, err
	}

	redisClient := rediscache.New(cfg.RedisAddr(), cfg.RedisPassword, cfg.RedisTLS)

	startupCtx, cancel := context.WithTimeout(context.Background(), cfg.HTTPReadTimeout)
	defer cancel()

	if err := pg.Ready(startupCtx); err != nil {
		_ = pg.Close()
		return nil, fmt.Errorf("postgres startup check failed: %w", err)
	}

	migrator := migrate.NewMigrator(pg, cfg.MigrationsDir)
	if _, err := migrator.Up(startupCtx); err != nil {
		_ = pg.Close()
		_ = redisClient.Close()
		return nil, fmt.Errorf("postgres migration failed: %w", err)
	}

	if err := redisClient.Ready(startupCtx); err != nil {
		_ = pg.Close()
		_ = redisClient.Close()
		return nil, fmt.Errorf("redis startup check failed: %w", err)
	}

	tokenManager := token.NewManager(cfg.JWTSecret, cfg.JWTExpiresIn)
	refreshStore := token.NewRefreshStore(redisClient.Raw(), cfg.RefreshTokenTTL)
	tokenBlacklist := token.NewBlacklist(redisClient.Raw())

	wizardService := wizard.NewService()

	rules, err := recommendation.LoadRulesFromFile(cfg.RecommendationRulesPath)
	if err != nil {
		_ = pg.Close()
		_ = redisClient.Close()
		return nil, err
	}
	recommendationEngine := recommendation.NewEngine(rules)
	recommendationService := recommendation.NewService(recommendationEngine)

	secureCookie := strings.EqualFold(strings.TrimSpace(cfg.AppEnv), "production")

	userRepository := postgres.NewUserRepository(pg)
	authService := auth.NewService(userRepository, tokenManager, refreshStore, tokenBlacklist).
		WithGoogle(auth.NewGoogleVerifier(cfg.GoogleClientID))
	authHandler := auth.NewHandler(authService, tokenManager, tokenBlacklist, cfg.RefreshTokenTTL, secureCookie)

	projectRepository := postgres.NewProjectRepository(pg)
	activityRepository := postgres.NewActivityRepository(pg)
	activityService := activity.NewService(activityRepository)
	activityHandler := activity.NewHandler(activityService, tokenManager, tokenBlacklist)
	sessionRepository := rediscache.NewSessionRepository(redisClient, cfg.SessionTTL)

	projectService := project.NewService(projectRepository, sessionRepository, wizardService, recommendationService)
	projectHandler := project.NewHandler(projectService)

	sessionService := session.NewService(sessionRepository, cfg.SessionTTL, wizardService, recommendationService)
	sessionHandler := session.NewHandler(sessionService, projectService)

	store, err := bootstrap.NewObjectStore(cfg)
	if err != nil {
		_ = pg.Close()
		_ = redisClient.Close()
		return nil, err
	}
	projectService.WithPDFCleaner(store)
	// Keeps a free Supabase project active: GET /health/storage (called every day by an
	// external scheduler) and one touch at startup, since the first call after Render's
	// idle sleep may time out before the backend answers.
	storageKeepAlive := apphttp.NewStorageKeepAlive(store)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if _, err := storageKeepAlive.Touch(ctx); err != nil {
			logger.Warn("storage keep-alive at startup failed", "error", err)
		}
	}()
	authService.WithFileCleanup(userRepository, store)

	m, err := bootstrap.NewMailer(cfg)
	if err != nil {
		_ = pg.Close()
		_ = redisClient.Close()
		return nil, err
	}
	// Email verification and password reset (links to the web app). They need a real mail
	// provider: without one, production keeps working without verification, while in
	// development the links are written to the log.
	if cfg.MailerProviderNormalized() != "noop" || cfg.AppEnv == "development" {
		authService.WithEmail(m, token.NewOneTimeStore(redisClient.Raw()), cfg.MailerFromEmail, cfg.MailerFromName, cfg.PublicFrontendURL())
	} else {
		logger.Warn("email verification and password reset are off: set MAILER_PROVIDER (e.g. brevo)")
	}

	pdfBuilder := pdf.NewBuilder()
	pdfGenerator := pdf.NewFPDFGenerator()
	pdfService := pdf.NewService(
		pdfBuilder,
		pdfGenerator,
		store,
		m,
		cfg.MailerFromEmail,
		cfg.MailerFromName,
		projectRepository,
		sessionRepository,
		projectService,
		sessionService,
	)
	if strings.TrimSpace(cfg.PDFHTMLRendererURL) != "" {
		pdfService.WithHTMLRenderer(pdf.NewGotenbergHTMLRenderer(cfg.PDFHTMLRendererURL, cfg.PDFHTMLRendererTimeout))
	}
	pdfHandler := pdf.NewHandler(pdfService)

	assistant, err := bootstrap.NewAssistant(cfg)
	if err != nil {
		_ = pg.Close()
		_ = redisClient.Close()
		return nil, err
	}

	// Users' own OpenRouter keys, stored encrypted; without the secret they are disabled.
	keyCipher, err := aikey.NewCipher(cfg.AIKeyEncryptionSecret)
	if err != nil {
		if !errors.Is(err, aikey.ErrNoSecret) {
			_ = pg.Close()
			_ = redisClient.Close()
			return nil, err
		}
		keyCipher = nil
		logger.Warn("users cannot add their own AI key: set AI_KEY_ENCRYPTION_SECRET")
	}
	userModels := cfg.AIUserModels
	if len(userModels) == 0 && strings.TrimSpace(cfg.AIModel) != "" {
		userModels = []string{cfg.AIModel}
	}
	if cfg.AIProviderNormalized() == "noop" || !strings.Contains(strings.ToLower(cfg.AIBaseURL), "openrouter") {
		userModels = nil // only OpenRouter keys are supported
	}
	aiKeys := aikey.NewService(postgres.NewAIKeyRepository(pg), keyCipher, aikey.NewOpenRouterVerifier(cfg.AIBaseURL), userModels).WithSharedKey(cfg.AIAPIKey)

	// Final documents are HTML printed by Chromium: Gotenberg when configured, else a
	// local Chrome/Edge; without either, a plain PDF.
	var documentRenderer design.HTMLRenderer
	if strings.TrimSpace(cfg.PDFHTMLRendererURL) != "" {
		documentRenderer = pdf.NewGotenbergHTMLRenderer(cfg.PDFHTMLRendererURL, cfg.PDFHTMLRendererTimeout)
	} else if !strings.EqualFold(strings.TrimSpace(cfg.PDFChromePath), "none") {
		if chrome, ok := pdf.FindChrome(cfg.PDFChromePath); ok {
			documentRenderer = pdf.NewChromeHTMLRenderer(chrome, 2*time.Minute)
			logger.Info("design documents printed with a local browser", "path", chrome)
		}
	}

	designReports := design.NewReportService(
		assistant,
		documentRenderer,
		store,
		postgres.NewDesignReportRepository(pg),
	)
	designHandler := design.NewHandler(
		design.NewService(),
		assistant,
		designReports,
		sessionRepository,
		rediscache.NewDesignRepository(redisClient, cfg.SessionTTL),
		projectRepository,
		postgres.NewDesignStateRepository(pg),
	).WithLogger(logger).WithPrefillTimeout(cfg.AIPrefillTimeout).WithPrefillMode(cfg.AIPrefillMode).
		WithEvaluationStore(projectRepository, recommendationService)

	application := &App{
		config: cfg,
		logger: logger,
		pg:     pg,
		redis:  redisClient,
	}

	application.router = apphttp.NewRouter(apphttp.Dependencies{
		Logger:             application.logger,
		ActivityRecorder:   activityService,
		Postgres:           application.pg,
		Redis:              application.redis,
		TokenManager:       tokenManager,
		TokenBlacklist:     tokenBlacklist,
		ActivityHandler:    activityHandler.Routes(),
		AuthHandler:        authHandler.Routes(),
		ProjectHandler:     projectHandler,
		SessionHandler:     sessionHandler,
		DesignHandler:      designHandler,
		PDFHandler:         pdfHandler,
		PDFBaseURL:         cfg.ObjectStoragePublicBaseURL,
		MaxBodyBytes:       cfg.HTTPMaxBodyBytes,
		CORSAllowedOrigins: cfg.CORSAllowedOrigins,
		StorageKeepAlive:   storageKeepAlive,
		AIKeys:             aiKeys,
	})

	summary := cfg.SafeSummary()
	application.logger.Info(
		"app_config",
		"app_env", summary["app_env"],
		"http_addr", summary["http_addr"],
		"http_max_body_bytes", summary["http_max_body_bytes"],
		"cors_allowed_origins", summary["cors_allowed_origins"],
		"migrations_dir", summary["migrations_dir"],
		"object_storage_provider", summary["object_storage_provider"],
		"mailer_provider", summary["mailer_provider"],
		"pdf_html_renderer", summary["pdf_html_renderer"],
		"ai_provider", summary["ai_provider"],
		"recommendation_rules", summary["recommendation_rules"],
	)

	return application, nil
}

func (a *App) Router() http.Handler {
	return a.router
}

func (a *App) Logger() *slog.Logger {
	return a.logger
}

func (a *App) Close() error {
	if err := a.pg.Close(); err != nil {
		return err
	}

	if err := a.redis.Close(); err != nil {
		return err
	}

	return nil
}
