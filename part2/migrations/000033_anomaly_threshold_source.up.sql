-- Migration 000033: where an anomaly's threshold came from.
--
-- A user can replace the threshold of a baseline in the dashboard (T3-24).
-- Part 2 then flags against the user's threshold, but the anomaly row only had
-- the threshold itself, so the dashboard called it the usual maximum. Part 2
-- now stores the origin with the anomaly, as it was when the event was flagged:
-- a later change of the rule does not rewrite it.
--
-- threshold_source: 'default' is the rule's own threshold for the baseline;
--   'p95', 'p99' and 'value' are the mode of the user's rule that replaced it.
--   NULL for an anomaly without a threshold, and for rows written before this
--   migration.
-- default_threshold: the rule's own threshold for the baseline at that time,
--   in the unit of threshold_value. NULL when no baseline had been learned.
ALTER TABLE anomalies
    ADD COLUMN threshold_source  TEXT,
    ADD COLUMN default_threshold DOUBLE PRECISION,
    ADD CONSTRAINT anomalies_threshold_source
        CHECK (threshold_source IS NULL OR threshold_source IN ('default', 'p95', 'p99', 'value'));
