-- Migration 000020: Add events timestamp and filter-dimension indexes (T3-26, U3-26-01).
CREATE INDEX IF NOT EXISTS idx_events_occurred_at
    ON events (COALESCE(end_time, start_time) DESC, event_id ASC);

CREATE INDEX IF NOT EXISTS idx_events_camera_occurred_at
    ON events (camera_id, COALESCE(end_time, start_time) DESC, event_id ASC);

CREATE INDEX IF NOT EXISTS idx_events_filter_dims
    ON events (camera_id, event_type_id, zone_version_id);
