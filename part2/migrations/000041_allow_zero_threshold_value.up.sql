-- Migration 000041: A user's threshold value may be 0.
-- A value rule of 0 flags every value above 0, such as every object that
-- enters a zone. Before, a value had to be above 0. Percentile rules are not
-- affected.
ALTER TABLE threshold_overrides
    DROP CONSTRAINT threshold_overrides_value,
    ADD CONSTRAINT threshold_overrides_value CHECK (
        (mode = 'value') = (value IS NOT NULL)
        AND (value IS NULL OR (value >= 0 AND value < 'Infinity'::DOUBLE PRECISION))
    );
