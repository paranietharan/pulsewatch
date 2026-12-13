package processor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"pulsewatch-api/internal/models"
	"pulsewatch-api/internal/rabbitmq"
	contracts "pulsewatch-contracts"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	amqp "github.com/rabbitmq/amqp091-go"
)

type ResultProcessor struct {
	db        *pgxpool.Pool
	rmqClient *rabbitmq.Client
	logger    *slog.Logger
	metrics   *contracts.Metrics
}

func NewResultProcessor(db *pgxpool.Pool, rmqClient *rabbitmq.Client, logger *slog.Logger, metrics ...*contracts.Metrics) *ResultProcessor {
	var m *contracts.Metrics
	if len(metrics) > 0 {
		m = metrics[0]
	}
	return &ResultProcessor{
		db:        db,
		rmqClient: rmqClient,
		logger:    logger,
		metrics:   m,
	}
}

// Start runs auto-reconnecting consumer pools for monitor results and notification delivery outcomes until ctx is canceled.
func (p *ResultProcessor) Start(ctx context.Context) error {
	if p.rmqClient == nil || p.rmqClient.Session() == nil {
		return fmt.Errorf("rabbitmq client is nil")
	}
	sess := p.rmqClient.Session()

	p.logger.Info("Result and outcome processors listening on RabbitMQ")

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		sess.RunConsumer(
			ctx,
			rabbitmq.DeliveryOutcomeQueue,
			"pulsewatch-api-outcome-processor",
			4,
			10,
			8*time.Second,
			p.processOutcomeDelivery,
		)
	}()

	go func() {
		defer wg.Done()
		sess.RunConsumer(
			ctx,
			rabbitmq.ResultsQueue,
			"pulsewatch-api-result-processor",
			8,
			20,
			8*time.Second,
			p.processResultDelivery,
		)
	}()

	wg.Wait()
	return nil
}

func (p *ResultProcessor) processOutcomeDelivery(ctx context.Context, d amqp.Delivery, retryFn contracts.RetryFunc) {
	payloadBytes, _ := contracts.UnwrapPayload(d.Body)
	var payload rabbitmq.DeliveryOutcomePayload
	if err := json.Unmarshal(payloadBytes, &payload); err != nil {
		p.logger.Error("Malformed delivery outcome payload, routing to DLQ", "error", err)
		_ = d.Nack(false, false)
		return
	}

	query := `
		UPDATE alert_deliveries
		SET status = $1,
		    attempt_count = $2,
		    last_error = $3,
		    updated_at = NOW()
		WHERE id = $4;
	`
	_, err := p.db.Exec(ctx, query, payload.Status, payload.AttemptCount, payload.LastError, payload.DeliveryID)
	if err != nil {
		p.logger.Error("Failed to update alert delivery in database", "delivery_id", payload.DeliveryID, "error", err)
		_ = retryFn(ctx, d)
		return
	}

	_ = d.Ack(false)
}

func (p *ResultProcessor) processResultDelivery(ctx context.Context, d amqp.Delivery, retryFn contracts.RetryFunc) {
	payloadBytes, _ := contracts.UnwrapPayload(d.Body)
	var result rabbitmq.CheckResult
	if err := json.Unmarshal(payloadBytes, &result); err != nil {
		p.logger.Error("Malformed check result body, routing to DLQ", "error", err)
		_ = d.Nack(false, false)
		return
	}

	if err := p.ProcessResult(ctx, result); err != nil {
		p.logger.Error("Failed to process check result, scheduling bounded retry",
			"monitor_id", result.MonitorID,
			"job_id", result.JobID,
			"error", err,
		)
		_ = retryFn(ctx, d)
		return
	}

	p.metrics.IncCounter("pulsewatch_results_processed_total", 1)
	_ = d.Ack(false)
}

// ProcessResult processes a single check result idempotently and transactionally.
func (p *ResultProcessor) ProcessResult(ctx context.Context, result rabbitmq.CheckResult) error {
	tx, err := p.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Lock monitor row FIRST so deleted monitors never trigger a heartbeats FK violation
	//    and concurrent duplicate deliveries for the same monitor serialize deterministically.
	selectMonitorQuery := `
		SELECT id, user_id, name, url, method, status, is_active,
		       failure_threshold, recovery_threshold, consecutive_failures,
		       consecutive_successes, avg_response_time_ms, last_checked_at
		FROM monitors
		WHERE id = $1
		FOR UPDATE;
	`
	var m models.Monitor
	err = tx.QueryRow(ctx, selectMonitorQuery, result.MonitorID).Scan(
		&m.ID,
		&m.UserID,
		&m.Name,
		&m.URL,
		&m.Method,
		&m.Status,
		&m.IsActive,
		&m.FailureThreshold,
		&m.RecoveryThreshold,
		&m.ConsecutiveFailures,
		&m.ConsecutiveSuccesses,
		&m.AvgResponseTimeMs,
		&m.LastCheckedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			p.logger.Debug("Discarding check result for deleted monitor", "monitor_id", result.MonitorID, "job_id", result.JobID)
			return tx.Commit(ctx)
		}
		return fmt.Errorf("failed to select monitor: %w", err)
	}

	// 2. Atomically insert heartbeat with ON CONFLICT deduplication on job_id
	var jobIDParam any
	if result.JobID != uuid.Nil {
		jobIDParam = result.JobID
	}

	checkedAt := result.CheckedAt
	if checkedAt.IsZero() {
		checkedAt = time.Now().UTC()
	}

	var heartbeatID int64
	insertHeartbeatQuery := `
		INSERT INTO heartbeats (
			monitor_id, status, status_code, response_time_ms, dns_lookup_ms,
			tcp_connect_ms, tls_handshake_ms, error_message, region, checked_at, job_id
		) VALUES ($1, $2::heartbeat_status, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (job_id) WHERE job_id IS NOT NULL DO NOTHING
		RETURNING id;
	`
	err = tx.QueryRow(ctx, insertHeartbeatQuery,
		result.MonitorID,
		result.Status,
		result.StatusCode,
		result.ResponseTimeMs,
		result.DNSLookupMs,
		result.TCPConnectMs,
		result.TLSHandshakeMs,
		result.ErrorMessage,
		result.Region,
		checkedAt,
		jobIDParam,
	).Scan(&heartbeatID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			p.logger.Debug("Duplicate check result deduplicated atomically", "job_id", result.JobID)
			return tx.Commit(ctx)
		}
		return fmt.Errorf("failed to insert heartbeat: %w", err)
	}

	// 3. Recalculate rolling 24h, 7d, and 30d uptime percentages from heartbeats
	var uptime24h, uptime7d, uptime30d float64
	err = tx.QueryRow(ctx, `
		SELECT
			COALESCE(ROUND(COUNT(*) FILTER (WHERE checked_at >= NOW() - INTERVAL '24 hours' AND status != 'DOWN') * 100.0 / NULLIF(COUNT(*) FILTER (WHERE checked_at >= NOW() - INTERVAL '24 hours'), 0), 2), 100.00),
			COALESCE(ROUND(COUNT(*) FILTER (WHERE checked_at >= NOW() - INTERVAL '7 days'   AND status != 'DOWN') * 100.0 / NULLIF(COUNT(*) FILTER (WHERE checked_at >= NOW() - INTERVAL '7 days'), 0), 2), 100.00),
			COALESCE(ROUND(COUNT(*) FILTER (WHERE status != 'DOWN') * 100.0 / NULLIF(COUNT(*), 0), 2), 100.00)
		FROM heartbeats
		WHERE monitor_id = $1 AND checked_at >= NOW() - INTERVAL '30 days';
	`, m.ID).Scan(&uptime24h, &uptime7d, &uptime30d)
	if err != nil {
		return fmt.Errorf("failed to compute rolling uptime: %w", err)
	}

	// 4. Guard against out-of-order delayed check results regressing live monitor state
	if m.LastCheckedAt != nil && checkedAt.Before(*m.LastCheckedAt) {
		_, err = tx.Exec(ctx, `
			UPDATE monitors
			SET uptime_24h = $1,
			    uptime_7d = $2,
			    uptime_30d = $3,
			    updated_at = NOW()
			WHERE id = $4;
		`, uptime24h, uptime7d, uptime30d, m.ID)
		if err != nil {
			return fmt.Errorf("update monitor uptime for out-of-order result: %w", err)
		}
		return tx.Commit(ctx)
	}

	// 5. Update consecutive counters and evaluate state transitions (UP / DEGRADED / DOWN)
	switch result.Status {
	case "UP":
		m.ConsecutiveSuccesses++
		m.ConsecutiveFailures = 0
	case "DEGRADED":
		// Slow-but-successful responses transition to DEGRADED without opening a false DOWN outage incident.
		m.ConsecutiveSuccesses = 0
	default: // "DOWN"
		m.ConsecutiveFailures++
		m.ConsecutiveSuccesses = 0
	}

	newAvg := result.ResponseTimeMs
	if m.AvgResponseTimeMs > 0 && result.ResponseTimeMs > 0 {
		newAvg = (m.AvgResponseTimeMs*9 + result.ResponseTimeMs) / 10
	}

	newStatus := m.Status
	var triggerIncidentOpen bool
	var triggerIncidentResolve bool
	var incidentID uuid.UUID
	var incidentStartedAt time.Time
	var incidentDuration int
	var causeSummary string

	if result.Status == "DOWN" && m.ConsecutiveFailures >= m.FailureThreshold {
		var activeID uuid.UUID
		err := tx.QueryRow(ctx, `
			SELECT id FROM incidents
			WHERE monitor_id = $1 AND status IN ('OPEN', 'ACKNOWLEDGED')
			LIMIT 1;
		`, m.ID).Scan(&activeID)

		if errors.Is(err, pgx.ErrNoRows) {
			incidentID = uuid.New()
			causeSummary = result.ErrorMessage
			if causeSummary == "" {
				causeSummary = fmt.Sprintf("Health check failed with status %d", result.StatusCode)
			}
			incidentStartedAt = checkedAt

			if _, err := tx.Exec(ctx, `
				INSERT INTO incidents (id, monitor_id, status, cause_summary, started_at)
				VALUES ($1, $2, 'OPEN'::incident_status, $3, $4);
			`, incidentID, m.ID, causeSummary, incidentStartedAt); err != nil {
				return fmt.Errorf("failed to insert incident: %w", err)
			}

			if _, err := tx.Exec(ctx, `
				INSERT INTO incident_updates (incident_id, status, message)
				VALUES ($1, 'OPEN'::incident_update_status, $2);
			`, incidentID, causeSummary); err != nil {
				return fmt.Errorf("failed to insert incident update: %w", err)
			}

			triggerIncidentOpen = true
			p.metrics.IncCounter("pulsewatch_incidents_opened_total", 1)
		} else if err != nil {
			return fmt.Errorf("query active incident: %w", err)
		}
		newStatus = "DOWN"
	} else if result.Status == "DEGRADED" && m.Status != "DOWN" {
		newStatus = "DEGRADED"
	} else if result.Status == "UP" {
		if m.ConsecutiveSuccesses >= m.RecoveryThreshold {
			err := tx.QueryRow(ctx, `
				SELECT id, started_at FROM incidents
				WHERE monitor_id = $1 AND status IN ('OPEN', 'ACKNOWLEDGED')
				ORDER BY started_at DESC
				LIMIT 1;
			`, m.ID).Scan(&incidentID, &incidentStartedAt)

			if err == nil {
				duration := int(checkedAt.Sub(incidentStartedAt).Seconds())
				if duration < 0 {
					duration = 0
				}
				incidentDuration = duration

				if _, err := tx.Exec(ctx, `
					UPDATE incidents
					SET status = 'RESOLVED'::incident_status,
					    resolved_at = $1,
					    duration_seconds = $2,
					    updated_at = NOW()
					WHERE id = $3;
				`, checkedAt, duration, incidentID); err != nil {
					return fmt.Errorf("failed to resolve incident: %w", err)
				}

				if _, err := tx.Exec(ctx, `
					INSERT INTO incident_updates (incident_id, status, message)
					VALUES ($1, 'RESOLVED'::incident_update_status, 'All health checks passing, threshold met');
				`, incidentID); err != nil {
					return fmt.Errorf("failed to insert incident resolve update: %w", err)
				}

				triggerIncidentResolve = true
				p.metrics.IncCounter("pulsewatch_incidents_resolved_total", 1)
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return fmt.Errorf("query incident for recovery: %w", err)
			}
			newStatus = "UP"
		} else if m.Status == "PENDING" {
			newStatus = "UP"
		}
	}

	_, err = tx.Exec(ctx, `
		UPDATE monitors
		SET status = $1::monitor_status,
		    last_checked_at = $2,
		    consecutive_failures = $3,
		    consecutive_successes = $4,
		    avg_response_time_ms = $5,
		    uptime_24h = $6,
		    uptime_7d = $7,
		    uptime_30d = $8,
		    updated_at = NOW()
		WHERE id = $9;
	`,
		newStatus,
		checkedAt,
		m.ConsecutiveFailures,
		m.ConsecutiveSuccesses,
		newAvg,
		uptime24h,
		uptime7d,
		uptime30d,
		m.ID,
	)
	if err != nil {
		return fmt.Errorf("failed to update monitor: %w", err)
	}

	if triggerIncidentOpen || triggerIncidentResolve {
		eventType := "OPEN"
		if triggerIncidentResolve {
			eventType = "RESOLVED"
		}
		if err := queueIncidentAlerts(ctx, tx, m, incidentID, eventType, causeSummary, incidentStartedAt, checkedAt, incidentDuration); err != nil {
			return fmt.Errorf("queue incident alerts: %w", err)
		}
	}
	return tx.Commit(ctx)
}

func queueIncidentAlerts(ctx context.Context, tx pgx.Tx, m models.Monitor, incidentID uuid.UUID, eventType, cause string, startedAt, checkedAt time.Time, duration int) error {
	rows, err := tx.Query(ctx, `
		SELECT ac.id, ac.type, ac.config
		FROM alert_channels ac
		JOIN monitor_alert_channels mac ON mac.alert_channel_id = ac.id
		WHERE mac.monitor_id = $1 AND ac.is_enabled
	`, m.ID)
	if err != nil {
		return err
	}
	channels, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (models.AlertChannel, error) {
		var ch models.AlertChannel
		err := row.Scan(&ch.ID, &ch.Type, &ch.Config)
		return ch, err
	})
	if err != nil {
		return err
	}
	if len(channels) == 0 {
		var email string
		if err := tx.QueryRow(ctx, "SELECT email FROM users WHERE id = $1", m.UserID).Scan(&email); err != nil {
			return err
		}
		cfg, err := json.Marshal(map[string]string{"email": email})
		if err != nil {
			return err
		}
		channels = append(channels, models.AlertChannel{Type: "EMAIL", Config: cfg})
	}

	for _, ch := range channels {
		var cfg struct{ Email, URL, Secret string }
		if err := json.Unmarshal(ch.Config, &cfg); err != nil {
			return err
		}
		id := uuid.NewSHA1(incidentID, []byte(eventType+"/"+ch.ID.String()))

		var channelIDParam any
		if ch.ID != uuid.Nil {
			channelIDParam = ch.ID
		}

		var key string
		var payload any
		switch ch.Type {
		case "EMAIL":
			if cfg.Email == "" {
				continue
			}
			_, err := tx.Exec(ctx, `
				INSERT INTO alert_deliveries (id, incident_id, alert_channel_id, channel_type, status, attempt_count, updated_at)
				VALUES ($1, $2, $3, 'EMAIL', 'PENDING', 0, NOW())
				ON CONFLICT (id) DO NOTHING
			`, id, incidentID, channelIDParam)
			if err != nil {
				return err
			}

			if eventType == "OPEN" {
				key = rabbitmq.RoutingKeyEmailIncidentOpened
				payload = rabbitmq.IncidentOpenedEmailPayload{
					DeliveryID:  id,
					IncidentID:  incidentID,
					ChannelID:   ch.ID,
					MonitorID:   m.ID,
					MonitorName: m.Name,
					MonitorURL:  m.URL,
					Email:       cfg.Email,
					Cause:       cause,
					StartedAt:   startedAt,
				}
			} else {
				key = rabbitmq.RoutingKeyEmailIncidentResolved
				payload = rabbitmq.IncidentResolvedEmailPayload{
					DeliveryID:      id,
					IncidentID:      incidentID,
					ChannelID:       ch.ID,
					MonitorID:       m.ID,
					MonitorName:     m.Name,
					MonitorURL:      m.URL,
					Email:           cfg.Email,
					DurationSeconds: duration,
					ResolvedAt:      checkedAt,
				}
			}

		case "WEBHOOK":
			if cfg.URL == "" {
				continue
			}
			_, err := tx.Exec(ctx, `
				INSERT INTO alert_deliveries (id, incident_id, alert_channel_id, channel_type, status, attempt_count, updated_at)
				VALUES ($1, $2, $3, 'WEBHOOK', 'PENDING', 0, NOW())
				ON CONFLICT (id) DO NOTHING
			`, id, incidentID, channelIDParam)
			if err != nil {
				return err
			}

			key = rabbitmq.RoutingKeyWebhookDispatch
			hook := rabbitmq.WebhookDispatchPayload{
				DeliveryID:   id,
				ChannelID:    ch.ID,
				TargetURL:    cfg.URL,
				Secret:       cfg.Secret,
				EventType:    "incident." + stringsToLower(eventType),
				IncidentID:   incidentID,
				MonitorID:    m.ID,
				MonitorName:  m.Name,
				MonitorURL:   m.URL,
				Status:       eventType,
				CauseSummary: cause,
				StartedAt:    startedAt,
				Timestamp:    checkedAt,
			}
			if eventType == "RESOLVED" {
				hook.ResolvedAt = &checkedAt
				hook.DurationSeconds = &duration
			}
			payload = hook

		default:
			continue
		}

		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO auth_outbox_events (id, event_type, routing_key, payload)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (id) DO NOTHING
		`, id, eventType, key, data)
		if err != nil {
			return err
		}
	}
	return nil
}

func stringsToLower(s string) string {
	switch s {
	case "OPEN":
		return "opened"
	case "RESOLVED":
		return "resolved"
	default:
		return s
	}
}
