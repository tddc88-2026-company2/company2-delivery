-- Migration 000037: Saved normal events.
-- A normal event, one without an anomaly, can be saved like an anomaly. Part 3
-- writes this table and Part 2 never does (AD-08), as with saved_anomalies.
-- Saved anomalies stay in saved_anomalies.
CREATE TABLE saved_events (
    event_id UUID PRIMARY KEY REFERENCES events (event_id) ON DELETE CASCADE,
    saved_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
