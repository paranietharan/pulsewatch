package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"pulsewatch-api/internal/config"
	"pulsewatch-api/internal/database"
	"pulsewatch-api/internal/handler"
	"pulsewatch-api/internal/middleware"
	"pulsewatch-api/internal/outbox"
	"pulsewatch-api/internal/processor"
	"pulsewatch-api/internal/rabbitmq"
	"pulsewatch-api/internal/repository"
	"pulsewatch-api/internal/service"
	contracts "pulsewatch-contracts"

	"github.com/go-chi/chi/v5"
)

func main() {
	logger, logLevel := contracts.NewLogger("info")
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		logger.Error("Failed to load configuration", "error", err)
		os.Exit(1)
	}
	contracts.SetLogLevel(logLevel, cfg.LogLevel)

	logger.Info("Starting PulseWatch API Service...", "environment", cfg.Environment)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	db, err := database.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("Failed to connect to database", "error", err)
		os.Exit(1)
	}
	defer db.Close()
	logger.Info("Connected to PostgreSQL successfully")

	rmqClient, err := rabbitmq.Connect(cfg.RabbitMQURL, logger)
	if err != nil {
		logger.Error("Failed to connect to RabbitMQ", "error", err)
		os.Exit(1)
	}
	defer func() { _ = rmqClient.Close() }()
	logger.Info("Connected to RabbitMQ with publisher confirms and DLQ topology enabled")

	metrics := contracts.NewMetrics()
	urlGuard := contracts.NewURLGuard(cfg.AllowInternalProbes, 10)

	userRepo := repository.NewUserRepository(db.Pool)
	tokenRepo := repository.NewTokenRepository(db.Pool)
	outboxRepo := repository.NewOutboxRepository(db.Pool)
	monitorRepo := repository.NewMonitorRepository(db.Pool)

	pwdService := service.NewPasswordService()
	tokenService := service.NewTokenService(cfg.JWTSecret, cfg.JWTAccessExpiry)
	authService := service.NewAuthService(
		cfg,
		db,
		userRepo,
		tokenRepo,
		outboxRepo,
		tokenService,
		pwdService,
	)

	workerCtx, workerCancel := context.WithCancel(context.Background())
	defer workerCancel()

	var bgWG sync.WaitGroup

	// 1. Transactional Outbox Dispatcher
	dispatcher := outbox.NewDispatcher(outboxRepo, rmqClient, logger, metrics)
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		dispatcher.Start(workerCtx)
	}()

	// 2. Check-Result and Delivery-Outcome Processor
	resultProcessor := processor.NewResultProcessor(db.Pool, rmqClient, logger, metrics)
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		if err := resultProcessor.Start(workerCtx); err != nil {
			logger.Error("Result processor stopped", "error", err)
		}
	}()

	// 3. Periodic Data Retention Cleanup Worker
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		runRetentionWorker(workerCtx, outboxRepo, cfg.HeartbeatRetentionDays, logger)
	}()

	authHandler := handler.NewAuthHandler(authService, cfg, logger)
	monitorHandler := handler.NewMonitorHandler(monitorRepo, logger, urlGuard)
	strictRateLimiter := middleware.NewRateLimiter(0.2, 5)
	defer strictRateLimiter.Stop()

	r := chi.NewRouter()

	r.Use(middleware.SetupClientIP(cfg))
	r.Use(middleware.Recoverer(logger))
	r.Use(middleware.RequestLogger(logger, metrics))
	r.Use(middleware.CORS(cfg.FrontendURL))
	r.Use(middleware.MaxBodySize(1 << 20)) // 1 MiB global payload limit

	// Liveness Probe
	r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		handler.JSON(w, http.StatusOK, map[string]string{
			"status":  "ok",
			"service": "pulsewatch-api",
		})
	})

	// Deep Readiness Probe (verifies PostgreSQL and RabbitMQ connectivity)
	r.Get("/readyz", func(w http.ResponseWriter, req *http.Request) {
		pingCtx, pingCancel := context.WithTimeout(req.Context(), 2*time.Second)
		defer pingCancel()

		dbErr := db.Pool.Ping(pingCtx)
		rmqOK := rmqClient.IsHealthy()
		if dbErr != nil || !rmqOK {
			statusMap := map[string]string{
				"status":   "degraded",
				"service":  "pulsewatch-api",
				"postgres": "ok",
				"rabbitmq": "ok",
			}
			if dbErr != nil {
				statusMap["postgres"] = "unreachable"
			}
			if !rmqOK {
				statusMap["rabbitmq"] = "disconnected"
			}
			handler.JSON(w, http.StatusServiceUnavailable, statusMap)
			return
		}
		handler.JSON(w, http.StatusOK, map[string]string{
			"status":   "ready",
			"service":  "pulsewatch-api",
			"postgres": "ok",
			"rabbitmq": "ok",
		})
	})

	// Prometheus Text Metrics Endpoint
	r.Get("/metrics", metrics.Handler())

	r.Route("/api/v1", func(r chi.Router) {
		r.Route("/auth", func(r chi.Router) {
			r.Use(middleware.MaxBodySize(64 << 10)) // 64 KiB strict limit on auth routes

			r.With(strictRateLimiter.Middleware()).Post("/signup", authHandler.Signup)
			r.With(strictRateLimiter.Middleware()).Post("/login", authHandler.Login)
			r.With(strictRateLimiter.Middleware()).Post("/forgot-password", authHandler.ForgotPassword)
			r.With(strictRateLimiter.Middleware()).Post("/reset-password", authHandler.ResetPassword)
			r.With(strictRateLimiter.Middleware()).Post("/resend-verification", authHandler.ResendVerification)
			r.With(strictRateLimiter.Middleware()).Post("/refresh", authHandler.Refresh)
			r.With(strictRateLimiter.Middleware()).Post("/verify-email", authHandler.VerifyEmail)

			r.Post("/logout", authHandler.Logout)

			r.Group(func(r chi.Router) {
				r.Use(middleware.AuthMiddleware(tokenService))
				r.Get("/me", authHandler.Me)
			})
		})

		r.Group(func(r chi.Router) {
			r.Use(middleware.AuthMiddleware(tokenService))

			r.Post("/monitors", monitorHandler.CreateMonitor)
			r.Get("/monitors", monitorHandler.ListMonitors)
			r.Get("/monitors/{monitorID}", monitorHandler.GetMonitor)
			r.Patch("/monitors/{monitorID}", monitorHandler.UpdateMonitor)
			r.Delete("/monitors/{monitorID}", monitorHandler.DeleteMonitor)
			r.Post("/monitors/{monitorID}/enable", monitorHandler.EnableMonitor)
			r.Post("/monitors/{monitorID}/disable", monitorHandler.DisableMonitor)
			r.Get("/monitors/{monitorID}/results", monitorHandler.GetResults)
			r.Get("/monitors/{monitorID}/incidents", monitorHandler.GetIncidents)
			r.Post("/monitors/{monitorID}/incidents/{incidentID}/acknowledge", monitorHandler.AcknowledgeIncident)

			r.Get("/dashboard/summary", monitorHandler.GetDashboardSummary)

			r.Get("/alert-channels", monitorHandler.ListAlertChannels)
			r.Post("/alert-channels", monitorHandler.CreateAlertChannel)
			r.Patch("/alert-channels/{channelID}", monitorHandler.UpdateAlertChannel)
			r.Delete("/alert-channels/{channelID}", monitorHandler.DeleteAlertChannel)
		})
	})

	serverAddr := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	server := &http.Server{
		Addr:              serverAddr,
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serverErrors := make(chan error, 1)
	go func() {
		logger.Info("HTTP Server listening", "addr", serverAddr)
		serverErrors <- server.ListenAndServe()
	}()

	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			logger.Error("HTTP Server failed", "error", err)
			workerCancel()
			bgWG.Wait()
			os.Exit(1)
		}
	case sig := <-shutdown:
		logger.Info("Shutdown signal received, draining HTTP and background workers...", "signal", sig.String())

		shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelShutdown()

		if err := server.Shutdown(shutdownCtx); err != nil {
			logger.Error("Could not stop HTTP server gracefully", "error", err)
			_ = server.Close()
		}

		workerCancel()
		workersDone := make(chan struct{})
		go func() {
			bgWG.Wait()
			close(workersDone)
		}()

		select {
		case <-workersDone:
			logger.Info("All background consumers and outbox workers drained cleanly")
		case <-time.After(10 * time.Second):
			logger.Warn("Timed out waiting for background workers to drain")
		}

		logger.Info("PulseWatch API Service shut down gracefully")
	}
}

func runRetentionWorker(ctx context.Context, outboxRepo *repository.OutboxRepository, heartbeatDays int, logger *slog.Logger) {
	prune := func() {
		pCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := outboxRepo.PruneExpiredData(pCtx, heartbeatDays); err != nil && ctx.Err() == nil {
			logger.Warn("Periodic data retention prune encountered error", "error", err)
		}
	}

	prune()
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			prune()
		}
	}
}
