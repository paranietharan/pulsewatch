-- PulseWatch Database Migration: 010_hardening_constraints_and_indexes.up.sql
-- Description: Enforce unique partial indexes for deduplication & active incidents,
--              add case-insensitive email index, optimize outbox & retention indexes,
--              add non-blocking lease columns to notification_receipts, and drop redundant indexes/views.

-- 1. Enforce unique job_id deduplication on heartbeats
DELETE FROM heartbeats a
USING heartbeats b
WHERE a.id > b.id
  AND a.job_id IS NOT NULL
  AND a.job_id = b.job_id;

DROP INDEX IF EXISTS idx_heartbeats_job_id;
CREATE UNIQUE INDEX IF NOT EXISTS idx_heartbeats_job_id_unique
    ON heartbeats(job_id)
    WHERE job_id IS NOT NULL;

-- 2. Enforce at most one active (OPEN / ACKNOWLEDGED) incident per monitor
WITH ranked_active AS (
    SELECT id,
           ROW_NUMBER() OVER (PARTITION BY monitor_id ORDER BY started_at DESC, id DESC) AS rn
    FROM incidents
    WHERE status IN ('OPEN', 'ACKNOWLEDGED')
)
UPDATE incidents
SET status = 'RESOLVED',
    resolved_at = COALESCE(resolved_at, NOW()),
    duration_seconds = COALESCE(duration_seconds, 0),
    updated_at = NOW()
WHERE id IN (SELECT id FROM ranked_active WHERE rn > 1);

DROP INDEX IF EXISTS idx_incidents_active;
CREATE UNIQUE INDEX IF NOT EXISTS idx_incidents_active_unique
    ON incidents(monitor_id)
    WHERE status IN ('OPEN', 'ACKNOWLEDGED');

-- 3. Case-insensitive functional unique index on users(LOWER(email))
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email_lower
    ON users (LOWER(email));

-- 4. Drop redundant indexes duplicating PostgreSQL UNIQUE constraints and unused dashboard view
DROP INDEX IF EXISTS idx_users_email;
DROP INDEX IF EXISTS idx_refresh_tokens_hash;
DROP INDEX IF EXISTS idx_email_verification_tokens_hash;
DROP INDEX IF EXISTS idx_password_reset_tokens_hash;
DROP VIEW IF EXISTS v_monitor_dashboard_summary;

-- 5. Optimize transactional outbox polling & retention cleanup indexes
DROP INDEX IF EXISTS idx_auth_outbox_pending;
CREATE INDEX IF NOT EXISTS idx_auth_outbox_pending_ready
    ON auth_outbox_events (ready_at ASC, created_at ASC, id ASC)
    WHERE status = 'PENDING';

CREATE INDEX IF NOT EXISTS idx_auth_outbox_published_at
    ON auth_outbox_events (published_at)
    WHERE status = 'PUBLISHED';

-- 6. Extend notification_receipts for two-phase non-blocking lease claims and TTL pruning
ALTER TABLE notification_receipts
    ADD COLUMN IF NOT EXISTS status VARCHAR(20) NOT NULL DEFAULT 'DELIVERED'
        CHECK (status IN ('SENDING', 'DELIVERED')),
    ADD COLUMN IF NOT EXISTS locked_until TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_notification_receipts_delivered_at
    ON notification_receipts (delivered_at);
