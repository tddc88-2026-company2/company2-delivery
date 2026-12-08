-- Migration 000039: a camera Part 2 registered itself has no location.
--
-- Part 2 registered a camera it had not seen before with the location
-- 'Staging' and the timezone Europe/Stockholm, whatever the installation, so
-- the dashboard showed "Staging" as the camera's location. Part 2 now stores
-- no location and its own TIMEZONE. This clears the placeholder location of
-- the cameras Part 2 registered itself: those that still have its placeholder
-- name, "Camera " and the camera's UUID, which Part 3 also treats as no name.
-- A camera that was given a name or another location keeps it. The
-- timezone is left alone: the migration cannot know the installation's
-- TIMEZONE, and nothing reads cameras.timezone yet.
UPDATE cameras
SET location = NULL
WHERE location = 'Staging'
  AND lower(btrim(name)) = 'camera ' || camera_id::text;
