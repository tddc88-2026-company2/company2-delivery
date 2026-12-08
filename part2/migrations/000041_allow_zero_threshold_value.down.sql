-- Rules with the value 0 are kept: NOT VALID checks only rows written later.
ALTER TABLE threshold_overrides
    DROP CONSTRAINT threshold_overrides_value,
    ADD CONSTRAINT threshold_overrides_value CHECK (
        (mode = 'value') = (value IS NOT NULL)
        AND (value IS NULL OR (value > 0 AND value < 'Infinity'::DOUBLE PRECISION))
    ) NOT VALID;
