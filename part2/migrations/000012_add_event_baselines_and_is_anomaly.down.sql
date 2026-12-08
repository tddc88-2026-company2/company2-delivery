-- Migration 000012 Rollback: Drop event_baselines and remove is_anomaly column.

DROP TABLE IF EXISTS event_baselines;
DROP INDEX IF EXISTS idx_events_is_anomaly;
ALTER TABLE events DROP COLUMN IF EXISTS is_anomaly;

