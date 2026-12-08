-- Install the zone_occupancy event type (U2-20-02) once, including on already-migrated databases.
-- Preserve existing records; an incompatible ID/code mapping needs explicit review.
BEGIN;
LOCK TABLE event_types IN SHARE ROW EXCLUSIVE MODE;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM event_types existing
        WHERE (existing.event_type_id = 13 AND existing.code <> 'zone_occupancy')
           OR (existing.code = 'zone_occupancy' AND existing.event_type_id <> 13)
    ) THEN
        RAISE EXCEPTION 'Zone occupancy event type migration blocked: existing ID/code mapping conflicts with the standard dictionary; no records were overwritten. Review mapping and references before retrying.';
    END IF;
END $$;

INSERT INTO event_types (event_type_id, code, display_name, description, category)
VALUES
    (13, 'zone_occupancy', 'Zone occupancy', 'Maximum number of objects of a class in a camera zone per 30-minute interval; the metric of the zone occupancy baseline', 'micro_event')
ON CONFLICT (event_type_id) DO NOTHING;

-- Explicit seed IDs must not collide with future identity-generated IDs.
SELECT setval(pg_get_serial_sequence('event_types', 'event_type_id'),
    GREATEST((SELECT max(event_type_id) FROM event_types),
             (SELECT last_value FROM event_types_event_type_id_seq)), true);

COMMIT;
