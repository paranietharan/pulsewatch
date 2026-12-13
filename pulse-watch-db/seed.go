package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"os"
	"strings"
	"time"

	_ "github.com/lib/pq"
	"golang.org/x/crypto/bcrypt"
)

const seedBcryptCost = 12

type seedAccount struct {
	label     string
	role      string
	firstName string
	lastName  string
	email     string
	password  string
}

func loadSeedAccountsFromEnv() ([]seedAccount, error) {
	admin, err := readSeedAccount("SEED_ADMIN", "ADMIN")
	if err != nil {
		return nil, err
	}
	user, err := readSeedAccount("SEED_USER", "USER")
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(admin.email, user.email) {
		return nil, errors.New("SEED_ADMIN_EMAIL and SEED_USER_EMAIL must be distinct email addresses")
	}
	return []seedAccount{admin, user}, nil
}

func readSeedAccount(prefix, role string) (seedAccount, error) {
	firstName := strings.TrimSpace(os.Getenv(prefix + "_FIRST_NAME"))
	lastName := strings.TrimSpace(os.Getenv(prefix + "_LAST_NAME"))
	rawEmail := strings.TrimSpace(strings.ToLower(os.Getenv(prefix + "_EMAIL")))
	password := os.Getenv(prefix + "_PASSWORD")

	if firstName == "" {
		return seedAccount{}, fmt.Errorf("%s_FIRST_NAME must be set in environment/.env", prefix)
	}
	if len(firstName) > 100 || len(lastName) > 100 {
		return seedAccount{}, fmt.Errorf("%s_FIRST_NAME and %s_LAST_NAME must not exceed 100 characters", prefix, prefix)
	}
	if rawEmail == "" {
		return seedAccount{}, fmt.Errorf("%s_EMAIL must be set in environment/.env", prefix)
	}
	parsed, err := mail.ParseAddress(rawEmail)
	if err != nil || !strings.EqualFold(parsed.Address, rawEmail) || len(rawEmail) > 255 {
		return seedAccount{}, fmt.Errorf("%s_EMAIL (%q) is not a valid email address", prefix, rawEmail)
	}
	if len(password) < 8 {
		return seedAccount{}, fmt.Errorf("%s_PASSWORD must be at least 8 characters long", prefix)
	}
	if len(password) > 72 {
		return seedAccount{}, fmt.Errorf("%s_PASSWORD must not exceed 72 bytes (bcrypt limit)", prefix)
	}

	return seedAccount{
		label:     prefix,
		role:      role,
		firstName: firstName,
		lastName:  lastName,
		email:     rawEmail,
		password:  password,
	}, nil
}

func seedDatabase(ctx context.Context, dbURL string) error {
	accounts, err := loadSeedAccountsFromEnv()
	if err != nil {
		return fmt.Errorf("failed to load seed configuration: %w", err)
	}

	db, err := sql.Open("postgres", dbURL)
	if err != nil {
		return fmt.Errorf("failed to open database connection: %w", err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			fmt.Fprintf(os.Stderr, "warning: failed to close seed db connection: %v\n", closeErr)
		}
	}()

	db.SetMaxOpenConns(5)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(5 * time.Minute)

	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("failed to ping PostgreSQL: %w", err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin seed transaction: %w", err)
	}
	defer func() {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			fmt.Fprintf(os.Stderr, "warning: seed transaction rollback error: %v\n", rbErr)
		}
	}()

	upsertSQL := `
		INSERT INTO users (first_name, last_name, email, password_hash, role, is_active, is_verified)
		VALUES ($1, $2, $3, $4, $5::user_role, TRUE, TRUE)
		ON CONFLICT ((LOWER(email))) DO UPDATE
		SET first_name    = EXCLUDED.first_name,
		    last_name     = EXCLUDED.last_name,
		    email         = EXCLUDED.email,
		    password_hash = EXCLUDED.password_hash,
		    role          = EXCLUDED.role,
		    is_active     = TRUE,
		    is_verified   = TRUE,
		    updated_at    = CURRENT_TIMESTAMP
		RETURNING id;
	`

	for _, acc := range accounts {
		hashedBytes, err := bcrypt.GenerateFromPassword([]byte(acc.password), seedBcryptCost)
		if err != nil {
			return fmt.Errorf("failed to hash password for %s: %w", acc.label, err)
		}

		var userID string
		if err := tx.QueryRowContext(
			ctx,
			upsertSQL,
			acc.firstName,
			acc.lastName,
			acc.email,
			string(hashedBytes),
			acc.role,
		).Scan(&userID); err != nil {
			return fmt.Errorf("failed to upsert %s (%s): %w", acc.role, acc.email, err)
		}
		fmt.Printf("Seeded %s account: %s (id: %s)\n", acc.role, acc.email, userID)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit seed transaction: %w", err)
	}

	return nil
}
