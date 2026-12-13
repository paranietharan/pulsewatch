package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	DatabaseURL  string
	RabbitMQURL  string
	PollInterval time.Duration
	BatchSize    int
	LogLevel     string
	HealthAddr   string
}

func Load() (*Config, error) {
	_ = godotenv.Load(".env", "../.env", "../../.env")

	dbURL, err := resolveDatabaseURL()
	if err != nil {
		return nil, err
	}

	rmqURL := strings.TrimSpace(os.Getenv("RABBITMQ_URL"))
	if rmqURL == "" {
		return nil, errors.New("RABBITMQ_URL environment variable is required")
	}

	pollSeconds, err := strconv.Atoi(getEnv("SCHEDULER_POLL_INTERVAL_SEC", "5"))
	if err != nil || pollSeconds < 1 {
		pollSeconds = 5
	}

	batchSize, err := strconv.Atoi(getEnv("SCHEDULER_BATCH_SIZE", "50"))
	if err != nil || batchSize < 1 {
		batchSize = 50
	}

	return &Config{
		DatabaseURL:  dbURL,
		RabbitMQURL:  rmqURL,
		PollInterval: time.Duration(pollSeconds) * time.Second,
		BatchSize:    batchSize,
		LogLevel:     getEnv("LOG_LEVEL", "info"),
		HealthAddr:   getEnv("SCHEDULER_HEALTH_ADDR", ":8081"),
	}, nil
}

func resolveDatabaseURL() (string, error) {
	if dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL")); dbURL != "" {
		return dbURL, nil
	}
	user := strings.TrimSpace(os.Getenv("POSTGRES_USER"))
	pass := os.Getenv("POSTGRES_PASSWORD")
	dbName := strings.TrimSpace(os.Getenv("POSTGRES_DB"))
	if user == "" || pass == "" || dbName == "" {
		return "", errors.New("DATABASE_URL (or POSTGRES_USER, POSTGRES_PASSWORD, and POSTGRES_DB) is required")
	}
	return fmt.Sprintf("postgres://%s:%s@%s:%s/%s?sslmode=%s",
		user,
		pass,
		getEnv("POSTGRES_HOST", "localhost"),
		getEnv("POSTGRES_PORT", "5432"),
		dbName,
		getEnv("POSTGRES_SSLMODE", "disable"),
	), nil
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}
