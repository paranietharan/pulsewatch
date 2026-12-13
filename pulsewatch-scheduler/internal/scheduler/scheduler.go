package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	contracts "pulsewatch-contracts"
	"pulsewatch-scheduler/internal/models"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	ExchangeName       = contracts.ExchangeName
	ChecksQueue        = contracts.ChecksQueue
	RoutingKeyCheck    = contracts.RoutingKeyCheck
	DLXExchangeName    = contracts.DLXExchangeName
	ChecksDLQ          = contracts.ChecksDLQ
	maxBatchesPerSweep = 20
)

type Scheduler struct {
	db           *pgxpool.Pool
	rmqSession   *contracts.AMQPSession
	logger       *slog.Logger
	metrics      *contracts.Metrics
	pollInterval time.Duration
	batchSize    int
}

func New(db *pgxpool.Pool, rmqSession *contracts.AMQPSession, pollInterval time.Duration, batchSize int, logger *slog.Logger, metrics ...*contracts.Metrics) (*Scheduler, error) {
	if logger == nil {
		logger = slog.Default()
	}
	var m *contracts.Metrics
	if len(metrics) > 0 {
		m = metrics[0]
	}
	return &Scheduler{
		db:           db,
		rmqSession:   rmqSession,
		logger:       logger,
		metrics:      m,
		pollInterval: pollInterval,
		batchSize:    batchSize,
	}, nil
}

// Start runs the periodic scheduling loop until ctx is canceled.
func (s *Scheduler) Start(ctx context.Context) {
	s.logger.Info("Scheduler loop started",
		"poll_interval", s.pollInterval.String(),
		"batch_size", s.batchSize,
	)

	s.sweepAndDispatch(ctx)

	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			s.logger.Info("Scheduler loop stopped")
			return
		case <-ticker.C:
			s.sweepAndDispatch(ctx)
		}
	}
}

// sweepAndDispatch drains due monitor batches up to maxBatchesPerSweep and pipelines AMQP publisher confirms.
func (s *Scheduler) sweepAndDispatch(ctx context.Context) {
	if s.rmqSession != nil {
		if err := s.rmqSession.EnsureConnected(); err != nil {
			s.logger.Error("RabbitMQ unavailable, skipping monitor claim sweep", "error", err)
			return
		}
	}

	for batchIdx := 0; batchIdx < maxBatchesPerSweep; batchIdx++ {
		if ctx.Err() != nil {
			return
		}

		jobs, err := s.ClaimDueMonitors(ctx, s.batchSize)
		if err != nil {
			s.logger.Error("Failed to claim due monitors from database", "error", err)
			return
		}
		if len(jobs) == 0 {
			return
		}

		s.metrics.IncCounter("pulsewatch_scheduler_claimed_monitors_total", int64(len(jobs)))
		s.logger.Info("Claimed due monitors for scheduling", "count", len(jobs), "batch", batchIdx+1)

		publishedCount := s.publishBatch(ctx, jobs)
		s.metrics.IncCounter("pulsewatch_scheduler_published_jobs_total", int64(publishedCount))

		if missed := len(jobs) - publishedCount; missed > 0 {
			s.metrics.IncCounter("pulsewatch_scheduler_missed_jobs_total", int64(missed))
			s.logger.Warn("Missed scheduled observations", "count", missed)
		}
		s.logger.Debug("Dispatched check jobs batch",
			"total_claimed", len(jobs),
			"published", publishedCount,
		)

		if len(jobs) < s.batchSize {
			return
		}
	}
}

type pendingConfirm struct {
	job  models.CheckJob
	conf *amqp.DeferredConfirmation
}

func (s *Scheduler) publishBatch(ctx context.Context, jobs []models.CheckJob) int {
	pubCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	pending := make([]pendingConfirm, 0, len(jobs))
	for _, job := range jobs {
		body, err := json.Marshal(job)
		if err != nil {
			s.logger.Error("Failed to marshal check job payload", "monitor_id", job.MonitorID, "error", err)
			continue
		}
		conf, err := s.rmqSession.PublishAsync(pubCtx, RoutingKeyCheck, body, job.JobID.String(), job.JobID.String())
		if err != nil {
			s.logger.Error("Failed to publish check job to RabbitMQ",
				"monitor_id", job.MonitorID,
				"job_id", job.JobID,
				"error", err,
			)
			continue
		}
		pending = append(pending, pendingConfirm{job: job, conf: conf})
	}

	publishedCount := 0
	for _, item := range pending {
		ack, err := item.conf.WaitContext(pubCtx)
		if err != nil || !ack {
			s.logger.Error("Publisher confirmation failed for check job",
				"monitor_id", item.job.MonitorID,
				"job_id", item.job.JobID,
				"ack", ack,
				"error", err,
			)
			continue
		}
		publishedCount++
	}
	return publishedCount
}

// ClaimDueMonitors uses FOR UPDATE SKIP LOCKED to atomically advance next_check_at and claim monitors.
func (s *Scheduler) ClaimDueMonitors(ctx context.Context, limit int) ([]models.CheckJob, error) {
	query := `
		WITH due_monitors AS (
			SELECT id
			FROM monitors
			WHERE is_active = TRUE
			  AND next_check_at <= NOW()
			ORDER BY next_check_at ASC
			LIMIT $1
			FOR UPDATE SKIP LOCKED
		)
		UPDATE monitors m
		SET next_check_at = NOW() + (m.interval_seconds * INTERVAL '1 second'),
		    updated_at = NOW()
		FROM due_monitors d
		WHERE m.id = d.id
		RETURNING m.id, m.user_id, m.name, m.url, m.method,
		          m.timeout_seconds, m.expected_status_code, m.headers, m.body,
		          m.ssl_check_enabled;
	`

	rows, err := s.db.Query(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query due monitors: %w", err)
	}
	defer rows.Close()

	var jobs []models.CheckJob
	now := time.Now().UTC()

	for rows.Next() {
		var job models.CheckJob
		var headersRaw []byte
		var body *string

		err := rows.Scan(
			&job.MonitorID,
			&job.UserID,
			&job.Name,
			&job.URL,
			&job.Method,
			&job.TimeoutSeconds,
			&job.ExpectedStatusCode,
			&headersRaw,
			&body,
			&job.SSLCheckEnabled,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan monitor row: %w", err)
		}

		job.JobID = uuid.New()
		job.ScheduledAt = now

		if len(headersRaw) > 0 {
			if err := json.Unmarshal(headersRaw, &job.Headers); err != nil {
				s.logger.Warn("Failed to unmarshal monitor headers, using empty map",
					"monitor_id", job.MonitorID,
					"error", err,
				)
			}
		}
		if job.Headers == nil {
			job.Headers = make(map[string]string)
		}
		if body != nil {
			job.Body = *body
		}

		jobs = append(jobs, job)
	}

	return jobs, rows.Err()
}
