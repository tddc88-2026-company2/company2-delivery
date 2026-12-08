ALTER TABLE anomalies
    DROP CONSTRAINT IF EXISTS anomalies_severity,
    DROP COLUMN IF EXISTS severity;

ALTER TABLE threshold_overrides
    DROP CONSTRAINT IF EXISTS threshold_overrides_severity,
    DROP COLUMN IF EXISTS severity;

ALTER TABLE event_types
    DROP CONSTRAINT IF EXISTS event_types_default_severity,
    DROP COLUMN IF EXISTS default_severity;
