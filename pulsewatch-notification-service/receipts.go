package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	amqp "github.com/rabbitmq/amqp091-go"
	contracts "pulsewatch-contracts"
)

type deliveryResult int

const (
	retry deliveryResult = iota
	discard
	delivered
)

// withReceipt uses a two-phase non-blocking lease on notification_receipts so no PostgreSQL
// transaction or connection is held open across external SMTP or HTTP webhook network I/O.
func withReceipt(ctx context.Context, db *pgxpool.Pool, id string, deliver func() deliveryResult) (deliveryResult, error) {
	if id == "" || db == nil {
		return deliver(), nil
	}

	// Phase 1: short claim lease (60s)
	claimCtx, cancelClaim := context.WithTimeout(ctx, 5*time.Second)
	defer cancelClaim()

	var claimedStatus string
	err := db.QueryRow(claimCtx, `
		INSERT INTO notification_receipts (message_id, status, locked_until)
		VALUES ($1, 'SENDING', NOW() + INTERVAL '60 seconds')
		ON CONFLICT (message_id) DO UPDATE
		SET status = 'SENDING',
		    locked_until = NOW() + INTERVAL '60 seconds'
		WHERE notification_receipts.status != 'DELIVERED'
		  AND (notification_receipts.locked_until IS NULL OR notification_receipts.locked_until <= NOW())
		RETURNING status;
	`, id).Scan(&claimedStatus)

	if errors.Is(err, pgx.ErrNoRows) {
		var existingStatus string
		checkErr := db.QueryRow(claimCtx, "SELECT status FROM notification_receipts WHERE message_id = $1;", id).Scan(&existingStatus)
		if checkErr != nil {
			return retry, fmt.Errorf("check existing receipt status: %w", checkErr)
		}
		if existingStatus == "DELIVERED" {
			return delivered, nil
		}
		// Another worker holds an active in-flight lease
		return retry, nil
	}
	if err != nil {
		return retry, fmt.Errorf("claim notification receipt lease: %w", err)
	}

	// Phase 2: external I/O with NO database transaction held open
	result := deliver()

	// Phase 3: finalize receipt or release lease
	finCtx, cancelFin := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelFin()

	if result == delivered {
		if _, err := db.Exec(finCtx, `
			UPDATE notification_receipts
			SET status = 'DELIVERED',
			    delivered_at = NOW(),
			    locked_until = NULL
			WHERE message_id = $1;
		`, id); err != nil {
			return retry, fmt.Errorf("mark receipt delivered: %w", err)
		}
		return delivered, nil
	}

	if _, err := db.Exec(finCtx, `
		DELETE FROM notification_receipts
		WHERE message_id = $1 AND status = 'SENDING';
	`, id); err != nil {
		return result, fmt.Errorf("release receipt lease: %w", err)
	}
	return result, nil
}

func settle(ctx context.Context, db *pgxpool.Pool, d amqp.Delivery, retryFn contracts.RetryFunc, logger *slog.Logger, deliver func() deliveryResult) {
	result, err := withReceipt(ctx, db, d.MessageId, deliver)
	if err != nil {
		logger.Error("Notification receipt persistence failed", "message_id", d.MessageId, "error", err)
	}

	var ackErr error
	switch result {
	case delivered:
		ackErr = d.Ack(false)
	case retry:
		if retryFn != nil {
			ackErr = retryFn(ctx, d)
		} else {
			ackErr = d.Nack(false, true)
		}
	default: // discard -> route to DLQ
		ackErr = d.Nack(false, false)
	}
	if ackErr != nil {
		logger.Error("Notification acknowledgement failed", "message_id", d.MessageId, "error", ackErr)
	}
}
