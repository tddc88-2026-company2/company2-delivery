DROP FUNCTION IF EXISTS threshold_override_for(
    SMALLINT, UUID, TEXT, UUID, TEXT, TEXT, SMALLINT, SMALLINT, TIMESTAMPTZ
);
DROP TABLE IF EXISTS threshold_overrides;
DROP INDEX IF EXISTS idx_baselines_active_event_type;
ALTER TABLE baselines DROP COLUMN IF EXISTS default_threshold;
ALTER TABLE event_types DROP COLUMN IF EXISTS is_boolean;
