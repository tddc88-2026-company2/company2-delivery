BEGIN;
LOCK TABLE anomalies IN ACCESS EXCLUSIVE MODE;
-- Remove rows with NULL baseline_id before re-enforcing NOT NULL constraint
DELETE FROM anomalies WHERE baseline_id IS NULL;
ALTER TABLE anomalies ALTER COLUMN baseline_id SET NOT NULL;
COMMIT;
