-- Restore the previous baseline-versioned uniqueness rule without deleting records.
ALTER TABLE anomalies DROP CONSTRAINT anomalies_event_type_rule_key;
