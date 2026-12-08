-- Restore the whole-camera dwell metric for user limits. Only Part 2's dictionary
-- changes; user rules (threshold_overrides, Part 3's to write) and baselines,
-- events and anomalies are never touched.
BEGIN;
LOCK TABLE event_type_metrics IN SHARE ROW EXCLUSIVE MODE;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM event_types WHERE event_type_id = 1 AND code = 'loitering') THEN
        RAISE EXCEPTION 'Dwell metric rollback blocked: event type 1 is not loitering; no records were changed. Review the event type dictionary before retrying.';
    END IF;
END $$;

INSERT INTO event_type_metrics (event_type_id, metric_name, unit, limit_without_baseline)
VALUES (1, 'stationary_duration', 'seconds', true)
ON CONFLICT (event_type_id, metric_name) DO NOTHING;

COMMIT;
