-- Install the sudden group movement event type (U2-08-04) once, including on already-migrated databases.
-- Preserve existing records; an incompatible ID/code mapping needs explicit review.
BEGIN;
LOCK TABLE event_types IN SHARE ROW EXCLUSIVE MODE;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM event_types existing
        WHERE (existing.event_type_id = 10 AND existing.code <> 'sudden_group_movement')
           OR (existing.code = 'sudden_group_movement' AND existing.event_type_id <> 10)
    ) THEN
        RAISE EXCEPTION 'Sudden group movement event type migration blocked: existing ID/code mapping conflicts with the standard dictionary; no records were overwritten. Review mapping and references before retrying.';
    END IF;
END $$;

INSERT INTO event_types (event_type_id, code, display_name, description, category)
VALUES
    (10, 'sudden_group_movement', 'Sudden group movement', 'Multiple tracked objects of the same class suddenly accelerate within a 3-second window inside a zone above the baseline P90 count', 'composite_event')
ON CONFLICT (event_type_id) DO NOTHING;

-- Explicit seed IDs must not collide with future identity-generated IDs.
SELECT setval(pg_get_serial_sequence('event_types', 'event_type_id'),
    GREATEST((SELECT max(event_type_id) FROM event_types),
             (SELECT last_value FROM event_types_event_type_id_seq)), true);

COMMIT;
