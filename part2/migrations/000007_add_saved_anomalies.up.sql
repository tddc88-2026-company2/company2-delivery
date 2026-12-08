-- Migration 000007: Move saved status out of events, which Part 2 owns.
-- Part 3 stops using events.saved_at; existing saved states are not copied.
CREATE TABLE saved_anomalies (
    anomaly_id UUID PRIMARY KEY REFERENCES anomalies (anomaly_id) ON DELETE CASCADE,
    saved_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
