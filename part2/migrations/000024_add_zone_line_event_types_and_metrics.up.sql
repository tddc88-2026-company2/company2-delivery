-- Migration 000024: Zone entry, zone exit and line crossing as boolean events
-- (T2-26, T2-27, T2-28), and the metrics a user can set a limit
-- for before a baseline exists (T3-31).
--
-- IDs 18 to 20 leave 17 to posture_change (T2-23), which comes in a
-- later migration; the IDs do not depend on the order.
BEGIN;
LOCK TABLE event_types IN SHARE ROW EXCLUSIVE MODE;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM event_types existing
        JOIN (VALUES (18::SMALLINT, 'entered_zone'), (19::SMALLINT, 'exited_zone'),
                     (20::SMALLINT, 'line_crossed')) AS wanted (id, code)
          ON (existing.event_type_id = wanted.id AND existing.code <> wanted.code)
          OR (existing.code = wanted.code AND existing.event_type_id <> wanted.id)
    ) THEN
        RAISE EXCEPTION 'Zone and line event type migration blocked: existing ID/code mapping conflicts with the standard dictionary; no records were overwritten. Review mapping and references before retrying.';
    END IF;
END $$;

-- Each is flagged when it happens; the user can turn that off per camera, zone,
-- weekday, time and object class in the dashboard (T3-24). Entry and exit are
-- separate types so that they can be flagged separately.
INSERT INTO event_types (event_type_id, code, display_name, description, category, is_boolean)
VALUES
    (18, 'entered_zone', 'Zone entry', 'Object enters a zone', 'micro_event', true),
    (19, 'exited_zone', 'Zone exit', 'Object leaves a zone', 'micro_event', true),
    (20, 'line_crossed', 'Line crossing', 'Object crosses a line', 'micro_event', true)
ON CONFLICT (event_type_id) DO NOTHING;

SELECT setval(pg_get_serial_sequence('event_types', 'event_type_id'),
    GREATEST((SELECT max(event_type_id) FROM event_types),
             (SELECT last_value FROM event_types_event_type_id_seq)), true);

-- The combined zone entry/exit type (5) is replaced by 18 and 19. Dictionary
-- rows are never deleted (events and test fixtures refer to them), so it stays
-- as a type that nothing writes or flags any more.
UPDATE event_types
SET is_boolean = false,
    description = 'Replaced by entered_zone and exited_zone (migration 000024); no longer written'
WHERE code = 'zone_cross';

-- The measured metrics of the event types whose threshold a user can set, and
-- their units, so the dashboard can offer a limit before Part 2 has learned a
-- baseline. Part 2's rules (part2/internal/processor) are the source; a Go test
-- checks that every rule is listed here. limit_without_baseline is false where
-- the measure needs the baseline itself, such as a direction's deviation from
-- the usual direction: the limit applies once a baseline exists.
CREATE TABLE event_type_metrics (
    event_type_id          SMALLINT NOT NULL REFERENCES event_types (event_type_id),
    -- The metric_name of the event type's baselines. After-hours loitering's
    -- baselines add the operating hours, as in after_hours_dwell_duration_22-06.
    metric_name            TEXT     NOT NULL,
    unit                   TEXT     NOT NULL,
    limit_without_baseline BOOLEAN  NOT NULL DEFAULT true,
    PRIMARY KEY (event_type_id, metric_name)
);

INSERT INTO event_type_metrics (event_type_id, metric_name, unit, limit_without_baseline)
SELECT et.event_type_id, m.metric_name, m.unit, m.limit_without_baseline
FROM (VALUES
    ('loitering', 'stationary_duration', 'seconds', true),
    ('loitering', 'zone_dwell_duration', 'seconds', true),
    ('fast_movement', 'top_speed', 'normalised_image_units_per_s', true),
    ('suspected_collision', 'acceleration_magnitude', 'normalised_image_units_per_s2', true),
    ('sudden_movement', 'positive_acceleration', 'normalised_image_units_per_s2', true),
    ('sudden_direction_change', 'lateral_jerk', 'normalised_image_units_per_s3', true),
    ('after_hours_loitering', 'after_hours_dwell_duration', 'seconds', true),
    ('unusual_direction', 'direction_of_travel', 'degrees', false)
) AS m (code, metric_name, unit, limit_without_baseline)
JOIN event_types et ON et.code = m.code;

COMMIT;
