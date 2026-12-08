-- Migration 000038: Notes on normal events in event_comments.
-- Migration 000002 created event_comments from the target model, but nothing
-- has written it. This gives it the shape of anomaly_comments (000010), so
-- Part 3 keeps a normal event's notes there as it keeps an anomaly's: each note
-- has a comment_id of its own, the same checks apply, and notes are deleted
-- with their event. Existing rows are kept. An event with an anomaly keeps its
-- notes in anomaly_comments. Part 3 can read and insert notes, but cannot edit
-- or delete them (AD-08).
ALTER TABLE event_comments RENAME COLUMN body TO comment_text;

-- Two notes may be written in the same instant, so the key is the note's own.
ALTER TABLE event_comments
    ADD COLUMN comment_id UUID NOT NULL DEFAULT gen_random_uuid();
ALTER TABLE event_comments DROP CONSTRAINT event_comments_pkey;
ALTER TABLE event_comments ADD PRIMARY KEY (comment_id);

ALTER TABLE event_comments DROP CONSTRAINT event_comments_event_id_fkey;
ALTER TABLE event_comments
    ADD CONSTRAINT event_comments_event_id_fkey
        FOREIGN KEY (event_id) REFERENCES events (event_id) ON DELETE CASCADE;

ALTER TABLE event_comments
    ADD CONSTRAINT event_comments_not_empty
        CHECK (length(btrim(comment_text, E' \t\r\n')) > 0),
    ADD CONSTRAINT event_comments_max_length
        CHECK (char_length(comment_text) <= 2000);

CREATE INDEX idx_event_comments_event_id
    ON event_comments (event_id, created_at);
