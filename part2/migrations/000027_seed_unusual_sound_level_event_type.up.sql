-- Install the unusual_sound_level event type (U2-24-01) once, including on already-migrated databases.
-- It is boolean like entered zone and line crossed: every sound above the camera's sound pressure
-- level threshold (T1-20) is an anomaly unless the user turns flagging off (T3-24).
-- Preserve existing records; an incompatible ID/code mapping needs explicit review.
BEGIN;
LOCK TABLE event_types IN SHARE ROW EXCLUSIVE MODE;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM event_types existing
        WHERE (existing.event_type_id = 21 AND existing.code <> 'unusual_sound_level')
           OR (existing.code = 'unusual_sound_level' AND existing.event_type_id <> 21)
    ) THEN
        RAISE EXCEPTION 'Unusual sound level event type migration blocked: existing ID/code mapping conflicts with the standard dictionary; no records were overwritten. Review mapping and references before retrying.';
    END IF;
END $$;

INSERT INTO event_types (event_type_id, code, display_name, description, category, is_boolean)
VALUES
    (21, 'unusual_sound_level', 'Unusual sound level', 'Sound pressure level above the camera''s threshold', 'micro_event', true)
ON CONFLICT (event_type_id) DO NOTHING;

-- Explicit seed IDs must not collide with future identity-generated IDs.
SELECT setval(pg_get_serial_sequence('event_types', 'event_type_id'),
    GREATEST((SELECT max(event_type_id) FROM event_types),
             (SELECT last_value FROM event_types_event_type_id_seq)), true);

COMMIT;
