-- Migration 000013: Add zones, zone_versions, lines, and line_versions tables (U2-14-09, the Product Manager's design)
-- Implements target model V2 (docs/system/postgres-schema.md, Rules FK02, FK03, FK07, FK14, FK19, FK20, FK21).

CREATE TABLE IF NOT EXISTS zones (
    zone_id     UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    camera_id   UUID        NOT NULL,
    channel_id  TEXT        NOT NULL,
    name        TEXT        NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (camera_id, channel_id) REFERENCES camera_channels(camera_id, channel_id)
);

CREATE TABLE IF NOT EXISTS zone_versions (
    zone_version_id UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    zone_id         UUID        NOT NULL REFERENCES zones(zone_id) ON DELETE RESTRICT,
    version_number  INTEGER     NOT NULL CHECK (version_number > 0),
    polygon         JSONB       NOT NULL CHECK (jsonb_typeof(polygon) = 'array'),
    origin          TEXT        NOT NULL DEFAULT 'manual',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    confirmed_at    TIMESTAMPTZ,
    valid_from      TIMESTAMPTZ NOT NULL DEFAULT now(),
    valid_to        TIMESTAMPTZ,
    CONSTRAINT zone_versions_version_unique UNIQUE (zone_id, version_number),
    CONSTRAINT zone_versions_validity_order CHECK (valid_to IS NULL OR valid_to >= valid_from),
    CONSTRAINT zone_versions_no_overlap EXCLUDE USING gist (
        zone_id WITH =,
        tstzrange(valid_from, valid_to) WITH &&
    )
);

CREATE INDEX IF NOT EXISTS idx_zones_camera_channel ON zones(camera_id, channel_id);
CREATE INDEX IF NOT EXISTS idx_zone_versions_active ON zone_versions(zone_id, valid_from, valid_to);

-- Independent lines and line_versions tables (PostGresWithLines.html, FK19, FK20)
CREATE TABLE IF NOT EXISTS lines (
    line_id     UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    camera_id   UUID        NOT NULL,
    channel_id  TEXT        NOT NULL,
    name        TEXT        NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (camera_id, channel_id) REFERENCES camera_channels(camera_id, channel_id)
);

CREATE TABLE IF NOT EXISTS line_versions (
    line_version_id UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    line_id         UUID        NOT NULL REFERENCES lines(line_id) ON DELETE RESTRICT,
    version_number  INTEGER     NOT NULL CHECK (version_number > 0),
    points          JSONB       NOT NULL CHECK (jsonb_typeof(points) = 'array'),
    origin          TEXT        NOT NULL DEFAULT 'manual',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    confirmed_at    TIMESTAMPTZ,
    valid_from      TIMESTAMPTZ NOT NULL DEFAULT now(),
    valid_to        TIMESTAMPTZ,
    CONSTRAINT line_versions_version_unique UNIQUE (line_id, version_number),
    CONSTRAINT line_versions_validity_order CHECK (valid_to IS NULL OR valid_to >= valid_from),
    CONSTRAINT line_versions_no_overlap EXCLUDE USING gist (
        line_id WITH =,
        tstzrange(valid_from, valid_to) WITH &&
    )
);

CREATE INDEX IF NOT EXISTS idx_lines_camera_channel ON lines(camera_id, channel_id);
CREATE INDEX IF NOT EXISTS idx_line_versions_active ON line_versions(line_id, valid_from, valid_to);

ALTER TABLE baselines ADD COLUMN IF NOT EXISTS zone_version_id UUID REFERENCES zone_versions(zone_version_id) ON DELETE RESTRICT;
ALTER TABLE events ADD COLUMN IF NOT EXISTS zone_version_id UUID REFERENCES zone_versions(zone_version_id) ON DELETE RESTRICT;
ALTER TABLE events ADD COLUMN IF NOT EXISTS line_version_id UUID REFERENCES line_versions(line_version_id) ON DELETE RESTRICT;

-- Replace exclusion constraint on baselines to distinguish active baselines by zone_version_id (or NULL for whole-camera)
ALTER TABLE baselines DROP CONSTRAINT IF EXISTS baselines_camera_id_channel_id_object_type_event_type_id_m_excl;
ALTER TABLE baselines DROP CONSTRAINT IF EXISTS baselines_context_excl;

ALTER TABLE baselines ADD CONSTRAINT baselines_context_excl EXCLUDE USING gist (
    camera_id WITH =,
    channel_id WITH =,
    COALESCE(zone_version_id, '00000000-0000-0000-0000-000000000000'::uuid) WITH =,
    object_type WITH =,
    event_type_id WITH =,
    metric_name WITH =,
    weekday WITH =,
    time_slot WITH =,
    tstzrange(valid_from, valid_to) WITH &&
);
