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
