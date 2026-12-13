-- PulseWatch Database Migration: 010_hardening_constraints_and_indexes.down.sql
-- Description: Revert 010 constraints, indexes, notification_receipts lease columns, and restore 009 state.

DROP INDEX IF EXISTS idx_notification_receipts_delivered_at;
ALTER TABLE notification_receipts
    DROP COLUMN IF EXISTS locked_until,
    DROP COLUMN IF EXISTS status;

DROP INDEX IF EXISTS idx_auth_outbox_published_at;
DROP INDEX IF EXISTS idx_auth_outbox_pending_ready;
CREATE INDEX IF NOT EXISTS idx_auth_outbox_pending
    ON auth_outbox_events (status, created_at ASC)
    WHERE status = 'PENDING';

CREATE OR REPLACE VIEW v_monitor_dashboard_summary AS
SELECT 
    m.id,
    m.user_id,
    m.name,
    m.url,
    m.method,
    m.interval_seconds,
    m.timeout_seconds,
    m.failure_threshold,
    m.recovery_threshold,
    m.consecutive_failures,
    m.consecutive_successes,
    m.status,
    m.is_active,
    m.ssl_check_enabled,
    m.last_checked_at,
    m.next_check_at,
    m.uptime_24h,
    m.uptime_7d,
    m.uptime_30d,
    m.avg_response_time_ms,
    (
        SELECT COUNT(*)
        FROM incidents i
        WHERE i.monitor_id = m.id AND i.status = 'OPEN'
    ) AS open_incidents_count
FROM monitors m;

CREATE INDEX IF NOT EXISTS idx_users_email ON users(email);
CREATE INDEX IF NOT EXISTS idx_refresh_tokens_hash ON refresh_tokens(token_hash);
CREATE INDEX IF NOT EXISTS idx_email_verification_tokens_hash ON email_verification_tokens(token_hash);
CREATE INDEX IF NOT EXISTS idx_password_reset_tokens_hash ON password_reset_tokens(token_hash);

DROP INDEX IF EXISTS idx_users_email_lower;

DROP INDEX IF EXISTS idx_incidents_active_unique;
CREATE INDEX IF NOT EXISTS idx_incidents_active
    ON incidents(monitor_id, status)
    WHERE status IN ('OPEN', 'ACKNOWLEDGED');

DROP INDEX IF EXISTS idx_heartbeats_job_id_unique;
CREATE INDEX IF NOT EXISTS idx_heartbeats_job_id
    ON heartbeats(job_id)
    WHERE job_id IS NOT NULL;
