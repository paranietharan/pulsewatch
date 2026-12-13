package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/joho/godotenv"
)

func main() {
	_ = godotenv.Load(".env", "../.env", "../../.env")

	dbURL, err := resolveDatabaseURL()
	if err != nil {
		log.Fatalf("Configuration error: %v", err)
	}

	migrationsDir := findMigrationsDir()
	m, err := migrate.New("file://"+migrationsDir, dbURL)
	if err != nil {
		log.Fatalf("Failed to initialize migration driver: %v", err)
	}
	defer func() {
		srcErr, dbErr := m.Close()
		if srcErr != nil {
			log.Printf("Warning closing migration source: %v", srcErr)
		}
		if dbErr != nil {
			log.Printf("Warning closing migration database connection: %v", dbErr)
		}
	}()

	command := "up"
	if len(os.Args) > 1 {
		command = os.Args[1]
	}

	if command == "seed" {
		seedCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		fmt.Println("Seeding database accounts from environment...")
		if err := seedDatabase(seedCtx, dbURL); err != nil {
			log.Fatalf("Database seed failed: %v", err)
		}
		fmt.Println("Database seeding completed successfully!")
		return
	}

	switch command {
	case "up":
		fmt.Println("Applying pending migrations...")
		if err := m.Up(); err != nil {
			if errors.Is(err, migrate.ErrNoChange) {
				fmt.Println("Database is already up to date. No pending migrations.")
				return
			}
			log.Fatalf("Migration UP failed: %v", err)
		}
		fmt.Println("All migrations applied successfully!")

	case "down":
		steps := 1
		if len(os.Args) > 2 {
			if s, err := strconv.Atoi(os.Args[2]); err == nil && s > 0 {
				steps = s
			}
		}
		fmt.Printf("Rolling back %d migration(s)...\n", steps)
		if err := m.Steps(-steps); err != nil {
			if errors.Is(err, migrate.ErrNoChange) {
				fmt.Println("No migrations to rollback.")
				return
			}
			log.Fatalf("Migration DOWN failed: %v", err)
		}
		fmt.Printf("Rolled back %d migration(s) successfully!\n", steps)

	case "status", "version":
		version, dirty, err := m.Version()
		if err != nil {
			if errors.Is(err, migrate.ErrNilVersion) {
				fmt.Println("Status: No migrations applied yet (version 0).")
				return
			}
			log.Fatalf("Failed to query status: %v", err)
		}
		fmt.Printf("Status: Active migration version: %d | Dirty state: %t\n", version, dirty)

	case "force":
		if len(os.Args) < 3 {
			log.Fatal("Usage: go run main.go force <version_number>")
		}
		targetVersion, err := strconv.Atoi(os.Args[2])
		if err != nil {
			log.Fatalf("Invalid version number: %s", os.Args[2])
		}
		if err := m.Force(targetVersion); err != nil {
			log.Fatalf("Force failed: %v", err)
		}
		fmt.Printf("Forced migration version to %d.\n", targetVersion)

	default:
		fmt.Printf("Unknown command: %s\nAvailable commands: up, down [steps], status, force <version>, seed\n", command)
		os.Exit(1)
	}
}

func resolveDatabaseURL() (string, error) {
	if dbURL := os.Getenv("DATABASE_URL"); dbURL != "" {
		return dbURL, nil
	}
	user := os.Getenv("POSTGRES_USER")
	pass := os.Getenv("POSTGRES_PASSWORD")
	dbName := os.Getenv("POSTGRES_DB")
	if user == "" || pass == "" || dbName == "" {
		return "", errors.New("DATABASE_URL (or POSTGRES_USER, POSTGRES_PASSWORD, and POSTGRES_DB) must be set")
	}
	host := getEnv("POSTGRES_HOST", "localhost")
	port := getEnv("POSTGRES_PORT", "5432")
	sslMode := getEnv("POSTGRES_SSLMODE", "disable")
	return fmt.Sprintf("postgres://%s:%s@%s:%s/%s?sslmode=%s", user, pass, host, port, dbName, sslMode), nil
}

func getEnv(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

func findMigrationsDir() string {
	candidates := []string{
		"migrations",
		"pulse-watch-db/migrations",
		"../migrations",
	}
	for _, c := range candidates {
		if stat, err := os.Stat(c); err == nil && stat.IsDir() {
			if abs, err := filepath.Abs(c); err == nil {
				return abs
			}
		}
	}
	abs, err := filepath.Abs("migrations")
	if err != nil {
		return "migrations"
	}
	return abs
}
