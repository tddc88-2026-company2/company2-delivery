-- Install the unexpected_object_class_in_zone event type (U2-22-03) once, including on already-migrated databases.
-- Preserve existing records; an incompatible ID/code mapping needs explicit review.
BEGIN;
LOCK TABLE event_types IN SHARE ROW EXCLUSIVE MODE;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM event_types existing
        WHERE (existing.event_type_id = 12 AND existing.code <> 'unexpected_object_class_in_zone')
           OR (existing.code = 'unexpected_object_class_in_zone' AND existing.event_type_id <> 12)
    ) THEN
        RAISE EXCEPTION 'Unexpected object class event type migration blocked: existing ID/code mapping conflicts with the standard dictionary; no records were overwritten. Review mapping and references before retrying.';
    END IF;
END $$;

INSERT INTO event_types (event_type_id, code, display_name, description, category)
VALUES
    (12, 'unexpected_object_class_in_zone', 'Unexpected object class in zone', 'An object class whose P99 zone occupancy baseline is 0 entered a camera zone', 'micro_event')
ON CONFLICT (event_type_id) DO NOTHING;

-- Explicit seed IDs must not collide with future identity-generated IDs.
SELECT setval(pg_get_serial_sequence('event_types', 'event_type_id'),
    GREATEST((SELECT max(event_type_id) FROM event_types),
             (SELECT last_value FROM event_types_event_type_id_seq)), true);

COMMIT;
