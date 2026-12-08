-- Migration 000032: dwell is measured only inside configured zones (U2-05-07).
-- Part 2 no longer evaluates the whole-camera track duration, so its metric
-- stationary_duration is no longer one a user can set a limit for (T3-31);
-- zone_dwell_duration stays. Only Part 2's dictionary changes. threshold_overrides
-- is Part 3's to write (AD-08, AD-16), so a user rule saved on stationary_duration
-- is left as it is and matches nothing; rules without a metric keep applying.
-- Baselines, events and anomalies are not touched.
BEGIN;
LOCK TABLE event_type_metrics IN SHARE ROW EXCLUSIVE MODE;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM event_types WHERE event_type_id = 1 AND code = 'loitering') THEN
        RAISE EXCEPTION 'Dwell metric migration blocked: event type 1 is not loitering; no records were changed. Review the event type dictionary before retrying.';
    END IF;
END $$;

DELETE FROM event_type_metrics
WHERE event_type_id = 1 AND metric_name = 'stationary_duration';

COMMIT;
