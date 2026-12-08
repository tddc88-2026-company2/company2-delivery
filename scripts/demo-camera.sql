-- Register the replay's camera and channel 1 before a replay, so Part 3
-- can save its zone before Part 2 has written anything for it
-- (scripts/demo_zone.py). Part 2 registers a camera the same way when it
-- first writes for it: a placeholder name, no location and Part 2's
-- TIMEZONE. Run as the database owner with
-- psql -v camera_id=UUID, and -v timezone=ZONE when Part 2's TIMEZONE is
-- not its default, Europe/Stockholm.
\if :{?timezone}
\else
\set timezone Europe/Stockholm
\endif
INSERT INTO cameras (camera_id, name, location, timezone, created_at)
VALUES (:'camera_id'::uuid, 'Camera ' || :'camera_id', NULL,
        :'timezone', now())
ON CONFLICT (camera_id) DO NOTHING;
INSERT INTO camera_channels (camera_id, channel_id)
VALUES (:'camera_id'::uuid, '1')
ON CONFLICT (camera_id, channel_id) DO NOTHING;
