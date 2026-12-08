-- Dictionary rows can be referenced by historical data. Never delete them on rollback.
ALTER TABLE lines DROP COLUMN IF EXISTS tailgating_enabled;
