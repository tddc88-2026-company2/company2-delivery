-- Migration 000020 Rollback: Drop events timestamp and filter-dimension indexes.
DROP INDEX IF EXISTS idx_events_filter_dims;
DROP INDEX IF EXISTS idx_events_camera_occurred_at;
DROP INDEX IF EXISTS idx_events_occurred_at;
