-- Migration 000031: a suspected collision is two tracks meeting while one of them
-- brakes above the P99 of its braking baseline (T2-04 v2, U2-04-05..08), no
-- longer one track's acceleration magnitude of any sign. The metric a user can set
-- a limit for (T3-31) follows: braking_magnitude replaces acceleration_magnitude.
-- Only Part 2's dictionary changes. threshold_overrides is Part 3's to write
-- (AD-08, AD-16), so a user rule saved on acceleration_magnitude is left as it is
-- and no longer matches collisions; rules without a metric keep applying.
-- Baselines, events and anomalies are not touched.
BEGIN;
LOCK TABLE event_type_metrics IN SHARE ROW EXCLUSIVE MODE;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM event_types WHERE event_type_id = 8 AND code = 'suspected_collision') THEN
        RAISE EXCEPTION 'Collision metric migration blocked: event type 8 is not suspected_collision; no records were changed. Review the event type dictionary before retrying.';
    END IF;
END $$;

DELETE FROM event_type_metrics
WHERE event_type_id = 8 AND metric_name = 'acceleration_magnitude';

INSERT INTO event_type_metrics (event_type_id, metric_name, unit, limit_without_baseline)
SELECT et.event_type_id, m.metric_name, m.unit, m.limit_without_baseline
FROM (VALUES
    ('suspected_collision', 'braking_magnitude', 'normalised_image_units_per_s2', true)
) AS m (code, metric_name, unit, limit_without_baseline)
JOIN event_types et ON et.code = m.code
ON CONFLICT (event_type_id, metric_name) DO NOTHING;

UPDATE event_types
SET description = 'Two tracked objects meet while one of them brakes above its baseline P99'
WHERE event_type_id = 8 AND code = 'suspected_collision';

COMMIT;
