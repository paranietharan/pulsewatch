package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	contracts "pulsewatch-contracts"
	"pulsewatch-scheduler/internal/config"
	"pulsewatch-scheduler/internal/scheduler"

	"github.com/jackc/pgx/v5/pgxpool"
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

	logger.Info("Starting PulseWatch Scheduler Service...")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	pgConfig, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		logger.Error("Failed to parse database URL", "error", err)
		os.Exit(1)
	}
	pgConfig.MaxConns = 15
	pgConfig.MinConns = 2
	pgConfig.MaxConnLifetime = 30 * time.Minute

	dbPool, err := pgxpool.NewWithConfig(ctx, pgConfig)
	if err != nil {
		logger.Error("Failed to connect to PostgreSQL", "error", err)
		os.Exit(1)
	}
	defer dbPool.Close()

	if err := dbPool.Ping(ctx); err != nil {
		logger.Error("Failed to ping PostgreSQL", "error", err)
		os.Exit(1)
	}
	logger.Info("Connected to PostgreSQL successfully")

	rmqSession, err := contracts.DialAMQPSession(cfg.RabbitMQURL, logger)
	if err != nil {
		logger.Error("Failed to connect to RabbitMQ", "error", err)
		os.Exit(1)
	}
	defer func() { _ = rmqSession.Close() }()
	logger.Info("Connected to RabbitMQ successfully")

	metrics := contracts.NewMetrics()
	sched, err := scheduler.New(dbPool, rmqSession, cfg.PollInterval, cfg.BatchSize, logger, metrics)
	if err != nil {
		logger.Error("Failed to initialize scheduler", "error", err)
		os.Exit(1)
	}

	healthMux := http.NewServeMux()
	healthMux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		pCtx, pCancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer pCancel()
		if err := dbPool.Ping(pCtx); err != nil || !rmqSession.IsHealthy() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":"degraded","service":"pulsewatch-scheduler"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","service":"pulsewatch-scheduler"}`))
	})
	healthMux.Handle("/metrics", metrics.Handler())

	healthSrv := &http.Server{
		Addr:              cfg.HealthAddr,
		Handler:           healthMux,
		ReadHeaderTimeout: 3 * time.Second,
	}
	go func() {
		if err := healthSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Warn("Scheduler health server stopped", "error", err)
		}
	}()

	schedCtx, schedCancel := context.WithCancel(context.Background())
	defer schedCancel()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		sched.Start(schedCtx)
	}()

	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, os.Interrupt, syscall.SIGTERM)

	sig := <-shutdown
	logger.Info("Shutdown signal received, stopping scheduler...", "signal", sig.String())

	schedCancel()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		logger.Info("Scheduler sweep drained cleanly")
	case <-time.After(10 * time.Second):
		logger.Warn("Timed out waiting for scheduler sweep to finish")
	}

	hCtx, hCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer hCancel()
	_ = healthSrv.Shutdown(hCtx)

	logger.Info("PulseWatch Scheduler Service shut down gracefully")
}
