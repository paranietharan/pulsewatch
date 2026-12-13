package outbox

import (
	"context"
	"log/slog"
	"time"

	"pulsewatch-api/internal/rabbitmq"
	"pulsewatch-api/internal/repository"
	contracts "pulsewatch-contracts"
)

// Dispatcher periodically leases batches of pending outbox events and publishes them to RabbitMQ outside DB transactions.
type Dispatcher struct {
	outboxRepo *repository.OutboxRepository
	rmqClient  *rabbitmq.Client
	logger     *slog.Logger
	metrics    *contracts.Metrics
	interval   time.Duration
	batchSize  int
}

func NewDispatcher(
	outboxRepo *repository.OutboxRepository,
	rmqClient *rabbitmq.Client,
	logger *slog.Logger,
	metrics ...*contracts.Metrics,
) *Dispatcher {
	var m *contracts.Metrics
	if len(metrics) > 0 {
		m = metrics[0]
	}
	return &Dispatcher{
		outboxRepo: outboxRepo,
		rmqClient:  rmqClient,
		logger:     logger,
		metrics:    m,
		interval:   1 * time.Second,
		batchSize:  50,
	}
}

// Start runs the polling loop until ctx is canceled.
func (d *Dispatcher) Start(ctx context.Context) {
	ticker := time.NewTicker(d.interval)
	defer ticker.Stop()

	d.logger.Info("Transactional Outbox Dispatcher started")
	d.processPendingEvents(ctx)

	for {
		select {
		case <-ctx.Done():
			d.logger.Info("Transactional Outbox Dispatcher stopped")
			return
		case <-ticker.C:
			d.processPendingEvents(ctx)
		}
	}
}

func (d *Dispatcher) processPendingEvents(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		events, err := d.outboxRepo.ClaimBatch(ctx, d.batchSize)
		if err != nil {
			d.logger.Error("Failed to claim outbox batch", "error", err)
			return
		}
		if len(events) == 0 {
			return
		}

		for _, evt := range events {
			if ctx.Err() != nil {
				return
			}
			pubErr := d.rmqClient.PublishConfirm(ctx, evt.RoutingKey, evt.Payload, evt.ID.String())
			if pubErr != nil {
				d.metrics.IncCounter("pulsewatch_outbox_publish_errors_total", 1)
				d.logger.Error("Outbox publish failed, scheduling retry",
					"event_id", evt.ID,
					"routing_key", evt.RoutingKey,
					"retry_count", evt.RetryCount+1,
					"error", pubErr,
				)
				if markErr := d.outboxRepo.MarkPublishFailure(ctx, evt, pubErr); markErr != nil {
					d.logger.Error("Failed to record outbox publish failure", "event_id", evt.ID, "error", markErr)
				}
				continue
			}

			if err := d.outboxRepo.MarkPublished(ctx, evt); err != nil {
				d.logger.Error("Failed to mark outbox event published", "event_id", evt.ID, "error", err)
				continue
			}
			d.metrics.IncCounter("pulsewatch_outbox_published_total", 1)
		}

		if len(events) < d.batchSize {
			return
		}
	}
}
