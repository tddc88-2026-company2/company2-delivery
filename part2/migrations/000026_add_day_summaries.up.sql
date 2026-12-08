-- Migration 000026: The start page's AI summaries of a day (T3-30).
--
-- Part 3 writes one row per finished day (Europe/Stockholm) when a user asks
-- for its summary, so every user sees the same text and it is not asked for
-- again. Today is never stored: the day is not over. Part 2 does not read it.
CREATE TABLE day_summaries (
    -- The local day in timezone.
    summary_date DATE        NOT NULL,
    timezone     TEXT        NOT NULL DEFAULT 'Europe/Stockholm',
    -- The summary as Part 3 shows it: a headline and points, each with the
    -- Event log filters it links to.
    summary      JSONB       NOT NULL,
    -- The AI model that wrote it, for reference.
    model        TEXT        NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),

    PRIMARY KEY (summary_date, timezone),
    CONSTRAINT day_summaries_summary_is_object CHECK (jsonb_typeof(summary) = 'object')
);
