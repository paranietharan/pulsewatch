-- PulseWatch Database Migration: 006_create_auth_and_outbox_tables.down.sql
-- Description: Drop notification receipts, transactional outbox, and auth token tables

DROP TABLE IF EXISTS notification_receipts CASCADE;
DROP TABLE IF EXISTS auth_outbox_events CASCADE;
DROP TABLE IF EXISTS password_reset_tokens CASCADE;
DROP TABLE IF EXISTS email_verification_tokens CASCADE;
DROP TABLE IF EXISTS refresh_tokens CASCADE;
