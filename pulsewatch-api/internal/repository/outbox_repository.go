package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"pulsewatch-api/internal/models"
)

const MaxOutboxRetries = 15

// OutboxRepository manages database operations for transactional outbox events and data retention.
type OutboxRepository struct {
	pool *pgxpool.Pool
}

func NewOutboxRepository(pool *pgxpool.Pool) *OutboxRepository {
	return &OutboxRepository{pool: pool}
}

// Create inserts a new outbox event within an optional transaction.
func (r *OutboxRepository) Create(ctx context.Context, tx pgx.Tx, event *models.OutboxEvent) error {
	query := `
		INSERT INTO auth_outbox_events (event_type, routing_key, payload, status)
		VALUES ($1, $2, $3, $4)
		RETURNING id, created_at;
	`
	var row pgx.Row
	if tx != nil {
		row = tx.QueryRow(ctx, query, event.EventType, event.RoutingKey, event.Payload, models.OutboxStatusPending)
	} else {
		row = r.pool.QueryRow(ctx, query, event.EventType, event.RoutingKey, event.Payload, models.OutboxStatusPending)
	}
	if err := row.Scan(&event.ID, &event.CreatedAt); err != nil {
		return fmt.Errorf("failed to create outbox event: %w", err)
	}
	event.Status = models.OutboxStatusPending
	return nil
}

// ClaimBatch atomically leases up to limit due outbox events for 30 seconds in a short transaction,
// allowing the caller to publish to RabbitMQ without holding open a database transaction across network I/O.
func (r *OutboxRepository) ClaimBatch(ctx context.Context, limit int) ([]models.OutboxEvent, error) {
	if limit < 1 {
		limit = 1
	}
	query := `
		WITH claimed AS (
			SELECT id
			FROM auth_outbox_events
			WHERE status = 'PENDING'
			  AND ready_at <= NOW()
			ORDER BY ready_at ASC, created_at ASC, id ASC
			LIMIT $1
			FOR UPDATE SKIP LOCKED
		)
		UPDATE auth_outbox_events e
		SET ready_at = NOW() + INTERVAL '30 seconds'
		FROM claimed c
		WHERE e.id = c.id
		RETURNING e.id, e.event_type, e.routing_key, e.payload, e.retry_count;
	`
	rows, err := r.pool.Query(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("claim outbox batch: %w", err)
	}
	defer rows.Close()

	var events []models.OutboxEvent
	for rows.Next() {
		var evt models.OutboxEvent
		if err := rows.Scan(&evt.ID, &evt.EventType, &evt.RoutingKey, &evt.Payload, &evt.RetryCount); err != nil {
			return nil, fmt.Errorf("scan claimed outbox event: %w", err)
		}
		events = append(events, evt)
	}
	return events, rows.Err()
}

// MarkPublished finalizes a successfully broker-confirmed outbox event.
func (r *OutboxRepository) MarkPublished(ctx context.Context, evt models.OutboxEvent) error {
	_, err := r.pool.Exec(ctx, `
		UPDATE auth_outbox_events
		SET status = 'PUBLISHED',
		    published_at = NOW(),
		    error_message = NULL
		WHERE id = $1;
	`, evt.ID)
	if err != nil {
		return fmt.Errorf("mark outbox event published: %w", err)
	}
	return nil
}

// MarkPublishFailure increments retry_count and schedules exponential backoff, or transitions to FAILED after MaxOutboxRetries.
func (r *OutboxRepository) MarkPublishFailure(ctx context.Context, evt models.OutboxEvent, pubErr error) error {
	errMsg := ""
	if pubErr != nil {
		errMsg = pubErr.Error()
	}
	_, err := r.pool.Exec(ctx, `
		UPDATE auth_outbox_events
		SET retry_count = retry_count + 1,
		    status = CASE WHEN retry_count + 1 >= $3 THEN 'FAILED' ELSE 'PENDING' END,
		    ready_at = NOW() + LEAST(300, POWER(2, LEAST(retry_count, 9))) * INTERVAL '1 second',
		    error_message = $2
		WHERE id = $1;
	`, evt.ID, errMsg, MaxOutboxRetries)
	if err != nil {
		return fmt.Errorf("record outbox publish failure: %w", err)
	}
	return nil
}

// DispatchOne claims a single due event via a short lease transaction, publishes outside any open DB transaction,
// and persists the outcome. Preserves stable message identity across retries.
func (r *OutboxRepository) DispatchOne(ctx context.Context, publish func(context.Context, string, []byte, string) error) (bool, error) {
	batch, err := r.ClaimBatch(ctx, 1)
	if err != nil {
		return false, err
	}
	if len(batch) == 0 {
		return false, nil
	}
	evt := batch[0]
	pubErr := publish(ctx, evt.RoutingKey, evt.Payload, evt.ID.String())
	if pubErr != nil {
		markErr := r.MarkPublishFailure(ctx, evt, pubErr)
		return true, errors.Join(markErr, pubErr)
	}
	if err := r.MarkPublished(ctx, evt); err != nil {
		return true, err
	}
	return true, nil
}

// PruneExpiredData deletes aged heartbeats, published outbox records, delivered notification receipts, and expired auth tokens.
func (r *OutboxRepository) PruneExpiredData(ctx context.Context, heartbeatRetentionDays int) error {
	if heartbeatRetentionDays < 1 {
		heartbeatRetentionDays = 30
	}
	queries := []struct {
		sql  string
		args []any
	}{
		{
			sql:  "DELETE FROM heartbeats WHERE checked_at < NOW() - ($1 * INTERVAL '1 day');",
			args: []any{heartbeatRetentionDays},
		},
		{
			sql: "DELETE FROM auth_outbox_events WHERE status = 'PUBLISHED' AND published_at < NOW() - INTERVAL '7 days';",
		},
		{
			sql: "DELETE FROM notification_receipts WHERE status = 'DELIVERED' AND delivered_at < NOW() - INTERVAL '7 days';",
		},
		{
			sql: "DELETE FROM refresh_tokens WHERE expires_at < NOW() - INTERVAL '1 day';",
		},
		{
			sql: "DELETE FROM email_verification_tokens WHERE expires_at < NOW() - INTERVAL '1 day';",
		},
		{
			sql: "DELETE FROM password_reset_tokens WHERE expires_at < NOW() - INTERVAL '1 day';",
		},
	}

	for _, q := range queries {
		if _, err := r.pool.Exec(ctx, q.sql, q.args...); err != nil {
			return fmt.Errorf("retention cleanup query failed: %w", err)
		}
	}
	return nil
}
