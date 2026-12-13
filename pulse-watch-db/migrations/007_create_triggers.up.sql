-- PulseWatch Database Migration: 007_create_triggers.up.sql
-- Description: Automatic updated_at triggers for mutable tables

CREATE OR REPLACE FUNCTION update_updated_at_column()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = CURRENT_TIMESTAMP;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_users_updated_at ON users;
CREATE TRIGGER trg_users_updated_at
BEFORE UPDATE ON users
FOR EACH ROW
EXECUTE FUNCTION update_updated_at_column();

DROP TRIGGER IF EXISTS trg_monitors_updated_at ON monitors;
CREATE TRIGGER trg_monitors_updated_at
BEFORE UPDATE ON monitors
FOR EACH ROW
EXECUTE FUNCTION update_updated_at_column();

DROP TRIGGER IF EXISTS trg_incidents_updated_at ON incidents;
CREATE TRIGGER trg_incidents_updated_at
BEFORE UPDATE ON incidents
FOR EACH ROW
EXECUTE FUNCTION update_updated_at_column();

DROP TRIGGER IF EXISTS trg_alert_channels_updated_at ON alert_channels;
CREATE TRIGGER trg_alert_channels_updated_at
BEFORE UPDATE ON alert_channels
FOR EACH ROW
EXECUTE FUNCTION update_updated_at_column();

DROP TRIGGER IF EXISTS trg_alert_deliveries_updated_at ON alert_deliveries;
CREATE TRIGGER trg_alert_deliveries_updated_at
BEFORE UPDATE ON alert_deliveries
FOR EACH ROW
EXECUTE FUNCTION update_updated_at_column();
