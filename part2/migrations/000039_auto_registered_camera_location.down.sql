-- Give the cameras Part 2 registered itself the placeholder location the
-- earlier Part 2 stored for them, 'Staging'. Only cameras with Part 2's
-- placeholder name and no location change; one with a name or a location set
-- on purpose keeps it.
UPDATE cameras
SET location = 'Staging'
WHERE location IS NULL
  AND lower(btrim(name)) = 'camera ' || camera_id::text;
