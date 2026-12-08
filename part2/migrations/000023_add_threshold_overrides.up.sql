-- Migration 000023: Threshold rules set by the user (T3-24, design decision AD-16).
--
-- Part 3 writes threshold_overrides when a user changes the anomaly threshold
-- of one or many baselines; Part 2 only reads them. A rule never changes a
-- calculated baseline: Part 2 keeps recalculating baselines as usual and applies
-- the rule on top when it evaluates an observation.
--
-- The posture change event type comes in a later migration, which marks
-- it boolean itself; the UPDATE below marks it too if it already exists.

-- Boolean events are flagged when they happen, not compared with a threshold:
-- bags, zone entry/exit, posture change, and line crossed when it exists. A
-- rule can only turn their flagging on or off. A new boolean anomaly sets this
-- in the migration that seeds its event type.
ALTER TABLE event_types ADD COLUMN is_boolean BOOLEAN NOT NULL DEFAULT false;

UPDATE event_types
SET is_boolean = true
WHERE code IN ('left_behind', 'handover', 'bag_picked_up', 'zone_cross', 'posture_change');

-- The threshold Part 2's own rule uses for this baseline, such as its P99,
-- written by Part 2 with the baseline. NULL when the rule does not evaluate
-- the baseline, for example with too little data, and for rate baselines.
ALTER TABLE baselines ADD COLUMN default_threshold DOUBLE PRECISION;

-- The active baselines get the threshold their rule uses today (ThresholdFor
-- in part2/internal/processor), so the dashboard can show it at once. Part 2
-- writes it for new baselines and corrects it when it next evaluates one.
UPDATE baselines b
SET default_threshold = (b.statistics ->> t.percentile)::DOUBLE PRECISION
FROM (VALUES
    (1::SMALLINT, 'p99'),  -- loitering, all classes
    (7::SMALLINT, 'p95'),  -- fast movement
    (8::SMALLINT, 'p99'),  -- suspected collision
    (9::SMALLINT, 'p95'),  -- sudden movement
    (11::SMALLINT, 'p95'), -- sudden direction change
    (15::SMALLINT, 'p95')  -- after-hours loitering
) AS t (event_type_id, percentile)
WHERE b.event_type_id = t.event_type_id
  AND b.valid_to IS NULL
  AND b.statistics ? t.percentile;

-- Unusual direction is only evaluated where the history has a usual direction
-- (DIRECTION_MIN_RESULTANT_LENGTH, 0.2 by default) and some spread.
UPDATE baselines
SET default_threshold = (statistics ->> 'p99')::DOUBLE PRECISION
WHERE event_type_id = 16
  AND valid_to IS NULL
  AND (statistics ->> 'resultant_length')::DOUBLE PRECISION >= 0.2
  AND (statistics ->> 'p99')::DOUBLE PRECISION > 0;

-- The Baselines view lists and counts the active baselines by event type.
CREATE INDEX idx_baselines_active_event_type
    ON baselines (event_type_id, camera_id)
    WHERE valid_to IS NULL;

-- One rule. It names one event type and, optionally, which baselines of it:
-- a camera, a channel, a zone or only outside zones, an object type, a metric,
-- weekdays and a range of half-hour slots. NULL means all.
--
-- mode:
--   default  the event type's own threshold, as without any rule
--   p95/p99  the baseline's 95th or 99th percentile
--   value    the value, in the baseline's unit
--   flag     boolean events: flag them (the default)
--   ignore   do not flag: the events are still stored as normal events
--
-- A rule is never deleted or edited. A change closes it (valid_to) and adds a
-- new one, so earlier thresholds stay known.
CREATE TABLE threshold_overrides (
    override_id   UUID             PRIMARY KEY DEFAULT gen_random_uuid(),
    event_type_id SMALLINT         NOT NULL REFERENCES event_types (event_type_id),
    camera_id     UUID             REFERENCES cameras (camera_id),
    channel_id    TEXT,
    zone_id       UUID             REFERENCES zones (zone_id),
    outside_zones BOOLEAN          NOT NULL DEFAULT false,
    object_type   TEXT,
    metric_name   TEXT,
    -- ISO weekdays, 1 = Monday to 7 = Sunday.
    weekdays      SMALLINT[],
    -- The first and last half-hour slot, both included, 0 to 47.
    slot_from     SMALLINT,
    slot_to       SMALLINT,
    mode          TEXT             NOT NULL,
    value         DOUBLE PRECISION,
    -- Who made the rule: a user in the dashboard, or a later AI feature.
    source        TEXT             NOT NULL DEFAULT 'manual',
    created_at    TIMESTAMPTZ      NOT NULL DEFAULT now(),
    valid_from    TIMESTAMPTZ      NOT NULL DEFAULT now(),
    valid_to      TIMESTAMPTZ,

    CONSTRAINT threshold_overrides_channel_needs_camera CHECK (
        channel_id IS NULL OR camera_id IS NOT NULL
    ),
    CONSTRAINT threshold_overrides_one_zone_choice CHECK (
        NOT (outside_zones AND zone_id IS NOT NULL)
    ),
    CONSTRAINT threshold_overrides_weekdays CHECK (
        weekdays IS NULL OR (
            cardinality(weekdays) BETWEEN 1 AND 7
            AND weekdays <@ ARRAY[1, 2, 3, 4, 5, 6, 7]::SMALLINT[]
        )
    ),
    CONSTRAINT threshold_overrides_slots CHECK (
        (slot_from IS NULL) = (slot_to IS NULL)
        AND (slot_from IS NULL OR (0 <= slot_from AND slot_from <= slot_to AND slot_to <= 47))
    ),
    CONSTRAINT threshold_overrides_mode CHECK (
        mode IN ('default', 'p95', 'p99', 'value', 'flag', 'ignore')
    ),
    -- A value only with mode value, and then a positive finite number.
    CONSTRAINT threshold_overrides_value CHECK (
        (mode = 'value') = (value IS NOT NULL)
        AND (value IS NULL OR (value > 0 AND value < 'Infinity'::DOUBLE PRECISION))
    ),
    CONSTRAINT threshold_overrides_source CHECK (source IN ('manual', 'ai')),
    CONSTRAINT threshold_overrides_validity CHECK (
        valid_to IS NULL OR valid_to >= valid_from
    )
);

CREATE INDEX idx_threshold_overrides_event_type
    ON threshold_overrides (event_type_id, valid_from);

-- The rule that applies to one context at one moment, or no row.
--
-- Part 2 calls it for each observation context it evaluates and Part 3 for
-- each baseline it shows, so both always agree. p_zone_version is the zone
-- version the observation or baseline belongs to, NULL outside every zone.
--
-- Of the rules that match, the most specific wins: the one that names the most
-- of camera, channel, zone, object type, metric, weekdays and slots. Then the
-- narrowest, covering the fewest weekdays times slots, then the newest.
CREATE FUNCTION threshold_override_for(
    p_event_type   SMALLINT,
    p_camera       UUID,
    p_channel      TEXT,
    p_zone_version UUID,
    p_object_type  TEXT,
    p_metric       TEXT,
    p_weekday      SMALLINT,
    p_slot         SMALLINT,
    p_at           TIMESTAMPTZ
) RETURNS SETOF threshold_overrides
LANGUAGE sql STABLE AS $$
    SELECT o.*
    FROM threshold_overrides o
    WHERE o.event_type_id = p_event_type
      AND o.valid_from <= p_at
      AND (o.valid_to IS NULL OR o.valid_to > p_at)
      AND (o.camera_id IS NULL OR o.camera_id = p_camera)
      AND (o.channel_id IS NULL OR o.channel_id = p_channel)
      AND CASE
              WHEN o.zone_id IS NOT NULL THEN o.zone_id = (
                  SELECT zv.zone_id FROM zone_versions zv
                  WHERE zv.zone_version_id = p_zone_version
              )
              WHEN o.outside_zones THEN p_zone_version IS NULL
              ELSE true
          END
      AND (o.object_type IS NULL OR o.object_type = p_object_type)
      AND (o.metric_name IS NULL OR o.metric_name = p_metric)
      AND (o.weekdays IS NULL OR p_weekday = ANY (o.weekdays))
      AND (o.slot_from IS NULL OR p_slot BETWEEN o.slot_from AND o.slot_to)
    ORDER BY
        (o.camera_id IS NOT NULL)::INT
        + (o.channel_id IS NOT NULL)::INT
        + (o.zone_id IS NOT NULL OR o.outside_zones)::INT
        + (o.object_type IS NOT NULL)::INT
        + (o.metric_name IS NOT NULL)::INT
        + (o.weekdays IS NOT NULL)::INT
        + (o.slot_from IS NOT NULL)::INT DESC,
        COALESCE(cardinality(o.weekdays), 7) * COALESCE(o.slot_to - o.slot_from + 1, 48),
        o.created_at DESC,
        o.override_id
    LIMIT 1
$$;
