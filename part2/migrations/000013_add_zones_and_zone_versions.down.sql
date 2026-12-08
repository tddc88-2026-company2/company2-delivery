-- Migration 000013 rollback: remove zones, zone_versions, lines, and line_versions

-- Detach any anomalies referencing zone-specific baselines before removing those baselines,
-- so live anomaly alarms are preserved while restoring the whole-camera exclusion constraint.
UPDATE anomalies
SET baseline_id = NULL
WHERE baseline_id IN (
    SELECT baseline_id FROM baselines WHERE zone_version_id IS NOT NULL
);

DELETE FROM baselines WHERE zone_version_id IS NOT NULL;

ALTER TABLE baselines DROP CONSTRAINT IF EXISTS baselines_context_excl;

-- Restore previous whole-camera exclusion constraint
ALTER TABLE baselines ADD CONSTRAINT baselines_camera_id_channel_id_object_type_event_type_id_m_excl EXCLUDE USING gist (
    camera_id WITH =, channel_id WITH =, object_type WITH =, event_type_id WITH =,
    metric_name WITH =, weekday WITH =, time_slot WITH =,
    tstzrange(valid_from, valid_to) WITH &&
);

ALTER TABLE events DROP COLUMN IF EXISTS line_version_id;
ALTER TABLE events DROP COLUMN IF EXISTS zone_version_id;
ALTER TABLE baselines DROP COLUMN IF EXISTS zone_version_id;

DROP TABLE IF EXISTS line_versions;
DROP TABLE IF EXISTS lines;
DROP TABLE IF EXISTS zone_versions;
DROP TABLE IF EXISTS zones;
