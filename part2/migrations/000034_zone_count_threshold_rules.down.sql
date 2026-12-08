-- Roll back migration 000034: the zone count detectors no longer read the
-- user's threshold rules. Only Part 2's dictionary and its own baselines
-- change; user rules (threshold_overrides, Part 3's to write), events and
-- anomalies are never touched. Rules saved for event types 12 to 14 stay and
-- match nothing until the migration runs again. The object_type attribute that
-- the up migration added to earlier type-12 events is left in place; Part 2
-- writes it on new events anyway, and only the occurrence-rate baselines of
-- boolean event types read it.
BEGIN;
LOCK TABLE event_types IN SHARE ROW EXCLUSIVE MODE;
LOCK TABLE event_type_metrics IN SHARE ROW EXCLUSIVE MODE;

DO $$
BEGIN
    IF (SELECT count(*) FROM event_types
        WHERE (event_type_id, code) IN ((12, 'unexpected_object_class_in_zone'),
                                        (13, 'zone_occupancy'),
                                        (14, 'sudden_crowd_disappearance'))) <> 3 THEN
        RAISE EXCEPTION 'Zone count rules rollback blocked: event types 12 to 14 are not unexpected_object_class_in_zone, zone_occupancy and sudden_crowd_disappearance; no records were changed. Review the event type dictionary before retrying.';
    END IF;
END $$;

DELETE FROM event_type_metrics
WHERE (event_type_id = 13 AND metric_name = 'max_zone_occupancy')
   OR (event_type_id = 14 AND metric_name = 'crowd_disappearance_decrease');

UPDATE event_types SET is_boolean = false WHERE event_type_id = 12;

-- Nothing evaluates an unexpected class's occurrence rate any more.
UPDATE baselines SET valid_to = now()
WHERE event_type_id = 12 AND valid_to IS NULL;

-- Before the migration these baselines had no default threshold, and the
-- dashboard showed them as not adjustable.
UPDATE baselines SET default_threshold = NULL
WHERE event_type_id IN (13, 14) AND default_threshold IS NOT NULL;

COMMIT;
