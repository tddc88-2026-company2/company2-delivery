-- Migration 000010: Add anomaly_comments for notes on anomalies.
-- Part 3 can read and insert comments, but cannot edit or delete them.
-- Comments are automatically deleted when their anomaly is deleted.
CREATE TABLE anomaly_comments (
    comment_id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    anomaly_id UUID NOT NULL
        REFERENCES anomalies(anomaly_id) ON DELETE CASCADE,
    comment_text TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT anomaly_comments_not_empty
        CHECK (length(btrim(comment_text, E' \t\r\n')) > 0),

    CONSTRAINT anomaly_comments_max_length
        CHECK (char_length(comment_text) <= 2000)
);

CREATE INDEX idx_anomaly_comments_anomaly_id
    ON anomaly_comments (anomaly_id, created_at);
