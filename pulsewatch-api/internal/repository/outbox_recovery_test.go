package repository

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestOutboxRetainsIdentityAfterFailedPublish(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		if os.Getenv("CI") == "true" {
			t.Fatal("TEST_DATABASE_URL or DATABASE_URL required in CI")
		}
		t.Skip("TEST_DATABASE_URL or DATABASE_URL required")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		if os.Getenv("CI") == "true" {
			t.Fatal(err)
		}
		t.Skipf("PostgreSQL not accessible: %v", err)
	}
	defer db.Close()
	if err := db.Ping(ctx); err != nil {
		if os.Getenv("CI") == "true" {
			t.Fatal(err)
		}
		t.Skipf("PostgreSQL ping failed: %v", err)
	}

	_, err = db.Exec(ctx, `CREATE TEMP TABLE auth_outbox_events (LIKE public.auth_outbox_events INCLUDING ALL)`)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	if _, err = db.Exec(ctx, `INSERT INTO auth_outbox_events(id,event_type,routing_key,payload) VALUES($1,'OPEN','incident','{}')`, id); err != nil {
		t.Fatal(err)
	}
	down := errors.New("broker unavailable")
	attempts := 0
	publish := func(_ context.Context, _ string, _ []byte, messageID string) error {
		attempts++
		if messageID != id {
			t.Fatal("message identity changed")
		}
		if attempts == 1 {
			return down
		}
		return nil
	}
	repo := NewOutboxRepository(db)
	if _, err := repo.DispatchOne(ctx, publish); !errors.Is(err, down) {
		t.Fatalf("unexpected failure: %v", err)
	}
	if _, err = db.Exec(ctx, "UPDATE auth_outbox_events SET ready_at=now()"); err != nil {
		t.Fatal(err)
	}
	if ok, err := NewOutboxRepository(db).DispatchOne(ctx, publish); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := repo.DispatchOne(ctx, publish); err != nil || ok {
		t.Fatal(ok, err)
	}
}
