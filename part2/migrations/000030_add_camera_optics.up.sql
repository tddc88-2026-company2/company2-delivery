-- Migration 000030: Camera zoom and focus set from the dashboard (T1-21, AD-18).
--
-- Part 3 writes both tables; Part 2 reads camera_view_changes. Part 3 sends the
-- desired optics in camera_optics to Part 1, which passes them to ingestion,
-- so they are set again after a restart (U1-21-06).

-- The zoom and focus last set from the dashboard, one row per camera.
CREATE TABLE camera_optics (
    camera_id        UUID        PRIMARY KEY REFERENCES cameras (camera_id),
    -- Optical magnification; NULL when the zoom has not been set.
    magnification    DOUBLE PRECISION,
    -- Manual focus, 0 (near) to 1 (far); NULL when the focus is left to the
    -- camera's autofocus.
    focus_position   DOUBLE PRECISION,
    -- The latest one-off focus action and its number, which grows with every
    -- action so ingestion carries each out once.
    focus_request_id BIGINT      NOT NULL DEFAULT 0,
    focus_request    TEXT,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),

    CONSTRAINT camera_optics_magnification CHECK (magnification IS NULL OR magnification >= 1),
    CONSTRAINT camera_optics_focus_position CHECK (focus_position IS NULL OR focus_position BETWEEN 0 AND 1),
    CONSTRAINT camera_optics_focus_request_id CHECK (focus_request_id >= 0),
    CONSTRAINT camera_optics_focus_request CHECK (focus_request IS NULL OR focus_request IN ('autofocus', 'reset'))
);

-- Each confirmed zoom change starts a new view of the camera (option B of
-- T1-21): the camera's zones and lines need a check until zones_checked_at is
-- set (U1-21-08), and Part 2 learns the camera's baselines only from data after
-- the latest changed_at (U1-21-09).
CREATE TABLE camera_view_changes (
    change_id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    camera_id            UUID        NOT NULL REFERENCES cameras (camera_id),
    changed_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- The zoom before and after; before is NULL when it was not known.
    magnification_before DOUBLE PRECISION,
    magnification        DOUBLE PRECISION NOT NULL,
    -- When the operator confirmed or redrew the zones and lines after it.
    zones_checked_at     TIMESTAMPTZ,

    CONSTRAINT camera_view_changes_magnification CHECK (magnification >= 1)
);

CREATE INDEX idx_camera_view_changes_latest ON camera_view_changes (camera_id, changed_at DESC);
