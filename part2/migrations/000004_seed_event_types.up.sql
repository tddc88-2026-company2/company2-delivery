-- Install static dictionary rows once, including on already-migrated databases.
-- Preserve existing records; incompatible ID/code mappings need explicit review.
BEGIN;
LOCK TABLE event_types IN SHARE ROW EXCLUSIVE MODE;
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM event_types existing
        JOIN (VALUES (1,'loitering'), (2,'left_behind'), (3,'attribute_change'),
                     (4,'handover'), (5,'zone_cross')) expected(id,code)
          ON existing.event_type_id = expected.id OR existing.code = expected.code
        WHERE existing.event_type_id <> expected.id OR existing.code <> expected.code
    ) THEN
        RAISE EXCEPTION 'Event type seed migration blocked: existing ID/code mapping conflicts with standard dictionary; no records were overwritten. Review mapping and references before retrying.';
    END IF;
END $$;
INSERT INTO event_types (event_type_id, code, display_name, description, category)
VALUES
    (1, 'loitering', 'Loitering', 'Unusually long dwell time in area', 'micro_event'),
    (2, 'left_behind', 'Object left behind', 'Object remains unattended', 'micro_event'),
    (3, 'attribute_change', 'Attribute change', 'Object attribute changed', 'micro_event'),
    (4, 'handover', 'Handover', 'Bag or object handover between tracks', 'composite_event'),
    (5, 'zone_cross', 'Zone entry/exit', 'Object enters or exits zone', 'micro_event')
ON CONFLICT (event_type_id) DO NOTHING;

-- Explicit seed IDs must not collide with future identity-generated IDs.
SELECT setval(pg_get_serial_sequence('event_types', 'event_type_id'),
    GREATEST((SELECT max(event_type_id) FROM event_types),
             (SELECT last_value FROM event_types_event_type_id_seq)), true);
COMMIT;
