package main

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestCommittedReceiptSuppressesReplayAndFailuresRetry(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		if os.Getenv("CI") == "true" {
			t.Fatal("TEST_DATABASE_URL or DATABASE_URL is required in CI")
		}
		t.Skip("TEST_DATABASE_URL or DATABASE_URL with migration 010 required")
	}

	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		if os.Getenv("CI") == "true" {
			t.Fatalf("connect postgres: %v", err)
		}
		t.Skipf("PostgreSQL not accessible: %v", err)
	}
	defer db.Close()

	if err := db.Ping(ctx); err != nil {
		if os.Getenv("CI") == "true" {
			t.Fatalf("ping postgres: %v", err)
		}
		t.Skipf("PostgreSQL ping failed: %v", err)
	}

	id := uuid.NewString()
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), "DELETE FROM notification_receipts WHERE message_id = $1;", id)
	})

	calls := 0
	send := func() deliveryResult {
		calls++
		if calls == 1 {
			return retry
		}
		return delivered
	}
	for _, want := range []deliveryResult{retry, delivered, delivered} {
		result, err := withReceipt(ctx, db, id, send)
		if err != nil || result != want {
			t.Fatalf("result %v want %v: %v", result, want, err)
		}
	}
	if calls != 2 {
		t.Fatalf("sent %d times, expected 2", calls)
	}
}
