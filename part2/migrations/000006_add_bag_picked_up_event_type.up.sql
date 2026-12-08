-- Migration 000006: Add bag_picked_up event type
-- Decided for U2-15-02 by the Product Manager and the Architect
BEGIN;
LOCK TABLE event_types IN SHARE ROW EXCLUSIVE MODE;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM event_types existing
        WHERE (existing.event_type_id = 6 AND existing.code <> 'bag_picked_up')
           OR (existing.code = 'bag_picked_up' AND existing.event_type_id <> 6)
    ) THEN
        RAISE EXCEPTION 'Event type seed migration blocked: existing ID/code mapping conflicts with standard dictionary; no records were overwritten. Review mapping and references before retrying.';
    END IF;
END $$;

INSERT INTO event_types (event_type_id, code, display_name, description, category)
VALUES
    (6, 'bag_picked_up', 'Bag picked up', 'Object picked up by human track', 'micro_event')
ON CONFLICT (event_type_id) DO NOTHING;

-- Explicit seed IDs must not collide with future identity-generated IDs.
SELECT setval(pg_get_serial_sequence('event_types', 'event_type_id'),
    GREATEST((SELECT max(event_type_id) FROM event_types),
             (SELECT last_value FROM event_types_event_type_id_seq)), true);

COMMIT;
