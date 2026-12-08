-- Removes what one camera-free demo replay stored in PostgreSQL, after
-- setup's check (customer_install.py replay --smoke-test). Run as the
-- database owner with psql -q -tA, ON_ERROR_STOP and these variables:
--   camera_id  the configured camera the replay wrote under
--   run_id     the replay's run ID: its track IDs are RUN_ID-SOURCE_ID
--   since      a time just before the demo started
--   until      a time just after it ended
--   zone_name  the demo's zone (demo/expectations.json)
-- No camera sends while the demo runs, so what the camera got between
-- since and until, or dated within the replay's hour, is the demo's.
-- Other data, and data of other cameras, is kept. The order follows
-- demo/history-seed-remove.sql. It prints
-- removed_zones=N; Part 1 needs a restart to drop a removed zone.
BEGIN;

CREATE TEMP TABLE demo_tracks ON COMMIT DROP AS
SELECT track_id FROM tracks
WHERE camera_id = :'camera_id'
  AND starts_with(source_track_id, :'run_id' || '-');

CREATE TEMP TABLE demo_events ON COMMIT DROP AS
SELECT event_id FROM event_tracks
WHERE track_id IN (SELECT track_id FROM demo_tracks)
UNION
-- Camera-wide events, such as zone occupancy, have no track. Part 2
-- dates events by the replayed times, which start up to an hour before
-- the replay (scripts/demo_zone.py, REPLAY_MARGIN).
SELECT event_id FROM events e
WHERE camera_id = :'camera_id'
  AND start_time >= :'since'::timestamptz - interval '1 hour'
  AND start_time <= :'until'
  AND NOT EXISTS (SELECT 1 FROM event_tracks t WHERE t.event_id = e.event_id);
-- Events built on them.
INSERT INTO demo_events
SELECT event_id FROM event_evidence
WHERE source_event_id IN (SELECT event_id FROM demo_events)
EXCEPT SELECT event_id FROM demo_events;

-- The demo zone, only if this demo added it (scripts/demo_zone.py).
CREATE TEMP TABLE demo_zones ON COMMIT DROP AS
SELECT zone_id FROM zones
WHERE camera_id = :'camera_id' AND name = :'zone_name'
  AND created_at BETWEEN :'since' AND :'until';

-- Saved states, comments and normal marks go with their anomaly or
-- event (ON DELETE CASCADE).
DELETE FROM anomalies WHERE event_id IN (SELECT event_id FROM demo_events);
DELETE FROM event_evidence
WHERE event_id IN (SELECT event_id FROM demo_events)
   OR source_event_id IN (SELECT event_id FROM demo_events);
DELETE FROM event_metrics WHERE event_id IN (SELECT event_id FROM demo_events);
DELETE FROM event_tracks
WHERE event_id IN (SELECT event_id FROM demo_events)
   OR track_id IN (SELECT track_id FROM demo_tracks);
DELETE FROM events WHERE event_id IN (SELECT event_id FROM demo_events);
DELETE FROM tracks WHERE track_id IN (SELECT track_id FROM demo_tracks);

-- Baselines Part 2 wrote during the demo: its demo-stub-v1 baselines and
-- any it computed from the demo's data. Writing one closed the open
-- baseline of its context, so that one is reopened.
CREATE TEMP TABLE demo_baselines ON COMMIT DROP AS
SELECT baseline_id, channel_id, zone_version_id, object_type, event_type_id,
       metric_name, weekday, time_slot, valid_from
FROM baselines
WHERE camera_id = :'camera_id'
  AND computed_at BETWEEN :'since' AND :'until';
DELETE FROM baselines
WHERE baseline_id IN (SELECT baseline_id FROM demo_baselines);
UPDATE baselines b SET valid_to = NULL
FROM demo_baselines d
WHERE b.camera_id = :'camera_id' AND b.channel_id = d.channel_id
  AND b.zone_version_id IS NOT DISTINCT FROM d.zone_version_id
  AND b.object_type = d.object_type AND b.event_type_id = d.event_type_id
  AND b.metric_name = d.metric_name AND b.weekday = d.weekday
  AND b.time_slot = d.time_slot AND b.valid_to = d.valid_from
  AND NOT EXISTS (
      SELECT 1 FROM baselines o
      WHERE o.camera_id = b.camera_id AND o.channel_id = b.channel_id
        AND o.zone_version_id IS NOT DISTINCT FROM b.zone_version_id
        AND o.object_type = b.object_type
        AND o.event_type_id = b.event_type_id
        AND o.metric_name = b.metric_name AND o.weekday = b.weekday
        AND o.time_slot = b.time_slot AND o.valid_to IS NULL);

DELETE FROM zone_versions WHERE zone_id IN (SELECT zone_id FROM demo_zones);
DELETE FROM zones WHERE zone_id IN (SELECT zone_id FROM demo_zones);

-- The camera, only if the demo registered it (scripts/demo-camera.sql)
-- and nothing of it is left.
CREATE TEMP TABLE demo_camera ON COMMIT DROP AS
SELECT camera_id FROM cameras c
WHERE camera_id = :'camera_id' AND created_at BETWEEN :'since' AND :'until'
  AND NOT EXISTS (SELECT 1 FROM tracks WHERE camera_id = c.camera_id)
  AND NOT EXISTS (SELECT 1 FROM events WHERE camera_id = c.camera_id)
  AND NOT EXISTS (SELECT 1 FROM baselines WHERE camera_id = c.camera_id)
  AND NOT EXISTS (SELECT 1 FROM zones WHERE camera_id = c.camera_id)
  AND NOT EXISTS (SELECT 1 FROM lines WHERE camera_id = c.camera_id);
DELETE FROM threshold_overrides WHERE camera_id IN (SELECT camera_id FROM demo_camera);
DELETE FROM camera_coverage WHERE camera_id IN (SELECT camera_id FROM demo_camera);
DELETE FROM camera_health_periods WHERE camera_id IN (SELECT camera_id FROM demo_camera);
DELETE FROM camera_optics WHERE camera_id IN (SELECT camera_id FROM demo_camera);
DELETE FROM camera_view_changes WHERE camera_id IN (SELECT camera_id FROM demo_camera);
DELETE FROM camera_channels WHERE camera_id IN (SELECT camera_id FROM demo_camera);
DELETE FROM cameras WHERE camera_id IN (SELECT camera_id FROM demo_camera);

-- Cached AI day summaries written meanwhile may describe the demo.
DELETE FROM day_summaries WHERE created_at BETWEEN :'since' AND :'until';

SELECT 'removed_zones=' || count(*) FROM demo_zones;
COMMIT;
