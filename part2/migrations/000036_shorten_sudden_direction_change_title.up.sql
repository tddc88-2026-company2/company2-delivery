-- Migration 000036: shorten the display_name of event type 11.
-- Keeps the internal code 'sudden_direction_change' unchanged.
UPDATE event_types
SET display_name = 'Sharp turn'
WHERE event_type_id = 11
  AND code = 'sudden_direction_change';
