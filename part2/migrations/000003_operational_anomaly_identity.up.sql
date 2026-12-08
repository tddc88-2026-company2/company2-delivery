-- One operational alarm per observation/category/rule, independent of baseline rebuilds.
-- Keep the existing baseline FK and original evidence. Never silently delete history.
BEGIN;
LOCK TABLE anomalies IN ACCESS EXCLUSIVE MODE;
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM anomalies
        GROUP BY event_id, anomaly_type, rule_version
        HAVING count(*) > 1
    ) THEN
        RAISE EXCEPTION 'Operational anomaly identity migration blocked: duplicate event/category/rule groups exist. Review and resolve existing assessments explicitly before retrying; no history was deleted.';
    END IF;
END $$;
ALTER TABLE anomalies ADD CONSTRAINT anomalies_event_type_rule_key
    UNIQUE (event_id, anomaly_type, rule_version);
COMMIT;
