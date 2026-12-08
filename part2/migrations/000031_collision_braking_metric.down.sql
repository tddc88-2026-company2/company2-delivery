-- Restore the first collision definition's metric for user limits. Only Part 2's
-- dictionary changes; user rules (threshold_overrides, Part 3's to write) and
-- baselines, events and anomalies are never touched.
BEGIN;
LOCK TABLE event_type_metrics IN SHARE ROW EXCLUSIVE MODE;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM event_types WHERE event_type_id = 8 AND code = 'suspected_collision') THEN
        RAISE EXCEPTION 'Collision metric rollback blocked: event type 8 is not suspected_collision; no records were changed. Review the event type dictionary before retrying.';
    END IF;
END $$;

DELETE FROM event_type_metrics
WHERE event_type_id = 8 AND metric_name = 'braking_magnitude';

INSERT INTO event_type_metrics (event_type_id, metric_name, unit, limit_without_baseline)
VALUES (8, 'acceleration_magnitude', 'normalised_image_units_per_s2', true)
ON CONFLICT (event_type_id, metric_name) DO NOTHING;

UPDATE event_types
SET description = 'Acceleration magnitude of a tracked object, speeding up or braking, above its baseline P99'
WHERE event_type_id = 8 AND code = 'suspected_collision';

COMMIT;
