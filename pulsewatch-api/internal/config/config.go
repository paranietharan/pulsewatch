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

// Config holds all configuration parameters for the pulsewatch-api service.
type Config struct {
	Port                   int
	Host                   string
	DatabaseURL            string
	RabbitMQURL            string
	JWTSecret              string
	JWTAccessExpiry        time.Duration
	RefreshTokenExpiry     time.Duration
	VerifyTokenExpiry      time.Duration
	ResetTokenExpiry       time.Duration
	Environment            string
	LogLevel               string
	FrontendURL            string
	AllowInternalProbes    bool
	HeartbeatRetentionDays int
	ClientIPStrategy       string   // "remote_addr", "cloudflare", "header", "xff", "proxy_hops"
	ClientIPHeader         string   // Header name when strategy is "header" or "cloudflare"
	ClientIPTrustedCIDRs   []string // Trusted CIDR ranges for "xff" strategy
	ClientIPTrustedProxies int      // Number of trusted proxy hops for "proxy_hops" strategy
}

// Load loads configuration from .env files and active environment variables, failing fast on missing secrets.
func Load() (*Config, error) {
	_ = godotenv.Load(".env", "../.env", "../../.env")

	port, err := strconv.Atoi(getEnv("API_PORT", "8080"))
	if err != nil || port < 1 || port > 65535 {
		port = 8080
	}

	jwtSecret := strings.TrimSpace(os.Getenv("JWT_SECRET"))
	if jwtSecret == "" {
		return nil, errors.New("JWT_SECRET environment variable is required")
	}
	if len(jwtSecret) < 16 {
		return nil, errors.New("JWT_SECRET must be at least 16 characters long for security")
	}

	databaseURL, err := resolveDatabaseURL()
	if err != nil {
		return nil, err
	}

	rabbitmqURL := strings.TrimSpace(os.Getenv("RABBITMQ_URL"))
	if rabbitmqURL == "" {
		return nil, errors.New("RABBITMQ_URL environment variable is required")
	}

	clientIPStrategy := getEnv("CLIENT_IP_STRATEGY", "remote_addr")
	clientIPHeader := getEnv("CLIENT_IP_HEADER", "")
	if clientIPStrategy == "cloudflare" && clientIPHeader == "" {
		clientIPHeader = "CF-Connecting-IP"
	}

	var trustedCIDRs []string
	if cidrsStr := getEnv("CLIENT_IP_TRUSTED_CIDRS", ""); cidrsStr != "" {
		for _, c := range strings.Split(cidrsStr, ",") {
			trimmed := strings.TrimSpace(c)
			if trimmed != "" {
				trustedCIDRs = append(trustedCIDRs, trimmed)
			}
		}
	}

	trustedProxies, err := strconv.Atoi(getEnv("CLIENT_IP_TRUSTED_PROXIES", "1"))
	if err != nil || trustedProxies < 1 {
		trustedProxies = 1
	}

	retentionDays, err := strconv.Atoi(getEnv("HEARTBEAT_RETENTION_DAYS", "30"))
	if err != nil || retentionDays < 1 {
		retentionDays = 30
	}

	return &Config{
		Port:                   port,
		Host:                   getEnv("API_HOST", "0.0.0.0"),
		DatabaseURL:            databaseURL,
		RabbitMQURL:            rabbitmqURL,
		JWTSecret:              jwtSecret,
		JWTAccessExpiry:        15 * time.Minute,
		RefreshTokenExpiry:     7 * 24 * time.Hour,
		VerifyTokenExpiry:      24 * time.Hour,
		ResetTokenExpiry:       1 * time.Hour,
		Environment:            getEnv("ENVIRONMENT", "development"),
		LogLevel:               getEnv("LOG_LEVEL", "info"),
		FrontendURL:            getEnv("FRONTEND_URL", "http://localhost:3000"),
		AllowInternalProbes:    strings.EqualFold(getEnv("ALLOW_INTERNAL_PROBES", "false"), "true"),
		HeartbeatRetentionDays: retentionDays,
		ClientIPStrategy:       clientIPStrategy,
		ClientIPHeader:         clientIPHeader,
		ClientIPTrustedCIDRs:   trustedCIDRs,
		ClientIPTrustedProxies: trustedProxies,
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
