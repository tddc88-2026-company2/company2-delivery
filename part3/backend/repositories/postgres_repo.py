"""PostgreSQL query abstraction for Part 3 using asyncpg."""

import asyncio
from collections import defaultdict
from dataclasses import dataclass
from datetime import date, datetime, time, timedelta, timezone
import json
import logging
import re
from time import monotonic
from typing import Awaitable, Callable, List, Literal, Optional, Tuple, Union
from uuid import UUID
import asyncpg

from domain.models import (
    ActiveLine,
    ActiveZone,
    AnomalyDetail,
    AnomalyRecord,
    BaselineRecord,
    AnomalyComment,
    AnomalyHourlyCount,
    CameraHealthPeriod,
    HealthCondition,
    EventDetail,
    EventRecord,
    HourlyCount,
    OverlayLine,
    OverlayZone,
    SavedLine,
    SavedZone,
    ZoneConfigSnapshot,
)
from domain.day_facts import (
    DayData,
    DayGroup,
    EarlierDay,
    HealthPeriod,
    HighAnomaly,
)
from domain.statistics import (
    ATTRIBUTE,
    DISTRIBUTION_BINS,
    MEASURED_NOTES,
    MEASURED_UNITS,
    MEASURED_VALUES,
    Statistics,
    WhatIf,
    WhatIfResult,
    build_statistics,
    build_what_if,
    is_measurable,
    previous_period,
)
from domain.baseline_selector import (
    CHANGED_CONDITION,
    DEFAULT_MODES,
    DEFAULT_SEVERITY,
    EFFECTIVE_RULE_JOIN,
    BaselineSelector,
    baseline_conditions,
    changes_default,
    type_severity,
)
from domain.threshold_rules import (
    CAMERA_WIDE_EVENT_TYPES,
    INSERT_RULE,
    ActiveRule,
    RuleCount,
    ThresholdChange,
    ThresholdChangeError,
    ThresholdChangeResult,
    ThresholdPreview,
    ThresholdRule,
    check_change,
    rule_inside_conditions,
    rule_source_condition,
    rule_overlap_conditions,
    rule_selector,
    rule_values,
    rule_within_conditions,
)
from domain.camera_optics import (
    DesiredOptics,
    LineToCheck,
    ViewChange,
    ZoneToCheck,
)
from domain.rule_text import rule_sentence
from domain.zone_input import LineSave, ZoneSave
from domain.zone_save import (
    LINE,
    ZONE,
    Kind,
    UnknownCameraChannelError,
    UnknownCameraError,
    plan_save,
)

logger = logging.getLogger(__name__)


# A camera's name in the cameras table (alias c), or NULL when it is
# the placeholder Part 2 stores for a camera nobody has named: "Camera "
# and the camera's own UUID. The dashboard then shows the short
# form, "Camera …00c1", as for a camera without a name.
_STORED_CAMERA_NAME = (
    "CASE WHEN lower(btrim(c.name)) = 'camera ' || c.camera_id::text "
    "THEN NULL ELSE c.name END"
)


def _camera_label(field: str, camera: str, labels: int) -> str:
    """SQL for a camera's name or location as the dashboard shows it.

    The one configured in DASHBOARD_CAMERAS_JSON comes first (the jsonb
    parameter $labels, keyed by camera UUID), so the anomaly views match
    the cameras page; otherwise the cameras table's (alias c), where
    Part 2's placeholder name counts as no name.
    """
    stored = _STORED_CAMERA_NAME if field == "name" else f"c.{field}"
    return (
        f"COALESCE(${labels}::jsonb -> {camera}::text ->> '{field}', {stored})"
    )


# The track named in an event's triggering_track_id attribute, the one
# that braked in a suspected collision (T2-04 v2) or the one that
# followed in a possible tailgating (U2-09-02). A tailgating event
# stored before Part 2 wrote that attribute names the follower as its
# second_track_id. Other events have none. Part 2 picks the class of a
# boolean event's history by the same rule.
_TRIGGERING_TRACK = (
    "COALESCE(e.attributes ->> 'triggering_track_id', "
    "e.attributes ->> 'second_track_id')"
)


def _subject_order(triggering_track: str = _TRIGGERING_TRACK) -> str:
    """The order in which an event's subject tracks are chosen.

    The triggering track comes first, so a collision is shown as the
    track that braked and a tailgating as the track that followed;
    otherwise the earliest track wins.
    """
    return (
        f"(t.source_track_id = {triggering_track}) IS NOT TRUE, "
        "t.start_time, t.source_track_id"
    )


def _severity(event_types: str) -> str:
    """The severity of anomaly row a: the one the user's Flag
    rule gave it, else for a boolean event (score method rule_trigger)
    its event type's default severity (low without one), else from the
    score: high from 1 (one scale or more above its threshold), medium
    from 0.75 (see part2/internal/processor/score.go). NULL for an event
    without an anomaly row. event_types is the alias of the joined
    event_types row of a's event."""
    return f"""CASE WHEN a.anomaly_id IS NULL THEN NULL
                    WHEN a.severity IS NOT NULL THEN a.severity
                    WHEN a.score_method = 'rule_trigger'
                        THEN COALESCE({event_types}.default_severity, 'low')
                    WHEN a.score >= 1 THEN 'high'
                    WHEN a.score >= 0.75 THEN 'medium'
                    ELSE 'low' END"""


# The title of an anomaly type that is an event type code, such as
# "Possible tailgating" for tailgating; NULL for other types.
# The anomaly and event rows join event_types aty instead, which is
# faster than a subquery per row before the page limit.
def _anomaly_type_name(column: str = "a.anomaly_type") -> str:
    return f"""(SELECT aty.display_name FROM event_types aty
                WHERE aty.code = {column})"""


# The anomalies Part 3 shows and counts: every anomaly row but those a
# user marked as normal (normal_marked_anomalies). Used in place of the
# anomalies table, so an event whose anomalies are all marked is shown
# as a normal event everywhere: not in the anomaly log, the counts, the
# day summary or the statistics, and saved and noted as a normal event.
# PostgreSQL pulls the subquery up into an anti-join, so the anomaly
# list still reads idx_anomalies_detected_at in order.
_ANOMALIES = """(SELECT * FROM anomalies an
        WHERE NOT EXISTS (SELECT 1 FROM normal_marked_anomalies nm
                          WHERE nm.anomaly_id = an.anomaly_id))"""


def _marked_normal(event: str) -> str:
    """Whether a user marked event row `event` as normal: it has an
    anomaly marked as normal and none that is not."""
    return f"""(EXISTS (SELECT 1 FROM anomalies ma
                    JOIN normal_marked_anomalies nm
                      ON nm.anomaly_id = ma.anomaly_id
                    WHERE ma.event_id = {event}.event_id)
                AND NOT EXISTS (SELECT 1 FROM {_ANOMALIES} la
                                WHERE la.event_id = {event}.event_id))"""


def _is_anomaly(event: str) -> str:
    """events.is_anomaly of event row `event`, false when a user marked
    it as normal. Only an anomalous event's marks are looked up."""
    return f"({event}.is_anomaly AND NOT {_marked_normal(event)})"


# The saved state of an anomaly row, and of an event row: an
# event with an anomaly is saved as its anomaly, and a normal event in
# saved_events (se, see _EVENT_DIMENSION_JOINS).
_ANOMALY_SAVED = "s.anomaly_id IS NOT NULL AS saved, s.saved_at"
_EVENT_SAVED = """COALESCE(s.anomaly_id, se.event_id) IS NOT NULL AS saved,
               COALESCE(s.saved_at, se.saved_at) AS saved_at"""


# The columns of an anomaly or event row; t is its one subject track
# (see _subject_order). labels is the number of the camera labels
# parameter. An event without a track, such as a zone count, has its
# anomaly's class. saved is _ANOMALY_SAVED or _EVENT_SAVED.
def _common_select_fields(labels: int, saved: str = _ANOMALY_SAVED) -> str:
    return f"""a.anomaly_id, a.baseline_id, a.anomaly_type,
               aty.display_name AS anomaly_type_name,
               a.observed_value, a.threshold_value,
               a.threshold_source, a.default_threshold,
               a.score, a.score_method,
               {_severity("ety")} AS severity,
               a.rule_version, a.explanation, a.detected_at,
               {saved},
               e.camera_id,
               {_camera_label("name", "e.camera_id", labels)} AS camera_name,
               {_camera_label("location", "e.camera_id", labels)} AS location,
               e.channel_id,
               e.event_type_id,
               ety.display_name AS event_type,
               zv.zone_id, zn.name AS zone_name, ln.name AS line_name,
               COALESCE(t.object_type, NULLIF(a.object_type, ''))
                   AS object_type,
               t.source_track_id AS track_id"""


# One row each: every join below matches at most one row.
_DIMENSION_JOINS = """
        LEFT JOIN saved_anomalies s ON s.anomaly_id = a.anomaly_id
        LEFT JOIN cameras c       ON c.camera_id = e.camera_id
        LEFT JOIN event_types ety ON ety.event_type_id = e.event_type_id
        LEFT JOIN event_types aty ON aty.code = a.anomaly_type
        LEFT JOIN zone_versions zv ON zv.zone_version_id = e.zone_version_id
        LEFT JOIN zones zn        ON zn.zone_id = zv.zone_id
        LEFT JOIN line_versions lv ON lv.line_version_id = e.line_version_id
        LEFT JOIN lines ln        ON ln.line_id = lv.line_id"""
# Every subject track of the event; callers keep one with DISTINCT ON.
# A normal event's own save; an event with an anomaly is saved as it.
_EVENT_DIMENSION_JOINS = (
    _DIMENSION_JOINS
    + """
        LEFT JOIN saved_events se ON se.event_id = e.event_id
                                 AND a.anomaly_id IS NULL
        LEFT JOIN event_tracks et ON et.event_id = e.event_id
                                 AND et.role = 'subject'
        LEFT JOIN tracks t        ON t.track_id = et.track_id"""
)


# One row per anomaly. The subject track is picked per event in a
# LATERAL join, so no DISTINCT ON over all anomalies is needed and the
# filters and ORDER BY detected_at reach idx_anomalies_detected_at.
# A DISTINCT ON subquery would hide detected_at from the index and
# sort every anomaly on each call.
def _anomaly_select(labels: int) -> str:
    return f"""
    SELECT * FROM (
        SELECT a.event_id,
               {_common_select_fields(labels)}
        FROM {_ANOMALIES} a
        JOIN events e             ON e.event_id = a.event_id{_DIMENSION_JOINS}
        LEFT JOIN LATERAL (
            SELECT t.object_type, t.source_track_id
            FROM event_tracks et
            JOIN tracks t ON t.track_id = et.track_id
            WHERE et.event_id = e.event_id AND et.role = 'subject'
            ORDER BY {_subject_order()}
            LIMIT 1
        ) t ON true
    ) AS anomaly
"""


# The same rows as _anomaly_select, with only the columns that
# _filters_sql and the hourly grouping use, the severity included so
# the hourly counts split each hour as the list does. Counts
# read every matching anomaly, so they skip the subject track lookup
# they do not need.
def _anomaly_filter_select(labels: int) -> str:
    return f"""
    SELECT * FROM (
        SELECT a.anomaly_id, a.anomaly_type, a.detected_at,
               {_severity("ety")} AS severity,
               s.anomaly_id IS NOT NULL AS saved,
               e.camera_id,
               {_camera_label("location", "e.camera_id", labels)} AS location,
               e.event_type_id, zv.zone_id
        FROM {_ANOMALIES} a
        JOIN events e             ON e.event_id = a.event_id{_DIMENSION_JOINS}
    ) AS anomaly
"""


_EVENT_OCCURRED_AT = "COALESCE(e.end_time, e.start_time)"


def _event_filters(labels: int) -> str:
    """WHERE filters $1-$10 directly on events e without track joins."""
    ts = _EVENT_OCCURRED_AT
    return f"""
    WHERE ($1::uuid IS NULL OR e.camera_id = $1)
    AND ($2::text IS NULL OR COALESCE(
        ${labels}::jsonb -> e.camera_id::text ->> 'location',
        (SELECT c.location FROM cameras c WHERE c.camera_id = e.camera_id)
    ) = $2)
    AND ($3::smallint IS NULL OR e.event_type_id = $3)
    AND ($4::text IS NULL OR EXISTS (
        SELECT 1 FROM {_ANOMALIES} af
        WHERE af.event_id = e.event_id AND af.anomaly_type = $4
    ))
    AND ($5::timestamptz IS NULL OR {ts} >= $5)
    AND ($6::timestamptz IS NULL OR {ts} <= $6)
    AND ($7::boolean IS NULL OR (EXISTS (
        SELECT 1 FROM {_ANOMALIES} af
        JOIN saved_anomalies sf ON sf.anomaly_id = af.anomaly_id
        WHERE af.event_id = e.event_id
    ) OR (EXISTS (
        SELECT 1 FROM saved_events sf WHERE sf.event_id = e.event_id
    ) AND NOT EXISTS (
        SELECT 1 FROM {_ANOMALIES} af WHERE af.event_id = e.event_id
    ))) = $7)
    AND ($8::time IS NULL OR CASE WHEN $8 <= $9::time THEN
        ({ts} AT TIME ZONE 'Europe/Stockholm')::time >= $8
        AND (({ts} AT TIME ZONE 'Europe/Stockholm')::time
            - TIME '00:00')
            < ($9::time - TIME '00:00') + INTERVAL '1 minute'
    ELSE
        ({ts} AT TIME ZONE 'Europe/Stockholm')::time >= $8
        OR (({ts} AT TIME ZONE 'Europe/Stockholm')::time
            - TIME '00:00')
            < ($9::time - TIME '00:00') + INTERVAL '1 minute'
    END)
    AND ($10::uuid IS NULL OR e.zone_version_id IN (
        SELECT zv.zone_version_id FROM zone_versions zv WHERE zv.zone_id = $10
    ))
"""


# Of an event's anomalies, a row shows a saved one first, so its star
# agrees with the Saved page, then the latest.
_SAVED_ANOMALY_FIRST = "s.anomaly_id IS NULL"


# The events with a saved anomaly or saved themselves, few even
# among millions of events. Added only for saved=true, so the planner
# starts from them instead of reading every event; $7 still decides.
_SAVED_EVENT_SET = f"""
    AND e.event_id IN (
        SELECT a.event_id FROM {_ANOMALIES} a
        JOIN saved_anomalies s ON s.anomaly_id = a.anomaly_id
        UNION ALL
        SELECT event_id FROM saved_events
    )"""


def _events_page_query(
    direction: str, tie_direction: str, saved_only: bool = False
) -> str:
    """Two-step page query picking <=LIMIT event_ids first.

    saved_only: only saved=true is asked for, see _SAVED_EVENT_SET.
    """
    ts = _EVENT_OCCURRED_AT
    joins = _EVENT_DIMENSION_JOINS
    saved_set = _SAVED_EVENT_SET if saved_only else ""
    return f"""
    WITH page_events AS (
        SELECT e.event_id,
               {_TRIGGERING_TRACK} AS triggering_track_id,
               {_is_anomaly("e")} AS is_anomaly,
               {ts} AS occurred_at,
               e.camera_id,
               e.channel_id,
               e.event_type_id,
               e.zone_version_id,
               e.line_version_id
        FROM events e{_event_filters(13)}{saved_set}
        ORDER BY {ts} {direction}, e.event_id {tie_direction}
        LIMIT $11 OFFSET $12
    )
    SELECT * FROM (
        SELECT DISTINCT ON (e.event_id)
               e.event_id,
               e.is_anomaly,
               e.occurred_at,
               {_common_select_fields(13, _EVENT_SAVED)}
        FROM page_events e
        LEFT JOIN {_ANOMALIES} a     ON a.event_id = e.event_id{joins}
        ORDER BY e.event_id, {_SAVED_ANOMALY_FIRST},
                 a.detected_at DESC NULLS LAST,
                 a.anomaly_id, {_subject_order("e.triggering_track_id")}
    ) AS event_row
    ORDER BY occurred_at {direction}, event_id {tie_direction}
"""


def _filters_sql(time_col: str) -> str:
    """Shared WHERE filters $1-$10 for anomaly queries."""
    return f"""
    WHERE ($1::uuid IS NULL OR camera_id = $1)
    AND ($2::text IS NULL OR location = $2)
    AND ($3::smallint IS NULL OR event_type_id = $3)
    AND ($4::text IS NULL OR anomaly_type = $4)
    AND ($5::timestamptz IS NULL OR {time_col} >= $5)
    AND ($6::timestamptz IS NULL OR {time_col} <= $6)
    AND ($7::boolean IS NULL OR saved = $7)
    AND ($8::time IS NULL OR CASE WHEN $8 <= $9::time THEN
        ({time_col} AT TIME ZONE 'Europe/Stockholm')::time >= $8
        AND (({time_col} AT TIME ZONE 'Europe/Stockholm')::time
            - TIME '00:00')
            < ($9::time - TIME '00:00') + INTERVAL '1 minute'
    ELSE
        ({time_col} AT TIME ZONE 'Europe/Stockholm')::time >= $8
        OR (({time_col} AT TIME ZONE 'Europe/Stockholm')::time
            - TIME '00:00')
            < ($9::time - TIME '00:00') + INTERVAL '1 minute'
    END)
    AND ($10::uuid IS NULL OR zone_id = $10)
"""


def _count_sql(base_select: str, filters: str) -> str:
    return f"""
    SELECT count(*) AS total
    FROM ({base_select}{filters}
    ) AS filtered
"""


# The date $11 is bounded by its Stockholm midnights, as in the event
# hourly counts, so the time index finds the day. Comparing each row's
# Stockholm date instead would read the whole history. Each hour is
# also counted per severity in the same pass over the day.
def _hourly_counts_sql(base_select: str, filters: str, time_col: str) -> str:
    return f"""
    SELECT EXTRACT(HOUR FROM {time_col} AT TIME ZONE 'Europe/Stockholm')::int
               AS hour,
           count(*) AS count,
           count(*) FILTER (WHERE severity = 'high') AS high,
           count(*) FILTER (WHERE severity = 'medium') AS medium,
           count(*) FILTER (WHERE severity = 'low') AS low
    FROM ({base_select}{filters}
        AND {time_col}
            >= ($11::date::timestamp AT TIME ZONE 'Europe/Stockholm')
        AND {time_col}
            < (($11::date + 1)::timestamp AT TIME ZONE 'Europe/Stockholm')
    ) AS filtered
    GROUP BY hour
"""


def _detail_subqueries(alias: str) -> str:
    return f"""e.start_time    AS event_start,
           e.end_time      AS event_end,
           (SELECT json_agg(json_build_object(
                       'name', m.metric_name, 'value', m.value, 'unit', m.unit)
                       ORDER BY m.metric_name)
              FROM event_metrics m
             WHERE m.event_id = {alias}.event_id) AS metrics,
           (SELECT array_agg(DISTINCT t.object_type ORDER BY t.object_type)
              FROM event_tracks etr
              JOIN tracks t ON t.track_id = etr.track_id
             WHERE etr.event_id = {alias}.event_id
               -- <> '' also drops NULL
               AND t.object_type <> '') AS object_types,
           e.attributes,
           -- Each track's part in the event, e.g. a handover's giver.
           (SELECT json_agg(json_build_object(
                       'role', etr.role,
                       'object_type', t.object_type,
                       'track_id', t.source_track_id)
                       ORDER BY etr.role, t.source_track_id)
              FROM event_tracks etr
              JOIN tracks t ON t.track_id = etr.track_id
             WHERE etr.event_id = {alias}.event_id) AS tracks"""


# Filters $1–$10, shared by the anomaly list and the hourly counts so
# both always agree. Daily bounds include the entire end minute in
# Stockholm time. Equal bounds match one minute; an earlier end wraps
# overnight. Compare elapsed intervals so 23:59 + 1 minute stays at
# 24:00. The zone ($10) is zones.zone_id, so it matches the anomalies
# of every version of a redrawn zone.
_ANOMALY_FILTERS = _filters_sql("detected_at")
_EVENT_FILTERS = _event_filters(11)
# Number of filtered anomalies/events, with camera labels in $11.
_ANOMALY_COUNT = _count_sql(_anomaly_filter_select(11), _ANOMALY_FILTERS)
_EVENT_COUNT = f"""
    SELECT count(*) AS total
    FROM events e{_event_filters(11)}
"""
_SAVED_EVENT_COUNT = f"""
    SELECT count(*) AS total
    FROM events e{_event_filters(11)}{_SAVED_EVENT_SET}
"""
# Filtered anomalies/events on the Stockholm date $11, counted per hour.
_HOURLY_COUNTS = _hourly_counts_sql(
    _anomaly_filter_select(12), _ANOMALY_FILTERS, "detected_at"
)
_EVENT_HOURLY_COUNTS = f"""
    SELECT EXTRACT(HOUR FROM {_EVENT_OCCURRED_AT}
                   AT TIME ZONE 'Europe/Stockholm')::int AS hour,
           count(*) AS count
    FROM events e{_event_filters(12)}
      AND {_EVENT_OCCURRED_AT}
          >= ($11::date::timestamp AT TIME ZONE 'Europe/Stockholm')
      AND {_EVENT_OCCURRED_AT}
          < (($11::date + 1)::timestamp AT TIME ZONE 'Europe/Stockholm')
    GROUP BY hour
"""
# One anomaly or event ($1, labels in $2) plus supporting event data.
_ANOMALY_DETAIL_SELECT = f"""
    SELECT anomaly.*,
           {_detail_subqueries("anomaly")}
    FROM ({_anomaly_select(2)}) AS anomaly
    JOIN events e           ON e.event_id = anomaly.event_id
    WHERE anomaly.anomaly_id = $1
"""
_EVENT_DETAIL_SELECT = f"""
    WITH one_event AS (
        SELECT DISTINCT ON (e.event_id)
               e.event_id,
               {_is_anomaly("e")} AS is_anomaly,
               {_marked_normal("e")} AS marked_normal,
               {_EVENT_OCCURRED_AT} AS occurred_at,
               {_common_select_fields(2, _EVENT_SAVED)}
        FROM events e
        LEFT JOIN {_ANOMALIES} a
               ON a.event_id = e.event_id{_EVENT_DIMENSION_JOINS}
        WHERE e.event_id = $1
        ORDER BY e.event_id, {_SAVED_ANOMALY_FIRST},
                 a.detected_at DESC NULLS LAST,
                 a.anomaly_id, {_subject_order()}
    )
    SELECT event_row.*,
           {_detail_subqueries("event_row")},
           (SELECT ety.code FROM event_types ety
             WHERE ety.event_type_id = e.event_type_id) AS event_type_code
    FROM one_event AS event_row
    JOIN events e           ON e.event_id = event_row.event_id
"""
# Both return a row exactly when the anomaly exists, so repeating a save
# or unsave still succeeds. DO NOTHING keeps the first save time.
_SAVE_ANOMALY = """
    WITH saved AS (
        INSERT INTO saved_anomalies (anomaly_id)
        SELECT anomaly_id FROM anomalies WHERE anomaly_id = $1
        ON CONFLICT (anomaly_id) DO NOTHING
    )
    SELECT anomaly_id FROM anomalies WHERE anomaly_id = $1
"""
_UNSAVE_ANOMALY = """
    WITH unsaved AS (
        DELETE FROM saved_anomalies WHERE anomaly_id = $1
    )
    SELECT anomaly_id FROM anomalies WHERE anomaly_id = $1
"""
# Event $1 and whether it has an anomaly. A normal event, one
# without an anomaly, is saved and has notes of its own; an event with
# one is saved and has notes as that anomaly.
_NORMAL_EVENT_TARGET = f"""
    WITH target AS (
        SELECT e.event_id, EXISTS (
            SELECT 1 FROM {_ANOMALIES} a WHERE a.event_id = e.event_id
        ) AS has_anomaly
        FROM events e
        WHERE e.event_id = $1
    )"""
# A normal event is saved in saved_events. Both return a row exactly
# when the event exists, saying whether it has an anomaly; only an event
# without one is saved or unsaved. DO NOTHING keeps the first save time.
_SAVE_EVENT = f"""{_NORMAL_EVENT_TARGET}, saved AS (
        INSERT INTO saved_events (event_id)
        SELECT event_id FROM target WHERE NOT has_anomaly
        ON CONFLICT (event_id) DO NOTHING
    )
    SELECT has_anomaly FROM target
"""
_UNSAVE_EVENT = f"""{_NORMAL_EVENT_TARGET}, unsaved AS (
        DELETE FROM saved_events
        WHERE event_id IN (SELECT event_id FROM target WHERE NOT has_anomaly)
    )
    SELECT has_anomaly FROM target
"""
# A normal event's notes, oldest first, as for an anomaly. No row for an
# unknown event, one row without a note for an event with an anomaly or
# without notes, and one row per note otherwise. An event marked as
# normal also shows the notes written while it was an anomaly.
_EVENT_COMMENTS = f"""{_NORMAL_EVENT_TARGET}, notes AS (
        SELECT comment_id, comment_text AS text, created_at
        FROM event_comments
        WHERE event_id = $1
        UNION ALL
        SELECT ac.comment_id, ac.comment_text, ac.created_at
        FROM anomaly_comments ac
        JOIN anomalies a ON a.anomaly_id = ac.anomaly_id
        WHERE a.event_id = $1
    )
    SELECT t.has_anomaly, c.comment_id, c.text, c.created_at
    FROM target t
    LEFT JOIN notes c ON NOT t.has_anomaly
    ORDER BY c.created_at ASC, c.comment_id ASC
"""
# Adds note $2 to a normal event. A row exactly when the event exists,
# with the note when it was added, never for an event with an anomaly.
_ADD_EVENT_COMMENT = f"""{_NORMAL_EVENT_TARGET}, added AS (
        INSERT INTO event_comments (event_id, comment_text)
        SELECT event_id, $2 FROM target WHERE NOT has_anomaly
        RETURNING comment_id, comment_text AS text, created_at
    )
    SELECT t.has_anomaly, a.comment_id, a.text, a.created_at
    FROM target t
    LEFT JOIN added a ON true
"""
# Marks event $1 as normal: each of its anomalies goes into
# normal_marked_anomalies, and a saved anomaly's save moves to the
# event, which is now saved as a normal event, keeping the first save
# time.
# Unmarking does the reverse, saving each anomaly it gives back when the
# event was saved. Both return a row exactly when the event exists,
# saying whether it has any anomaly row, so repeating either succeeds.
_EVENT_HAS_ANOMALY_ROWS = """
    SELECT EXISTS (
        SELECT 1 FROM anomalies a WHERE a.event_id = e.event_id
    ) AS has_anomalies
    FROM events e
    WHERE e.event_id = $1
"""
_MARK_EVENT_NORMAL = f"""
    WITH target AS (
        SELECT a.anomaly_id FROM {_ANOMALIES} a WHERE a.event_id = $1
    ), marked AS (
        INSERT INTO normal_marked_anomalies (anomaly_id)
        SELECT anomaly_id FROM target
        ON CONFLICT (anomaly_id) DO NOTHING
    ), unsaved AS (
        DELETE FROM saved_anomalies s
        USING target t
        WHERE s.anomaly_id = t.anomaly_id
        RETURNING s.saved_at
    ), saved AS (
        INSERT INTO saved_events (event_id, saved_at)
        SELECT $1, min(saved_at) FROM unsaved
        HAVING count(*) > 0
        ON CONFLICT (event_id) DO NOTHING
    ){_EVENT_HAS_ANOMALY_ROWS}"""
_UNMARK_EVENT_NORMAL = f"""
    WITH target AS (
        SELECT nm.anomaly_id
        FROM normal_marked_anomalies nm
        JOIN anomalies a ON a.anomaly_id = nm.anomaly_id
        WHERE a.event_id = $1
    ), unmarked AS (
        DELETE FROM normal_marked_anomalies nm
        USING target t
        WHERE nm.anomaly_id = t.anomaly_id
    ), unsaved AS (
        DELETE FROM saved_events se
        WHERE se.event_id = $1 AND EXISTS (SELECT 1 FROM target)
        RETURNING se.saved_at
    ), saved AS (
        INSERT INTO saved_anomalies (anomaly_id, saved_at)
        SELECT t.anomaly_id, u.saved_at FROM target t CROSS JOIN unsaved u
        ON CONFLICT (anomaly_id) DO NOTHING
    ){_EVENT_HAS_ANOMALY_ROWS}"""


# The values of the latest anomaly that event $1 was marked as normal
# from, for the bar in its detail panel.
_MARKED_ANOMALY_COMPARISON = """
    SELECT a.observed_value, a.threshold_value,
           a.threshold_source, a.default_threshold
    FROM anomalies a
    JOIN normal_marked_anomalies nm ON nm.anomaly_id = a.anomaly_id
    WHERE a.event_id = $1
    ORDER BY a.detected_at DESC, a.anomaly_id
    LIMIT 1
"""


# Active baselines with their camera, zone and event type names (T3-25).
# The camera labels are parameter $1; the selector's conditions follow.
_BASELINE_SELECT = f"""
    SELECT b.baseline_id, b.camera_id,
           {_camera_label("name", "b.camera_id", 1)} AS camera_name,
           {_camera_label("location", "b.camera_id", 1)} AS location,
           b.channel_id, zv.zone_id, z.name AS zone_name,
           b.object_type, b.event_type_id, et.display_name AS event_type,
           b.metric_name, b.unit,
           b.weekday, b.time_slot, b.sample_count, b.statistics,
           b.training_start, b.training_end, b.computed_at,
           b.valid_from, b.valid_to,
           COALESCE(et.is_boolean, false) AS is_boolean, b.default_threshold,
           et.default_severity,
           o.override_id AS rule_id, o.mode AS rule_mode,
           o.value AS rule_value, o.severity AS rule_severity,
           o.source AS rule_source
    FROM baselines b
    LEFT JOIN cameras c ON c.camera_id = b.camera_id
    LEFT JOIN zone_versions zv ON zv.zone_version_id = b.zone_version_id
    LEFT JOIN zones z ON z.zone_id = zv.zone_id
    LEFT JOIN event_types et ON et.event_type_id = b.event_type_id
    {EFFECTIVE_RULE_JOIN}
"""

# The list is grouped by camera, then by zone (outside zones first),
# event type, object and metric, and ordered by weekday and time within
# each; baseline_id keeps pages stable.
_BASELINE_ORDER = """
    ORDER BY b.camera_id, b.channel_id, z.name NULLS FIRST, zv.zone_id,
             et.display_name, b.event_type_id, b.object_type,
             b.metric_name, b.weekday, b.time_slot, b.baseline_id
"""

# The values the Baselines filters can offer: one row per camera, zone,
# event type and object type that has an active baseline.
_BASELINE_FILTER_OPTIONS = f"""
    SELECT DISTINCT ON (o.camera_id, o.zone_id, o.event_type_id,
                        o.object_type)
           o.camera_id,
           {_camera_label("name", "o.camera_id", 1)} AS camera_name,
           {_camera_label("location", "o.camera_id", 1)} AS location,
           o.zone_id, z.name AS zone_name,
           o.event_type_id, et.display_name AS event_type,
           COALESCE(et.is_boolean, false) AS is_boolean,
           o.object_type
    FROM (
        SELECT DISTINCT b.camera_id, zv.zone_id, b.event_type_id,
               b.object_type
        FROM baselines b
        LEFT JOIN zone_versions zv
            ON zv.zone_version_id = b.zone_version_id
        WHERE b.valid_to IS NULL
    ) AS o
    LEFT JOIN cameras c ON c.camera_id = o.camera_id
    LEFT JOIN zones z ON z.zone_id = o.zone_id
    LEFT JOIN event_types et ON et.event_type_id = o.event_type_id
    ORDER BY o.camera_id, o.zone_id, o.event_type_id, o.object_type
"""


# The event types a rule can be set for before they have a baseline
# (T3-31): the boolean ones, flagged or not, and those with a metric in
# event_type_metrics (migration 000024), with their units and whether a
# limit applies without a baseline.
_SETTABLE_EVENT_TYPES = """
    SELECT et.event_type_id, et.code, et.display_name AS event_type,
           et.is_boolean, et.default_severity, m.units,
           m.limit_without_baseline
    FROM event_types et
    LEFT JOIN (
        SELECT event_type_id,
               array_agg(DISTINCT unit ORDER BY unit) AS units,
               bool_and(limit_without_baseline) AS limit_without_baseline
        FROM event_type_metrics
        GROUP BY event_type_id
    ) m ON m.event_type_id = et.event_type_id
    WHERE et.is_boolean OR m.event_type_id IS NOT NULL
"""

# The rules that apply now, newest first (U3-31-06), with the names the
# Rules list shows and the unit of a measured event type. Labels in $1;
# the filters' conditions (rule_overlap_conditions) and the page follow.
_ACTIVE_RULES = f"""
    SELECT r.override_id, r.event_type_id, r.camera_id, r.channel_id,
           r.zone_id, r.outside_zones, r.object_type, r.metric_name,
           r.weekdays, r.slot_from, r.slot_to, r.mode, r.value, r.source,
           r.severity, r.created_at,
           et.display_name AS event_type,
           COALESCE(et.is_boolean, false) AS is_boolean,
           et.default_severity,
           {_camera_label("name", "r.camera_id", 1)} AS camera_name,
           {_camera_label("location", "r.camera_id", 1)} AS location,
           z.name AS zone_name,
           (SELECT min(m.unit) FROM event_type_metrics m
            WHERE m.event_type_id = r.event_type_id
              AND (r.metric_name IS NULL
                   OR starts_with(r.metric_name, m.metric_name))) AS unit
    FROM threshold_overrides r
    JOIN event_types et ON et.event_type_id = r.event_type_id
    LEFT JOIN cameras c ON c.camera_id = r.camera_id
    LEFT JOIN zones z ON z.zone_id = r.zone_id
    WHERE {{conditions}}
    ORDER BY r.created_at DESC, r.override_id
    LIMIT {{limit}} OFFSET {{offset}}
"""

# One threshold save per event type at a time. The lock is held
# by the session and taken before the save's transaction begins, so a
# save that waited gets a now() after the one before it committed;
# inside the transaction, its rules would start before the rules they
# replace. The pool's reset on release also unlocks it.
_THRESHOLD_SAVE_KEY = (
    "hashtextextended('threshold_overrides:' || $1::smallint, 0)"
)
_THRESHOLD_SAVE_LOCK = f"SELECT pg_advisory_lock({_THRESHOLD_SAVE_KEY})"
_THRESHOLD_SAVE_UNLOCK = f"SELECT pg_advisory_unlock({_THRESHOLD_SAVE_KEY})"

# Removing a rule closes it, so it stays in the history (U3-31-07).
_CLOSE_RULE = """
    UPDATE threshold_overrides SET valid_to = now()
    WHERE override_id = $1 AND valid_to IS NULL
    RETURNING override_id
"""

# Every camera, and every zone with an active version, for the Baselines
# filters before they have baselines (T3-31). Camera labels in $1.
_CAMERA_OPTIONS = f"""
    SELECT c.camera_id,
           {_camera_label("name", "c.camera_id", 1)} AS camera_name,
           {_camera_label("location", "c.camera_id", 1)} AS location
    FROM cameras c
"""
_ZONE_OPTIONS = f"""
    SELECT DISTINCT z.zone_id, z.camera_id, z.name AS zone_name,
           {_camera_label("name", "z.camera_id", 1)} AS camera_name
    FROM zones z
    JOIN zone_versions zv ON zv.zone_id = z.zone_id AND zv.valid_to IS NULL
    LEFT JOIN cameras c ON c.camera_id = z.camera_id
"""

# The units of an event type's metrics, for a limit before it has a
# baseline: $1 the event type, $2 a metric or NULL for all of them. A
# metric such as after_hours_dwell_duration_22-06 starts with its row's
# name.
_METRIC_UNITS = """
    SELECT coalesce(array_agg(DISTINCT unit), '{}') AS units,
           coalesce(bool_and(limit_without_baseline), false)
               AS limit_without_baseline
    FROM event_type_metrics
    WHERE event_type_id = $1
      AND ($2::text IS NULL OR starts_with($2::text, metric_name))
"""

# The object classes always offered, also before they have baselines:
# those Part 1 tracks and Part 2 evaluates.
KNOWN_OBJECT_TYPES = ("bike", "bus", "car", "human", "truck", "vehicleother")

# Boolean event types whose anomalies always name one class, as Part 2's
# booleanObjectType does; the others name the track's class.
FIXED_OBJECT_TYPES = {
    "left_behind": "bag",
    "handover": "bag",
    "bag_picked_up": "bag",
    "posture_change": "human",
    "possible_fall": "human",
    "unusual_sound_level": "sound",
}

# Event types whose events have no object: the statistics count them
# by their object type in FIXED_OBJECT_TYPES, not as unknown.
_OBJECTLESS_EVENT_TYPES = CAMERA_WIDE_EVENT_TYPES


# Zones and lines whose version is valid now. The id comes from zones /
# lines, not from the version tables, so it stays the same when a zone
# or line is redrawn. now() is the transaction start, so both queries
# see the same moment.
_ACTIVE_ZONES = """
    SELECT z.zone_id, z.camera_id, z.channel_id, zv.polygon
    FROM zones z
    JOIN zone_versions zv ON zv.zone_id = z.zone_id
    WHERE zv.valid_from <= now()
      AND (zv.valid_to IS NULL OR zv.valid_to > now())
    ORDER BY z.camera_id, z.channel_id, z.zone_id
"""

# The zone version an event was matched to, which stays the zone as it
# was then also after the zone is redrawn (T3-34).
_EVENT_ZONE = """
    SELECT z.name, zv.polygon
    FROM events e
    JOIN zone_versions zv ON zv.zone_version_id = e.zone_version_id
    JOIN zones z ON z.zone_id = zv.zone_id
    WHERE e.event_id = $1
    LIMIT 1
"""

# One camera channel's zones and lines whose version was valid at $3,
# for drawing them over an event's video (T3-34), oldest first.
# involved marks the zone or line of event $4.
_PLACES_AT_ZONES = """
    SELECT z.name, zv.polygon,
           EXISTS (
               SELECT 1
               FROM events e
               JOIN zone_versions ev
                 ON ev.zone_version_id = e.zone_version_id
               WHERE e.event_id = $4 AND ev.zone_id = z.zone_id
           ) AS involved
    FROM zones z
    JOIN zone_versions zv ON zv.zone_id = z.zone_id
    WHERE z.camera_id = $1 AND z.channel_id = $2
      AND zv.valid_from <= $3
      AND (zv.valid_to IS NULL OR zv.valid_to > $3)
    ORDER BY z.created_at, z.zone_id
"""
_PLACES_AT_LINES = """
    SELECT l.name, lv.points,
           EXISTS (
               SELECT 1
               FROM events e
               JOIN line_versions ev
                 ON ev.line_version_id = e.line_version_id
               WHERE e.event_id = $4 AND ev.line_id = l.line_id
           ) AS involved
    FROM lines l
    JOIN line_versions lv ON lv.line_id = l.line_id
    WHERE l.camera_id = $1 AND l.channel_id = $2
      AND lv.valid_from <= $3
      AND (lv.valid_to IS NULL OR lv.valid_to > $3)
    ORDER BY l.created_at, l.line_id
"""

_CAMERA_EXISTS = "SELECT EXISTS (SELECT 1 FROM cameras WHERE camera_id = $1)"

# Camera zoom and focus set from the dashboard (T1-21, migration
# 000030).
_OPTICS_COLUMNS = """
    camera_id, magnification, focus_position, focus_request_id,
    focus_request, updated_at
"""
_ALL_CAMERA_OPTICS = (
    f"SELECT {_OPTICS_COLUMNS} FROM camera_optics ORDER BY camera_id"
)
_CAMERA_OPTICS = (
    f"SELECT {_OPTICS_COLUMNS} FROM camera_optics WHERE camera_id = $1"
)
# A zoom clears a manual focus, since the camera's autofocus runs after
# it.
_SET_ZOOM = f"""
    INSERT INTO camera_optics (camera_id, magnification, updated_at)
    VALUES ($1, $2, clock_timestamp())
    ON CONFLICT (camera_id) DO UPDATE
        SET magnification = EXCLUDED.magnification,
            focus_position = NULL,
            updated_at = EXCLUDED.updated_at
    RETURNING {_OPTICS_COLUMNS}
"""
_ADD_VIEW_CHANGE = """
    INSERT INTO camera_view_changes
        (camera_id, magnification_before, magnification)
    VALUES ($1, $2, $3)
"""
_RECORDED_ZOOM = """
    SELECT magnification FROM camera_view_changes
    WHERE camera_id = $1
    ORDER BY changed_at DESC
    LIMIT 1
"""
_SET_FOCUS = f"""
    INSERT INTO camera_optics (camera_id, focus_position, updated_at)
    VALUES ($1, $2, clock_timestamp())
    ON CONFLICT (camera_id) DO UPDATE
        SET focus_position = EXCLUDED.focus_position,
            updated_at = EXCLUDED.updated_at
    RETURNING {_OPTICS_COLUMNS}
"""
# Autofocus and Reset focus leave the focus to the camera's autofocus.
_REQUEST_FOCUS = f"""
    INSERT INTO camera_optics
        (camera_id, focus_request_id, focus_request, updated_at)
    VALUES ($1, 1, $2, clock_timestamp())
    ON CONFLICT (camera_id) DO UPDATE
        SET focus_request_id = camera_optics.focus_request_id + 1,
            focus_request = EXCLUDED.focus_request,
            focus_position = NULL,
            updated_at = EXCLUDED.updated_at
    RETURNING {_OPTICS_COLUMNS}
"""
# The latest zoom change.
_LATEST_VIEW_CHANGE = """
    SELECT changed_at, zones_checked_at
    FROM camera_view_changes
    WHERE camera_id = $1
    ORDER BY changed_at DESC
    LIMIT 1
"""


def _items_to_check(kind: str) -> str:
    """The camera's active zones or lines (kind "zone" or "line") that
    need a check after the zoom at $2: each one whose version was drawn
    and last confirmed before it. Redrawing gives a new version and
    confirming sets confirmed_at, so each clears only its own mark.
    Only these fixed names reach the SQL."""
    table, versions, key = f"{kind}s", f"{kind}_versions", f"{kind}_id"
    return f"""
        SELECT t.{key}, t.name
        FROM {table} t
        JOIN {versions} v ON v.{key} = t.{key}
        WHERE t.camera_id = $1 AND v.valid_to IS NULL
          AND COALESCE(v.confirmed_at, v.valid_from) < $2
        ORDER BY t.name, t.{key}
    """


def _confirm_item(kind: str) -> str:
    """Confirm that one active zone or line of the camera still fits."""
    table, versions, key = f"{kind}s", f"{kind}_versions", f"{kind}_id"
    return f"""
        UPDATE {versions} v SET confirmed_at = now()
        FROM {table} t
        WHERE t.{key} = v.{key} AND t.camera_id = $1
          AND v.{key} = $2 AND v.valid_to IS NULL
        RETURNING v.{key}
    """


_ZONES_TO_CHECK = _items_to_check("zone")
_LINES_TO_CHECK = _items_to_check("line")
_CONFIRM_ZONE = _confirm_item("zone")
_CONFIRM_LINE = _confirm_item("line")
# "They still fit" confirms every zone and line of the camera at once.
_MARK_ZONES_CHECKED = """
    UPDATE camera_view_changes SET zones_checked_at = now()
    WHERE camera_id = $1 AND zones_checked_at IS NULL
"""
_CONFIRM_CAMERA_ZONES = """
    UPDATE zone_versions v SET confirmed_at = now()
    FROM zones t
    WHERE t.zone_id = v.zone_id AND t.camera_id = $1 AND v.valid_to IS NULL
"""
_CONFIRM_CAMERA_LINES = """
    UPDATE line_versions v SET confirmed_at = now()
    FROM lines t
    WHERE t.line_id = v.line_id AND t.camera_id = $1 AND v.valid_to IS NULL
"""


def _desired_optics(row) -> DesiredOptics:
    return DesiredOptics(
        camera_id=row["camera_id"],
        magnification=row["magnification"],
        focus_position=row["focus_position"],
        focus_request_id=row["focus_request_id"],
        focus_request=row["focus_request"],
        updated_at=row["updated_at"],
    )


# One camera's zones whose version is valid now, oldest zone first. A
# redrawn zone has one active version, so it appears once.
_CAMERA_ZONES = """
    SELECT z.zone_id, z.name, z.channel_id, zv.polygon
    FROM zones z
    JOIN zone_versions zv ON zv.zone_id = z.zone_id
    WHERE z.camera_id = $1
      AND zv.valid_from <= now()
      AND (zv.valid_to IS NULL OR zv.valid_to > now())
    ORDER BY z.created_at, z.zone_id
"""

# One camera's lines whose version is valid now, oldest line first, as
# _CAMERA_ZONES does for zones.
_CAMERA_LINES = """
    SELECT l.line_id, l.name, l.channel_id, lv.points, l.tailgating_enabled
    FROM lines l
    JOIN line_versions lv ON lv.line_id = l.line_id
    WHERE l.camera_id = $1
      AND lv.valid_from <= now()
      AND (lv.valid_to IS NULL OR lv.valid_to > now())
    ORDER BY l.created_at, l.line_id
"""


def _filter_zones_sql(include_non_anomalies: bool) -> str:
    """Zone options SQL: active zones plus historical event zones."""
    anomaly_join = (
        ""
        if include_non_anomalies
        else f"\n        JOIN {_ANOMALIES} a ON a.event_id = e.event_id"
    )
    return f"""
    SELECT z.zone_id, z.name, z.camera_id,
           {_camera_label("name", "z.camera_id", 3)} AS camera_name,
           {_camera_label("location", "z.camera_id", 3)} AS camera_location
    FROM zones z
    LEFT JOIN cameras c ON c.camera_id = z.camera_id
    WHERE ($1::uuid IS NULL OR z.camera_id = $1)
    AND ($2::text IS NULL
         OR {_camera_label("location", "z.camera_id", 3)} = $2)
    AND (EXISTS (
        SELECT 1 FROM zone_versions zv
        WHERE zv.zone_id = z.zone_id
          AND zv.valid_from <= now()
          AND (zv.valid_to IS NULL OR zv.valid_to > now())
    ) OR EXISTS (
        SELECT 1 FROM zone_versions zv
        JOIN events e ON e.zone_version_id = zv.zone_version_id{anomaly_join}
        WHERE zv.zone_id = z.zone_id
    ))
    ORDER BY z.name, camera_name, z.zone_id
"""


# The zone filter's options (U3-04-01): every zone drawn now, as on the
# Zones & lines page, and removed zones whose anomalies can still be
# filtered. Only the zones of the camera $1 and of the cameras in the
# location $2 when they are set; camera labels in $3.
_FILTER_ZONES = _filter_zones_sql(False)
_EVENT_FILTER_ZONES = _filter_zones_sql(True)

# The Saved page's zone options (U3-20-06): only zones with a saved
# anomaly or saved normal event, so a filter never offers a value
# without one. Parameters as in _FILTER_ZONES.
_SAVED_FILTER_ZONES = f"""
    SELECT z.zone_id, z.name, z.camera_id,
           {_camera_label("name", "z.camera_id", 3)} AS camera_name,
           {_camera_label("location", "z.camera_id", 3)} AS camera_location
    FROM zones z
    LEFT JOIN cameras c ON c.camera_id = z.camera_id
    WHERE ($1::uuid IS NULL OR z.camera_id = $1)
    AND ($2::text IS NULL
         OR {_camera_label("location", "z.camera_id", 3)} = $2)
    AND (EXISTS (
        SELECT 1 FROM zone_versions zv
        JOIN events e ON e.zone_version_id = zv.zone_version_id
        JOIN {_ANOMALIES} a ON a.event_id = e.event_id
        JOIN saved_anomalies s ON s.anomaly_id = a.anomaly_id
        WHERE zv.zone_id = z.zone_id
    ) OR EXISTS (
        SELECT 1 FROM zone_versions zv
        JOIN events e ON e.zone_version_id = zv.zone_version_id
        JOIN saved_events se ON se.event_id = e.event_id
        WHERE zv.zone_id = z.zone_id
          AND NOT EXISTS (
              SELECT 1 FROM {_ANOMALIES} a WHERE a.event_id = e.event_id
          )
    ))
    ORDER BY z.name, camera_name, z.zone_id
"""


# Saving a camera's zones or lines. Every statement runs in one
# transaction, so now() is the same moment for every row: an ended
# version's valid_to is its new version's valid_from.
@dataclass(frozen=True)
class _SaveStatements:
    lock: str
    end_version: str
    rename: str
    insert: str
    insert_version: str
    # Sets Kind.setting_field; None for a kind without one.
    set_setting: Optional[str] = None


def _save_statements(
    kind: str, shape: str, setting: Optional[str] = None
) -> _SaveStatements:
    """The save SQL for the tables of kind ("zone": zones,
    zone_versions, zone_id), its shape column and its setting column.
    Only these fixed names reach the SQL.
    """
    table, versions, key = f"{kind}s", f"{kind}_versions", f"{kind}_id"
    return _SaveStatements(
        # One save per camera at a time, also before it has any.
        lock=(
            "SELECT pg_advisory_xact_lock("
            f"hashtextextended('{table}:' || $1, 0))"
        ),
        end_version=f"""
            UPDATE {versions} SET valid_to = now()
            WHERE {key} = $1
              AND valid_from <= now()
              AND (valid_to IS NULL OR valid_to > now())
        """,
        rename=f"UPDATE {table} SET name = $2 WHERE {key} = $1",
        set_setting=(
            f"UPDATE {table} SET {setting} = $2 WHERE {key} = $1"
            if setting
            else None
        ),
        insert=f"""
            INSERT INTO {table} (camera_id, channel_id, name)
            VALUES ($1, $2, $3)
            RETURNING {key}
        """,
        # A drawing saved by the user is confirmed when it is saved.
        insert_version=f"""
            INSERT INTO {versions} (
                {key}, version_number, {shape}, origin, confirmed_at,
                valid_from
            )
            SELECT $1, COALESCE(MAX(version_number), 0) + 1, $2::jsonb,
                   'manual', now(), now()
            FROM {versions}
            WHERE {key} = $1
        """,
    )


_SAVE_ZONES = _save_statements("zone", "polygon")
_SAVE_LINES = _save_statements("line", "points", "tailgating_enabled")

_ACTIVE_LINES = """
    SELECT l.line_id, l.camera_id, l.channel_id, lv.points
    FROM lines l
    JOIN line_versions lv ON lv.line_id = l.line_id
    WHERE lv.valid_from <= now()
      AND (lv.valid_to IS NULL OR lv.valid_to > now())
    ORDER BY l.camera_id, l.channel_id, l.line_id
"""

# The newest change: a version was created (drawn or redrawn) or ended
# (redrawn or removed). GREATEST skips NULLs, so this is NULL only when
# both tables are empty.
_ZONE_CONFIG_CHANGED_AT = """
    SELECT GREATEST(
        (SELECT MAX(created_at) FROM zone_versions),
        (SELECT MAX(valid_to) FROM zone_versions),
        (SELECT MAX(created_at) FROM line_versions),
        (SELECT MAX(valid_to) FROM line_versions)
    )
"""

_UNIX_EPOCH = datetime(1970, 1, 1, tzinfo=timezone.utc)


def _saved_zones(rows) -> List[SavedZone]:
    """Zones from _CAMERA_ZONES rows; the JSONB polygon is text."""
    return [
        SavedZone(**{**row, "polygon": json.loads(row["polygon"])})
        for row in rows
    ]


def _saved_lines(rows) -> List[SavedLine]:
    """Lines from _CAMERA_LINES rows; the JSONB points are text."""
    return [
        SavedLine(**{**row, "points": json.loads(row["points"])})
        for row in rows
    ]


def _points_json(points) -> str:
    """A zone's polygon or a line's points as stored in the version
    tables: [{"x": .., "y": ..}]."""
    return json.dumps([{"x": point.x, "y": point.y} for point in points])


def _unix_millis(moment: Optional[datetime]) -> int:
    """Unix milliseconds of moment, or 0 for None."""
    if moment is None:
        return 0
    return (moment - _UNIX_EPOCH) // timedelta(milliseconds=1)


# Sort directions for GET /anomalies?order= (U3-20-01).
_DETECTED_ORDER = {"desc": "DESC", "asc": "ASC"}


# Camera image health periods (story T1-19). A period opens when a
# type becomes active and closes at the camera time it stops; $3 is that
# time.
# The insert skips a type that already has an open period, and one whose
# period with this start was closed already, so the same state applied
# again changes nothing.
_OPEN_HEALTH_PERIOD = """
    INSERT INTO camera_health_periods (camera_id, health_type, started_at)
    SELECT $1, $2, $3
    WHERE NOT EXISTS (
        SELECT 1 FROM camera_health_periods
        WHERE camera_id = $1 AND health_type = $2
          AND (ended_at IS NULL OR started_at = $3)
    )
    ON CONFLICT (camera_id, health_type) WHERE ended_at IS NULL DO NOTHING
"""
# An active type with a later start than its open period means Part 3
# missed that it stopped and started again, for example while the stream
# from Part 1 was down. The open period is ended at the new start, the
# latest time it can have ended, so the new one gets its own period.
_END_EARLIER_HEALTH_PERIOD = """
    UPDATE camera_health_periods
    SET ended_at = $3
    WHERE camera_id = $1 AND health_type = $2 AND ended_at IS NULL
      AND started_at < $3
"""
# A camera clock that went back must not end a period before it started.
_CLOSE_HEALTH_PERIOD = """
    UPDATE camera_health_periods
    SET ended_at = GREATEST(started_at, $3)
    WHERE camera_id = $1 AND health_type = $2 AND ended_at IS NULL
"""
_HEALTH_PERIODS = """
    SELECT period_id, camera_id, health_type, started_at, ended_at,
           seen_at IS NOT NULL AS seen
    FROM camera_health_periods
    WHERE ($1::uuid IS NULL OR camera_id = $1)
    ORDER BY started_at DESC, period_id
    LIMIT $2
"""


# The start page day's AI summary (T3-30): its anomalies from $1 up to
# $2, labels in $3. Grouped by everything the facts count, so a busy
# day is a few hundred rows, not every anomaly.
_DAY_GROUPS = f"""
    SELECT EXTRACT(HOUR FROM a.detected_at
                   AT TIME ZONE 'Europe/Stockholm')::int AS hour,
           a.anomaly_type, a.anomaly_type_name,
           a.event_type_id, a.event_type,
           a.camera_id, a.camera_name, a.zone_id, a.zone_name,
           a.severity,
           a.saved,
           a.saved AND EXISTS (
               SELECT 1 FROM anomaly_comments ac
               WHERE ac.anomaly_id = a.anomaly_id
           ) AS has_notes,
           count(*) AS count
    FROM ({_anomaly_select(3)}) AS a
    WHERE a.detected_at >= $1 AND a.detected_at < $2
    GROUP BY 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12
"""
# The day's most severe high-severity anomalies, the highest score
# first, then the earliest; at most $4. Not the day's first ones.
_DAY_HIGH = f"""
    SELECT a.detected_at, a.anomaly_type, a.anomaly_type_name,
           a.event_type_id, a.event_type,
           a.camera_id, a.camera_name, a.zone_id, a.zone_name,
           a.object_type
    FROM ({_anomaly_select(3)}) AS a
    WHERE a.detected_at >= $1 AND a.detected_at < $2
      AND a.severity = 'high'
    ORDER BY a.score DESC, a.detected_at, a.anomaly_id
    LIMIT $4
"""
# Camera health periods that overlap $1 to $2, labels in $3.
_DAY_HEALTH = f"""
    SELECT h.camera_id,
           {_camera_label("name", "h.camera_id", 3)} AS camera_name,
           h.health_type, h.started_at, h.ended_at
    FROM camera_health_periods h
    LEFT JOIN cameras c ON c.camera_id = h.camera_id
    WHERE h.started_at < $2 AND (h.ended_at IS NULL OR h.ended_at > $1)
    ORDER BY h.started_at, h.camera_id, h.health_type
    LIMIT $4
"""
# For each range $1[i] to $2[i]: its anomalies, and whether any event
# was stored then (the system was running). The events are found by
# when they occurred, which idx_events_occurred_at indexes.
_EARLIER_DAYS = f"""
    SELECT r.i,
           (SELECT count(*) FROM {_ANOMALIES} a
            WHERE a.detected_at >= r.start_at AND a.detected_at < r.end_at)
               AS count,
           EXISTS (SELECT 1 FROM events e
                   WHERE {_EVENT_OCCURRED_AT} >= r.start_at
                     AND {_EVENT_OCCURRED_AT} < r.end_at) AS ran
    FROM unnest($1::timestamptz[], $2::timestamptz[])
         WITH ORDINALITY AS r(start_at, end_at, i)
    ORDER BY r.i
"""
# The saved normal events of the day from $1 up to $2, by when
# they happened, as the Saved page lists them.
_DAY_SAVED_EVENTS = f"""
    SELECT count(*)
    FROM saved_events se
    JOIN events e ON e.event_id = se.event_id
    WHERE {_EVENT_OCCURRED_AT} >= $1 AND {_EVENT_OCCURRED_AT} < $2
      AND NOT EXISTS (SELECT 1 FROM {_ANOMALIES} a
                      WHERE a.event_id = e.event_id)
"""
_DAY_SUMMARY = """
    SELECT summary, model, created_at FROM day_summaries
    WHERE summary_date = $1 AND timezone = 'Europe/Stockholm'
"""
_SAVE_DAY_SUMMARY = """
    INSERT INTO day_summaries (summary_date, summary, model)
    VALUES ($1, $2::jsonb, $3)
    ON CONFLICT (summary_date, timezone) DO UPDATE
    SET summary = EXCLUDED.summary, model = EXCLUDED.model,
        created_at = now()
    RETURNING created_at
"""


# --------------------------------------------------------------------
# Statistics (T3-35)
# --------------------------------------------------------------------
# Parameters of both statistics queries: $1 the first day read (the
# previous period's first day, or the period's own when the previous is
# not needed), $2 and $3 the period's first and last day, then the
# filters: $4 camera, $5 zone (zones.zone_id), $6 event type, $7 object
# type, $8 weekday and $9 hour.
_STOCKHOLM = "AT TIME ZONE 'Europe/Stockholm'"

# A name of Part 2's that is put into the SQL text.
_SAFE_NAME = re.compile(r"^[a-z0-9_]+$")


def _stored_value_sql(kind: str, name: str) -> str:
    """SQL for one place a normal event's measured value is stored."""
    if not _SAFE_NAME.match(name):
        raise ValueError(f"unsafe measured value name: {name!r}")
    if kind == ATTRIBUTE:
        # An attribute that is missing or not a number is no value.
        return (
            f"CASE WHEN jsonb_typeof(e.attributes -> '{name}') = 'number' "
            f"THEN (e.attributes ->> '{name}')::double precision END"
        )
    return (
        "(SELECT m.value FROM event_metrics m "
        f"WHERE m.event_id = e.event_id AND m.metric_name = '{name}')"
    )


def _normal_event_value_sql() -> str:
    """SQL for the measured value of normal event e, of event type ety,
    where MEASURED_VALUES says; NULL for a type without one."""
    cases = "\n".join(
        f"                WHEN '{code}' THEN COALESCE("
        + ", ".join(_stored_value_sql(kind, name) for kind, name in places)
        + ")"
        for code, places in MEASURED_VALUES.items()
        if _SAFE_NAME.match(code)
    )
    return f"""CASE ety.code
{cases}
                END"""


# What normal event $1 was compared with, for the bar in its detail
# panel: its measured value, the baseline Part 2 evaluated it
# with (event_baselines), and the user's rule that applied when it
# happened. Part 2 keeps no threshold for a normal event, so
# _applied_threshold works it out from these as Part 2 does.
_NORMAL_EVENT_COMPARISON = f"""
    SELECT {_normal_event_value_sql()} AS observed_value,
           COALESCE(ety.is_boolean, false) AS is_boolean,
           b.default_threshold,
           CASE WHEN jsonb_typeof(b.statistics -> 'p95') = 'number'
                THEN (b.statistics ->> 'p95')::double precision END AS p95,
           CASE WHEN jsonb_typeof(b.statistics -> 'p99') = 'number'
                THEN (b.statistics ->> 'p99')::double precision END AS p99,
           o.mode AS rule_mode, o.value AS rule_value
    FROM events e
    JOIN event_types ety ON ety.event_type_id = e.event_type_id
    JOIN LATERAL (
        SELECT b.*
        FROM event_baselines eb
        JOIN baselines b ON b.baseline_id = eb.baseline_id
        WHERE eb.event_id = e.event_id
        -- A suspected collision links both tracks' baselines; its value
        -- is the triggering track's, whose baseline is in its attributes.
        ORDER BY (b.baseline_id::text = e.attributes ->> 'baseline_id')
                     DESC NULLS LAST,
                 b.default_threshold IS NULL, b.metric_name, b.baseline_id
        LIMIT 1
    ) b ON true
    LEFT JOIN LATERAL threshold_override_for(
        b.event_type_id, b.camera_id, b.channel_id, b.zone_version_id,
        b.object_type, b.metric_name, b.weekday, b.time_slot,
        {_EVENT_OCCURRED_AT}
    ) o ON true
    WHERE e.event_id = $1
"""


def _measured_value_sql() -> str:
    """SQL for the measured value of event e, of event type ety.

    An anomaly has the value Part 2 compared with the threshold in its
    highest-scoring anomaly row (top); a normal event has it where
    MEASURED_VALUES says. Only events of the filtered event type ($6)
    get a value, so the others cost no lookup.
    """
    return f"""CASE WHEN e.event_type_id = $6 THEN COALESCE(
                top.observed_value,
                {_normal_event_value_sql()}) END"""


def _objectless_type_sql() -> str:
    """SQL for the object type of event e, of event type ety, when its
    type has no object.

    A sound is heard, not seen, so its events have no subject track and
    are counted as "sound", as Part 2 names their object type
    (FIXED_OBJECT_TYPES), not as unknown objects. Other events
    without a subject are unknown: their object was not identified.
    """
    types = {
        code: FIXED_OBJECT_TYPES[code]
        for code in sorted(_OBJECTLESS_EVENT_TYPES)
    }
    if not all(map(_SAFE_NAME.match, [*types, *types.values()])):
        raise ValueError(f"unsafe event or object type: {types!r}")
    cases = "\n".join(
        f"                   WHEN '{code}' THEN '{object_type}'"
        for code, object_type in types.items()
    )
    return f"""CASE ety.code
{cases}
                   END"""


def _statistics_scope(measured: bool = False) -> str:
    """The CTE scope: one row per event from day $1 to day $3.

    Each row has the values the events are grouped by, in Stockholm
    time, whether it is in the period itself (current) or before it,
    its severity, and one flag per filter that says whether the event
    passes it. A part of the statistics leaves out its own filter by
    not asking for that flag, so the conditions are written once.
    measured adds the event's measured value and threshold (what-if).

    The subject tracks and the anomaly rows are joined as sets, not
    looked up per event, so 100 000 events stay fast (U3-35-20).
    """
    occurred = _EVENT_OCCURRED_AT
    period_start = f"($2::date::timestamp {_STOCKHOLM})"
    attributes = ", e.attributes" if measured else ""
    value = (
        f"""
               {_measured_value_sql()} AS value,
               top.threshold_value AS threshold,"""
        if measured
        else ""
    )
    return f"""
    WITH in_range AS MATERIALIZED (
        SELECT e.event_id, e.camera_id, e.event_type_id,
               {_is_anomaly("e")} AS is_anomaly,
               e.zone_version_id{attributes},
               {_TRIGGERING_TRACK} AS triggering_track_id,
               {occurred} AS occurred_at
        FROM events e
        WHERE {occurred} >= ($1::date::timestamp {_STOCKHOLM})
          AND {occurred} < (($3::date + 1)::timestamp {_STOCKHOLM})
    ),
    -- The subject track of each event, chosen as in _anomaly_select.
    -- The previous period needs it only for the object type filter.
    subjects AS (
        SELECT DISTINCT ON (et.event_id) et.event_id, t.object_type
        FROM in_range e
        JOIN event_tracks et
          ON et.event_id = e.event_id AND et.role = 'subject'
        JOIN tracks t ON t.track_id = et.track_id
        WHERE $7::text IS NOT NULL OR e.occurred_at >= {period_start}
        ORDER BY et.event_id, {_subject_order("e.triggering_track_id")}
    ),
    -- The most severe, then highest-scoring, anomaly row of each
    -- anomalous event, with its severity. Severity comes first because a
    -- Flag rule's severity does not follow the score.
    tops AS (
        SELECT DISTINCT ON (a.event_id)
               a.event_id, a.observed_value, a.threshold_value,
               {_severity("et")} AS severity
        FROM in_range e
        JOIN {_ANOMALIES} a ON a.event_id = e.event_id
        LEFT JOIN event_types et ON et.event_type_id = e.event_type_id
        WHERE e.is_anomaly
        ORDER BY a.event_id,
                 CASE {_severity("et")} WHEN 'high' THEN 0
                                        WHEN 'medium' THEN 1
                                        ELSE 2 END,
                 a.score DESC, a.anomaly_id
    ),
    raw AS (
        SELECT e.camera_id,
               e.event_type_id,
               e.is_anomaly AS anomaly,
               zv.zone_id,
               COALESCE(
                   NULLIF(subject.object_type, ''),
                   {_objectless_type_sql()},
                   'unknown'
               ) AS object_type,
               e.occurred_at >= {period_start} AS current,
               e.occurred_at {_STOCKHOLM} AS local_time,
               top.severity,{value}
               -- Followed up: one of its anomaly rows is saved or has a
               -- comment.
               e.is_anomaly AND EXISTS (
                   SELECT 1 FROM {_ANOMALIES} af
                   WHERE af.event_id = e.event_id
                     AND (EXISTS (SELECT 1 FROM saved_anomalies sa
                                  WHERE sa.anomaly_id = af.anomaly_id)
                          OR EXISTS (SELECT 1 FROM anomaly_comments ac
                                     WHERE ac.anomaly_id = af.anomaly_id))
               ) AS followed_up
        FROM in_range e
        LEFT JOIN zone_versions zv
               ON zv.zone_version_id = e.zone_version_id
        LEFT JOIN event_types ety ON ety.event_type_id = e.event_type_id
        LEFT JOIN subjects subject ON subject.event_id = e.event_id
        LEFT JOIN tops top ON top.event_id = e.event_id
    ),
    scope AS MATERIALIZED (
        SELECT raw.*,
               local_time::date AS day,
               EXTRACT(ISODOW FROM local_time)::int AS weekday,
               EXTRACT(HOUR FROM local_time)::int AS hour,
               anomaly AND severity = 'high' AS high,
               anomaly AND severity = 'medium' AS medium,
               -- An anomaly without an anomaly row is low.
               anomaly AND (severity IS NULL OR severity = 'low') AS low,
               ($4::uuid IS NULL OR camera_id = $4) AS in_camera,
               -- $11: only the events outside every zone ("No zone").
               ($5::uuid IS NULL OR zone_id = $5)
               AND (NOT $11::boolean OR zone_id IS NULL) AS in_zone,
               ($6::smallint IS NULL OR event_type_id = $6) AS in_type,
               ($7::text IS NULL OR object_type = $7) AS in_object,
               ($8::int IS NULL
                   OR EXTRACT(ISODOW FROM local_time)::int = $8)
               AND ($9::int IS NULL
                   OR EXTRACT(HOUR FROM local_time)::int = $9) AS in_time,
               -- Before the point in the previous period that the
               -- period itself has reached: true for all of a period
               -- that is over, and up to the same time of day for one
               -- that is still going on.
               local_time < (now() AT TIME ZONE 'Europe/Stockholm')
                   - make_interval(days => $3::date - $2::date + 1)
                   AS comparable
        FROM raw
    )"""


# The flag of each filter in scope.
_STATISTICS_FLAGS = {
    "camera": "in_camera",
    "zone": "in_zone",
    "type": "in_type",
    "object": "in_object",
    "time": "in_time",
}
# The values a part can be grouped by, with their SQL types.
_STATISTICS_KEYS = {
    "current": "boolean",
    "day": "date",
    "weekday": "int",
    "hour": "int",
    "camera_id": "uuid",
    "zone_id": "uuid",
    "event_type_id": "smallint",
    "object_type": "text",
}
# Each part of the answer: what it is grouped by, the filter it leaves
# out so that it keeps showing its alternatives (U3-35-05), and which
# events it counts besides: None is the period and the previous one.
# previous_totals counts the previous period only as far as the period
# itself has come, so that a day that is not over is not compared with
# a whole one.
_STATISTICS_PARTS = (
    ("trend", ("current", "day", "hour"), None, None),
    ("previous_totals", ("current",), None, "NOT current AND comparable"),
    ("heatmap", ("weekday", "hour"), "time", "current"),
    ("cameras", ("camera_id",), "camera", "current"),
    ("zones", ("zone_id",), "zone", "current"),
    ("object_types", ("object_type",), "object", "current"),
    ("event_types", ("event_type_id",), "type", "current"),
)
_STATISTICS_COUNTS = """count(*) AS events,
               count(*) FILTER (WHERE anomaly) AS anomalies,
               count(*) FILTER (WHERE high) AS high,
               count(*) FILTER (WHERE medium) AS medium,
               count(*) FILTER (WHERE low) AS low,
               count(*) FILTER (WHERE followed_up) AS followed_up"""


def _statistics_where(left_out: Optional[str], which: Optional[str]) -> str:
    """Every filter flag except the part's own, and which."""
    flags = [
        flag for name, flag in _STATISTICS_FLAGS.items() if name != left_out
    ]
    if which:
        flags.append(which)
    return " AND ".join(flags)


def _statistics_part_sql(
    part: str,
    keys: Tuple[str, ...],
    left_out: Optional[str],
    which: Optional[str],
) -> str:
    columns = ", ".join(
        key if key in keys else f"NULL::{sql_type} AS {key}"
        for key, sql_type in _STATISTICS_KEYS.items()
    )
    return f"""
        SELECT '{part}'::text AS part, {columns},
               {_STATISTICS_COUNTS}
        FROM scope
        WHERE {_statistics_where(left_out, which)}
        GROUP BY {", ".join(keys)}"""


def _statistics_sql() -> str:
    """Every part of GET /statistics in one query; labels are $10.

    $11 keeps only the events outside every zone (the scope's in_zone).
    """
    parts = "\n        UNION ALL".join(
        _statistics_part_sql(*part) for part in _STATISTICS_PARTS
    )
    camera = "COALESCE(g.camera_id, z.camera_id)"
    return f"""{_statistics_scope()}
    SELECT g.*,
           z.name AS zone_name,
           z.camera_id AS zone_camera_id,
           {_camera_label("name", camera, 10)} AS camera_name,
           ety.display_name AS event_type_name,
           ety.code AS event_type_code
    FROM ({parts}
    ) g
    LEFT JOIN zones z ON z.zone_id = g.zone_id
    LEFT JOIN cameras c ON c.camera_id = {camera}
    LEFT JOIN event_types ety ON ety.event_type_id = g.event_type_id
"""


_STATISTICS = _statistics_sql()
# The measured values of the events that every filter keeps, for one
# measurable event type ($6): a summary, repeated on each row, and the
# number of events in each bin of equal width from the lowest to the
# highest value. A value on a border belongs to the higher bin and the
# highest value to the last. would_flag counts the values greater than
# the tried threshold ($10); equal is not flagged, as in Part 2. $11 is
# outside_zones, as in _STATISTICS.
_STATISTICS_WHAT_IF = f"""{_statistics_scope(measured=True)},
    measured AS (
        SELECT value, anomaly, threshold
        FROM scope
        WHERE {_statistics_where(None, "current")}
    ),
    summary AS (
        SELECT count(value) AS measured,
               count(*) - count(value) AS unmeasured,
               count(*) FILTER (WHERE anomaly AND value IS NOT NULL)
                   AS flagged,
               min(value) AS lowest,
               max(value) AS highest,
               percentile_cont(0.5) WITHIN GROUP (ORDER BY threshold)
                   FILTER (WHERE anomaly AND value IS NOT NULL)
                   AS typical_threshold,
               count(*) FILTER (WHERE value > $10::double precision)
                   AS would_flag
        FROM measured
    )
    SELECT s.*, b.bin, b.bin_events
    FROM summary s
    LEFT JOIN LATERAL (
        SELECT COALESCE(LEAST(floor(
                   (m.value - s.lowest) / NULLIF(s.highest - s.lowest, 0)
                   * {DISTRIBUTION_BINS})::int, {DISTRIBUTION_BINS - 1}), 0)
                   AS bin,
               count(*) AS bin_events
        FROM measured m
        WHERE m.value IS NOT NULL
        GROUP BY 1
    ) b ON true
"""
# The code of an event type and the unit of its measured value.
_STATISTICS_EVENT_TYPE = """
    SELECT et.code,
           (SELECT m.unit FROM event_type_metrics m
            WHERE m.event_type_id = et.event_type_id
            ORDER BY m.metric_name
            LIMIT 1) AS unit
    FROM event_types et
    WHERE et.event_type_id = $1
"""


def _applied_threshold(
    mode: Optional[str],
    value: Optional[float],
    p95: Optional[float],
    p99: Optional[float],
    default_threshold: Optional[float],
    is_boolean: bool,
) -> Tuple[Optional[float], Optional[str]]:
    """The threshold a baseline's values are compared with, and its
    source as in anomalies.threshold_source.

    The rule's mode decides it as Part 2 does (U3-24-01): P95 or P99 of
    the baseline, the rule's value, or the default threshold. A boolean
    event has none, an ignore rule compares nothing, and Part 2 applies
    a rule only where its own rule evaluates the baseline, which is
    where it has a default threshold: then (None, None).
    """
    if is_boolean or mode == "ignore" or default_threshold is None:
        return None, None
    custom = {"p95": p95, "p99": p99, "value": value}.get(mode)
    # Like Part 2, a percentile the baseline lacks keeps the default.
    if custom is not None and custom > 0:
        return custom, mode
    return default_threshold, "default"


def _baseline_record(row) -> BaselineRecord:
    """A baseline row with the threshold that applies to it now.

    The rule's mode decides it as Part 2 does (U3-24-01): P95 or P99 of
    the baseline, the rule's value, or the default threshold; ignore
    flags nothing. A boolean event has no threshold and is flagged
    unless a rule says ignore.
    """
    fields = dict(row)
    rule_id = fields.pop("rule_id", None)
    mode = fields.pop("rule_mode", None)
    value = fields.pop("rule_value", None)
    severity = fields.pop("rule_severity", None)
    source = fields.pop("rule_source", None)
    statistics = json.loads(fields.pop("statistics"))
    rule = (
        ThresholdRule(
            override_id=rule_id,
            mode=mode,
            value=value,
            severity=severity,
            source=source or "manual",
        )
        if rule_id is not None
        else None
    )
    record = BaselineRecord(**fields, statistics=statistics, rule=rule)
    record.changed = changes_default(mode, severity, record.default_severity)
    record.flagged = mode != "ignore"
    record.threshold, _ = _applied_threshold(
        mode,
        value,
        record.statistics.p95,
        record.statistics.p99,
        record.default_threshold,
        record.is_boolean,
    )
    return record


# How long, in seconds, the Event log reuses the rows its filter options
# are made of. Reading them scans every event or anomaly, and
# the dashboard asks again on every camera, zone or event type change.
# A camera, zone, event or anomaly type with its first event or anomaly
# is offered at most this much later, per backend process. Saved's
# options are never reused, and saving zones or marking an event as
# normal, or as an anomaly again, starts over. A link that opens the
# Event log with a camera, zone or type asks for refresh, so it is not
# rejected for a value newer than the rows. The cache is per process:
# Part 3 runs one uvicorn worker and one replica, so a zone save or a
# mark clears it for every request; with more, other processes would
# show the old options up to this much later.
FILTER_OPTIONS_TTL = 60.0


class _FilterRowsCache:
    """Rows of the filter options queries, reused for ttl seconds.

    Callers asking for a key while it is fetched wait for that fetch
    instead of starting their own. The repository runs on one event
    loop, so a lock per key is enough. clock gives seconds, such as
    time.monotonic.
    """

    def __init__(self, ttl: float, clock: Callable[[], float]) -> None:
        self._ttl = ttl
        self._clock = clock
        self._entries: dict = {}
        self._locks: dict = {}
        # Bumped by clear(), so a fetch that started before it does not
        # store rows read before the change.
        self._generation = 0
        # Number of fetches started, so a refresh can tell whether an
        # entry was read after it was asked for.
        self._fetches = 0

    async def get(
        self, key, fetch: Callable[[], Awaitable], refresh: bool = False
    ):
        """The rows of key, fetched again after ttl seconds.

        refresh reuses only rows whose fetch started after this call,
        such as those of another refresh it waited for, so they hold
        everything stored before it. Its rows are stored as any others.
        Rows within ttl are returned without the lock, so a refresh in
        progress does not hold up requests the stored rows can serve.
        """
        asked = self._fetches
        if not refresh and self._fresh(key):
            return self._entries[key][2]
        lock = self._locks.setdefault(key, asyncio.Lock())
        async with lock:
            entry = self._entries.get(key)
            if entry is not None and (
                entry[1] >= asked if refresh else self._fresh(key)
            ):
                return entry[2]
            # Rows are as old as the moment their query started.
            started, generation = self._clock(), self._generation
            number = self._fetches
            self._fetches += 1
            value = await fetch()
            if generation == self._generation:
                self._entries[key] = (started, number, value)
            return value

    def _fresh(self, key) -> bool:
        entry = self._entries.get(key)
        return entry is not None and self._clock() - entry[0] < self._ttl

    def clear(self) -> None:
        self._entries.clear()
        self._generation += 1


class PostgresRepo:
    """Reads baseline and anomaly data from PostgreSQL."""

    def __init__(
        self,
        pool: asyncpg.Pool,
        camera_labels: Optional[dict] = None,
        clock: Callable[[], float] = monotonic,
    ) -> None:
        self._pool = pool
        # {camera UUID: {name, location}} from DASHBOARD_CAMERAS_JSON,
        # as the jsonb parameter of the queries that show camera names.
        self._camera_labels = json.dumps(camera_labels or {})
        # {event type id: lock}: threshold saves for one event type wait
        # here, without a connection, so waiting saves cannot take the
        # whole pool from other requests.
        self._threshold_save_locks: defaultdict = defaultdict(asyncio.Lock)
        self._filter_rows = _FilterRowsCache(FILTER_OPTIONS_TTL, clock)

    @classmethod
    async def connect(
        cls, database_url: str, camera_labels: Optional[dict] = None
    ) -> "PostgresRepo":
        pool = await asyncpg.create_pool(database_url, min_size=1, max_size=5)
        logger.info("PostgreSQL connection pool established")
        return cls(pool, camera_labels)

    async def close(self) -> None:
        await self._pool.close()

    async def get_camera_zone_line_counts(self, camera_ids):
        """Count currently valid zones and lines for each camera."""
        if not camera_ids:
            return {}

        rows = await self._pool.fetch(
            """
            SELECT camera_id,
                COUNT(*) FILTER (WHERE kind = 'zone') AS zone_count,
                COUNT(*) FILTER (WHERE kind = 'line') AS line_count
            FROM (
                SELECT z.camera_id, 'zone' AS kind
                FROM zones z
                WHERE z.camera_id = ANY($1::uuid[])
                    AND EXISTS (
                        SELECT 1
                        FROM zone_versions zv
                        WHERE zv.zone_id = z.zone_id
                            AND zv.valid_from <= NOW()
                            AND (zv.valid_to IS NULL
                            OR zv.valid_to > NOW())
                        )
                    UNION ALL

                    SELECT l.camera_id, 'line' AS kind
                    FROM lines l
                    WHERE l.camera_id = ANY($1::uuid[])
                        AND EXISTS (
                            SELECT 1
                            FROM line_versions lv
                            WHERE lv.line_id = l.line_id
                                AND lv.valid_from <= NOW()
                                AND (lv.valid_to IS NULL
                                OR lv.valid_to > NOW())
                        )
                    ) AS configured
                    GROUP BY camera_id
                    """,
            camera_ids,
        )
        return {
            str(row["camera_id"]): {
                "zone_count": row["zone_count"],
                "line_count": row["line_count"],
            }
            for row in rows
        }

    async def get_anomalies(
        self,
        limit: int = 50,
        offset: int = 0,
        camera_id: Optional[UUID] = None,
        location: Optional[str] = None,
        event_type_id: Optional[int] = None,
        anomaly_type: Optional[str] = None,
        start_time: Optional[datetime] = None,
        end_time: Optional[datetime] = None,
        saved: Optional[bool] = None,
        start_time_of_day: Optional[time] = None,
        end_time_of_day: Optional[time] = None,
        zone_id: Optional[UUID] = None,
        order: str = "desc",
    ) -> List[AnomalyRecord]:
        """Return filtered anomalies, newest first, or oldest first."""
        # Only fixed strings reach the SQL, never the request text.
        direction = _DETECTED_ORDER[order]

        query = (
            _anomaly_select(13)
            + _ANOMALY_FILTERS
            + f"""
            ORDER BY detected_at {direction}, anomaly_id
            LIMIT $11 OFFSET $12
        """
        )

        rows = await self._pool.fetch(
            query,
            camera_id,
            location,
            event_type_id,
            anomaly_type,
            start_time,
            end_time,
            saved,
            start_time_of_day,
            end_time_of_day,
            zone_id,
            limit,
            offset,
            self._camera_labels,
        )

        return [AnomalyRecord(**dict(row)) for row in rows]

    async def count_anomalies(
        self,
        camera_id: Optional[UUID] = None,
        location: Optional[str] = None,
        event_type_id: Optional[int] = None,
        anomaly_type: Optional[str] = None,
        start_time: Optional[datetime] = None,
        end_time: Optional[datetime] = None,
        saved: Optional[bool] = None,
        start_time_of_day: Optional[time] = None,
        end_time_of_day: Optional[time] = None,
        zone_id: Optional[UUID] = None,
    ) -> int:
        """Return how many anomalies match the filters, on all pages."""
        row = await self._pool.fetchrow(
            _ANOMALY_COUNT,
            camera_id,
            location,
            event_type_id,
            anomaly_type,
            start_time,
            end_time,
            saved,
            start_time_of_day,
            end_time_of_day,
            zone_id,
            self._camera_labels,
        )
        return row["total"]

    async def get_hourly_counts(
        self,
        day: date,
        camera_id: Optional[UUID] = None,
        location: Optional[str] = None,
        event_type_id: Optional[int] = None,
        anomaly_type: Optional[str] = None,
        start_time: Optional[datetime] = None,
        end_time: Optional[datetime] = None,
        start_time_of_day: Optional[time] = None,
        end_time_of_day: Optional[time] = None,
        zone_id: Optional[UUID] = None,
    ) -> List[AnomalyHourlyCount]:
        """Return filtered anomalies per Stockholm hour of day, 0–23.

        Each hour also counts its anomalies per severity, over
        all of them in the database. Hours without anomalies are 0. On
        the autumn daylight saving change both 02:xx hours count as
        hour 2; in spring hour 2 does not exist and is 0.
        """
        rows = await self._pool.fetch(
            _HOURLY_COUNTS,
            camera_id,
            location,
            event_type_id,
            anomaly_type,
            start_time,
            end_time,
            None,  # saved is not a filter of the counts
            start_time_of_day,
            end_time_of_day,
            zone_id,
            day,
            self._camera_labels,
        )
        by_hour = {row["hour"]: row for row in rows}
        fields = ("count", "high", "medium", "low")
        return [
            AnomalyHourlyCount(
                hour=hour,
                **{
                    field: by_hour[hour][field] if hour in by_hour else 0
                    for field in fields
                },
            )
            for hour in range(24)
        ]

    @staticmethod
    def _deserialize_detail(row) -> dict:
        fields = dict(row)
        # asyncpg returns json as text and an empty aggregate as NULL.
        fields["metrics"] = json.loads(fields["metrics"] or "[]")
        fields["object_types"] = fields["object_types"] or []
        fields["attributes"] = json.loads(fields["attributes"] or "{}")
        fields["tracks"] = json.loads(fields["tracks"] or "[]")
        return fields

    async def get_anomaly(self, anomaly_id: UUID) -> Optional[AnomalyDetail]:
        """Return one anomaly with the supporting data of its event.

        Query errors are raised, so callers can tell them apart from an
        unknown ID.
        """
        row = await self._pool.fetchrow(
            _ANOMALY_DETAIL_SELECT, anomaly_id, self._camera_labels
        )
        if row is None:
            return None
        return AnomalyDetail(**self._deserialize_detail(row))

    async def get_event_zone(self, event_id: UUID) -> Optional[OverlayZone]:
        """The zone of the event as it was then, or None."""
        row = await self._pool.fetchrow(_EVENT_ZONE, event_id)
        if row is None:
            return None
        return OverlayZone(
            name=row["name"],
            polygon=json.loads(row["polygon"]),
            involved=True,
        )

    async def get_places_at(
        self,
        camera_id: UUID,
        channel_id: str,
        at: datetime,
        event_id: UUID,
    ) -> tuple[List[OverlayZone], List[OverlayLine]]:
        """The channel's zones and lines as they were at the time at,
        with the event's own zone or line marked as involved."""
        async with self._pool.acquire() as conn:
            zone_rows = await conn.fetch(
                _PLACES_AT_ZONES, camera_id, channel_id, at, event_id
            )
            line_rows = await conn.fetch(
                _PLACES_AT_LINES, camera_id, channel_id, at, event_id
            )
        zones = [
            OverlayZone(
                name=row["name"],
                polygon=json.loads(row["polygon"]),
                involved=row["involved"],
            )
            for row in zone_rows
        ]
        lines = [
            OverlayLine(
                name=row["name"],
                points=json.loads(row["points"]),
                involved=row["involved"],
            )
            for row in line_rows
        ]
        return zones, lines

    async def get_events(
        self,
        limit: int = 50,
        offset: int = 0,
        camera_id: Optional[UUID] = None,
        location: Optional[str] = None,
        event_type_id: Optional[int] = None,
        anomaly_type: Optional[str] = None,
        start_time: Optional[datetime] = None,
        end_time: Optional[datetime] = None,
        saved: Optional[bool] = None,
        start_time_of_day: Optional[time] = None,
        end_time_of_day: Optional[time] = None,
        zone_id: Optional[UUID] = None,
        order: str = "desc",
    ) -> List[EventRecord]:
        """Return filtered evaluated events (anomalous or normal)."""
        direction = _DETECTED_ORDER[order]
        # Flip tie-breaker so ASC uses backward index scan cleanly.
        tie_direction = "ASC" if direction == "DESC" else "DESC"
        query = _events_page_query(
            direction, tie_direction, saved_only=saved is True
        )
        rows = await self._pool.fetch(
            query,
            camera_id,
            location,
            event_type_id,
            anomaly_type,
            start_time,
            end_time,
            saved,
            start_time_of_day,
            end_time_of_day,
            zone_id,
            limit,
            offset,
            self._camera_labels,
        )
        return [EventRecord(**dict(row)) for row in rows]

    async def count_events(
        self,
        camera_id: Optional[UUID] = None,
        location: Optional[str] = None,
        event_type_id: Optional[int] = None,
        anomaly_type: Optional[str] = None,
        start_time: Optional[datetime] = None,
        end_time: Optional[datetime] = None,
        saved: Optional[bool] = None,
        start_time_of_day: Optional[time] = None,
        end_time_of_day: Optional[time] = None,
        zone_id: Optional[UUID] = None,
    ) -> int:
        """Return total count of matching evaluated events."""
        row = await self._pool.fetchrow(
            _SAVED_EVENT_COUNT if saved is True else _EVENT_COUNT,
            camera_id,
            location,
            event_type_id,
            anomaly_type,
            start_time,
            end_time,
            saved,
            start_time_of_day,
            end_time_of_day,
            zone_id,
            self._camera_labels,
        )
        return row["total"]

    async def get_event_hourly_counts(
        self,
        day: date,
        camera_id: Optional[UUID] = None,
        location: Optional[str] = None,
        event_type_id: Optional[int] = None,
        anomaly_type: Optional[str] = None,
        start_time: Optional[datetime] = None,
        end_time: Optional[datetime] = None,
        start_time_of_day: Optional[time] = None,
        end_time_of_day: Optional[time] = None,
        zone_id: Optional[UUID] = None,
    ) -> List[HourlyCount]:
        """Return filtered evaluated events per Stockholm hour."""
        rows = await self._pool.fetch(
            _EVENT_HOURLY_COUNTS,
            camera_id,
            location,
            event_type_id,
            anomaly_type,
            start_time,
            end_time,
            None,
            start_time_of_day,
            end_time_of_day,
            zone_id,
            day,
            self._camera_labels,
        )
        counts = {row["hour"]: row["count"] for row in rows}
        return [
            HourlyCount(hour=hour, count=counts.get(hour, 0))
            for hour in range(24)
        ]

    async def get_event(self, event_id: UUID) -> Optional[EventDetail]:
        """Return one event (anomalous or normal) with event details."""
        row = await self._pool.fetchrow(
            _EVENT_DETAIL_SELECT, event_id, self._camera_labels
        )
        if row is None:
            return None
        detail = EventDetail(**self._deserialize_detail(row))
        if detail.marked_normal:
            await self._add_marked_comparison(detail)
        elif detail.anomaly_id is None:
            await self._add_comparison(detail)
        return detail

    async def _add_marked_comparison(self, detail: EventDetail) -> None:
        """Give an event marked as normal the value and threshold of
        the anomaly it was marked from, so its panel still shows why
        Part 2 flagged it."""
        row = await self._pool.fetchrow(
            _MARKED_ANOMALY_COMPARISON, detail.event_id
        )
        if row is None:
            return
        detail.observed_value = row["observed_value"]
        detail.threshold_value = row["threshold_value"]
        detail.threshold_source = row["threshold_source"]
        detail.default_threshold = row["default_threshold"]

    async def _add_comparison(self, detail: EventDetail) -> None:
        """Give a normal event its measured value and the threshold it
        was compared with, as an anomaly has them, for the bar in its
        detail panel. An event without both keeps neither."""
        row = await self._pool.fetchrow(
            _NORMAL_EVENT_COMPARISON, detail.event_id
        )
        if row is None or row["observed_value"] is None:
            return
        threshold, source = _applied_threshold(
            row["rule_mode"],
            row["rule_value"],
            row["p95"],
            row["p99"],
            row["default_threshold"],
            row["is_boolean"],
        )
        if threshold is None:
            return
        detail.observed_value = row["observed_value"]
        detail.threshold_value = threshold
        detail.threshold_source = source
        detail.default_threshold = row["default_threshold"]

    async def _read_filter_rows(
        self, include_non_anomalies: bool, saved_only: bool
    ) -> Tuple[list, list]:
        """The distinct option rows and all zone options, unnarrowed."""
        if include_non_anomalies:
            options_query = f"""
            SELECT DISTINCT
                pairs.camera_id,
                {_camera_label("name", "pairs.camera_id", 1)} AS camera_name,
                {_camera_label("location", "pairs.camera_id", 1)} AS location,
                zv.zone_id,
                et.event_type_id,
                et.display_name AS event_type,
                pairs.anomaly_type,
                {_anomaly_type_name("pairs.anomaly_type")}
                    AS anomaly_type_name
            FROM (
                SELECT ev.camera_id, ev.zone_version_id, ev.event_type_id,
                       NULL::text AS anomaly_type
                FROM (
                    SELECT DISTINCT camera_id, zone_version_id, event_type_id
                    FROM events
                ) AS ev
                UNION ALL
                SELECT DISTINCT
                    e.camera_id, e.zone_version_id, e.event_type_id,
                    a.anomaly_type
                FROM {_ANOMALIES} a
                JOIN events e ON e.event_id = a.event_id
            ) AS pairs
            LEFT JOIN cameras c ON c.camera_id = pairs.camera_id
            LEFT JOIN event_types et ON et.event_type_id = pairs.event_type_id
            LEFT JOIN zone_versions zv
                ON zv.zone_version_id = pairs.zone_version_id
        """
        else:
            # The Saved page only offers values of saved anomalies and
            # saved normal events, which have no anomaly type.
            source = (
                f"""(
                SELECT a.event_id, a.anomaly_type
                FROM {_ANOMALIES} a
                JOIN saved_anomalies s ON s.anomaly_id = a.anomaly_id
                UNION ALL
                SELECT se.event_id, NULL::text
                FROM saved_events se
                WHERE NOT EXISTS (
                    SELECT 1 FROM {_ANOMALIES} a WHERE a.event_id = se.event_id
                )
            ) AS a"""
                if saved_only
                else f"{_ANOMALIES} a"
            )
            options_query = f"""
            SELECT DISTINCT
                e.camera_id,
                {_camera_label("name", "e.camera_id", 1)} AS camera_name,
                {_camera_label("location", "e.camera_id", 1)} AS location,
                zv.zone_id,
                et.event_type_id,
                et.display_name AS event_type,
                a.anomaly_type,
                {_anomaly_type_name()} AS anomaly_type_name
            FROM {source}
            JOIN events e ON e.event_id = a.event_id
            LEFT JOIN cameras c ON c.camera_id = e.camera_id
            LEFT JOIN event_types et ON et.event_type_id = e.event_type_id
            LEFT JOIN zone_versions zv
                ON zv.zone_version_id = e.zone_version_id
        """
        rows = await self._pool.fetch(options_query, self._camera_labels)
        if include_non_anomalies:
            zone_query = _EVENT_FILTER_ZONES
        elif saved_only:
            zone_query = _SAVED_FILTER_ZONES
        else:
            zone_query = _FILTER_ZONES
        all_zones = await self._pool.fetch(
            zone_query, None, None, self._camera_labels
        )
        return rows, all_zones

    async def _fetch_filter_options(
        self,
        *,
        include_non_anomalies: bool,
        saved_only: bool = False,
        camera_id: Optional[UUID] = None,
        zone_id: Optional[UUID] = None,
        event_type_id: Optional[int] = None,
        location: Optional[str] = None,
        refresh: bool = False,
    ) -> dict:
        if saved_only:
            # Few rows, and a newly saved anomaly or event must show at
            # once (U3-20-06), so never reused.
            rows, all_zones = await self._read_filter_rows(
                include_non_anomalies, saved_only
            )
        else:
            rows, all_zones = await self._filter_rows.get(
                (include_non_anomalies, saved_only),
                lambda: self._read_filter_rows(
                    include_non_anomalies, saved_only
                ),
                refresh=refresh,
            )
        zones = [
            zone
            for zone in all_zones
            if (camera_id is None or zone["camera_id"] == camera_id)
            and (location is None or zone.get("camera_location") == location)
        ]
        # Camera options are global, even when the offered zones are
        # narrowed. Include zone owners without anomaly rows and retain
        # their location so location groups remain available.
        cameras = {}
        for row in rows:
            cameras.setdefault(
                row["camera_id"],
                {
                    "id": str(row["camera_id"]),
                    "name": row["camera_name"],
                    "location": row["location"],
                },
            )
        for zone in all_zones:
            cameras.setdefault(
                zone["camera_id"],
                {
                    "id": str(zone["camera_id"]),
                    "name": zone["camera_name"],
                    "location": zone.get("camera_location"),
                },
            )
        # A selection the one before it no longer offers, such as the
        # zone of another camera, is about to be reset, so it narrows
        # nothing.
        if zone_id not in {zone["zone_id"] for zone in zones}:
            zone_id = None
        in_camera = [
            row
            for row in rows
            if (camera_id is None or row["camera_id"] == camera_id)
            and (location is None or row["location"] == location)
        ]
        in_zone = [
            row
            for row in in_camera
            if zone_id is None or row["zone_id"] == zone_id
        ]
        if event_type_id not in {row["event_type_id"] for row in in_zone}:
            event_type_id = None
        of_event_type = [
            row
            for row in in_zone
            if event_type_id is None or row["event_type_id"] == event_type_id
        ]

        return {
            "cameras": [cameras[key] for key in sorted(cameras, key=str)],
            # The camera tells zones with the same name apart.
            "zones": [
                {
                    "id": str(zone["zone_id"]),
                    "camera_id": str(zone["camera_id"]),
                    "name": zone["name"],
                    "camera_name": zone["camera_name"],
                }
                for zone in zones
            ],
            "locations": sorted(
                {
                    camera["location"]
                    for camera in cameras.values()
                    if camera["location"]
                }
            ),
            "event_types": [
                {
                    "id": type_id,
                    "name": next(
                        (
                            row["event_type"]
                            for row in in_zone
                            if row["event_type_id"] == type_id
                        ),
                        None,
                    ),
                }
                for type_id in sorted(
                    {
                        row["event_type_id"]
                        for row in in_zone
                        if row["event_type_id"] is not None
                    }
                )
            ],
            "anomaly_types": sorted(
                {
                    row["anomaly_type"]
                    for row in of_event_type
                    if row["anomaly_type"]
                }
            ),
            # Titles of the anomaly types that are event type codes.
            "anomaly_type_names": {
                row["anomaly_type"]: row["anomaly_type_name"]
                for row in of_event_type
                if row.get("anomaly_type_name")
            },
        }

    async def get_anomaly_filter_options(
        self,
        camera_id: Optional[UUID] = None,
        zone_id: Optional[UUID] = None,
        event_type_id: Optional[int] = None,
        location: Optional[str] = None,
        saved: bool = False,
        refresh: bool = False,
    ) -> dict:
        """Return available filter values for existing anomalies.

        Each selection narrows the options after it: the camera, or all
        cameras in a location, narrows zones, event types and anomaly
        types, the zone narrows event and anomaly types, and the event
        type narrows anomaly types. Cameras are always all of them, so
        another camera can be chosen. saved limits every option to the
        saved anomalies (U3-20-06). refresh reads the options again
        instead of reusing them (FILTER_OPTIONS_TTL).
        """
        return await self._fetch_filter_options(
            include_non_anomalies=False,
            saved_only=saved,
            camera_id=camera_id,
            zone_id=zone_id,
            event_type_id=event_type_id,
            location=location,
            refresh=refresh,
        )

    async def get_event_filter_options(
        self,
        camera_id: Optional[UUID] = None,
        zone_id: Optional[UUID] = None,
        event_type_id: Optional[int] = None,
        location: Optional[str] = None,
        refresh: bool = False,
    ) -> dict:
        """Return filter values across all evaluated events."""
        return await self._fetch_filter_options(
            include_non_anomalies=True,
            camera_id=camera_id,
            zone_id=zone_id,
            event_type_id=event_type_id,
            location=location,
            refresh=refresh,
        )

    async def set_anomaly_saved(self, anomaly_id: UUID, saved: bool) -> bool:
        """Save or unsave an anomaly; False if no such anomaly.

        Database errors propagate so that a failed write is not reported
        as a missing anomaly.
        """
        query = _SAVE_ANOMALY if saved else _UNSAVE_ANOMALY
        row = await self._pool.fetchrow(query, anomaly_id)
        return row is not None

    async def set_event_saved(
        self, event_id: UUID, saved: bool
    ) -> Literal["done", "unknown", "has_anomaly"]:
        """Save or unsave a normal event.

        "unknown" when there is no such event, and "has_anomaly" when
        the event has an anomaly, which is saved as that anomaly; then
        nothing changes. Database errors propagate, as for anomalies.
        """
        query = _SAVE_EVENT if saved else _UNSAVE_EVENT
        row = await self._pool.fetchrow(query, event_id)
        if row is None:
            return "unknown"
        return "has_anomaly" if row["has_anomaly"] else "done"

    async def set_event_normal(
        self, event_id: UUID, normal: bool
    ) -> Literal["done", "unknown", "no_anomaly"]:
        """Mark an event as normal, or as an anomaly again.

        "unknown" when there is no such event, and "no_anomaly" when it
        has no anomaly row, so there is nothing to mark; then nothing
        changes. Database errors propagate, as for saves.
        """
        query = _MARK_EVENT_NORMAL if normal else _UNMARK_EVENT_NORMAL
        row = await self._pool.fetchrow(query, event_id)
        if row is None:
            return "unknown"
        if not row["has_anomalies"]:
            return "no_anomaly"
        # The filter options leave out marked anomalies, so the mark can
        # take the last anomaly of a camera, zone or type with it, or
        # bring it back. The Event log reloads its options next.
        self._filter_rows.clear()
        return "done"

    async def get_comments(
        self, anomaly_id: UUID
    ) -> Optional[List[AnomalyComment]]:
        """Return oldest-first notes, or None for an unknown anomaly."""
        exists = await self._pool.fetchrow(
            "SELECT anomaly_id FROM anomalies WHERE anomaly_id = $1",
            anomaly_id,
        )
        if exists is None:
            return None

        # With the notes its event got while marked as normal.
        rows = await self._pool.fetch(
            """
            SELECT comment_id, comment_text AS text, created_at
            FROM anomaly_comments
            WHERE anomaly_id = $1
            UNION ALL
            SELECT ec.comment_id, ec.comment_text, ec.created_at
            FROM event_comments ec
            JOIN anomalies a ON a.event_id = ec.event_id
            WHERE a.anomaly_id = $1
            ORDER BY created_at ASC, comment_id ASC
        """,
            anomaly_id,
        )
        return [AnomalyComment(**dict(row)) for row in rows]

    async def add_comment(
        self, anomaly_id: UUID, body: str
    ) -> Optional[AnomalyComment]:
        """Insert a note and return database-generated values.

        The INSERT ... SELECT avoids a foreign-key error for an
        anomaly that does not exist.
        """
        row = await self._pool.fetchrow(
            """
            INSERT INTO anomaly_comments (anomaly_id, comment_text)
            SELECT anomaly_id, $2
            FROM anomalies
            WHERE anomaly_id = $1
            RETURNING comment_id, comment_text AS text, created_at
        """,
            anomaly_id,
            body,
        )
        return AnomalyComment(**dict(row)) if row is not None else None

    async def get_event_comments(
        self, event_id: UUID
    ) -> Union[List[AnomalyComment], Literal["unknown", "has_anomaly"]]:
        """A normal event's notes, oldest first.

        "unknown" when there is no such event, and "has_anomaly" when
        the event has an anomaly, whose notes are the anomaly's.
        """
        rows = await self._pool.fetch(_EVENT_COMMENTS, event_id)
        if not rows:
            return "unknown"
        if rows[0]["has_anomaly"]:
            return "has_anomaly"
        return [
            AnomalyComment(
                comment_id=row["comment_id"],
                text=row["text"],
                created_at=row["created_at"],
            )
            for row in rows
            if row["comment_id"] is not None
        ]

    async def add_event_comment(
        self, event_id: UUID, body: str
    ) -> Union[AnomalyComment, Literal["unknown", "has_anomaly"]]:
        """Add a note to a normal event and return it as stored.

        "unknown" and "has_anomaly" as get_event_comments; then nothing
        is added.
        """
        row = await self._pool.fetchrow(_ADD_EVENT_COMMENT, event_id, body)
        if row is None:
            return "unknown"
        if row["has_anomaly"]:
            return "has_anomaly"
        return AnomalyComment(
            comment_id=row["comment_id"],
            text=row["text"],
            created_at=row["created_at"],
        )

    async def get_baselines(
        self,
        selector: Optional[BaselineSelector] = None,
        limit: int = 50,
        offset: int = 0,
        changed_only: bool = False,
    ) -> List[BaselineRecord]:
        """Return one page of the active baselines the selector matches.

        Without a selector every active baseline matches (U3-25-01).
        Each baseline comes with the user's rule that applies to it now
        and the threshold that results (U3-24-01); changed_only keeps
        the baselines a rule changes. Query errors are raised, so
        callers can tell them apart from an empty result.
        """
        args: list = [self._camera_labels]
        where = baseline_conditions(selector or BaselineSelector(), args)
        if changed_only:
            where += f"\n      AND {CHANGED_CONDITION}"
        args += [limit, offset]
        rows = await self._pool.fetch(
            f"{_BASELINE_SELECT}    WHERE {where}{_BASELINE_ORDER}"
            f"    LIMIT ${len(args) - 1} OFFSET ${len(args)}",
            *args,
        )
        return [_baseline_record(row) for row in rows]

    async def count_baselines(
        self,
        selector: Optional[BaselineSelector] = None,
        changed_only: bool = False,
    ) -> int:
        """Return how many active baselines the selector matches."""
        args: list = []
        where = baseline_conditions(selector or BaselineSelector(), args)
        if changed_only:
            where += f"\n      AND {CHANGED_CONDITION}"
        row = await self._pool.fetchrow(
            f"SELECT count(*) AS total FROM baselines b WHERE {where}", *args
        )
        return row["total"]

    async def get_baselines_summary(self, selector: BaselineSelector) -> dict:
        """Describe what applies to the baselines the selector matches.

        How many there are, how many a user's rule changes, and how many
        follow each kind of threshold now. A later AI feature answers
        questions such as "which threshold applies to fast movement on
        Thursdays" with it.
        """
        args: list = []
        where = baseline_conditions(selector, args)
        rows = await self._pool.fetch(
            f"""
            SELECT COALESCE(o.mode, 'default') AS mode, count(*) AS total,
                   min(b.default_threshold) AS lowest_default,
                   max(b.default_threshold) AS highest_default
            FROM baselines b{EFFECTIVE_RULE_JOIN}
            WHERE {where}
            GROUP BY 1
            ORDER BY 1
            """,
            *args,
        )
        by_mode = {row["mode"]: row["total"] for row in rows}
        return {
            "total": sum(by_mode.values()),
            "changed": sum(
                total
                for mode, total in by_mode.items()
                if mode not in DEFAULT_MODES
            ),
            "by_mode": by_mode,
        }

    async def get_baseline_facts(self, selector: BaselineSelector) -> dict:
        """What the answers to questions about baselines are made of
        (T3-29, U3-29-05): how many baselines the selector matches, how
        many follow the default, a user's own limit or a percentile, or
        are not flagged; whether the default is their P95 or P99; and
        the medians of their P95, P99, default threshold and occurrence
        rate, in their unit."""
        args: list = []
        where = baseline_conditions(selector, args)
        row = await self._pool.fetchrow(
            f"""
            SELECT count(*) AS total,
                   count(*) FILTER (WHERE COALESCE(o.mode, 'default')
                                    IN ('default', 'flag')) AS defaults,
                   count(*) FILTER (WHERE o.mode = 'ignore') AS ignored,
                   count(*) FILTER (WHERE o.mode = 'value') AS own_limit,
                   count(*) FILTER (WHERE o.mode IN ('p95', 'p99'))
                       AS percentile,
                   count(*) FILTER (WHERE b.default_threshold
                       = (b.statistics ->> 'p95')::double precision)
                       AS default_p95,
                   count(*) FILTER (WHERE b.default_threshold
                       = (b.statistics ->> 'p99')::double precision)
                       AS default_p99,
                   percentile_cont(0.5) WITHIN GROUP (
                       ORDER BY (b.statistics ->> 'p95')::double precision)
                       AS p95,
                   percentile_cont(0.5) WITHIN GROUP (
                       ORDER BY (b.statistics ->> 'p99')::double precision)
                       AS p99,
                   percentile_cont(0.5) WITHIN GROUP (
                       ORDER BY b.default_threshold) AS default_threshold,
                   percentile_cont(0.5) WITHIN GROUP (
                       ORDER BY (b.statistics ->> 'avg')::double precision)
                       FILTER (WHERE b.unit = 'events_per_30min') AS rate,
                   coalesce(array_agg(DISTINCT b.unit), '{{}}') AS units
            FROM baselines b{EFFECTIVE_RULE_JOIN}
            WHERE {where}
            """,
            *args,
        )
        return dict(row)

    # ------------------------------------------------------------------
    # The facts of the answers in plain language (T3-29)
    # ------------------------------------------------------------------

    async def get_baseline_history(self, selector: BaselineSelector) -> dict:
        """When the selector's baselines were learned, from how much
        data, and how many are demo baselines from short history."""
        args: list = []
        where = baseline_conditions(selector, args)
        row = await self._pool.fetchrow(
            f"""
            SELECT count(*) AS total,
                   min(b.training_start) AS training_start,
                   max(b.training_end) AS training_end,
                   max(b.computed_at) AS computed_at,
                   percentile_cont(0.5) WITHIN GROUP (ORDER BY b.sample_count)
                       AS samples,
                   count(*) FILTER (WHERE b.calculation_version LIKE '%demo%')
                       AS demo
            FROM baselines b WHERE {where}
            """,
            *args,
        )
        return dict(row)

    async def get_baseline_times(
        self, selector: BaselineSelector, highest: bool = True, limit: int = 3
    ) -> List[dict]:
        """The weekdays and half hours with the highest (or lowest)
        usual values: the median P95, or for a boolean event the median
        number per half hour. Each row also has how many baselines the
        answer is based on, over all weekdays and half hours."""
        args: list = []
        where = baseline_conditions(selector, args)
        rows = await self._pool.fetch(
            f"""
            SELECT b.weekday, b.time_slot,
                   percentile_cont(0.5) WITHIN GROUP (ORDER BY
                       CASE WHEN b.unit = 'events_per_30min'
                            THEN (b.statistics ->> 'avg')::double precision
                            ELSE (b.statistics ->> 'p95')::double precision
                       END) AS value,
                   min(b.unit) AS unit,
                   (sum(count(*)) OVER ())::int AS baselines
            FROM baselines b WHERE {where}
            GROUP BY 1, 2
            HAVING count(*) > 0
            ORDER BY 3 {"DESC" if highest else "ASC"} NULLS LAST, 1, 2
            LIMIT {int(limit)}
            """,
            *args,
        )
        return [dict(row) for row in rows if row["value"] is not None]

    async def _change_context(self, connection, change: ThresholdChange):
        """Check the change and return its preview (U3-24-04).

        Raises ThresholdChangeError when the change does not fit.
        """
        selector = change.selector
        event_type = await connection.fetchrow(
            "SELECT is_boolean, code FROM event_types"
            " WHERE event_type_id = $1",
            selector.event_type_id,
        )
        if event_type is None:
            raise ThresholdChangeError("unknown event type")
        is_boolean = event_type["is_boolean"]
        args: list = []
        where = baseline_conditions(selector, args)
        counts = await connection.fetchrow(
            "SELECT count(*) AS baselines,"
            " count(b.default_threshold) AS evaluated,"
            " coalesce(array_agg(DISTINCT b.unit), '{}') AS units"
            f" FROM baselines b WHERE {where}",
            *args,
        )
        units = set(counts["units"])
        settable = None
        if not counts["baselines"] and not is_boolean:
            # Before a baseline exists, the unit and whether a limit
            # can be set come from the event type's metrics (T3-31).
            metrics = await connection.fetchrow(
                _METRIC_UNITS, selector.event_type_id, selector.metric_name
            )
            units = set(metrics["units"])
            settable = bool(units)
        check_change(
            change,
            is_boolean,
            units,
            evaluated=counts["evaluated"],
            baselines=counts["baselines"],
            settable_without_baselines=settable,
            camera_wide=event_type["code"] in CAMERA_WIDE_EVENT_TYPES,
        )
        rule_args: list = []
        replaced = await connection.fetchval(
            "SELECT count(*) FROM threshold_overrides r WHERE "
            + rule_within_conditions(selector, rule_args),
            *rule_args,
        )
        return ThresholdPreview(
            baselines=counts["baselines"],
            replaced_rules=replaced,
            is_boolean=is_boolean,
        )

    async def preview_threshold_change(
        self, change: ThresholdChange
    ) -> ThresholdPreview:
        """Say how many baselines a change gives a new threshold and
        how many earlier changes it replaces, without saving it."""
        async with self._pool.acquire() as connection:
            return await self._change_context(connection, change)

    async def save_threshold_change(
        self, change: ThresholdChange
    ) -> ThresholdChangeResult:
        """Save a user's threshold change as one rule (U3-24-02 to 05).

        In one transaction, the active rules inside the selector are
        closed, since the change replaces them, and the new rule is
        added from now on. A change back to the default (default, or
        flag with the event type's default severity for a boolean
        event) adds a rule only when another active rule that applies to
        some of the selector would still change what the default does,
        also before any baseline exists there.

        Saves for the same event type run one at a time, so two
        concurrent saves cannot both close the same rules and leave two
        active ones. Every selector names one event type, and
        rules of different event types never overlap. Saves in this
        process wait for each other before they take a connection, so
        waiting saves do not hold the pool; the advisory lock orders
        them with saves in other processes.
        """
        event_type_id = change.selector.event_type_id
        async with self._threshold_save_locks[event_type_id]:
            async with self._pool.acquire() as connection:
                await connection.execute(_THRESHOLD_SAVE_LOCK, event_type_id)
                try:
                    return await self._save_locked_threshold_change(
                        connection, change
                    )
                finally:
                    await connection.execute(
                        _THRESHOLD_SAVE_UNLOCK, event_type_id
                    )

    async def _save_locked_threshold_change(
        self, connection, change: ThresholdChange
    ) -> ThresholdChangeResult:
        """The transaction of save_threshold_change, under its lock."""
        async with connection.transaction():
            preview = await self._change_context(connection, change)
            rule_args: list = []
            await connection.execute(
                "UPDATE threshold_overrides r SET valid_to = now() WHERE "
                + rule_within_conditions(change.selector, rule_args),
                *rule_args,
            )
            needed = changes_default(
                change.mode,
                change.severity,
                await connection.fetchval(
                    "SELECT default_severity FROM event_types"
                    " WHERE event_type_id = $1",
                    change.selector.event_type_id,
                ),
            )
            if not needed:
                args: list = []
                overlapping = rule_overlap_conditions(change.selector, args)
                needed = await connection.fetchval(
                    "SELECT EXISTS (SELECT 1 FROM threshold_overrides r"
                    f" WHERE {overlapping}"
                    "  AND (r.mode NOT IN ('default', 'flag')"
                    f"       OR r.severity <> {type_severity('r')}))",
                    *args,
                )
            override_id = (
                await connection.fetchval(INSERT_RULE, *rule_values(change))
                if needed
                else None
            )
        return ThresholdChangeResult(
            **preview.model_dump(), override_id=override_id
        )

    async def get_threshold_rules(
        self,
        selector: Optional[BaselineSelector] = None,
        limit: int = 20,
        offset: int = 0,
        inside: bool = False,
        source: Optional[str] = None,
    ) -> List[ActiveRule]:
        """One page of the user's rules that apply now to the filters,
        newest first, each with how many active baselines it covers now
        (U3-31-06). inside lists only the rules wholly inside the
        filters instead (to remove them, T3-29); source narrows them
        to rules made with AI ("ai") or by a user ("manual")."""
        args: list = [self._camera_labels]
        conditions = (
            rule_inside_conditions if inside else rule_overlap_conditions
        )(selector or BaselineSelector(), args)
        conditions += rule_source_condition(args, source)
        args += [limit, offset]
        query = _ACTIVE_RULES.format(
            conditions=conditions,
            limit=f"${len(args) - 1}",
            offset=f"${len(args)}",
        )
        async with self._pool.acquire() as connection:
            rows = await connection.fetch(query, *args)
            rules = []
            for row in rows:
                rule = rule_selector(row)
                # A Flag rule's sentence says its severity; without one,
                # the event type's default applies. It says when
                # it is the default, as the AI's proposal does.
                default_severity = severity = None
                if row["mode"] == "flag":
                    default_severity = (
                        row["default_severity"] or DEFAULT_SEVERITY
                    )
                    severity = row["severity"] or default_severity
                count_args: list = []
                where = baseline_conditions(rule, count_args)
                count = await connection.fetchval(
                    f"SELECT count(*) FROM baselines b WHERE {where}",
                    *count_args,
                )
                rules.append(
                    ActiveRule(
                        override_id=row["override_id"],
                        selector=rule,
                        mode=row["mode"],
                        value=row["value"],
                        severity=severity,
                        unit=row["unit"],
                        source=row["source"],
                        created_at=row["created_at"],
                        event_type=row["event_type"],
                        is_boolean=row["is_boolean"],
                        camera_name=row["camera_name"],
                        location=row["location"],
                        zone_name=row["zone_name"],
                        baselines=count,
                        description=rule_sentence(
                            event_type=row["event_type"]
                            or f"Type {rule.event_type_id}",
                            is_boolean=row["is_boolean"],
                            mode=row["mode"],
                            value=row["value"],
                            unit=row["unit"],
                            object_type=rule.object_type,
                            camera_name=row["camera_name"],
                            camera_id=rule.camera_id,
                            zone_name=row["zone_name"],
                            outside_zones=rule.outside_zones,
                            has_camera=rule.camera_id is not None,
                            weekdays=rule.weekdays,
                            slot_from=rule.slot_from,
                            slot_to=rule.slot_to,
                            severity=severity,
                            default_severity=default_severity,
                        ),
                    )
                )
        return rules

    async def count_threshold_rules(
        self,
        selector: Optional[BaselineSelector] = None,
        inside: bool = False,
        source: Optional[str] = None,
    ) -> RuleCount:
        """How many active rules apply to the filters, and in all."""
        args: list = []
        conditions = (
            rule_inside_conditions if inside else rule_overlap_conditions
        )(selector or BaselineSelector(), args)
        conditions += rule_source_condition(args, source)
        row = await self._pool.fetchrow(
            "SELECT count(*) FILTER (WHERE "
            + conditions
            + ") AS total, count(*) AS all FROM threshold_overrides r"
            " WHERE r.valid_to IS NULL",
            *args,
        )
        return RuleCount(total=row["total"], all=row["all"])

    async def remove_threshold_rule(self, override_id: UUID) -> bool:
        """Stop a rule from applying to new events; it stays in the
        history. False when no active rule has that id (U3-31-07)."""
        return (
            await self._pool.fetchval(_CLOSE_RULE, override_id)
        ) is not None

    async def get_baseline_filter_options(
        self,
        camera_id: Optional[UUID] = None,
        zone_id: Optional[UUID] = None,
        event_type_id: Optional[int] = None,
        outside_zones: bool = False,
    ) -> dict:
        """Return the values the Baselines filters can offer.

        The values of the active baselines are offered, and also every
        camera, zone, event type and object type a rule can be set for
        before it has a baseline (T3-31). As in the Event log, a
        selection narrows the options after it: the camera narrows
        zones, event types and object types, the zone narrows event and
        object types, and the event type narrows object types. Cameras
        are always all of them. A zone, or outside_zones, leaves out the
        event types of the whole camera (CAMERA_WIDE_EVENT_TYPES).
        """
        settable = await self._pool.fetch(_SETTABLE_EVENT_TYPES)
        all_cameras = await self._pool.fetch(
            _CAMERA_OPTIONS, self._camera_labels
        )
        all_zones = await self._pool.fetch(_ZONE_OPTIONS, self._camera_labels)
        rows = await self._pool.fetch(
            _BASELINE_FILTER_OPTIONS, self._camera_labels
        )
        in_camera = [
            row
            for row in rows
            if camera_id is None or row["camera_id"] == camera_id
        ]
        zones = {}
        for row in in_camera:
            if row["zone_id"] is not None:
                zones.setdefault(
                    row["zone_id"],
                    {
                        "id": str(row["zone_id"]),
                        "name": row["zone_name"],
                        "camera_id": str(row["camera_id"]),
                        "camera_name": row["camera_name"],
                    },
                )
        for row in all_zones:
            if camera_id is None or row["camera_id"] == camera_id:
                zones.setdefault(
                    row["zone_id"],
                    {
                        "id": str(row["zone_id"]),
                        "name": row["zone_name"],
                        "camera_id": str(row["camera_id"]),
                        "camera_name": row["camera_name"],
                    },
                )
        # A selection the one before it no longer offers is about to be
        # reset, so it narrows nothing.
        if zone_id not in zones:
            zone_id = None
        in_zone = [
            row
            for row in in_camera
            if zone_id is None or row["zone_id"] == zone_id
        ]
        # The event types of the whole camera have their rule for the
        # whole camera only, so a zone or outside zones leaves them out,
        # also when Part 2 has a baseline for them, as it learns one for
        # sound without a zone.
        camera_wide = (
            {
                row["event_type_id"]
                for row in settable
                if row["code"] in CAMERA_WIDE_EVENT_TYPES
            }
            if zone_id is not None or outside_zones
            else set()
        )
        in_zone = [
            row for row in in_zone if row["event_type_id"] not in camera_wide
        ]

        event_types = {}
        for row in in_zone:
            event_types.setdefault(
                row["event_type_id"],
                {
                    "id": row["event_type_id"],
                    "name": row["event_type"],
                    # Boolean events are flagged or not (T3-24).
                    "is_boolean": bool(row.get("is_boolean")),
                },
            )
        # Boolean events can be flagged or not, and a measured event
        # type can get a limit, before Part 2 has a baseline for them.
        codes = {}
        for row in settable:
            codes[row["event_type_id"]] = row["code"]
            if row["event_type_id"] in camera_wide:
                continue
            entry = event_types.setdefault(
                row["event_type_id"],
                {
                    "id": row["event_type_id"],
                    "name": row["event_type"],
                    "is_boolean": bool(row["is_boolean"]),
                },
            )
            if row["is_boolean"]:
                # What a Flag rule starts from.
                entry["default_severity"] = (
                    row.get("default_severity") or DEFAULT_SEVERITY
                )
            units = row["units"] or []
            if not row["is_boolean"] and units:
                entry["unit"] = units[0] if len(units) == 1 else None
                entry["limit_without_baseline"] = bool(
                    row["limit_without_baseline"]
                )
        if event_type_id not in event_types:
            event_type_id = None
        of_event_type = [
            row
            for row in in_zone
            if event_type_id is None or row["event_type_id"] == event_type_id
        ]
        # Every class a rule can be set for is offered, also before
        # it has a baseline: Part 2 writes one when the class first
        # appears.
        object_types = {row["object_type"] for row in of_event_type}
        fixed = FIXED_OBJECT_TYPES.get(codes.get(event_type_id))
        object_types |= {fixed} if fixed else set(KNOWN_OBJECT_TYPES)

        cameras = {}
        for row in [*rows, *all_cameras]:
            cameras.setdefault(
                row["camera_id"],
                {
                    "id": str(row["camera_id"]),
                    "name": row["camera_name"],
                    "location": row["location"],
                },
            )
        return {
            "cameras": sorted(
                cameras.values(), key=lambda c: (c["name"] or "", c["id"])
            ),
            # The camera tells zones with the same name apart.
            "zones": sorted(
                zones.values(),
                key=lambda z: (z["name"] or "", z["camera_name"] or ""),
            ),
            # Whether any baseline of the camera is outside every zone,
            # or the camera has none yet, so a rule can be set there.
            "outside_zones": not in_camera
            or any(row["zone_id"] is None for row in in_camera),
            "event_types": sorted(
                event_types.values(),
                key=lambda t: (t["name"] or "", t["id"]),
            ),
            "object_types": sorted(object_types),
        }

    async def get_camera_zones(self, camera_id: UUID) -> List[SavedZone]:
        """Return the camera's zones whose version is valid now."""
        return _saved_zones(await self._pool.fetch(_CAMERA_ZONES, camera_id))

    async def get_camera_lines(self, camera_id: UUID) -> List[SavedLine]:
        """Return the camera's lines whose version is valid now."""
        return _saved_lines(await self._pool.fetch(_CAMERA_LINES, camera_id))

    # ------------------------------------------------------------------
    # Camera zoom and focus (T1-21)
    # ------------------------------------------------------------------

    async def get_all_camera_optics(self) -> List[DesiredOptics]:
        """The zoom and focus last set for every camera, for Part 1."""
        return [
            _desired_optics(row)
            for row in await self._pool.fetch(_ALL_CAMERA_OPTICS)
        ]

    async def get_camera_optics(
        self, camera_id: UUID
    ) -> Optional[DesiredOptics]:
        row = await self._pool.fetchrow(_CAMERA_OPTICS, camera_id)
        return _desired_optics(row) if row else None

    async def _write_optics(self, camera_id: UUID, write) -> DesiredOptics:
        async with self._pool.acquire() as conn:
            async with conn.transaction():
                if not await conn.fetchval(_CAMERA_EXISTS, camera_id):
                    raise UnknownCameraError(camera_id)
                return _desired_optics(await write(conn))

    async def set_camera_zoom(
        self, camera_id: UUID, magnification: float
    ) -> DesiredOptics:
        """Store a new zoom. It becomes a change of the camera's view
        only once the camera has zoomed (add_view_change)."""

        async def write(conn):
            return await conn.fetchrow(_SET_ZOOM, camera_id, magnification)

        return await self._write_optics(camera_id, write)

    async def add_view_change(
        self,
        camera_id: UUID,
        before: Optional[float],
        magnification: float,
    ) -> None:
        """Record that the camera zoomed from before (None when not
        known) to magnification: a new view of the camera (U1-21-08,
        U1-21-09)."""
        await self._pool.execute(
            _ADD_VIEW_CHANGE, camera_id, before, magnification
        )

    async def get_recorded_zoom(self, camera_id: UUID) -> Optional[float]:
        """The zoom of the camera's latest recorded view, if any."""
        return await self._pool.fetchval(_RECORDED_ZOOM, camera_id)

    async def set_camera_focus(
        self, camera_id: UUID, position: float
    ) -> DesiredOptics:
        """Store a manual focus position, 0 (near) to 1 (far)."""

        async def write(conn):
            return await conn.fetchrow(_SET_FOCUS, camera_id, position)

        return await self._write_optics(camera_id, write)

    async def request_camera_focus(
        self, camera_id: UUID, kind: str
    ) -> DesiredOptics:
        """Ask for a one-off Autofocus or Reset focus ("autofocus" or
        "reset"); its number grows so ingestion carries it out once."""

        async def write(conn):
            return await conn.fetchrow(_REQUEST_FOCUS, camera_id, kind)

        return await self._write_optics(camera_id, write)

    async def get_view_change(self, camera_id: UUID) -> ViewChange:
        """The camera's latest zoom change and the zones and lines that
        need a check after it, each until it is confirmed or redrawn."""
        row = await self._pool.fetchrow(_LATEST_VIEW_CHANGE, camera_id)
        if row is None:
            return ViewChange()
        changed_at = row["changed_at"]
        # "They still fit" checked all of them at once.
        if row["zones_checked_at"] is not None:
            return ViewChange(changed_at=changed_at)
        zones = await self._pool.fetch(_ZONES_TO_CHECK, camera_id, changed_at)
        lines = await self._pool.fetch(_LINES_TO_CHECK, camera_id, changed_at)
        return ViewChange(
            changed_at=changed_at,
            zones=[ZoneToCheck(**row) for row in zones],
            lines=[LineToCheck(**row) for row in lines],
        )

    async def mark_zones_checked(self, camera_id: UUID) -> None:
        """The operator confirmed that all the camera's zones and lines
        still fit after the latest zoom change."""
        async with self._pool.acquire() as conn:
            async with conn.transaction():
                await conn.execute(_MARK_ZONES_CHECKED, camera_id)
                await conn.execute(_CONFIRM_CAMERA_ZONES, camera_id)
                await conn.execute(_CONFIRM_CAMERA_LINES, camera_id)

    async def mark_zone_checked(self, camera_id: UUID, zone_id: UUID) -> bool:
        """The operator confirmed that one zone still fits after the
        latest zoom change. False if the camera has no such zone."""
        row = await self._pool.fetchrow(_CONFIRM_ZONE, camera_id, zone_id)
        return row is not None

    async def mark_line_checked(self, camera_id: UUID, line_id: UUID) -> bool:
        """As mark_zone_checked, for one line."""
        row = await self._pool.fetchrow(_CONFIRM_LINE, camera_id, line_id)
        return row is not None

    async def save_camera_zones(
        self, camera_id: UUID, zones: List[ZoneSave]
    ) -> Tuple[List[SavedZone], bool]:
        """Make zones the camera's active zones, in one transaction.

        Returns the camera's zones afterwards, as get_camera_zones does,
        and whether anything changed. Raises a ZoneSaveError for a
        request that cannot be saved; then nothing is written.
        """
        saved, changed = await self._save_camera_items(
            camera_id, zones, ZONE, _SAVE_ZONES, _CAMERA_ZONES, _saved_zones
        )
        if changed:
            # The zone filter offers every zone drawn now (U3-04-01),
            # so it does not wait for FILTER_OPTIONS_TTL.
            self._filter_rows.clear()
        return saved, changed

    async def save_camera_lines(
        self, camera_id: UUID, lines: List[LineSave]
    ) -> Tuple[List[SavedLine], bool]:
        """Make lines the camera's active lines, in one transaction.

        Returns the camera's lines afterwards, as get_camera_lines does,
        and whether anything changed. Raises a ZoneSaveError for a
        request that cannot be saved; then nothing is written.
        """
        return await self._save_camera_items(
            camera_id, lines, LINE, _SAVE_LINES, _CAMERA_LINES, _saved_lines
        )

    async def _save_camera_items(
        self,
        camera_id: UUID,
        items: list,
        kind: Kind,
        sql: _SaveStatements,
        active_query: str,
        parse,
    ) -> Tuple[list, bool]:
        """Save the camera's zones or lines, as plan_save plans it."""
        async with self._pool.acquire() as conn:
            try:
                async with conn.transaction():
                    await conn.execute(sql.lock, str(camera_id))
                    # A list that creates nothing never meets the
                    # foreign key below, so check the camera here.
                    if not await conn.fetchval(_CAMERA_EXISTS, camera_id):
                        raise UnknownCameraError(camera_id)
                    active = parse(await conn.fetch(active_query, camera_id))
                    plan = plan_save(kind, active, items)
                    for item_id in plan.removed:
                        await conn.execute(sql.end_version, item_id)
                    for item_id, name in plan.renamed:
                        await conn.execute(sql.rename, item_id, name)
                    for item_id, value in plan.settings:
                        await conn.execute(sql.set_setting, item_id, value)
                    for item in plan.redrawn:
                        item_id = getattr(item, kind.id_field)
                        await conn.execute(sql.end_version, item_id)
                        await conn.execute(
                            sql.insert_version,
                            item_id,
                            _points_json(getattr(item, kind.shape_field)),
                        )
                    for item in plan.created:
                        item_id = await conn.fetchval(
                            sql.insert, camera_id, item.channel_id, item.name
                        )
                        # New items start with the default, off.
                        if kind.setting_field and getattr(
                            item, kind.setting_field
                        ):
                            await conn.execute(sql.set_setting, item_id, True)
                        await conn.execute(
                            sql.insert_version,
                            item_id,
                            _points_json(getattr(item, kind.shape_field)),
                        )
                    saved = parse(await conn.fetch(active_query, camera_id))
            except asyncpg.ForeignKeyViolationError:
                # zones and lines reference camera_channels.
                raise UnknownCameraChannelError(
                    camera_id, sorted({item.channel_id for item in items})
                )
        return saved, plan.changed

    async def get_zone_config(self) -> ZoneConfigSnapshot:
        """Return all zones and lines active now, and the version.

        The three queries run in one read-only snapshot, so the version
        always matches the zones and lines it is sent with. Query errors
        are raised, so that a database that cannot be read is never
        reported as "no zones".
        """
        async with self._pool.acquire() as conn:
            async with conn.transaction(
                isolation="repeatable_read", readonly=True
            ):
                zone_rows = await conn.fetch(_ACTIVE_ZONES)
                line_rows = await conn.fetch(_ACTIVE_LINES)
                changed_at = await conn.fetchval(_ZONE_CONFIG_CHANGED_AT)
        return ZoneConfigSnapshot(
            zones=[
                ActiveZone(**{**row, "polygon": json.loads(row["polygon"])})
                for row in zone_rows
            ],
            lines=[
                ActiveLine(**{**row, "points": json.loads(row["points"])})
                for row in line_rows
            ],
            version=_unix_millis(changed_at),
        )

    async def reconcile_camera_health(
        self, camera_id: UUID, conditions: List[HealthCondition]
    ) -> None:
        """Open a period for each active type without one, and close the
        open period of each inactive type, at the camera's change time.
        An active type that started later than its open period ends that
        period at the new start and opens a new one.

        Applying the same state twice changes nothing, so it is safe to
        call with every state Part 1 sends, also after a restart.
        """
        async with self._pool.acquire() as conn:
            async with conn.transaction():
                for condition in conditions:
                    args = (camera_id, condition.type, condition.changed_at)
                    if condition.active:
                        await conn.execute(_END_EARLIER_HEALTH_PERIOD, *args)
                        await conn.execute(_OPEN_HEALTH_PERIOD, *args)
                    else:
                        await conn.execute(_CLOSE_HEALTH_PERIOD, *args)

    async def get_camera_health_periods(
        self, camera_id: Optional[UUID] = None, limit: int = 100
    ) -> List[CameraHealthPeriod]:
        """Periods newest first, of one camera or of every camera."""
        rows = await self._pool.fetch(_HEALTH_PERIODS, camera_id, limit)
        return [CameraHealthPeriod(**row) for row in rows]

    async def count_unseen_camera_health_periods(self) -> int:
        return await self._pool.fetchval(
            "SELECT count(*) FROM camera_health_periods WHERE seen_at IS NULL"
        )

    async def mark_camera_health_period_seen(self, period_id: UUID) -> bool:
        """Mark a period seen for everyone; False if there is no such
        period. Seeing it again keeps the first seen_at."""
        row = await self._pool.fetchrow(
            "UPDATE camera_health_periods "
            "SET seen_at = COALESCE(seen_at, now()) "
            "WHERE period_id = $1 RETURNING period_id",
            period_id,
        )
        return row is not None

    async def mark_all_camera_health_periods_seen(
        self, up_to: datetime | None = None
    ) -> int:
        """Mark every unseen period seen for everyone; returns how many.
        With up_to, only periods that started at or before it, so one
        that started after the list was shown stays unseen. Periods
        already seen keep their first seen_at."""
        query = (
            "UPDATE camera_health_periods SET seen_at = now() "
            "WHERE seen_at IS NULL"
        )
        if up_to is None:
            status = await self._pool.execute(query)
        else:
            status = await self._pool.execute(
                query + " AND started_at <= $1", up_to
            )
        return int(status.split()[-1])

    async def delete_camera_health_periods_ended_before(
        self, cutoff: datetime
    ) -> int:
        """Delete periods that ended before cutoff; returns how many."""
        status = await self._pool.execute(
            "DELETE FROM camera_health_periods WHERE ended_at < $1", cutoff
        )
        return int(status.split()[-1])

    async def get_day_data(
        self,
        start: datetime,
        end: datetime,
        earlier: List[Tuple[datetime, datetime]],
        high_limit: int,
        health_limit: int,
    ) -> DayData:
        """What the AI summary of a day counts, from start up to end
        (T3-30). earlier are the ranges of the usual day."""
        labels = self._camera_labels
        async with self._pool.acquire() as connection:
            groups = await connection.fetch(_DAY_GROUPS, start, end, labels)
            high = await connection.fetch(
                _DAY_HIGH, start, end, labels, high_limit
            )
            health = await connection.fetch(
                _DAY_HEALTH, start, end, labels, health_limit
            )
            days = await connection.fetch(
                _EARLIER_DAYS,
                [range_start for range_start, _ in earlier],
                [range_end for _, range_end in earlier],
            )
            saved_events = await connection.fetchval(
                _DAY_SAVED_EVENTS, start, end
            )
        return DayData(
            groups=[DayGroup(**dict(row)) for row in groups],
            high=[HighAnomaly(**dict(row)) for row in high],
            health=[HealthPeriod(**dict(row)) for row in health],
            earlier=[
                EarlierDay(count=row["count"], ran=row["ran"]) for row in days
            ],
            saved_events=saved_events,
        )

    async def get_day_summary(self, day: date) -> Optional[dict]:
        """The stored summary of a finished day, with model and
        created_at, or None."""
        row = await self._pool.fetchrow(_DAY_SUMMARY, day)
        if row is None:
            return None
        return {
            "summary": json.loads(row["summary"]),
            "model": row["model"],
            "created_at": row["created_at"],
        }

    async def save_day_summary(
        self, day: date, summary: dict, model: str
    ) -> datetime:
        """Store or replace a finished day's summary; returns when."""
        return await self._pool.fetchval(
            _SAVE_DAY_SUMMARY, day, json.dumps(summary), model
        )

    async def _measured(
        self, event_type_id: Optional[int]
    ) -> Tuple[Optional[str], Optional[str]]:
        """The unit of a measurable event type and the note about its
        values; the unit is None for any other event type."""
        if event_type_id is None:
            return None, None
        row = await self._pool.fetchrow(_STATISTICS_EVENT_TYPE, event_type_id)
        if row is None or not is_measurable(row["code"]):
            return None, None
        return (
            row["unit"] or MEASURED_UNITS[row["code"]],
            MEASURED_NOTES.get(row["code"]),
        )

    async def get_statistics(
        self,
        from_date: date,
        to_date: date,
        camera_id: Optional[UUID] = None,
        zone_id: Optional[UUID] = None,
        event_type_id: Optional[int] = None,
        object_type: Optional[str] = None,
        weekday: Optional[int] = None,
        hour: Optional[int] = None,
        outside_zones: bool = False,
    ) -> Statistics:
        """Return the Statistics view's numbers for a period (T3-35).

        Events are counted in SQL by their Stockholm day, weekday and
        hour, camera, zone, object type and event type. Each part
        applies every filter except its own. outside_zones keeps only
        the events outside every zone ("No zone"). A measurable event
        type also gets the distribution of its measured values
        (what_if).
        """
        filters = (
            camera_id,
            zone_id,
            event_type_id,
            object_type,
            weekday,
            hour,
        )
        previous_from, _ = previous_period(from_date, to_date)
        rows = await self._pool.fetch(
            _STATISTICS,
            previous_from,
            from_date,
            to_date,
            *filters,
            self._camera_labels,
            outside_zones,
        )
        what_if: Optional[WhatIf] = None
        unit, note = await self._measured(event_type_id)
        if unit is not None:
            measured = await self._pool.fetch(
                _STATISTICS_WHAT_IF,
                from_date,
                from_date,
                to_date,
                *filters,
                None,
                outside_zones,
            )
            what_if = build_what_if(measured, unit, note)
        return build_statistics(from_date, to_date, rows, what_if)

    async def get_statistics_what_if(
        self,
        from_date: date,
        to_date: date,
        threshold: float,
        camera_id: Optional[UUID] = None,
        zone_id: Optional[UUID] = None,
        event_type_id: Optional[int] = None,
        object_type: Optional[str] = None,
        weekday: Optional[int] = None,
        hour: Optional[int] = None,
        outside_zones: bool = False,
    ) -> Optional[WhatIfResult]:
        """How many events a tried threshold would have flagged.

        Counts the events that every filter keeps whose measured value
        is greater than threshold. None when the event type is not
        measurable.
        """
        unit, _ = await self._measured(event_type_id)
        if unit is None:
            return None
        rows = await self._pool.fetch(
            _STATISTICS_WHAT_IF,
            from_date,
            from_date,
            to_date,
            camera_id,
            zone_id,
            event_type_id,
            object_type,
            weekday,
            hour,
            threshold,
            outside_zones,
        )
        summary = rows[0]
        return WhatIfResult(
            threshold=threshold,
            unit=unit,
            measured=summary["measured"],
            unmeasured=summary["unmeasured"],
            flagged=summary["flagged"],
            would_flag=summary["would_flag"],
        )
