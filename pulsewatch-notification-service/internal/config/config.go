package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	DatabaseURL        string
	RabbitMQURL        string
	FrontendURL        string
	SMTPHost           string
	SMTPPort           int
	SMTPUser           string
	SMTPPassword       string
	SMTPFrom           string
	AllowInternalHooks bool
	LogLevel           string
	HealthAddr         string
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

	smtpPort, err := strconv.Atoi(getEnv("SMTP_PORT", "1025"))
	if err != nil || smtpPort < 1 || smtpPort > 65535 {
		smtpPort = 1025
	}

	return &Config{
		DatabaseURL:        dbURL,
		RabbitMQURL:        rmqURL,
		FrontendURL:        getEnv("FRONTEND_URL", "http://localhost:3000"),
		SMTPHost:           getEnv("SMTP_HOST", "localhost"),
		SMTPPort:           smtpPort,
		SMTPUser:           os.Getenv("SMTP_USER"),
		SMTPPassword:       os.Getenv("SMTP_PASSWORD"),
		SMTPFrom:           getEnv("SMTP_FROM", "PulseWatch <alerts@pulsewatch.dev>"),
		AllowInternalHooks: strings.EqualFold(getEnv("ALLOW_INTERNAL_PROBES", "false"), "true"),
		LogLevel:           getEnv("LOG_LEVEL", "info"),
		HealthAddr:         getEnv("NOTIFIER_HEALTH_ADDR", ":8083"),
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
