-- Migration 000040: Anomalies a user marked as normal.
-- An operator can mark an anomaly's event as normal from its detail panel.
-- Each of the event's anomalies then gets a row here, and Part 3 shows the
-- event as a normal event: it leaves the anomaly log, the counts and the
-- statistics, and is listed among all events as normal. Detection is not
-- affected; Part 2 never reads this table. Part 3 writes it and Part 2 never
-- does (AD-08), as with saved_anomalies. Deleting a row marks the anomaly as
-- an anomaly again, and a row goes with its anomaly.
CREATE TABLE normal_marked_anomalies (
    anomaly_id UUID PRIMARY KEY REFERENCES anomalies (anomaly_id) ON DELETE CASCADE,
    marked_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
