package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"pulsewatch-api/internal/models"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrMonitorNotFound      = errors.New("monitor not found")
	ErrAlertChannelNotFound = errors.New("alert channel not found")
	ErrIncidentNotFound     = errors.New("incident not found")
)

type MonitorRepository struct {
	db *pgxpool.Pool
}

func NewMonitorRepository(db *pgxpool.Pool) *MonitorRepository {
	return &MonitorRepository{db: db}
}

func deduplicateUUIDs(ids []uuid.UUID) []uuid.UUID {
	if len(ids) == 0 {
		return []uuid.UUID{}
	}
	seen := make(map[uuid.UUID]struct{}, len(ids))
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if id == uuid.Nil {
			continue
		}
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out
}

func bindOwnedAlertChannelsTx(ctx context.Context, tx pgx.Tx, monitorID, userID uuid.UUID, channelIDs []uuid.UUID) ([]uuid.UUID, error) {
	uniqueIDs := deduplicateUUIDs(channelIDs)
	if len(uniqueIDs) == 0 {
		return []uuid.UUID{}, nil
	}

	var ownedCount int
	err := tx.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM alert_channels
		WHERE user_id = $1 AND id = ANY($2);
	`, userID, uniqueIDs).Scan(&ownedCount)
	if err != nil {
		return nil, fmt.Errorf("verify alert channel ownership: %w", err)
	}
	if ownedCount != len(uniqueIDs) {
		return nil, ErrAlertChannelNotFound
	}

	for _, chID := range uniqueIDs {
		_, err := tx.Exec(ctx, `
			INSERT INTO monitor_alert_channels (monitor_id, alert_channel_id)
			VALUES ($1, $2)
			ON CONFLICT DO NOTHING;
		`, monitorID, chID)
		if err != nil {
			return nil, fmt.Errorf("bind alert channel to monitor: %w", err)
		}
	}
	return uniqueIDs, nil
}

func (r *MonitorRepository) Create(ctx context.Context, m *models.Monitor, channelIDs []uuid.UUID) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	headersJSON, err := json.Marshal(m.Headers)
	if err != nil {
		return fmt.Errorf("marshal monitor headers: %w", err)
	}

	query := `
		INSERT INTO monitors (
			id, user_id, name, url, method, interval_seconds, timeout_seconds,
			expected_status_code, headers, body, failure_threshold, recovery_threshold,
			status, is_active, ssl_check_enabled, next_check_at, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5::http_method, $6, $7,
			$8, $9, $10, $11, $12,
			$13::monitor_status, $14, $15, $16, $17, $18
		) RETURNING created_at, updated_at;
	`

	now := time.Now().UTC()
	m.CreatedAt = now
	m.UpdatedAt = now
	if m.NextCheckAt.IsZero() {
		m.NextCheckAt = now
	}

	err = tx.QueryRow(ctx, query,
		m.ID,
		m.UserID,
		m.Name,
		m.URL,
		m.Method,
		m.IntervalSeconds,
		m.TimeoutSeconds,
		m.ExpectedStatusCode,
		headersJSON,
		m.Body,
		m.FailureThreshold,
		m.RecoveryThreshold,
		m.Status,
		m.IsActive,
		m.SSLCheckEnabled,
		m.NextCheckAt,
		m.CreatedAt,
		m.UpdatedAt,
	).Scan(&m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		return fmt.Errorf("failed to insert monitor: %w", err)
	}

	bound, err := bindOwnedAlertChannelsTx(ctx, tx, m.ID, m.UserID, channelIDs)
	if err != nil {
		return err
	}
	m.AlertChannelIDs = bound
	m.Uptime24h = 100.0
	m.Uptime7d = 100.0
	m.Uptime30d = 100.0

	return tx.Commit(ctx)
}

func (r *MonitorRepository) ListByUserID(ctx context.Context, userID uuid.UUID, page, limit int, status string) ([]models.Monitor, int, error) {
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	offset := (page - 1) * limit

	var countQuery string
	var query string
	var args []any
	var countArgs []any

	if status != "" {
		countQuery = "SELECT COUNT(*) FROM monitors WHERE user_id = $1 AND status = $2::monitor_status;"
		countArgs = []any{userID, status}
		query = `
			SELECT m.id, m.user_id, m.name, m.url, m.method, m.interval_seconds, m.timeout_seconds,
			       m.expected_status_code, m.headers, m.body, m.status, m.is_active, m.ssl_check_enabled,
			       m.failure_threshold, m.recovery_threshold, m.consecutive_failures, m.consecutive_successes,
			       m.last_checked_at, m.next_check_at, m.uptime_24h, m.uptime_7d, m.uptime_30d,
			       m.avg_response_time_ms, m.created_at, m.updated_at,
			       COALESCE(ARRAY(SELECT mac.alert_channel_id FROM monitor_alert_channels mac WHERE mac.monitor_id = m.id ORDER BY mac.created_at ASC), '{}')
			FROM monitors m
			WHERE m.user_id = $1 AND m.status = $2::monitor_status
			ORDER BY m.created_at DESC
			LIMIT $3 OFFSET $4;
		`
		args = []any{userID, status, limit, offset}
	} else {
		countQuery = "SELECT COUNT(*) FROM monitors WHERE user_id = $1;"
		countArgs = []any{userID}
		query = `
			SELECT m.id, m.user_id, m.name, m.url, m.method, m.interval_seconds, m.timeout_seconds,
			       m.expected_status_code, m.headers, m.body, m.status, m.is_active, m.ssl_check_enabled,
			       m.failure_threshold, m.recovery_threshold, m.consecutive_failures, m.consecutive_successes,
			       m.last_checked_at, m.next_check_at, m.uptime_24h, m.uptime_7d, m.uptime_30d,
			       m.avg_response_time_ms, m.created_at, m.updated_at,
			       COALESCE(ARRAY(SELECT mac.alert_channel_id FROM monitor_alert_channels mac WHERE mac.monitor_id = m.id ORDER BY mac.created_at ASC), '{}')
			FROM monitors m
			WHERE m.user_id = $1
			ORDER BY m.created_at DESC
			LIMIT $2 OFFSET $3;
		`
		args = []any{userID, limit, offset}
	}

	var total int
	if err := r.db.QueryRow(ctx, countQuery, countArgs...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count monitors: %w", err)
	}

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query monitors: %w", err)
	}
	defer rows.Close()

	var monitors []models.Monitor
	for rows.Next() {
		m, err := scanMonitorRow(rows)
		if err != nil {
			return nil, 0, err
		}
		monitors = append(monitors, m)
	}

	return monitors, total, rows.Err()
}

func (r *MonitorRepository) GetByIDAndUserID(ctx context.Context, monitorID, userID uuid.UUID) (*models.Monitor, error) {
	query := `
		SELECT m.id, m.user_id, m.name, m.url, m.method, m.interval_seconds, m.timeout_seconds,
		       m.expected_status_code, m.headers, m.body, m.status, m.is_active, m.ssl_check_enabled,
		       m.failure_threshold, m.recovery_threshold, m.consecutive_failures, m.consecutive_successes,
		       m.last_checked_at, m.next_check_at, m.uptime_24h, m.uptime_7d, m.uptime_30d,
		       m.avg_response_time_ms, m.created_at, m.updated_at,
		       COALESCE(ARRAY(SELECT mac.alert_channel_id FROM monitor_alert_channels mac WHERE mac.monitor_id = m.id ORDER BY mac.created_at ASC), '{}')
		FROM monitors m
		WHERE m.id = $1 AND m.user_id = $2;
	`
	m, err := scanMonitorRow(r.db.QueryRow(ctx, query, monitorID, userID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrMonitorNotFound
		}
		return nil, err
	}
	return &m, nil
}

func scanMonitorRow(row pgx.Row) (models.Monitor, error) {
	var m models.Monitor
	var headersRaw []byte
	var body *string

	err := row.Scan(
		&m.ID,
		&m.UserID,
		&m.Name,
		&m.URL,
		&m.Method,
		&m.IntervalSeconds,
		&m.TimeoutSeconds,
		&m.ExpectedStatusCode,
		&headersRaw,
		&body,
		&m.Status,
		&m.IsActive,
		&m.SSLCheckEnabled,
		&m.FailureThreshold,
		&m.RecoveryThreshold,
		&m.ConsecutiveFailures,
		&m.ConsecutiveSuccesses,
		&m.LastCheckedAt,
		&m.NextCheckAt,
		&m.Uptime24h,
		&m.Uptime7d,
		&m.Uptime30d,
		&m.AvgResponseTimeMs,
		&m.CreatedAt,
		&m.UpdatedAt,
		&m.AlertChannelIDs,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return m, err
		}
		return m, fmt.Errorf("failed to scan monitor row: %w", err)
	}

	if len(headersRaw) > 0 {
		if err := json.Unmarshal(headersRaw, &m.Headers); err != nil {
			return m, fmt.Errorf("failed to unmarshal monitor headers: %w", err)
		}
	}
	if m.Headers == nil {
		m.Headers = make(map[string]string)
	}
	if m.AlertChannelIDs == nil {
		m.AlertChannelIDs = []uuid.UUID{}
	}
	if body != nil {
		m.Body = *body
	}
	return m, nil
}

func (r *MonitorRepository) Update(ctx context.Context, m *models.Monitor, channelIDs *[]uuid.UUID) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	headersJSON, err := json.Marshal(m.Headers)
	if err != nil {
		return fmt.Errorf("marshal monitor headers: %w", err)
	}

	query := `
		UPDATE monitors
		SET name = $1,
		    url = $2,
		    method = $3::http_method,
		    interval_seconds = $4,
		    timeout_seconds = $5,
		    expected_status_code = $6,
		    headers = $7,
		    body = $8,
		    failure_threshold = $9,
		    recovery_threshold = $10,
		    ssl_check_enabled = $11,
		    updated_at = NOW()
		WHERE id = $12 AND user_id = $13
		RETURNING updated_at;
	`
	err = tx.QueryRow(ctx, query,
		m.Name,
		m.URL,
		m.Method,
		m.IntervalSeconds,
		m.TimeoutSeconds,
		m.ExpectedStatusCode,
		headersJSON,
		m.Body,
		m.FailureThreshold,
		m.RecoveryThreshold,
		m.SSLCheckEnabled,
		m.ID,
		m.UserID,
	).Scan(&m.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrMonitorNotFound
		}
		return fmt.Errorf("failed to update monitor: %w", err)
	}

	if channelIDs != nil {
		if _, err := tx.Exec(ctx, "DELETE FROM monitor_alert_channels WHERE monitor_id = $1;", m.ID); err != nil {
			return fmt.Errorf("clear monitor alert channels: %w", err)
		}
		bound, err := bindOwnedAlertChannelsTx(ctx, tx, m.ID, m.UserID, *channelIDs)
		if err != nil {
			return err
		}
		m.AlertChannelIDs = bound
	}

	return tx.Commit(ctx)
}

func (r *MonitorRepository) SetEnabled(ctx context.Context, monitorID, userID uuid.UUID, enabled bool) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	query := `
		UPDATE monitors
		SET is_active = $1,
		    status = CASE WHEN $1 = FALSE THEN 'PENDING'::monitor_status ELSE status END,
		    consecutive_failures = CASE WHEN $1 = FALSE THEN 0 ELSE consecutive_failures END,
		    consecutive_successes = CASE WHEN $1 = FALSE THEN 0 ELSE consecutive_successes END,
		    next_check_at = CASE WHEN $1 = TRUE THEN NOW() ELSE next_check_at END,
		    updated_at = NOW()
		WHERE id = $2 AND user_id = $3;
	`
	res, err := tx.Exec(ctx, query, enabled, monitorID, userID)
	if err != nil {
		return fmt.Errorf("failed to update monitor status: %w", err)
	}
	if res.RowsAffected() == 0 {
		return ErrMonitorNotFound
	}

	if !enabled {
		// Resolve any active incidents cleanly when a monitor is paused so stale OPEN rows never wedge future alerting.
		rows, err := tx.Query(ctx, `
			UPDATE incidents
			SET status = 'RESOLVED'::incident_status,
			    resolved_at = NOW(),
			    duration_seconds = GREATEST(0, EXTRACT(EPOCH FROM (NOW() - started_at))::INTEGER),
			    updated_at = NOW()
			WHERE monitor_id = $1 AND status IN ('OPEN', 'ACKNOWLEDGED')
			RETURNING id;
		`, monitorID)
		if err != nil {
			return fmt.Errorf("resolve incidents on pause: %w", err)
		}
		resolvedIDs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (uuid.UUID, error) {
			var id uuid.UUID
			err := row.Scan(&id)
			return id, err
		})
		if err != nil {
			return fmt.Errorf("collect resolved incidents: %w", err)
		}
		for _, incID := range resolvedIDs {
			if _, err := tx.Exec(ctx, `
				INSERT INTO incident_updates (incident_id, status, message)
				VALUES ($1, 'RESOLVED'::incident_update_status, 'Monitor paused by user');
			`, incID); err != nil {
				return fmt.Errorf("insert pause incident update: %w", err)
			}
		}
	}

	return tx.Commit(ctx)
}

func (r *MonitorRepository) Delete(ctx context.Context, monitorID, userID uuid.UUID) error {
	res, err := r.db.Exec(ctx, "DELETE FROM monitors WHERE id = $1 AND user_id = $2;", monitorID, userID)
	if err != nil {
		return fmt.Errorf("failed to delete monitor: %w", err)
	}
	if res.RowsAffected() == 0 {
		return ErrMonitorNotFound
	}
	return nil
}

func (r *MonitorRepository) GetResults(ctx context.Context, monitorID, userID uuid.UUID, page, limit int) ([]models.Heartbeat, int, error) {
	var exists bool
	err := r.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM monitors WHERE id = $1 AND user_id = $2);", monitorID, userID).Scan(&exists)
	if err != nil {
		return nil, 0, fmt.Errorf("check monitor ownership: %w", err)
	}
	if !exists {
		return nil, 0, ErrMonitorNotFound
	}

	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 50
	}
	offset := (page - 1) * limit

	var total int
	if err := r.db.QueryRow(ctx, "SELECT COUNT(*) FROM heartbeats WHERE monitor_id = $1;", monitorID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count heartbeats: %w", err)
	}

	query := `
		SELECT id, monitor_id, status, status_code, response_time_ms,
		       dns_lookup_ms, tcp_connect_ms, tls_handshake_ms,
		       error_message, region, checked_at, job_id
		FROM heartbeats
		WHERE monitor_id = $1
		ORDER BY checked_at DESC
		LIMIT $2 OFFSET $3;
	`
	rows, err := r.db.Query(ctx, query, monitorID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query heartbeats: %w", err)
	}
	defer rows.Close()

	var heartbeats []models.Heartbeat
	for rows.Next() {
		var h models.Heartbeat
		var errMsg *string
		var statusCode *int
		err := rows.Scan(
			&h.ID,
			&h.MonitorID,
			&h.Status,
			&statusCode,
			&h.ResponseTimeMs,
			&h.DNSLookupMs,
			&h.TCPConnectMs,
			&h.TLSHandshakeMs,
			&errMsg,
			&h.Region,
			&h.CheckedAt,
			&h.JobID,
		)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to scan heartbeat: %w", err)
		}
		if errMsg != nil {
			h.ErrorMessage = *errMsg
		}
		if statusCode != nil {
			h.StatusCode = *statusCode
		}
		heartbeats = append(heartbeats, h)
	}

	return heartbeats, total, rows.Err()
}

func (r *MonitorRepository) GetIncidents(ctx context.Context, monitorID, userID uuid.UUID, page, limit int) ([]models.Incident, int, error) {
	var exists bool
	err := r.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM monitors WHERE id = $1 AND user_id = $2);", monitorID, userID).Scan(&exists)
	if err != nil {
		return nil, 0, fmt.Errorf("check monitor ownership: %w", err)
	}
	if !exists {
		return nil, 0, ErrMonitorNotFound
	}

	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	offset := (page - 1) * limit

	var total int
	if err := r.db.QueryRow(ctx, "SELECT COUNT(*) FROM incidents WHERE monitor_id = $1;", monitorID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("failed to count incidents: %w", err)
	}

	query := `
		SELECT i.id, i.monitor_id, m.name, i.status, i.cause_summary,
		       i.started_at, i.resolved_at, i.duration_seconds, i.created_at, i.updated_at
		FROM incidents i
		JOIN monitors m ON m.id = i.monitor_id
		WHERE i.monitor_id = $1
		ORDER BY i.started_at DESC
		LIMIT $2 OFFSET $3;
	`
	rows, err := r.db.Query(ctx, query, monitorID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to query incidents: %w", err)
	}
	defer rows.Close()

	var incidents []models.Incident
	var incidentIDs []uuid.UUID
	for rows.Next() {
		var inc models.Incident
		var cause *string
		err := rows.Scan(
			&inc.ID,
			&inc.MonitorID,
			&inc.MonitorName,
			&inc.Status,
			&cause,
			&inc.StartedAt,
			&inc.ResolvedAt,
			&inc.DurationSeconds,
			&inc.CreatedAt,
			&inc.UpdatedAt,
		)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to scan incident: %w", err)
		}
		if cause != nil {
			inc.CauseSummary = *cause
		}
		incidents = append(incidents, inc)
		incidentIDs = append(incidentIDs, inc.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	if len(incidentIDs) > 0 {
		upRows, err := r.db.Query(ctx, `
			SELECT id, incident_id, status, message, created_at
			FROM incident_updates
			WHERE incident_id = ANY($1)
			ORDER BY created_at ASC, id ASC;
		`, incidentIDs)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to query incident updates: %w", err)
		}
		defer upRows.Close()

		updatesByIncident := make(map[uuid.UUID][]models.IncidentUpdate, len(incidentIDs))
		for upRows.Next() {
			var u models.IncidentUpdate
			if err := upRows.Scan(&u.ID, &u.IncidentID, &u.Status, &u.Message, &u.CreatedAt); err != nil {
				return nil, 0, fmt.Errorf("failed to scan incident update: %w", err)
			}
			updatesByIncident[u.IncidentID] = append(updatesByIncident[u.IncidentID], u)
		}
		if err := upRows.Err(); err != nil {
			return nil, 0, err
		}
		for i := range incidents {
			incidents[i].Updates = updatesByIncident[incidents[i].ID]
		}
	}

	return incidents, total, nil
}

func (r *MonitorRepository) AcknowledgeIncident(ctx context.Context, monitorID, incidentID, userID uuid.UUID, message string) (*models.Incident, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var inc models.Incident
	var cause *string
	err = tx.QueryRow(ctx, `
		UPDATE incidents i
		SET status = CASE WHEN i.status = 'OPEN' THEN 'ACKNOWLEDGED'::incident_status ELSE i.status END,
		    updated_at = NOW()
		FROM monitors m
		WHERE i.id = $1
		  AND i.monitor_id = $2
		  AND m.id = i.monitor_id
		  AND m.user_id = $3
		RETURNING i.id, i.monitor_id, m.name, i.status, i.cause_summary,
		          i.started_at, i.resolved_at, i.duration_seconds, i.created_at, i.updated_at;
	`, incidentID, monitorID, userID).Scan(
		&inc.ID,
		&inc.MonitorID,
		&inc.MonitorName,
		&inc.Status,
		&cause,
		&inc.StartedAt,
		&inc.ResolvedAt,
		&inc.DurationSeconds,
		&inc.CreatedAt,
		&inc.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrIncidentNotFound
		}
		return nil, fmt.Errorf("acknowledge incident: %w", err)
	}
	if cause != nil {
		inc.CauseSummary = *cause
	}

	if message == "" {
		message = "Incident acknowledged by operator"
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO incident_updates (incident_id, status, message)
		VALUES ($1, 'INVESTIGATING'::incident_update_status, $2);
	`, incidentID, message); err != nil {
		return nil, fmt.Errorf("insert acknowledgement update: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit acknowledgement: %w", err)
	}
	return &inc, nil
}

func (r *MonitorRepository) GetDashboardSummary(ctx context.Context, userID uuid.UUID) (*models.DashboardSummary, error) {
	query := `
		SELECT
			COUNT(*) AS total,
			COUNT(*) FILTER (WHERE status = 'UP') AS healthy,
			COUNT(*) FILTER (WHERE status = 'DEGRADED') AS degraded,
			COUNT(*) FILTER (WHERE status = 'DOWN') AS down,
			COUNT(*) FILTER (WHERE is_active = FALSE) AS paused,
			COALESCE(ROUND(AVG(uptime_24h), 2), 100.0) AS avg_uptime,
			COALESCE(AVG(avg_response_time_ms)::INTEGER, 0) AS avg_latency
		FROM monitors
		WHERE user_id = $1;
	`

	var s models.DashboardSummary
	err := r.db.QueryRow(ctx, query, userID).Scan(
		&s.TotalMonitors,
		&s.HealthyMonitors,
		&s.DegradedMonitors,
		&s.DownMonitors,
		&s.PausedMonitors,
		&s.AvgUptime24h,
		&s.AvgResponseTimeMs,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to calculate dashboard summary: %w", err)
	}

	incidentQuery := `
		SELECT COUNT(*)
		FROM incidents i
		JOIN monitors m ON m.id = i.monitor_id
		WHERE m.user_id = $1 AND i.status IN ('OPEN', 'ACKNOWLEDGED');
	`
	if err := r.db.QueryRow(ctx, incidentQuery, userID).Scan(&s.ActiveIncidents); err != nil {
		return nil, fmt.Errorf("failed to count active incidents: %w", err)
	}

	return &s, nil
}

func (r *MonitorRepository) ListAlertChannels(ctx context.Context, userID uuid.UUID) ([]models.AlertChannel, error) {
	query := `
		SELECT id, user_id, type, name, config, is_enabled, created_at, updated_at
		FROM alert_channels
		WHERE user_id = $1
		ORDER BY created_at DESC;
	`
	rows, err := r.db.Query(ctx, query, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to query alert channels: %w", err)
	}
	defer rows.Close()

	var channels []models.AlertChannel
	for rows.Next() {
		var ch models.AlertChannel
		if err := rows.Scan(&ch.ID, &ch.UserID, &ch.Type, &ch.Name, &ch.Config, &ch.IsEnabled, &ch.CreatedAt, &ch.UpdatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan alert channel: %w", err)
		}
		channels = append(channels, ch)
	}
	return channels, rows.Err()
}

func (r *MonitorRepository) GetAlertChannelByIDAndUserID(ctx context.Context, channelID, userID uuid.UUID) (*models.AlertChannel, error) {
	var ch models.AlertChannel
	err := r.db.QueryRow(ctx, `
		SELECT id, user_id, type, name, config, is_enabled, created_at, updated_at
		FROM alert_channels
		WHERE id = $1 AND user_id = $2;
	`, channelID, userID).Scan(&ch.ID, &ch.UserID, &ch.Type, &ch.Name, &ch.Config, &ch.IsEnabled, &ch.CreatedAt, &ch.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrAlertChannelNotFound
		}
		return nil, fmt.Errorf("query alert channel: %w", err)
	}
	return &ch, nil
}

func (r *MonitorRepository) CreateAlertChannel(ctx context.Context, ch *models.AlertChannel) error {
	query := `
		INSERT INTO alert_channels (id, user_id, type, name, config, is_enabled)
		VALUES ($1, $2, $3::alert_channel_type, $4, $5, $6)
		RETURNING created_at, updated_at;
	`
	return r.db.QueryRow(ctx, query, ch.ID, ch.UserID, ch.Type, ch.Name, ch.Config, ch.IsEnabled).Scan(&ch.CreatedAt, &ch.UpdatedAt)
}

func (r *MonitorRepository) UpdateAlertChannel(ctx context.Context, ch *models.AlertChannel) error {
	err := r.db.QueryRow(ctx, `
		UPDATE alert_channels
		SET name = $1,
		    config = $2,
		    is_enabled = $3,
		    updated_at = NOW()
		WHERE id = $4 AND user_id = $5
		RETURNING updated_at;
	`, ch.Name, ch.Config, ch.IsEnabled, ch.ID, ch.UserID).Scan(&ch.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAlertChannelNotFound
		}
		return fmt.Errorf("update alert channel: %w", err)
	}
	return nil
}

func (r *MonitorRepository) DeleteAlertChannel(ctx context.Context, channelID, userID uuid.UUID) error {
	res, err := r.db.Exec(ctx, "DELETE FROM alert_channels WHERE id = $1 AND user_id = $2;", channelID, userID)
	if err != nil {
		return fmt.Errorf("failed to delete alert channel: %w", err)
	}
	if res.RowsAffected() == 0 {
		return ErrAlertChannelNotFound
	}
	return nil
}
