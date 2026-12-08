-- Possible tailgating (T2-09): the event type (U2-09-02), installed once,
-- including on already-migrated databases, and the per-line setting that enables
-- it (U2-09-01). Preserve existing records; an incompatible ID/code mapping needs
-- explicit review.
BEGIN;
LOCK TABLE event_types IN SHARE ROW EXCLUSIVE MODE;

DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM event_types existing
        WHERE (existing.event_type_id = 23 AND existing.code <> 'tailgating')
           OR (existing.code = 'tailgating' AND existing.event_type_id <> 23)
    ) THEN
        RAISE EXCEPTION 'Tailgating event type migration blocked: existing ID/code mapping conflicts with the standard dictionary; no records were overwritten. Review mapping and references before retrying.';
    END IF;
END $$;

INSERT INTO event_types (event_type_id, code, display_name, description, category, is_boolean)
VALUES
    (23, 'tailgating', 'Possible tailgating', 'Two objects near each other cross an access line in the same direction within the tailgating window', 'composite_event', true)
ON CONFLICT (event_type_id) DO NOTHING;

-- Explicit seed IDs must not collide with future identity-generated IDs.
SELECT setval(pg_get_serial_sequence('event_types', 'event_type_id'),
    GREATEST((SELECT max(event_type_id) FROM event_types),
             (SELECT last_value FROM event_types_event_type_id_seq)), true);

-- Tailgating is evaluated only on the lines the user enables it for, since only
-- they know which lines are access points. No line is enabled by default. The
-- setting is on the line, not its version, so it stays when the line is redrawn.
ALTER TABLE lines ADD COLUMN IF NOT EXISTS tailgating_enabled BOOLEAN NOT NULL DEFAULT false;

COMMIT;
