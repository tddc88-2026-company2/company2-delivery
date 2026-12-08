-- Migration 000034: a user's threshold rules apply to the zone count detectors
-- (T3-24, T3-31): unusual zone occupancy (T2-20), sudden crowd
-- disappearance (T2-21) and unexpected object class in zone (T2-22).
--
-- Part 2's dictionary, its own baselines and the object_type attribute of
-- earlier type-12 events change: each such event with an anomaly gets the
-- anomaly's class in events.attributes. threshold_overrides is Part 3's to
-- write (AD-08, AD-16) and is not touched.
BEGIN;
LOCK TABLE event_types IN SHARE ROW EXCLUSIVE MODE;
LOCK TABLE event_type_metrics IN SHARE ROW EXCLUSIVE MODE;

DO $$
BEGIN
    IF (SELECT count(*) FROM event_types
        WHERE (event_type_id, code) IN ((12, 'unexpected_object_class_in_zone'),
                                        (13, 'zone_occupancy'),
                                        (14, 'sudden_crowd_disappearance'))) <> 3 THEN
        RAISE EXCEPTION 'Zone count rules migration blocked: event types 12 to 14 are not unexpected_object_class_in_zone, zone_occupancy and sudden_crowd_disappearance; no records were changed. Review the event type dictionary before retrying.';
    END IF;
END $$;

-- An unexpected class in a zone is flagged when it happens: a class enters a
-- zone where its usual maximum is 0. It has no value to compare, so a rule can
-- only flag it or not, like the other boolean events, and Part 2 learns how
-- often it happens (occurrence-rate baselines, T2-18).
UPDATE event_types SET is_boolean = true WHERE event_type_id = 12;

-- Its rate baselines and rules are per object class. Part 2 now stores the
-- class on the event; the earlier events get it from their anomaly.
UPDATE events e
SET attributes = e.attributes || jsonb_build_object('object_type', a.object_type)
FROM anomalies a
WHERE a.event_id = e.event_id
  AND e.event_type_id = 12
  AND NOT e.attributes ? 'object_type';

-- The counts a user can set a limit for, also before a baseline exists (T3-31):
-- the occupancy of a zone and the size of a drop in it within 20 seconds.
INSERT INTO event_type_metrics (event_type_id, metric_name, unit, limit_without_baseline)
SELECT et.event_type_id, m.metric_name, m.unit, m.limit_without_baseline
FROM (VALUES
    ('zone_occupancy', 'max_zone_occupancy', 'objects', true),
    ('sudden_crowd_disappearance', 'crowd_disappearance_decrease', 'objects_per_20s_window', true)
) AS m (code, metric_name, unit, limit_without_baseline)
JOIN event_types et ON et.code = m.code
ON CONFLICT (event_type_id, metric_name) DO NOTHING;

-- The detectors' own threshold is the P99, which Part 2 now writes with each
-- new baseline. The active baselines get it here so the dashboard offers the
-- rule at once. Zone occupancy evaluates only a P99 above 0; a P99 of 0 is the
-- unexpected class detector's, which has no threshold.
UPDATE baselines
SET default_threshold = (statistics ->> 'p99')::DOUBLE PRECISION
WHERE valid_to IS NULL
  AND default_threshold IS NULL
  AND statistics ? 'p99'
  AND (
      (event_type_id = 13 AND (statistics ->> 'p99')::DOUBLE PRECISION > 0)
      OR event_type_id = 14
  );

COMMIT;
