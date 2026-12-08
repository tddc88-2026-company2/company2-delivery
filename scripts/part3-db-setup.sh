#!/bin/sh
# Create part3_user, Part 3's restricted database login. Safe to rerun: existing
# databases get the role too, and a changed password or lost grant is restored.
# Needs PG* settings for a superuser login and PART3_DB_PASSWORD (psql 15 or newer).
set -eu

: "${PART3_DB_PASSWORD:?}"

# The grants require saved_anomalies, anomaly_comments, the zone and line tables,
# camera_health_periods, threshold_overrides, event_type_metrics,
# day_summaries, camera_optics, camera_view_changes, event_baselines,
# saved_events and normal_marked_anomalies, which exist once Part 2 has applied
# migrations 000007, 000010, 000012, 000013, 000021, 000023, 000024, 000026,
# 000030, 000037 and 000040. Part 3
# starts after this script, and its anomaly queries read
# anomalies.threshold_source and default_threshold (migration 000033)
# and anomalies.severity (migration 000035), and its notes on normal
# events event_comments.comment_id (migration 000038; the table itself
# is older), so the script also waits for those columns: Part 3 never starts
# against a database without them.
for attempt in $(seq 1 90); do
    if [ "$(psql --no-password -Atc "
        SELECT to_regclass('public.saved_anomalies') IS NOT NULL
           AND to_regclass('public.anomaly_comments') IS NOT NULL
           AND to_regclass('public.line_versions') IS NOT NULL
           AND to_regclass('public.camera_health_periods') IS NOT NULL
           AND to_regclass('public.threshold_overrides') IS NOT NULL
           AND to_regclass('public.event_type_metrics') IS NOT NULL
           AND to_regclass('public.day_summaries') IS NOT NULL
           AND to_regclass('public.camera_optics') IS NOT NULL
           AND to_regclass('public.camera_view_changes') IS NOT NULL
           AND to_regclass('public.event_baselines') IS NOT NULL
           AND to_regclass('public.saved_events') IS NOT NULL
           AND to_regclass('public.normal_marked_anomalies') IS NOT NULL
           AND EXISTS (
               SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'public' AND table_name = 'anomalies'
                 AND column_name = 'threshold_source')
           AND EXISTS (
               SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'public' AND table_name = 'anomalies'
                 AND column_name = 'severity')
           AND EXISTS (
               SELECT 1 FROM information_schema.columns
               WHERE table_schema = 'public' AND table_name = 'event_comments'
                 AND column_name = 'comment_id')
    " 2>/dev/null)" = t ]; then
        break
    fi
    if [ "$attempt" -eq 90 ]; then
        echo 'saved_anomalies, anomaly_comments, line_versions, camera_health_periods, threshold_overrides, event_type_metrics, day_summaries, camera_optics, camera_view_changes, event_baselines, saved_events, normal_marked_anomalies, anomalies.threshold_source, anomalies.severity or event_comments.comment_id is missing; did Part 2 apply its migrations?' >&2
        exit 1
    fi
    sleep 2
done

# \getenv keeps the password out of the SQL text and command arguments, and
# :'part3_password' lets psql quote it.
psql --no-password --set=ON_ERROR_STOP=1 <<'SQL'
\getenv part3_password PART3_DB_PASSWORD
SELECT 'CREATE ROLE part3_user'
WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'part3_user') \gexec
-- Keep the password out of the server log, even if the next statement fails.
SET log_statement = none;
SET log_min_duration_statement = -1;
SET log_min_error_statement = panic;
ALTER ROLE part3_user LOGIN PASSWORD :'part3_password';
SELECT format('GRANT CONNECT ON DATABASE %I TO part3_user', current_database()) \gexec
GRANT USAGE ON SCHEMA public TO part3_user;
GRANT SELECT ON anomalies, baselines, cameras, event_baselines, event_metrics,
    event_tracks, event_type_metrics, event_types, events, tracks TO part3_user;
-- Saved anomalies, and saved normal events.
GRANT SELECT, INSERT, DELETE ON saved_anomalies, saved_events TO part3_user;
-- Anomalies users marked as normal; unmarking deletes the row.
GRANT SELECT, INSERT, DELETE ON normal_marked_anomalies TO part3_user;
-- Notes on anomalies, and on normal events.
GRANT SELECT, INSERT ON anomaly_comments, event_comments TO part3_user;
GRANT SELECT, INSERT, UPDATE ON zones, zone_versions, lines, line_versions
    TO part3_user;
GRANT SELECT, INSERT, UPDATE, DELETE ON camera_health_periods TO part3_user;
-- Users' threshold rules (AD-16): Part 3 adds them and closes them, never deletes.
GRANT SELECT, INSERT, UPDATE ON threshold_overrides TO part3_user;
-- The start page's AI summaries of finished days (T3-30): stored and replaced.
GRANT SELECT, INSERT, UPDATE ON day_summaries TO part3_user;
-- Camera zoom and focus set from the dashboard, and each zoom change (T1-21).
GRANT SELECT, INSERT, UPDATE ON camera_optics, camera_view_changes TO part3_user;
SQL
