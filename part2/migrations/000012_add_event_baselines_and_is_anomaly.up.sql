-- Migration 000012: Add is_anomaly column to events and create event_baselines table (U2-19-01, U2-19-04).

-- 1. Add is_anomaly status to events table
ALTER TABLE events
    ADD COLUMN is_anomaly BOOLEAN NOT NULL DEFAULT FALSE;

CREATE INDEX idx_events_is_anomaly ON events (is_anomaly);

-- 2. Create event_baselines join table linking events to statistical baselines
CREATE TABLE event_baselines (
    event_id    UUID NOT NULL REFERENCES events (event_id) ON DELETE CASCADE,
    baseline_id UUID NOT NULL REFERENCES baselines (baseline_id) ON DELETE CASCADE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (event_id, baseline_id)
);

CREATE INDEX idx_event_baselines_baseline_id ON event_baselines (baseline_id);

-- 3. Backfill existing anomaly events and their baseline associations
UPDATE events e
SET is_anomaly = TRUE
WHERE EXISTS (
    SELECT 1 FROM anomalies a WHERE a.event_id = e.event_id
);

INSERT INTO event_baselines (event_id, baseline_id)
SELECT DISTINCT a.event_id, a.baseline_id
FROM anomalies a
WHERE a.baseline_id IS NOT NULL
ON CONFLICT (event_id, baseline_id) DO NOTHING;

