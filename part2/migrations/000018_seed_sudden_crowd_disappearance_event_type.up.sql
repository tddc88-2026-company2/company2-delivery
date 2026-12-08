-- Install the sudden crowd disappearance event type (U2-21-04, U2-21-05) once, including on already-migrated databases.
-- Preserve existing records; an incompatible ID/code mapping needs explicit review.
BEGIN;
LOCK TABLE event_types IN SHARE ROW EXCLUSIVE MODE;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM event_types existing
        WHERE (existing.event_type_id = 14 AND existing.code <> 'sudden_crowd_disappearance')
           OR (existing.code = 'sudden_crowd_disappearance' AND existing.event_type_id <> 14)
    ) THEN
        RAISE EXCEPTION 'Sudden crowd disappearance event type migration blocked: existing ID/code mapping conflicts with the standard dictionary; no records were overwritten. Review mapping and references before retrying.';
    END IF;
END $$;

INSERT INTO event_types (event_type_id, code, display_name, description, category)
VALUES
    (14, 'sudden_crowd_disappearance', 'Sudden crowd disappearance', 'Count of objects in a zone decreases within 20s beyond historical P99 baseline', 'composite_event')
ON CONFLICT (event_type_id) DO NOTHING;

-- Explicit seed IDs must not collide with future identity-generated IDs.
SELECT setval(pg_get_serial_sequence('event_types', 'event_type_id'),
    GREATEST((SELECT max(event_type_id) FROM event_types),
             (SELECT last_value FROM event_types_event_type_id_seq)), true);

COMMIT;
