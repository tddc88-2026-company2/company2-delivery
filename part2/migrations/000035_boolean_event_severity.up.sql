-- Migration 000035: the severity of a boolean event.
--
-- Boolean events, such as a bag left behind or a zone entry, have score 1, so
-- the dashboard showed every one as high severity. Each boolean event type now
-- has its own default severity, agreed with the PM, and a user's Flag
-- rule can give its events another one, for example medium for bag handovers
-- between 00:00 and 06:00.
--
-- event_types.default_severity: the severity of a boolean event type's events
--   when no rule sets one. NULL for an event type that is not boolean; the
--   dashboard shows a boolean event type without one as low.
-- threshold_overrides.severity: the severity a Flag rule gives the events it
--   flags. NULL keeps the event type's default, and so does every rule
--   without mode flag.
-- anomalies.severity: the severity of the rule that flagged the event, as it
--   was then: a later change of the rule does not rewrite it. NULL when no
--   rule set one, and for rows written before this migration; the dashboard
--   then shows a boolean event with its event type's default severity, and
--   works out any other anomaly's severity from its score.
ALTER TABLE event_types
    ADD COLUMN default_severity TEXT,
    ADD CONSTRAINT event_types_default_severity CHECK (
        default_severity IS NULL OR default_severity IN ('low', 'medium', 'high')
    );

UPDATE event_types
SET default_severity = CASE code
        WHEN 'possible_fall' THEN 'high'
        WHEN 'unexpected_object_class_in_zone' THEN 'high'
        WHEN 'unusual_sound_level' THEN 'medium'
        WHEN 'tailgating' THEN 'medium'
        WHEN 'left_behind' THEN 'medium'
        ELSE 'low'
    END
WHERE is_boolean;

ALTER TABLE threshold_overrides
    ADD COLUMN severity TEXT,
    ADD CONSTRAINT threshold_overrides_severity CHECK (
        severity IS NULL OR (mode = 'flag' AND severity IN ('low', 'medium', 'high'))
    );

ALTER TABLE anomalies
    ADD COLUMN severity TEXT,
    ADD CONSTRAINT anomalies_severity
        CHECK (severity IS NULL OR severity IN ('low', 'medium', 'high'));
