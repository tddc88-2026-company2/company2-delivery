-- Gives event_comments back the shape migration 000002 created. Its rows are
-- kept; two notes on one event in the same instant would no longer fit the
-- old key, so the migration then fails instead of losing one.
DROP INDEX IF EXISTS idx_event_comments_event_id;

ALTER TABLE event_comments
    DROP CONSTRAINT event_comments_max_length,
    DROP CONSTRAINT event_comments_not_empty;

ALTER TABLE event_comments DROP CONSTRAINT event_comments_event_id_fkey;
ALTER TABLE event_comments
    ADD CONSTRAINT event_comments_event_id_fkey
        FOREIGN KEY (event_id) REFERENCES events (event_id);

ALTER TABLE event_comments DROP CONSTRAINT event_comments_pkey;
ALTER TABLE event_comments DROP COLUMN comment_id;
ALTER TABLE event_comments ADD PRIMARY KEY (event_id, created_at);

ALTER TABLE event_comments RENAME COLUMN comment_text TO body;
