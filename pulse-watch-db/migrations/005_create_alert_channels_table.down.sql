-- PulseWatch Database Migration: 005_create_alert_channels_table.down.sql
-- Description: Drop alert deliveries, monitor alert channel associations, alert channels, and ENUM type

DROP TABLE IF EXISTS alert_deliveries CASCADE;
DROP TABLE IF EXISTS monitor_alert_channels CASCADE;
DROP TABLE IF EXISTS alert_channels CASCADE;
DROP TYPE IF EXISTS alert_channel_type;
