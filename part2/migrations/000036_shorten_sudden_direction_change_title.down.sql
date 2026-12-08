-- Rollback migration 000036: restore event type 11 display_name.
UPDATE event_types
SET display_name = 'Sudden direction change'
WHERE event_type_id = 11
  AND code = 'sudden_direction_change';
