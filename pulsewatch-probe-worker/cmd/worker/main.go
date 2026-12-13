package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	contracts "pulsewatch-contracts"
	"pulsewatch-probe-worker/internal/config"
	"pulsewatch-probe-worker/internal/probe"
	"pulsewatch-probe-worker/internal/worker"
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

	logger.Info("Starting PulseWatch Probe Worker Service...",
		"region", cfg.Region,
		"concurrency", cfg.WorkerCount,
		"prefetch", cfg.PrefetchCount,
		"allow_internal_probes", cfg.AllowInternalProbes,
	)

	rmqSession, err := contracts.DialAMQPSession(cfg.RabbitMQURL, logger)
	if err != nil {
		logger.Error("Failed to connect to RabbitMQ", "error", err)
		os.Exit(1)
	}
	defer func() { _ = rmqSession.Close() }()
	logger.Info("Connected to RabbitMQ successfully")

	metrics := contracts.NewMetrics()
	prober := probe.NewProberWithOptions(cfg.Region, cfg.AllowInternalProbes, cfg.DegradedThresholdMs)
	pool := worker.NewWorkerPool(rmqSession, prober, cfg.WorkerCount, cfg.PrefetchCount, logger, metrics)

	healthMux := http.NewServeMux()
	healthMux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		if !rmqSession.IsHealthy() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"status":"degraded","service":"pulsewatch-probe-worker"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","service":"pulsewatch-probe-worker"}`))
	})
	healthMux.Handle("/metrics", metrics.Handler())

	healthSrv := &http.Server{
		Addr:              cfg.HealthAddr,
		Handler:           healthMux,
		ReadHeaderTimeout: 3 * time.Second,
	}
	go func() {
		if err := healthSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Warn("Probe worker health server stopped", "error", err)
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	poolDone := make(chan struct{})
	go func() {
		defer close(poolDone)
		pool.Run(ctx)
	}()

	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, os.Interrupt, syscall.SIGTERM)

	sig := <-shutdown
	logger.Info("Shutdown signal received, draining active probes cleanly...", "signal", sig.String())
	cancel()

	<-poolDone

	hCtx, hCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer hCancel()
	_ = healthSrv.Shutdown(hCtx)

	logger.Info("PulseWatch Probe Worker Service shut down gracefully")
}
