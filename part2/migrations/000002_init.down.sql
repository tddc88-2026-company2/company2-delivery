-- Drops the core schema and restores the prototype tables from 000001.

-- Dependents first. Indexes are dropped with their tables.
DROP TABLE IF EXISTS anomalies;
DROP TABLE IF EXISTS baselines;
DROP TABLE IF EXISTS event_comments;
DROP TABLE IF EXISTS event_evidence;
DROP TABLE IF EXISTS event_metrics;
DROP TABLE IF EXISTS event_tracks;
DROP TABLE IF EXISTS events;
DROP TABLE IF EXISTS tracks;
DROP TABLE IF EXISTS event_types;
DROP TABLE IF EXISTS camera_coverage;
DROP TABLE IF EXISTS camera_channels;
DROP TABLE IF EXISTS cameras;

DROP EXTENSION IF EXISTS btree_gist;

-- Restore the 000001 tables so the database matches version 1 again.
CREATE TABLE IF NOT EXISTS baselines (
    id              BIGSERIAL PRIMARY KEY,
    channel_id      TEXT NOT NULL,
    object_type     TEXT NOT NULL,
    avg_duration    DOUBLE PRECISION,
    p95_duration    DOUBLE PRECISION,
    max_duration    DOUBLE PRECISION,
    sample_count    INTEGER,
    window_start    TIMESTAMPTZ,
    window_end      TIMESTAMPTZ,
    computed_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS anomalies (
    id                BIGSERIAL PRIMARY KEY,
    channel_id        TEXT NOT NULL,
    object_type       TEXT NOT NULL,
    track_id          TEXT NOT NULL UNIQUE,
    observed_duration DOUBLE PRECISION,
    baseline_p95      DOUBLE PRECISION,
    detected_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
