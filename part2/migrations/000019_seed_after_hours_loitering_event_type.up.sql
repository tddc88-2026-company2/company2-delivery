-- Install the after-hours loitering event type (U2-12-01) once, including on already-migrated databases.
-- Preserve existing records; an incompatible ID/code mapping needs explicit review.
BEGIN;
LOCK TABLE event_types IN SHARE ROW EXCLUSIVE MODE;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM event_types existing
        WHERE (existing.event_type_id = 15 AND existing.code <> 'after_hours_loitering')
           OR (existing.code = 'after_hours_loitering' AND existing.event_type_id <> 15)
    ) THEN
        RAISE EXCEPTION 'After-hours loitering event type migration blocked: existing ID/code mapping conflicts with the standard dictionary; no records were overwritten. Review mapping and references before retrying.';
    END IF;
END $$;

INSERT INTO event_types (event_type_id, code, display_name, description, category)
VALUES
    (15, 'after_hours_loitering', 'After-hours loitering', 'Time a tracked object spent in the camera or a zone during the after-hours window above its baseline P95', 'micro_event')
ON CONFLICT (event_type_id) DO NOTHING;

-- Explicit seed IDs must not collide with future identity-generated IDs.
SELECT setval(pg_get_serial_sequence('event_types', 'event_type_id'),
    GREATEST((SELECT max(event_type_id) FROM event_types),
             (SELECT last_value FROM event_types_event_type_id_seq)), true);

COMMIT;
