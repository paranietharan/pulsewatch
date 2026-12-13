-- PulseWatch Database Migration: 007_create_triggers.down.sql
-- Description: Drop updated_at triggers and trigger function

DROP TRIGGER IF EXISTS trg_alert_deliveries_updated_at ON alert_deliveries;
DROP TRIGGER IF EXISTS trg_alert_channels_updated_at ON alert_channels;
DROP TRIGGER IF EXISTS trg_incidents_updated_at ON incidents;
DROP TRIGGER IF EXISTS trg_monitors_updated_at ON monitors;
DROP TRIGGER IF EXISTS trg_users_updated_at ON users;
DROP FUNCTION IF EXISTS update_updated_at_column();
