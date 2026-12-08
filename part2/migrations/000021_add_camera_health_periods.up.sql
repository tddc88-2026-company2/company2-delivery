-- Migration 000021: Add camera_health_periods for camera image health (story T1-19).
-- Part 3 writes one row for each period in which an AXIS Image Health Analytics
-- type was active on a camera, closes it when the type is no longer active, marks
-- it seen when an operator opens it, and deletes it 30 days after it ended.
-- The current state of a camera is not stored; Part 3 gets it from Part 1.
CREATE TABLE camera_health_periods (
    period_id   UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    -- The camera UUID that ingestion sends. Not a foreign key: a camera can
    -- report its health before Part 2 has written it to cameras.
    camera_id   UUID        NOT NULL,
    health_type TEXT        NOT NULL,
    -- Camera time of the change that started and ended the period.
    started_at  TIMESTAMPTZ NOT NULL,
    ended_at    TIMESTAMPTZ,
    -- When an operator first opened the period; shared by every user.
    seen_at     TIMESTAMPTZ,

    CONSTRAINT camera_health_periods_type CHECK (
        health_type IN ('block', 'redirect', 'blur', 'underexposure', 'unsuitability')
    ),
    CONSTRAINT camera_health_periods_order CHECK (
        ended_at IS NULL OR ended_at >= started_at
    )
);

-- At most one ongoing period per camera and type.
CREATE UNIQUE INDEX camera_health_periods_one_open
    ON camera_health_periods (camera_id, health_type)
    WHERE ended_at IS NULL;

CREATE INDEX idx_camera_health_periods_camera
    ON camera_health_periods (camera_id, started_at DESC);

CREATE INDEX idx_camera_health_periods_started
    ON camera_health_periods (started_at DESC);
