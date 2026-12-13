package config

import (
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	RabbitMQURL         string
	WorkerCount         int
	PrefetchCount       int
	Region              string
	LogLevel            string
	AllowInternalProbes bool
	DegradedThresholdMs int
	HealthAddr          string
}

func Load() (*Config, error) {
	_ = godotenv.Load(".env", "../.env", "../../.env")

	rmqURL := strings.TrimSpace(os.Getenv("RABBITMQ_URL"))
	if rmqURL == "" {
		return nil, errors.New("RABBITMQ_URL environment variable is required")
	}

	workerCount, err := strconv.Atoi(getEnv("PROBE_WORKER_CONCURRENCY", "20"))
	if err != nil || workerCount < 1 {
		workerCount = 20
	}

	prefetchCount, err := strconv.Atoi(getEnv("PROBE_WORKER_PREFETCH", "20"))
	if err != nil || prefetchCount < 1 {
		prefetchCount = 20
	}

	degradedThresholdMs, err := strconv.Atoi(getEnv("DEGRADED_THRESHOLD_MS", "2500"))
	if err != nil || degradedThresholdMs < 100 {
		degradedThresholdMs = 2500
	}

	return &Config{
		RabbitMQURL:         rmqURL,
		WorkerCount:         workerCount,
		PrefetchCount:       prefetchCount,
		Region:              getEnv("PROBE_REGION", "default"),
		LogLevel:            getEnv("LOG_LEVEL", "info"),
		AllowInternalProbes: strings.EqualFold(getEnv("ALLOW_INTERNAL_PROBES", "false"), "true"),
		DegradedThresholdMs: degradedThresholdMs,
		HealthAddr:          getEnv("PROBE_HEALTH_ADDR", ":8082"),
	}, nil
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}
