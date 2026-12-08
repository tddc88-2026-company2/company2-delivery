-- Dictionary rows are kept: the zone and line event types stay in the table,
-- which is harmless and keeps the events that refer to them. The combined zone
-- entry/exit type is boolean again.
DROP TABLE IF EXISTS event_type_metrics;

UPDATE event_types
SET is_boolean = true, description = 'Object enters or exits zone'
WHERE code = 'zone_cross';
