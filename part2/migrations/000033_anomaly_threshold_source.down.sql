ALTER TABLE anomalies
    DROP CONSTRAINT IF EXISTS anomalies_threshold_source,
    DROP COLUMN IF EXISTS default_threshold,
    DROP COLUMN IF EXISTS threshold_source;
