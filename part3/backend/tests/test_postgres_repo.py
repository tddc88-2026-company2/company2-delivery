"""Unit tests for the Part 3 PostgreSQL repository.

The asyncpg pool is replaced by a fake that returns fixed rows, so these
tests check how the repository turns database rows into API records and
how it handles empty results and errors. Running the SQL itself needs a
real database and is covered by the manual check against the seed data.
"""

import json
from datetime import date, datetime, time, timezone, timedelta
from uuid import UUID

import pytest

from domain.models import (
    AnomalyDetail,
    AnomalyHourlyCount,
    AnomalyRecord,
    BaselineRecord,
    EventDetail,
    EventMetric,
    EventRecord,
    EventTrack,
    HourlyCount,
)
from repositories.postgres_repo import (
    _ANOMALY_FILTERS,
    _EVENT_FILTERS,
    _EVENT_FILTER_ZONES,
    _EVENT_COUNT,
    _EVENT_DETAIL_SELECT,
    _EVENT_OCCURRED_AT,
    _FILTER_ZONES,
    _NORMAL_EVENT_COMPARISON,
    _SAVED_EVENT_COUNT,
    _ANOMALIES,
    _SAVED_EVENT_SET,
    _SAVED_FILTER_ZONES,
    _STORED_CAMERA_NAME,
    FILTER_OPTIONS_TTL,
    PostgresRepo,
    _anomaly_filter_select,
    _anomaly_select,
    _applied_threshold,
    _camera_label,
    _event_filters,
    _events_page_query,
    _severity,
)

ANOMALY_ID = UUID("00000000-0000-0000-0000-000000000401")
CAMERA_ID = UUID("00000000-0000-0000-0000-0000000000c1")
EVENT_ID = UUID("00000000-0000-0000-0000-000000000202")
ZONE_ID = UUID("00000000-0000-0000-0000-0000000000a1")


def anomaly_row(**overrides):
    """A row shaped like the result of the anomaly query."""
    row = {
        "anomaly_id": ANOMALY_ID,
        "event_id": EVENT_ID,
        "baseline_id": UUID("00000000-0000-0000-0000-000000000301"),
        "anomaly_type": "unusually_long_duration",
        "observed_value": 45.0,
        "threshold_value": 20.0,
        "score": 0.97,
        "score_method": "percentile",
        "rule_version": "v1",
        "explanation": "Person stationary for 45 s; p95 is 20 s.",
        "detected_at": datetime(2026, 10, 12, 8, 10, 47, tzinfo=timezone.utc),
        "saved": False,
        "saved_at": None,
        "camera_id": CAMERA_ID,
        "camera_name": "Entrance camera",
        "location": "Main entrance",
        "channel_id": "1",
        "event_type": "Stationary object",
        "object_type": "human",
        "track_id": "axis-1002",
    }
    row.update(overrides)
    return row


def anomaly_detail_row(**overrides):
    """A row shaped like the result of the anomaly detail query.

    asyncpg returns json_agg as text and array_agg as a list; both are
    NULL when the event has no metrics or tracks.
    """
    row = anomaly_row(
        event_start=datetime(2026, 10, 12, 8, 10, tzinfo=timezone.utc),
        event_end=datetime(2026, 10, 12, 8, 10, 45, tzinfo=timezone.utc),
        metrics=json.dumps(
            [{"name": "stationary_duration", "value": 45.0, "unit": "seconds"}]
        ),
        object_types=["human"],
        attributes=json.dumps({"position": {"x": 0.45, "y": 0.67}}),
        tracks=json.dumps(
            [{"role": "subject", "object_type": "human", "track_id": "t1"}]
        ),
    )
    row.update(overrides)
    return row


def baseline_row(statistics, **overrides):
    """A row shaped like the baseline query.

    asyncpg returns JSONB columns as text, so statistics is a string.
    """
    row = {
        "baseline_id": UUID("00000000-0000-0000-0000-000000000301"),
        "camera_id": CAMERA_ID,
        "camera_name": "Entrance camera",
        "channel_id": "1",
        "object_type": "human",
        "event_type_id": 1,
        "metric_name": "stationary_duration",
        "unit": "seconds",
        "weekday": 1,
        "time_slot": 20,
        "sample_count": 240,
        "statistics": json.dumps(statistics),
        "training_start": datetime(2026, 9, 14, tzinfo=timezone.utc),
        "training_end": datetime(2026, 10, 11, 23, 59, tzinfo=timezone.utc),
        "computed_at": datetime(2026, 10, 12, 0, 5, tzinfo=timezone.utc),
        "valid_from": datetime(2026, 10, 12, tzinfo=timezone.utc),
        "valid_to": None,
    }
    row.update(overrides)
    return row


class FakePool:
    """asyncpg pool replacement that returns fixed rows."""

    def __init__(self, rows=None, error=None):
        self.rows = rows or []
        self.error = error
        self.query = None
        self.args = None

    async def fetch(self, query, *args):
        self.query = query
        self.args = args
        if self.error:
            raise self.error
        return self.rows

    async def fetchrow(self, query, *args):
        self.query = query
        self.args = args
        if self.error:
            raise self.error
        return self.rows[0] if self.rows else None


class FilterOptionsPool(FakePool):
    """FakePool that answers the zone options query with zone rows."""

    def __init__(self, rows=None, zones=None):
        super().__init__(rows)
        self.zones = zones or []

    async def fetch(self, query, *args):
        rows = await super().fetch(query, *args)
        return (
            self.zones
            if query in (_FILTER_ZONES, _SAVED_FILTER_ZONES)
            else rows
        )


def repo_with(pool):
    """A repository that uses the given pool instead of connecting."""
    return PostgresRepo(pool)


class FakeClock:
    """A clock for PostgresRepo that only moves when now is set."""

    def __init__(self):
        self.now = 0.0

    def __call__(self):
        return self.now


# --------------------------------------------------------------------
# get_anomalies
# --------------------------------------------------------------------


@pytest.mark.anyio
async def test_get_anomalies_maps_rows_to_records():
    repo = repo_with(FakePool(rows=[anomaly_row()]))

    result = await repo.get_anomalies()

    assert result == [AnomalyRecord(**anomaly_row())]


@pytest.mark.anyio
async def test_get_anomalies_passes_limit_and_offset_to_query():
    pool = FakePool()
    repo = repo_with(pool)

    await repo.get_anomalies(limit=7, offset=14)

    assert pool.args == (
        None,
        None,
        None,
        None,
        None,
        None,
        None,
        None,
        None,
        None,
        7,
        14,
        "{}",
    )


@pytest.mark.anyio
async def test_u3_01_01_anomalies_ordered_newest_first():
    pool = FakePool()
    repo = repo_with(pool)

    await repo.get_anomalies()

    assert "ORDER BY detected_at DESC" in pool.query


@pytest.mark.anyio
async def test_u3_20_01_anomalies_ordered_oldest_first_when_ascending():
    pool = FakePool()
    repo = repo_with(pool)

    await repo.get_anomalies(order="asc")

    assert "ORDER BY detected_at ASC, anomaly_id" in pool.query


@pytest.mark.anyio
async def test_get_anomalies_rejects_unknown_order():
    pool = FakePool()
    repo = repo_with(pool)

    with pytest.raises(KeyError):
        await repo.get_anomalies(order="sideways")

    assert pool.query is None


@pytest.mark.anyio
async def test_get_anomalies_without_track_keeps_anomaly():
    row = anomaly_row(object_type=None, track_id=None)
    repo = repo_with(FakePool(rows=[row]))

    result = await repo.get_anomalies()

    assert len(result) == 1
    assert result[0].track_id is None
    assert result[0].object_type is None


@pytest.mark.anyio
async def test_get_anomalies_without_threshold_keeps_anomaly():
    repo = repo_with(FakePool(rows=[anomaly_row(threshold_value=None)]))

    result = await repo.get_anomalies()

    assert result[0].threshold_value is None


@pytest.mark.anyio
async def test_get_anomalies_includes_camera_name():
    repo = repo_with(FakePool(rows=[anomaly_row()]))

    result = await repo.get_anomalies()

    assert result[0].camera_name == "Entrance camera"


@pytest.mark.anyio
async def test_get_anomalies_camera_without_name_keeps_anomaly():
    repo = repo_with(FakePool(rows=[anomaly_row(camera_name=None)]))

    result = await repo.get_anomalies()

    assert result[0].camera_name is None


@pytest.mark.anyio
async def test_get_anomalies_includes_location():
    repo = repo_with(FakePool(rows=[anomaly_row()]))

    result = await repo.get_anomalies()

    assert result[0].location == "Main entrance"


@pytest.mark.anyio
async def test_get_anomalies_camera_without_location_keeps_anomaly():
    repo = repo_with(FakePool(rows=[anomaly_row(location=None)]))

    result = await repo.get_anomalies()

    assert result[0].location is None


@pytest.mark.anyio
@pytest.mark.parametrize(
    ("saved", "saved_at"),
    [(True, datetime(2026, 10, 12, 9, 0, tzinfo=timezone.utc)), (False, None)],
)
async def test_u3_05_04_anomalies_include_saved_state(saved, saved_at):
    pool = FakePool(rows=[anomaly_row(saved=saved, saved_at=saved_at)])
    repo = repo_with(pool)

    result = await repo.get_anomalies()

    assert result[0].saved is saved
    assert result[0].saved_at == saved_at
    assert "s.anomaly_id IS NOT NULL AS saved, s.saved_at" in pool.query
    assert (
        "LEFT JOIN saved_anomalies s ON s.anomaly_id = a.anomaly_id"
        in pool.query
    )


@pytest.mark.anyio
async def test_u3_05_01_save_inserts_into_saved_anomalies():
    pool = FakePool(rows=[{"anomaly_id": ANOMALY_ID}])
    repo = repo_with(pool)

    assert await repo.set_anomaly_saved(ANOMALY_ID, True) is True
    assert pool.args == (ANOMALY_ID,)
    assert "INSERT INTO saved_anomalies" in pool.query


@pytest.mark.anyio
async def test_u3_05_03_unsave_deletes_from_saved_anomalies():
    pool = FakePool(rows=[{"anomaly_id": ANOMALY_ID}])
    repo = repo_with(pool)

    assert await repo.set_anomaly_saved(ANOMALY_ID, False) is True
    assert pool.args == (ANOMALY_ID,)
    assert "DELETE FROM saved_anomalies" in pool.query


@pytest.mark.anyio
async def test_set_anomaly_saved_keeps_original_save_time():
    pool = FakePool(rows=[{"anomaly_id": ANOMALY_ID}])

    await repo_with(pool).set_anomaly_saved(ANOMALY_ID, True)

    assert "ON CONFLICT (anomaly_id) DO NOTHING" in pool.query


@pytest.mark.anyio
@pytest.mark.parametrize("saved", [True, False])
async def test_set_anomaly_saved_result_depends_only_on_the_anomaly(saved):
    """A repeat changes no row but still finds the anomaly."""
    pool = FakePool(rows=[{"anomaly_id": ANOMALY_ID}])

    assert await repo_with(pool).set_anomaly_saved(ANOMALY_ID, saved) is True

    assert pool.query.rstrip().endswith(
        "SELECT anomaly_id FROM anomalies WHERE anomaly_id = $1"
    )


@pytest.mark.anyio
@pytest.mark.parametrize(
    "call",
    [
        lambda repo: repo.get_anomalies(),
        lambda repo: repo.get_anomaly(ANOMALY_ID),
        lambda repo: repo.set_anomaly_saved(ANOMALY_ID, True),
        lambda repo: repo.set_anomaly_saved(ANOMALY_ID, False),
    ],
)
async def test_saved_status_does_not_use_events_saved_at(call):
    pool = FakePool()

    await call(repo_with(pool))

    assert "e.saved_at" not in pool.query
    assert "UPDATE events" not in pool.query


@pytest.mark.anyio
async def test_set_anomaly_saved_unknown_id_returns_false():
    repo = repo_with(FakePool(rows=[]))

    assert await repo.set_anomaly_saved(ANOMALY_ID, True) is False


@pytest.mark.anyio
async def test_set_anomaly_saved_database_error_is_raised():
    repo = repo_with(FakePool(error=RuntimeError("connection lost")))

    with pytest.raises(RuntimeError):
        await repo.set_anomaly_saved(ANOMALY_ID, True)


@pytest.mark.anyio
async def test_get_anomalies_empty_table_returns_empty_list():
    repo = repo_with(FakePool(rows=[]))

    result = await repo.get_anomalies()

    assert result == []


@pytest.mark.anyio
async def test_get_anomalies_database_error_is_raised():
    repo = repo_with(FakePool(error=RuntimeError("connection lost")))

    with pytest.raises(RuntimeError):
        await repo.get_anomalies()


# --------------------------------------------------------------------
# get_anomaly
# --------------------------------------------------------------------


@pytest.mark.anyio
async def test_get_anomaly_existing_id_returns_record():
    pool = FakePool(rows=[anomaly_detail_row()])
    repo = repo_with(pool)

    result = await repo.get_anomaly(ANOMALY_ID)

    assert result.anomaly_id == ANOMALY_ID
    assert result.camera_name == "Entrance camera"
    assert pool.args == (ANOMALY_ID, "{}")


@pytest.mark.anyio
async def test_u3_02_03_get_anomaly_includes_supporting_data():
    repo = repo_with(FakePool(rows=[anomaly_detail_row()]))

    result = await repo.get_anomaly(ANOMALY_ID)

    assert isinstance(result, AnomalyDetail)
    assert result.explanation == "Person stationary for 45 s; p95 is 20 s."
    assert result.observed_value == 45.0
    assert result.threshold_value == 20.0
    assert result.event_type == "Stationary object"
    assert result.event_start == datetime(
        2026, 10, 12, 8, 10, tzinfo=timezone.utc
    )
    assert result.metrics == [
        EventMetric(name="stationary_duration", value=45.0, unit="seconds")
    ]
    assert result.object_types == ["human"]


@pytest.mark.anyio
async def test_u3_02_03_get_anomaly_without_metrics_has_empty_lists():
    row = anomaly_detail_row(
        metrics=None,
        object_types=None,
        event_end=None,
        attributes=None,
        tracks=None,
    )
    repo = repo_with(FakePool(rows=[row]))

    result = await repo.get_anomaly(ANOMALY_ID)

    assert result.metrics == []
    assert result.object_types == []
    assert result.event_end is None
    assert result.attributes == {}
    assert result.tracks == []


@pytest.mark.anyio
async def test_u3_02_03_get_anomaly_includes_event_attributes_and_roles():
    """A handover's position and its giver, receiver and bag tracks."""
    row = anomaly_detail_row(
        anomaly_type="bag_handover",
        attributes=json.dumps(
            {
                "position": {"x": 0.52, "y": 0.41},
                "previous_owner_track_id": "person_123",
                "new_owner_track_id": "person_456",
                "confidence": 0.92,
            }
        ),
        tracks=json.dumps(
            [
                {"role": "giver", "object_type": "human", "track_id": "p1"},
                {"role": "receiver", "object_type": "human", "track_id": "p2"},
                {"role": "subject", "object_type": "bag", "track_id": "b1"},
            ]
        ),
    )
    repo = repo_with(FakePool(rows=[row]))

    result = await repo.get_anomaly(ANOMALY_ID)

    assert result.attributes["position"] == {"x": 0.52, "y": 0.41}
    assert result.attributes["confidence"] == 0.92
    assert result.tracks == [
        EventTrack(role="giver", object_type="human", track_id="p1"),
        EventTrack(role="receiver", object_type="human", track_id="p2"),
        EventTrack(role="subject", object_type="bag", track_id="b1"),
    ]


@pytest.mark.anyio
async def test_u3_04_01_camera_names_come_from_the_dashboard_config():
    """Each query that shows a camera name gets the configured names."""
    labels = {str(CAMERA_ID): {"name": "Lab", "location": "Room 2"}}
    pool = FakePool()
    repo = PostgresRepo(pool, labels)

    for call in (
        repo.get_anomalies(),
        repo.get_anomaly(ANOMALY_ID),
        repo.get_anomaly_filter_options(),
    ):
        await call
        # The labels are the last parameter, as JSON.
        assert json.loads(pool.args[-1]) == labels
        number = len(pool.args)
        assert f"COALESCE(${number}::jsonb -> " in pool.query
        assert f"->> 'name', {_STORED_CAMERA_NAME})" in pool.query

    # The hourly counts show no names, but filter on the configured
    # location.
    await repo.get_hourly_counts(date(2026, 11, 9))
    assert json.loads(pool.args[-1]) == labels
    number = len(pool.args)
    assert f"COALESCE(${number}::jsonb -> " in pool.query
    assert "->> 'location', c.location)" in pool.query

    # The baseline queries put the labels first, before the filters.
    for call in (repo.get_baselines(), repo.get_baseline_filter_options()):
        await call
        assert json.loads(pool.args[0]) == labels
        assert "COALESCE($1::jsonb -> " in pool.query
        assert f"->> 'name', {_STORED_CAMERA_NAME})" in pool.query


@pytest.mark.anyio
async def test_camera_label_treats_part2s_placeholder_as_no_name():
    """Run actual SQL with TEST_POSTGRES_DSN using a temporary table.

    Part 2 stores a camera nobody has named as "Camera <its UUID>".
    That name counts as no name, so the dashboard shows
    "Camera …00c1"; every other name is kept.
    """
    import os

    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )
    other = "00000000-0000-0000-0000-0000000000c2"
    cases = {
        # name stored in the cameras table: name shown
        f"Camera {CAMERA_ID}": None,
        f"Camera {str(CAMERA_ID).upper()}": None,
        f" Camera {CAMERA_ID} ": None,
        f"Lab Camera {CAMERA_ID}": f"Lab Camera {CAMERA_ID}",
        f"Camera {CAMERA_ID} north": f"Camera {CAMERA_ID} north",
        f"Camera {other}": f"Camera {other}",
        "Camera 1": "Camera 1",
    }
    query = f"""
        SELECT {_camera_label("name", "c.camera_id", 1)} AS camera_name,
               {_camera_label("location", "c.camera_id", 1)} AS location
        FROM cameras c
    """
    connection = await asyncpg.connect(dsn)
    try:
        await connection.execute("""
            CREATE TEMP TABLE cameras (
                camera_id uuid, name text, location text
            )
        """)
        shown = {}
        for stored in cases:
            await connection.execute("DELETE FROM cameras")
            await connection.execute(
                "INSERT INTO cameras VALUES ($1, $2, 'Loading dock')",
                CAMERA_ID,
                stored,
            )
            row = await connection.fetchrow(query, "{}")
            shown[stored] = row["camera_name"]
            assert row["location"] == "Loading dock"
        # A name from DASHBOARD_CAMERAS_JSON still comes first.
        await connection.execute(
            "UPDATE cameras SET name = $1", f"Camera {CAMERA_ID}"
        )
        configured = await connection.fetchrow(
            query, json.dumps({str(CAMERA_ID): {"name": "Lab"}})
        )
    finally:
        await connection.close()

    assert shown == cases
    assert configured["camera_name"] == "Lab"


@pytest.mark.anyio
async def test_camera_label_auto_registered_camera_has_no_location():
    """Run actual SQL with TEST_POSTGRES_DSN using a temporary table.

    Part 2 registers a camera it has not seen before with its
    placeholder name and no location. The dashboard then shows
    no location ("–") rather than "Staging", until
    DASHBOARD_CAMERAS_JSON gives one.
    """
    import os

    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )
    query = f"""
        SELECT {_camera_label("name", "c.camera_id", 1)} AS camera_name,
               {_camera_label("location", "c.camera_id", 1)} AS location
        FROM cameras c
    """
    connection = await asyncpg.connect(dsn)
    try:
        await connection.execute("""
            CREATE TEMP TABLE cameras (
                camera_id uuid, name text, location text
            )
        """)
        await connection.execute(
            "INSERT INTO cameras VALUES ($1, $2, NULL)",
            CAMERA_ID,
            f"Camera {CAMERA_ID}",
        )
        unconfigured = await connection.fetchrow(query, "{}")
        configured = await connection.fetchrow(
            query, json.dumps({str(CAMERA_ID): {"location": "Office"}})
        )
    finally:
        await connection.close()

    assert unconfigured["camera_name"] is None
    assert unconfigured["location"] is None
    assert configured["location"] == "Office"


@pytest.mark.anyio
async def test_u3_04_01_location_filter_uses_the_shown_location():
    """Filtering on a configured location matches the shown location."""
    pool = FakePool()
    await repo_with(pool).get_anomalies(location="Room 2")

    select = pool.query.split(") AS anomaly\n", 1)[0]
    # The anomaly query names the configured location "location", and
    # the filter compares with that column.
    assert "->> 'location', c.location) AS location" in select
    assert "($2::text IS NULL OR location = $2)" in pool.query


@pytest.mark.anyio
async def test_get_anomaly_unknown_id_returns_none():
    repo = repo_with(FakePool(rows=[]))

    result = await repo.get_anomaly(ANOMALY_ID)

    assert result is None


@pytest.mark.anyio
async def test_get_anomaly_database_error_is_raised():
    repo = repo_with(FakePool(error=RuntimeError("connection lost")))

    with pytest.raises(RuntimeError):
        await repo.get_anomaly(ANOMALY_ID)


# --------------------------------------------------------------------
# get_baselines
# --------------------------------------------------------------------

DURATION_STATS = {
    "avg": 7.5,
    "p50": 5.0,
    "p95": 20.0,
    "p99": 35.0,
    "min": 1.0,
    "max": 48.0,
}


@pytest.mark.anyio
async def test_get_baselines_parses_statistics_json():
    repo = repo_with(FakePool(rows=[baseline_row(DURATION_STATS)]))

    result = await repo.get_baselines()

    assert len(result) == 1
    assert isinstance(result[0], BaselineRecord)
    assert result[0].statistics.p95 == 20.0
    assert result[0].statistics.max == 48.0


@pytest.mark.anyio
async def test_get_baselines_missing_statistic_is_none():
    stats = {"avg": 7.5, "p50": 5.0, "p95": 20.0, "p99": 35.0, "max": 48.0}
    repo = repo_with(FakePool(rows=[baseline_row(stats)]))

    result = await repo.get_baselines()

    assert result[0].statistics.min is None
    assert result[0].statistics.p95 == 20.0


@pytest.mark.anyio
async def test_get_baselines_other_baseline_kind_does_not_hide_the_rest():
    frequency = {
        "intervals_with_event": 1,
        "valid_intervals": 30,
        "rate": 0.033,
    }
    rows = [
        baseline_row(DURATION_STATS),
        baseline_row(frequency, metric_name="occurrence"),
    ]
    repo = repo_with(FakePool(rows=rows))

    result = await repo.get_baselines()

    assert len(result) == 2
    assert result[0].statistics.p95 == 20.0


@pytest.mark.anyio
async def test_get_baselines_frequency_statistics_survive_serialization():
    frequency = {
        "intervals_with_event": 1,
        "valid_intervals": 30,
        "rate": 0.033,
    }
    row = baseline_row(frequency, metric_name="occurrence")
    repo = repo_with(FakePool(rows=[row]))

    result = await repo.get_baselines()

    statistics = result[0].model_dump(mode="json")["statistics"]
    assert statistics["intervals_with_event"] == 1
    assert statistics["valid_intervals"] == 30
    assert statistics["rate"] == 0.033


@pytest.mark.anyio
async def test_get_baselines_includes_camera_name():
    repo = repo_with(FakePool(rows=[baseline_row(DURATION_STATS)]))

    result = await repo.get_baselines()

    assert result[0].camera_name == "Entrance camera"


@pytest.mark.anyio
async def test_get_baselines_passes_limit_to_query():
    pool = FakePool()
    repo = repo_with(pool)

    await repo.get_baselines(limit=3, offset=6)

    # Labels, then the limit and offset.
    assert pool.args == ("{}", 3, 6)
    assert pool.query.rstrip().endswith("LIMIT $2 OFFSET $3")


@pytest.mark.anyio
async def test_get_baselines_database_error_is_raised():
    repo = repo_with(FakePool(error=RuntimeError("connection lost")))

    with pytest.raises(RuntimeError):
        await repo.get_baselines()


# --------------------------------------------------------------------
# T3-04 — Repository filtering
# --------------------------------------------------------------------


@pytest.mark.anyio
async def test_u3_04_02_all_filters_passed_to_sql():
    pool = FakePool()
    repo = repo_with(pool)

    camera_id = CAMERA_ID
    start = datetime(2026, 11, 4, 23, tzinfo=timezone.utc)
    end = datetime(2026, 11, 5, 2, tzinfo=timezone.utc)

    await repo.get_anomalies(
        camera_id=camera_id,
        location="Main entrance",
        event_type_id=2,
        anomaly_type="unusually_long_duration",
        start_time=start,
        end_time=end,
        saved=True,
        start_time_of_day=time(22),
        end_time_of_day=time(6),
        zone_id=ZONE_ID,
        limit=20,
        offset=5,
    )

    assert pool.args == (
        camera_id,
        "Main entrance",
        2,
        "unusually_long_duration",
        start,
        end,
        True,
        time(22),
        time(6),
        ZONE_ID,
        20,
        5,
        "{}",
    )

    assert " AND " in pool.query
    assert "ORDER BY detected_at DESC" in pool.query
    assert "LIMIT $11 OFFSET $12" in pool.query


@pytest.mark.anyio
async def test_u3_05_02_saved_filter_is_part_of_the_query():
    pool = FakePool()
    repo = repo_with(pool)

    await repo.get_anomalies(saved=True)

    assert "($7::boolean IS NULL OR saved = $7)" in pool.query
    assert pool.args[6] is True


@pytest.mark.anyio
async def test_u3_04_03_filter_options_are_distinct():
    rows = [
        {
            "camera_id": CAMERA_ID,
            "camera_name": "Entrance camera",
            "location": "Main entrance",
            "zone_id": None,
            "event_type_id": 1,
            "event_type": "Stationary object",
            "anomaly_type": "unusually_long_duration",
        },
        {
            "camera_id": CAMERA_ID,
            "camera_name": "Entrance camera",
            "location": "Main entrance",
            "zone_id": None,
            "event_type_id": 1,
            "event_type": "Stationary object",
            "anomaly_type": "unusually_long_duration",
        },
    ]

    repo = repo_with(FilterOptionsPool(rows=rows))

    options = await repo.get_anomaly_filter_options()

    assert options == {
        "cameras": [
            {
                "id": str(CAMERA_ID),
                "name": "Entrance camera",
                "location": "Main entrance",
            }
        ],
        "zones": [],
        "locations": ["Main entrance"],
        "event_types": [{"id": 1, "name": "Stationary object"}],
        "anomaly_types": ["unusually_long_duration"],
        "anomaly_type_names": {},
    }


@pytest.mark.anyio
async def test_anomaly_types_that_are_event_type_codes_get_their_title():
    """Tailgating is shown as its title, Possible tailgating."""
    row = {
        "camera_id": CAMERA_ID,
        "camera_name": "Entrance camera",
        "location": "Main entrance",
        "zone_id": None,
        "event_type_id": 23,
        "event_type": "Possible tailgating",
    }
    rows = [
        {
            **row,
            "anomaly_type": "tailgating",
            "anomaly_type_name": "Possible tailgating",
        },
        {**row, "anomaly_type": "rare_occurrence", "anomaly_type_name": None},
    ]
    pool = FilterOptionsPool(rows=rows)

    options = await repo_with(pool).get_anomaly_filter_options()

    assert options["anomaly_types"] == ["rare_occurrence", "tailgating"]
    assert options["anomaly_type_names"] == {
        "tailgating": "Possible tailgating"
    }


@pytest.mark.anyio
async def test_u3_04_03_empty_data_returns_empty_options():
    repo = repo_with(FilterOptionsPool())

    options = await repo.get_anomaly_filter_options()

    assert options == {
        "cameras": [],
        "zones": [],
        "locations": [],
        "event_types": [],
        "anomaly_types": [],
        "anomaly_type_names": {},
    }


@pytest.mark.anyio
@pytest.mark.parametrize("saved", [False, True])
async def test_u3_04_01_zone_options_name_each_zone_with_its_camera(saved):
    """Each zone option has its zone_id, its name and its camera."""
    other_zone = UUID("00000000-0000-0000-0000-0000000000a2")
    zones = [
        {
            "zone_id": ZONE_ID,
            "camera_id": CAMERA_ID,
            "name": "Gate",
            "camera_name": "Entrance camera",
        },
        {
            "zone_id": other_zone,
            "camera_id": CAMERA_ID,
            "name": "Platform",
            "camera_name": None,
        },
    ]
    pool = FilterOptionsPool(zones=zones)

    options = await repo_with(pool).get_anomaly_filter_options(saved=saved)

    assert options["zones"] == [
        {
            "id": str(ZONE_ID),
            "camera_id": str(CAMERA_ID),
            "name": "Gate",
            "camera_name": "Entrance camera",
        },
        {
            "id": str(other_zone),
            "camera_id": str(CAMERA_ID),
            "name": "Platform",
            "camera_name": None,
        },
    ]


@pytest.mark.anyio
async def test_u3_04_01_selections_narrow_the_options_after_them():
    """Camera narrows zones, event and anomaly types; zone narrows event
    and anomaly types; event type narrows anomaly types."""
    other_camera = UUID("00000000-0000-0000-0000-0000000000c2")
    other_zone = UUID("00000000-0000-0000-0000-0000000000a2")

    def row(camera, zone, event_type_id, event_type, anomaly_type):
        return {
            "camera_id": camera,
            "camera_name": str(camera)[-2:],
            "location": None,
            "zone_id": zone,
            "event_type_id": event_type_id,
            "event_type": event_type,
            "anomaly_type": anomaly_type,
        }

    rows = [
        row(CAMERA_ID, ZONE_ID, 1, "Loitering", "unusually_long_duration"),
        row(CAMERA_ID, ZONE_ID, 1, "Loitering", "significant_dwell_time"),
        row(CAMERA_ID, ZONE_ID, 7, "Fast movement", "fast_movement"),
        row(CAMERA_ID, None, 2, "Object left behind", "unattended_item"),
        row(other_camera, other_zone, 9, "Sudden movement", "sudden_movement"),
    ]
    zones = [
        {
            "zone_id": ZONE_ID,
            "camera_id": CAMERA_ID,
            "name": "Gate",
            "camera_name": "c1",
        },
        {
            "zone_id": other_zone,
            "camera_id": other_camera,
            "name": "Dock",
            "camera_name": "c2",
        },
    ]
    pool = FilterOptionsPool(rows=rows, zones=zones)
    repo = repo_with(pool)

    def names(options):
        return (
            [t["name"] for t in options["event_types"]],
            options["anomaly_types"],
        )

    everything = await repo.get_anomaly_filter_options()
    assert len(everything["cameras"]) == 2
    assert len(everything["event_types"]) == 4

    camera = await repo.get_anomaly_filter_options(camera_id=CAMERA_ID)
    # Load all zone owners before narrowing zone choices locally.
    assert pool.args == (None, None, "{}")
    # Every camera stays an option, so another one can be chosen.
    assert len(camera["cameras"]) == 2
    assert names(camera) == (
        ["Loitering", "Object left behind", "Fast movement"],
        [
            "fast_movement",
            "significant_dwell_time",
            "unattended_item",
            "unusually_long_duration",
        ],
    )

    zone = await repo.get_anomaly_filter_options(
        camera_id=CAMERA_ID, zone_id=ZONE_ID
    )
    assert names(zone) == (
        ["Loitering", "Fast movement"],
        ["fast_movement", "significant_dwell_time", "unusually_long_duration"],
    )

    loitering = await repo.get_anomaly_filter_options(
        camera_id=CAMERA_ID, zone_id=ZONE_ID, event_type_id=1
    )
    # The event types stay, so another event type can be chosen.
    assert names(loitering) == (
        ["Loitering", "Fast movement"],
        ["significant_dwell_time", "unusually_long_duration"],
    )


@pytest.mark.anyio
async def test_u3_04_01_a_location_narrows_like_its_cameras():
    """All cameras in a location narrow the event and anomaly types to
    theirs, and the zones query gets the location."""
    other_camera = UUID("00000000-0000-0000-0000-0000000000c2")
    third_camera = UUID("00000000-0000-0000-0000-0000000000c3")

    def row(camera, location, event_type_id, event_type, anomaly_type):
        return {
            "camera_id": camera,
            "camera_name": str(camera)[-2:],
            "location": location,
            "zone_id": None,
            "event_type_id": event_type_id,
            "event_type": event_type,
            "anomaly_type": anomaly_type,
        }

    rows = [
        row(CAMERA_ID, "Hall", 1, "Loitering", "unusually_long_duration"),
        row(other_camera, "Hall", 7, "Fast movement", "fast_movement"),
        row(third_camera, "Yard", 2, "Object left behind", "unattended_item"),
    ]
    pool = FilterOptionsPool(rows=rows)

    hall = await repo_with(pool).get_anomaly_filter_options(location="Hall")

    assert pool.args == (None, None, "{}")
    assert [t["name"] for t in hall["event_types"]] == [
        "Loitering",
        "Fast movement",
    ]
    assert hall["anomaly_types"] == [
        "fast_movement",
        "unusually_long_duration",
    ]
    assert len(hall["cameras"]) == 3


@pytest.mark.anyio
async def test_u3_04_01_a_selection_about_to_be_reset_narrows_nothing():
    """After a camera change, the old camera's zone and an event type
    the new camera lacks do not empty the options after them."""
    other_camera = UUID("00000000-0000-0000-0000-0000000000c2")
    rows = [
        {
            "camera_id": other_camera,
            "camera_name": "c2",
            "location": None,
            "zone_id": None,
            "event_type_id": event_type_id,
            "event_type": name,
            "anomaly_type": anomaly_type,
        }
        for event_type_id, name, anomaly_type in [
            (1, "Loitering", "unusually_long_duration"),
            (2, "Object left behind", "unattended_item"),
        ]
    ]
    # The zones query has only the new camera's zones, not ZONE_ID.
    repo = repo_with(FilterOptionsPool(rows=rows))

    kept = await repo.get_anomaly_filter_options(
        camera_id=other_camera, zone_id=ZONE_ID, event_type_id=1
    )
    assert [t["name"] for t in kept["event_types"]] == [
        "Loitering",
        "Object left behind",
    ]
    assert kept["anomaly_types"] == ["unusually_long_duration"]

    missing = await repo.get_anomaly_filter_options(
        camera_id=other_camera, event_type_id=7
    )
    assert missing["anomaly_types"] == [
        "unattended_item",
        "unusually_long_duration",
    ]


@pytest.mark.anyio
async def test_u3_04_01_postgres_zone_options_drawn_or_with_anomalies():
    """Run actual SQL with TEST_POSTGRES_DSN using temporary tables.

    Listed: every zone drawn now, as on the Zones & lines page, and a
    removed zone with anomalies. Not listed: a removed zone without any.
    """
    import os

    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )

    connection = await asyncpg.connect(dsn)
    try:
        # Temporary tables hide the real ones of the same name.
        await connection.execute("""
            CREATE TEMP TABLE cameras (
                camera_id uuid, name text, location text
            );
            CREATE TEMP TABLE zones (zone_id uuid, camera_id uuid, name text);
            CREATE TEMP TABLE zone_versions (
                zone_version_id uuid, zone_id uuid,
                valid_from timestamptz, valid_to timestamptz
            );
            CREATE TEMP TABLE events (event_id uuid, zone_version_id uuid);
            CREATE TEMP TABLE anomalies (anomaly_id uuid, event_id uuid);
        """)
        await connection.execute(
            "INSERT INTO cameras VALUES ($1, 'Entrance camera', 'Hall')",
            CAMERA_ID,
        )
        cases = {
            # name: (version valid_to, has an anomaly)
            "Drawn, no anomalies": (None, False),
            "Drawn, anomalies": (None, True),
            "Redrawn later": ("2999-01-01", False),
            "Removed, anomalies": ("2026-01-02", True),
            "Removed, no anomalies": ("2026-01-02", False),
        }
        for number, (name, (valid_to, has_anomaly)) in enumerate(
            cases.items(), start=1
        ):
            zone = UUID(int=number)
            version = UUID(int=100 + number)
            await connection.execute(
                "INSERT INTO zones VALUES ($1, $2, $3)", zone, CAMERA_ID, name
            )
            await connection.execute(
                "INSERT INTO zone_versions VALUES "
                "($1, $2, '2026-01-01', $3::timestamptz)",
                version,
                zone,
                datetime.fromisoformat(valid_to).replace(tzinfo=timezone.utc)
                if valid_to
                else None,
            )
            if has_anomaly:
                event = UUID(int=200 + number)
                await connection.execute(
                    "INSERT INTO events VALUES ($1, $2)", event, version
                )
                await connection.execute(
                    "INSERT INTO anomalies VALUES ($1, $2)",
                    UUID(int=300 + number),
                    event,
                )

        other_camera = UUID("00000000-0000-0000-0000-0000000000c2")
        await connection.execute(
            "INSERT INTO zones VALUES ($1, $2, 'Other camera')",
            UUID(int=99),
            other_camera,
        )
        await connection.execute(
            "INSERT INTO zone_versions VALUES ($1, $2, '2026-01-01', NULL)",
            UUID(int=199),
            UUID(int=99),
        )
        await connection.execute(
            "INSERT INTO cameras VALUES ($1, 'Dock camera', 'Yard')",
            other_camera,
        )

        rows = await connection.fetch(_FILTER_ZONES, CAMERA_ID, None, "{}")

        assert [(row["name"], row["camera_name"]) for row in rows] == [
            ("Drawn, anomalies", "Entrance camera"),
            ("Drawn, no anomalies", "Entrance camera"),
            ("Redrawn later", "Entrance camera"),
            ("Removed, anomalies", "Entrance camera"),
        ]
        # Without a camera, every camera's zones are options.
        rows = await connection.fetch(_FILTER_ZONES, None, None, "{}")
        assert "Other camera" in [row["name"] for row in rows]
        # A location gives the zones of its cameras only.
        rows = await connection.fetch(_FILTER_ZONES, None, "Yard", "{}")
        assert [row["name"] for row in rows] == ["Other camera"]
    finally:
        await connection.close()


@pytest.mark.anyio
async def test_u3_04_01_list_rows_name_the_event_type():
    """Each event log row has its event type, as the detail has."""
    pool = FakePool(rows=[anomaly_row()])

    [record] = await repo_with(pool).get_anomalies()

    assert record.event_type == "Stationary object"
    select = _anomaly_select(13)
    assert "ety.display_name AS event_type" in select
    assert "ety.event_type_id = e.event_type_id" in select


@pytest.mark.anyio
async def test_u3_09_01_rows_without_a_track_have_the_anomalys_class():
    """Zone counts have no track, but their headlines name a class."""
    select = " ".join(_anomaly_select(13).split())
    assert (
        "COALESCE(t.object_type, NULLIF(a.object_type, '')) AS object_type"
        in select
    )


@pytest.mark.anyio
async def test_u3_04_01_zone_filter_matches_every_version_of_the_zone():
    """The filter compares zones.zone_id, not the zone version."""
    pool = FakePool()

    await repo_with(pool).get_anomalies(zone_id=ZONE_ID)

    select = _anomaly_select(13)
    assert "zv.zone_id" in select
    assert "zv.zone_version_id = e.zone_version_id" in select
    assert "($10::uuid IS NULL OR zone_id = $10)" in pool.query
    assert pool.args[9] == ZONE_ID


@pytest.mark.anyio
async def test_u3_04_02_daily_predicate_runs_in_sql_before_pagination():
    pool = FakePool()
    await repo_with(pool).get_anomalies(
        start_time_of_day=time(9),
        end_time_of_day=time(17),
        limit=2,
        offset=1,
    )
    assert pool.args[7:] == (time(9), time(17), None, 2, 1, "{}")
    assert (
        "AND ($8::time IS NULL OR CASE WHEN $8 <= $9::time THEN" in pool.query
    )
    assert "::time >= $8" in pool.query
    assert (
        pool.query.count("< ($9::time - TIME '00:00') + INTERVAL '1 minute'")
        == 2
    )
    assert pool.query.index(
        "AT TIME ZONE 'Europe/Stockholm'"
    ) < pool.query.index("LIMIT $11")


@pytest.mark.anyio
async def test_u3_04_02_postgres_daily_ranges_and_stockholm_dst():
    """Run actual SQL with TEST_POSTGRES_DSN using a temporary table."""
    import os

    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )

    connection = await asyncpg.connect(dsn)
    try:
        await connection.execute("""
            CREATE TEMP TABLE daily_filter_cases (
                anomaly_id integer, detected_at timestamptz,
                camera_id uuid, location text, event_type_id smallint,
                anomaly_type text, saved boolean, zone_id uuid
            )
        """)
        # Spring jumps from 01:59 to 03:00 local; autumn repeats 02:xx.
        instants = [
            "2026-03-28T08:00:00Z",  # 09:00 CET
            "2026-03-28T16:00:00Z",  # 17:00 CET
            "2026-03-28T16:01:00Z",  # outside daytime
            "2026-03-28T21:00:00Z",  # 22:00 CET
            "2026-03-29T00:59:00Z",  # 01:59 CET
            "2026-03-29T01:00:00Z",  # 03:00 CEST
            "2026-03-29T04:00:00Z",  # 06:00 CEST
            "2026-03-29T04:01:00Z",  # outside overnight
            "2026-03-29T07:00:00Z",  # 09:00 CEST
            "2026-03-29T15:00:00Z",  # 17:00 CEST
            "2026-10-25T00:30:00Z",  # first 02:30
            "2026-10-25T01:30:00Z",  # second 02:30
            "2026-10-26T01:30:00Z",  # 02:30 next date
        ]
        await connection.executemany(
            "INSERT INTO daily_filter_cases VALUES ($1,$2,$3,'Entrance',"
            "2,'frequency',true)",
            [
                (i, datetime.fromisoformat(value), CAMERA_ID)
                for i, value in enumerate(instants)
            ],
        )
        pool = FakePool()
        repo = repo_with(pool)
        cases = [
            (time(9), time(17), [9, 8, 1, 0]),
            (time(22), time(6), [12, 11, 10, 6, 5, 4, 3]),
            (time(2), time(3), [12, 11, 10, 5]),
            (time(2, 30), time(2, 30), [12, 11, 10]),
            (None, None, list(reversed(range(13)))),
        ]
        for start, end, expected in cases:
            await repo.get_anomalies(
                start_time_of_day=start,
                end_time_of_day=end,
            )
            # Reuse the exact repository WHERE, ORDER BY and pagination.
            suffix = pool.query.split(") AS anomaly\n", 1)[1]
            query = "SELECT * FROM daily_filter_cases " + suffix
            # The last parameter, the camera labels, is not used here.
            rows = await connection.fetch(query, *pool.args[:-1])
            assert [row["anomaly_id"] for row in rows] == expected

        # Boundary cases include seconds and the last microsecond, then
        # reject the next minute. Repeat on DST transition dates too.
        for date, offset in [
            ("2026-03-28", "+01:00"),
            ("2026-03-29", "+02:00"),
            ("2026-10-25", "+01:00"),
        ]:
            for start, end, clocks, expected in [
                (
                    time(11),
                    time(11, 55),
                    [
                        "10:59:59.999999",
                        "11:00:00",
                        "11:55:18",
                        "11:55:59.999999",
                        "11:56:00",
                    ],
                    [3, 2, 1],
                ),
                (
                    time(22),
                    time(6),
                    [
                        "21:59:59.999999",
                        "22:00:00",
                        "06:00:30",
                        "06:00:59.999999",
                        "06:01:00",
                    ],
                    [1, 3, 2],
                ),
                (
                    time(12),
                    time(12),
                    [
                        "11:59:59.999999",
                        "12:00:00",
                        "12:00:18",
                        "12:00:59.999999",
                        "12:01:00",
                    ],
                    [3, 2, 1],
                ),
                (
                    time(23, 58),
                    time(23, 59),
                    [
                        "23:57:59.999999",
                        "23:58:00",
                        "23:59:30",
                        "23:59:59.999999",
                        "00:00:00",
                    ],
                    [3, 2, 1],
                ),
                (
                    time(23, 59),
                    time(23, 59),
                    [
                        "23:58:59.999999",
                        "23:59:00",
                        "23:59:30",
                        "23:59:59.999999",
                        "00:00:00",
                    ],
                    [3, 2, 1],
                ),
            ]:
                await connection.execute("TRUNCATE daily_filter_cases")
                await connection.executemany(
                    "INSERT INTO daily_filter_cases VALUES "
                    "($1,$2,$3,'Entrance',2,'frequency',true)",
                    [
                        (
                            i,
                            datetime.fromisoformat(f"{date}T{clock}{offset}"),
                            CAMERA_ID,
                        )
                        for i, clock in enumerate(clocks)
                    ],
                )
                await repo.get_anomalies(
                    start_time_of_day=start,
                    end_time_of_day=end,
                )
                query = (
                    "SELECT * FROM daily_filter_cases "
                    + pool.query.split(") AS anomaly\n", 1)[1]
                )
                rows = await connection.fetch(query, *pool.args[:-1])
                assert [row["anomaly_id"] for row in rows] == expected

        # Restore the original multi-date fixture for combined filters.
        await connection.execute("TRUNCATE daily_filter_cases")
        await connection.executemany(
            "INSERT INTO daily_filter_cases VALUES ($1,$2,$3,'Entrance',"
            "2,'frequency',true)",
            [
                (i, datetime.fromisoformat(value), CAMERA_ID)
                for i, value in enumerate(instants)
            ],
        )
        await repo.get_anomalies(
            camera_id=CAMERA_ID,
            location="Entrance",
            event_type_id=2,
            anomaly_type="frequency",
            saved=True,
            start_time=datetime.fromisoformat(instants[3]),
            end_time=datetime.fromisoformat(instants[7]),
            start_time_of_day=time(22),
            end_time_of_day=time(6),
            limit=2,
            offset=1,
        )
        query = (
            "SELECT * FROM daily_filter_cases "
            + pool.query.split(") AS anomaly\n", 1)[1]
        )
        # The last parameter, the camera labels, is not used here.
        rows = await connection.fetch(query, *pool.args[:-1])
        assert [row["anomaly_id"] for row in rows] == [5, 4]
        args = list(pool.args[:-1])
        for index, value in [
            (0, EVENT_ID),
            (1, "Other"),
            (2, 3),
            (3, "duration"),
            (6, False),
            (9, ZONE_ID),
        ]:
            changed = args.copy()
            changed[index] = value
            assert await connection.fetch(query, *changed) == []
    finally:
        await connection.close()


# --------------------------------------------------------------------
# T3-16 — Anomaly counts per hour
# --------------------------------------------------------------------


@pytest.mark.anyio
async def test_u3_16_02_hourly_counts_include_every_hour_with_zeros():
    rows = {
        3: {"hour": 3, "count": 2, "high": 0, "medium": 0, "low": 2},
        14: {"hour": 14, "count": 4, "high": 1, "medium": 2, "low": 1},
    }
    pool = FakePool(rows=list(rows.values()))

    counts = await repo_with(pool).get_hourly_counts(date(2026, 11, 9))

    empty = {"count": 0, "high": 0, "medium": 0, "low": 0}
    assert counts == [
        AnomalyHourlyCount(**rows.get(hour, {"hour": hour, **empty}))
        for hour in range(24)
    ]


@pytest.mark.anyio
async def test_534_hourly_counts_split_by_the_listed_severity():
    """Each hour is counted per severity in the query, with the
    severity the anomaly list gives, so a bar agrees with the pills."""
    pool = FakePool()

    await repo_with(pool).get_hourly_counts(date(2026, 11, 9))

    assert f"{_severity('ety')} AS severity" in _anomaly_filter_select(12)
    assert _anomaly_filter_select(12) in pool.query
    query = " ".join(pool.query.split())
    for severity in ("high", "medium", "low"):
        assert (
            f"count(*) FILTER (WHERE severity = '{severity}') AS {severity}"
            in query
        )


@pytest.mark.anyio
async def test_u3_16_03_hourly_counts_use_the_anomaly_list_filters():
    pool = FakePool()
    repo = repo_with(pool)
    start = datetime(2026, 11, 1, tzinfo=timezone.utc)
    end = datetime(2026, 11, 30, tzinfo=timezone.utc)

    await repo.get_hourly_counts(
        date(2026, 11, 9),
        camera_id=CAMERA_ID,
        location="Main entrance",
        event_type_id=2,
        anomaly_type="frequency",
        start_time=start,
        end_time=end,
        start_time_of_day=time(22),
        end_time_of_day=time(6),
        zone_id=ZONE_ID,
    )

    assert pool.args == (
        CAMERA_ID,
        "Main entrance",
        2,
        "frequency",
        start,
        end,
        None,
        time(22),
        time(6),
        ZONE_ID,
        date(2026, 11, 9),
        "{}",
    )
    counts_query = pool.query
    await repo.get_anomalies()
    assert _ANOMALY_FILTERS in counts_query
    assert _ANOMALY_FILTERS in pool.query


@pytest.mark.anyio
async def test_hourly_counts_bound_the_date_so_the_time_index_is_used():
    """The day is a detected_at range, not each row's Stockholm date."""
    pool = FakePool()

    await repo_with(pool).get_hourly_counts(date(2026, 11, 9))

    query = " ".join(pool.query.split())
    assert (
        "detected_at >= ($11::date::timestamp AT TIME ZONE "
        "'Europe/Stockholm')" in query
    )
    assert (
        "detected_at < (($11::date + 1)::timestamp AT TIME ZONE "
        "'Europe/Stockholm')" in query
    )
    assert "::date = $11" not in query


@pytest.mark.anyio
async def test_get_hourly_counts_database_error_is_raised():
    pool = FakePool(error=RuntimeError("connection lost"))

    with pytest.raises(RuntimeError):
        await repo_with(pool).get_hourly_counts(date(2026, 11, 9))


# --------------------------------------------------------------------
# count_anomalies
# --------------------------------------------------------------------


@pytest.mark.anyio
async def test_u3_19_01_count_returns_the_total():
    pool = FakePool(rows=[{"total": 42}])

    assert await repo_with(pool).count_anomalies() == 42


@pytest.mark.anyio
async def test_u3_19_01_count_uses_the_anomaly_list_filters():
    pool = FakePool(rows=[{"total": 0}])
    repo = repo_with(pool)
    start = datetime(2026, 11, 1, tzinfo=timezone.utc)
    end = datetime(2026, 11, 30, tzinfo=timezone.utc)

    await repo.count_anomalies(
        camera_id=CAMERA_ID,
        location="Main entrance",
        event_type_id=2,
        anomaly_type="frequency",
        start_time=start,
        end_time=end,
        saved=True,
        start_time_of_day=time(22),
        end_time_of_day=time(6),
        zone_id=ZONE_ID,
    )

    assert pool.args == (
        CAMERA_ID,
        "Main entrance",
        2,
        "frequency",
        start,
        end,
        True,
        time(22),
        time(6),
        ZONE_ID,
        "{}",
    )
    count_query = pool.query
    pool.rows = []
    await repo.get_anomalies()
    # The same rows as the list: one per anomaly, the same filters.
    assert _anomaly_filter_select(11) in count_query
    assert _ANOMALY_FILTERS in count_query
    assert _ANOMALY_FILTERS in pool.query
    assert "LIMIT" not in count_query


@pytest.mark.anyio
async def test_count_anomalies_database_error_is_raised():
    pool = FakePool(error=RuntimeError("connection lost"))

    with pytest.raises(RuntimeError):
        await repo_with(pool).count_anomalies()


@pytest.mark.anyio
async def test_u3_19_01_postgres_count_matches_the_filters():
    """Run actual SQL with TEST_POSTGRES_DSN using a temporary table."""
    import os

    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )

    other_camera = UUID("00000000-0000-0000-0000-0000000000c2")
    connection = await asyncpg.connect(dsn)
    try:
        await connection.execute("""
            CREATE TEMP TABLE count_cases (
                anomaly_id integer, detected_at timestamptz,
                camera_id uuid, location text, event_type_id smallint,
                anomaly_type text, saved boolean, zone_id uuid
            )
        """)
        await connection.executemany(
            "INSERT INTO count_cases VALUES ($1,$2,$3,$4,2,$5,$6)",
            [
                (
                    1,
                    datetime(2026, 11, 9, 8, tzinfo=timezone.utc),
                    CAMERA_ID,
                    "Entrance",
                    "frequency",
                    True,
                ),
                (
                    2,
                    datetime(2026, 11, 9, 13, tzinfo=timezone.utc),
                    CAMERA_ID,
                    "Entrance",
                    "duration",
                    False,
                ),
                (
                    3,
                    datetime(2026, 11, 10, 8, tzinfo=timezone.utc),
                    other_camera,
                    "Hall",
                    "frequency",
                    True,
                ),
                (
                    4,
                    datetime(2026, 11, 11, 8, tzinfo=timezone.utc),
                    other_camera,
                    "Hall",
                    "frequency",
                    False,
                ),
            ],
        )
        await connection.execute(
            "UPDATE count_cases SET zone_id = $1 WHERE anomaly_id = 1", ZONE_ID
        )
        repo = repo_with(TableAsAnomalies(connection, "count_cases"))

        assert await repo.count_anomalies() == 4
        assert await repo.count_anomalies(zone_id=ZONE_ID) == 1
        assert await repo.count_anomalies(zone_id=ZONE_ID, saved=False) == 0
        assert await repo.count_anomalies(saved=True) == 2
        assert await repo.count_anomalies(camera_id=CAMERA_ID) == 2
        assert (
            await repo.count_anomalies(
                saved=True, anomaly_type="frequency", location="Hall"
            )
            == 1
        )
        assert (
            await repo.count_anomalies(
                start_time=datetime(2026, 11, 10, tzinfo=timezone.utc)
            )
            == 2
        )
        assert await repo.count_anomalies(location="Nowhere") == 0
    finally:
        await connection.close()


class TableAsAnomalies:
    """Pool that runs the repository's SQL on a temporary table.

    The table replaces the anomaly query, so the WHERE clause, date and
    hour grouping and the count run for real.
    """

    def __init__(self, connection, table):
        self._connection = connection
        self._table = table

    def _on_table(self, query, labels):
        assert _anomaly_filter_select(labels) in query
        return query.replace(
            _anomaly_filter_select(labels),
            f"SELECT * FROM {self._table} AS anomaly",
        )

    # The table has the camera labels already, so the last parameter
    # (the labels) is not used. Its number is the number of parameters.
    async def fetch(self, query, *args):
        query = self._on_table(query, len(args))
        return await self._connection.fetch(query, *args[:-1])

    async def fetchrow(self, query, *args):
        query = self._on_table(query, len(args))
        return await self._connection.fetchrow(query, *args[:-1])


@pytest.mark.anyio
async def test_u3_16_01_postgres_counts_per_stockholm_hour_of_the_date():
    """Run actual SQL with TEST_POSTGRES_DSN using a temporary table."""
    import os

    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )

    connection = await asyncpg.connect(dsn)
    try:
        await connection.execute("""
            CREATE TEMP TABLE hourly_count_cases (
                anomaly_id integer, detected_at timestamptz,
                camera_id uuid, location text, event_type_id smallint,
                anomaly_type text, saved boolean, zone_id uuid,
                severity text
            )
        """)
        instants = [
            # 9 Nov 2026, CET (+01:00)
            "2026-11-08T23:59:59.999999+01:00",  # day before
            "2026-11-09T00:00:00+01:00",  # hour 0, still 8 Nov in UTC
            "2026-11-09T14:10:00+01:00",
            "2026-11-09T14:50:00+01:00",
            "2026-11-09T23:59:59.999999+01:00",  # hour 23
            "2026-11-10T00:00:00+01:00",  # day after
            # 29 Mar 2026: clocks jump from 02:00 to 03:00
            "2026-03-29T01:30:00+01:00",
            "2026-03-29T03:00:00+02:00",
            # 25 Oct 2026: clocks go back, so 02:30 happens twice
            "2026-10-25T02:30:00+02:00",
            "2026-10-25T02:30:00+01:00",
        ]
        await connection.executemany(
            "INSERT INTO hourly_count_cases VALUES ($1,$2,$3,'Entrance',"
            "2,'frequency',true)",
            [
                (i, datetime.fromisoformat(value), CAMERA_ID)
                for i, value in enumerate(instants)
            ],
        )
        repo = repo_with(TableAsAnomalies(connection, "hourly_count_cases"))

        async def nonzero(day, **filters):
            counts = await repo.get_hourly_counts(day, **filters)
            return {c.hour: c.count for c in counts if c.count}

        assert await nonzero(date(2026, 11, 9)) == {0: 1, 14: 2, 23: 1}
        assert await nonzero(date(2026, 3, 29)) == {1: 1, 3: 1}
        assert await nonzero(date(2026, 10, 25)) == {2: 2}
        # The same filters as the anomaly list apply.
        assert await nonzero(
            date(2026, 11, 9),
            start_time_of_day=time(14),
            end_time_of_day=time(14, 30),
        ) == {14: 1}
        assert await nonzero(date(2026, 11, 9), location="Other") == {}
    finally:
        await connection.close()


@pytest.mark.anyio
async def test_534_postgres_hourly_severities_count_beyond_the_list():
    """Run the real anomaly SQL against TEST_POSTGRES_DSN temp tables.

    An hour's severities are counted over all its anomalies, not only
    the newest 500 that the start page lists, and each anomaly
    has the severity the list gives it.
    """
    import os

    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )

    connection = await asyncpg.connect(dsn)
    try:
        # Temporary tables hide the real ones of the same name.
        await connection.execute("""
            CREATE TEMP TABLE cameras (
                camera_id uuid PRIMARY KEY, name text, location text
            );
            CREATE TEMP TABLE event_types (
                event_type_id smallint PRIMARY KEY, code text UNIQUE,
                display_name text, default_severity text
            );
            CREATE TEMP TABLE zones (zone_id uuid PRIMARY KEY, name text);
            CREATE TEMP TABLE zone_versions (
                zone_version_id uuid PRIMARY KEY, zone_id uuid
            );
            CREATE TEMP TABLE lines (line_id uuid PRIMARY KEY, name text);
            CREATE TEMP TABLE line_versions (
                line_version_id uuid PRIMARY KEY, line_id uuid
            );
            CREATE TEMP TABLE events (
                event_id uuid PRIMARY KEY, event_type_id smallint,
                camera_id uuid, channel_id text, zone_version_id uuid,
                line_version_id uuid, attributes jsonb DEFAULT '{}'::jsonb
            );
            CREATE TEMP TABLE anomalies (
                anomaly_id uuid PRIMARY KEY, event_id uuid, baseline_id uuid,
                anomaly_type text, observed_value double precision,
                threshold_value double precision, score double precision,
                score_method text, rule_version text, explanation text,
                detected_at timestamptz, object_type text,
                threshold_source text, default_threshold double precision,
                severity text
            );
            CREATE TEMP TABLE saved_anomalies (
                anomaly_id uuid PRIMARY KEY, saved_at timestamptz
            );
            CREATE TEMP TABLE tracks (
                track_id uuid PRIMARY KEY, object_type text,
                source_track_id text, start_time timestamptz
            );
            CREATE TEMP TABLE event_tracks (
                event_id uuid, track_id uuid, role text
            );
        """)
        await connection.execute(
            "INSERT INTO cameras VALUES ($1, 'Entrance camera', 'Entrance')",
            CAMERA_ID,
        )
        # A measured event type, and a boolean one that is high by
        # default, such as a possible fall.
        await connection.execute(
            "INSERT INTO event_types VALUES "
            "(1, 'stationary_object', 'Stationary object', NULL), "
            "(2, 'possible_fall', 'Possible fall', 'high')"
        )

        async def add(number, at, event_type=1, score=0.5, severity=None):
            """One anomaly at Stockholm time at on 9 Nov 2026; severity
            is the one a user's Flag rule gave it."""
            method = "rule_trigger" if event_type == 2 else "percentile"
            event = UUID(int=100000 + number)
            await connection.execute(
                "INSERT INTO events (event_id, event_type_id, camera_id, "
                "channel_id) VALUES ($1, $2, $3, '1')",
                event,
                event_type,
                CAMERA_ID,
            )
            await connection.execute(
                "INSERT INTO anomalies (anomaly_id, event_id, anomaly_type, "
                "observed_value, score, score_method, rule_version, "
                "explanation, detected_at, severity) "
                "VALUES ($1, $2, 'dwell', 30, $3, $4, 'v1', 'Long', $5, $6)",
                UUID(int=number),
                event,
                score,
                method,
                datetime.fromisoformat(f"2026-11-09T{at}+01:00"),
                severity,
            )

        # 08:xx: 25% low, 50% medium, 25% high. One is medium by its
        # score, one by the user's Flag rule although its score is low,
        # and the possible fall is high by its event type's default.
        await add(1, "08:05:00", score=0.5)
        await add(2, "08:10:00", score=0.8)
        await add(3, "08:15:00", score=0.1, severity="medium")
        await add(4, "08:20:00", event_type=2, score=1.0)
        # 10:xx: 600 anomalies. The oldest 100 are 60 high and 40
        # medium; the newest 500, all that one request lists, are low.
        for i in range(600):
            score = 1.0 if i < 60 else 0.8 if i < 100 else 0.5
            minute, second = divmod(i * 5, 60)
            await add(1000 + i, f"10:{minute:02}:{second:02}", score=score)

        repo = repo_with(connection)
        counts = await repo.get_hourly_counts(date(2026, 11, 9))

        def split(hour):
            c = counts[hour]
            return c.count, c.high, c.medium, c.low

        assert split(8) == (4, 1, 2, 1)
        assert split(10) == (600, 60, 40, 500)
        assert [c.hour for c in counts if c.count] == [8, 10]
        assert all(c.high + c.medium + c.low == c.count for c in counts)

        # The list of the day's newest 500 sees only low ones at 10:xx,
        # and gives 08:xx the same severities as the counts.
        listed = await repo.get_anomalies(
            start_time=datetime(2026, 11, 8, 23, tzinfo=timezone.utc),
            end_time=datetime(2026, 11, 9, 23, tzinfo=timezone.utc),
            limit=500,
        )
        assert len(listed) == 500
        assert {a.severity for a in listed} == {"low"}
        early = await repo.get_anomalies(
            start_time=datetime(2026, 11, 9, 7, tzinfo=timezone.utc),
            end_time=datetime(2026, 11, 9, 8, tzinfo=timezone.utc),
        )
        assert sorted(a.severity for a in early) == [
            "high",
            "low",
            "medium",
            "medium",
        ]

        # A day without anomalies has 24 empty hours.
        empty = await repo.get_hourly_counts(date(2026, 11, 10))
        assert [(c.hour, c.count, c.high, c.medium, c.low) for c in empty] == [
            (hour, 0, 0, 0, 0) for hour in range(24)
        ]
    finally:
        await connection.close()


@pytest.mark.anyio
async def test_camera_zone_line_counts_exclude_historical_versions():
    camera_id = UUID("00000000-0000-0000-0000-0000000000c1")
    pool = FakePool(
        rows=[
            {
                "camera_id": camera_id,
                "zone_count": 2,
                "line_count": 1,
            }
        ]
    )
    repo = repo_with(pool)

    result = await repo.get_camera_zone_line_counts([camera_id])

    assert result[str(camera_id)] == {
        "zone_count": 2,
        "line_count": 1,
    }
    assert pool.args == ([camera_id],)
    assert "EXISTS" in pool.query
    assert "zone_versions" in pool.query
    assert "line_versions" in pool.query
    assert "valid_from <= NOW()" in pool.query
    assert "UNION ALL" in pool.query


@pytest.mark.anyio
async def test_u3_22_02_postgres_counts_only_current_zone_and_line_versions():
    """Verify actual zone/line counts against PostgreSQL."""
    import os
    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )

    connection = await asyncpg.connect(dsn)
    transaction = connection.transaction()
    try:
        await transaction.start()

        # Create two isolated test cameras.
        camera_id = await connection.fetchval(
            "INSERT INTO cameras (name) VALUES ($1) RETURNING camera_id",
            "Zone count test camera",
        )
        empty_camera_id = await connection.fetchval(
            "INSERT INTO cameras (name) VALUES ($1) RETURNING camera_id",
            "Empty zone count test camera",
        )

        await connection.execute(
            """
            INSERT INTO camera_channels (camera_id, channel_id)
            VALUES ($1, '1'), ($2, '1')
            """,
            camera_id,
            empty_camera_id,
        )

        async def add_zone(name):
            return await connection.fetchval(
                """
                INSERT INTO zones (camera_id, channel_id, name)
                VALUES ($1, '1', $2)
                RETURNING zone_id
                """,
                camera_id,
                name,
            )

        async def add_zone_version(zone_id, number, start, end):
            await connection.execute(
                """
                INSERT INTO zone_versions (
                    zone_id, version_number, polygon,
                    valid_from, valid_to
                )
                VALUES (
                    $1, $2, '[]'::jsonb,
                    NOW() + $3::interval,
                    NOW() + $4::interval
                )
                """,
                zone_id,
                number,
                start,
                end,
            )

        # 1. Current zone
        current_zone = await add_zone("Current")
        await add_zone_version(current_zone, 1, timedelta(days=-1), None)

        # 2. Expired-only zone
        expired_zone = await add_zone("Expired")
        await add_zone_version(
            expired_zone, 1, timedelta(days=-20), timedelta(days=-10)
        )

        # 3. Future-only zone
        future_zone = await add_zone("Future")
        await add_zone_version(
            future_zone, 1, timedelta(days=1), timedelta(days=10)
        )

        # 4. Expired and current versions
        replaced_zone = await add_zone("Replaced")
        await add_zone_version(
            replaced_zone, 1, timedelta(days=-20), timedelta(days=-10)
        )
        await add_zone_version(replaced_zone, 2, timedelta(days=-1), None)

        # 5. One current line: counted separately.
        line_id = await connection.fetchval(
            """
            INSERT INTO lines (camera_id, channel_id, name)
            VALUES ($1, '1', 'Current line')
            RETURNING line_id
            """,
            camera_id,
        )
        await connection.execute(
            """
            INSERT INTO line_versions (
                line_id, version_number, points, valid_from
            )
            VALUES ($1, 1, '[]'::jsonb, NOW() - INTERVAL '1 day')
            """,
            line_id,
        )

        # Use the actual repository method and SQL, running on
        # the same connection as the transaction.
        repo = PostgresRepo(connection)

        result = await repo.get_camera_zone_line_counts(
            [camera_id, empty_camera_id]
        )

        assert result == {
            str(camera_id): {
                "zone_count": 2,
                "line_count": 1,
            }
        }

        # 6. The empty camera must not appear in the SQL result.
        assert str(empty_camera_id) not in result

    finally:
        await transaction.rollback()
        await connection.close()


# --------------------------------------------------------------------
# get_zone_config
# --------------------------------------------------------------------

ZONE_ID = UUID("00000000-0000-0000-0000-00000000a001")
LINE_ID = UUID("00000000-0000-0000-0000-00000000b001")


class FakeZoneConnection:
    """asyncpg connection replacement for the zone config queries."""

    def __init__(self, zones, lines, changed_at):
        self.zones = zones
        self.lines = lines
        self.changed_at = changed_at
        self.transaction_args = None

    def transaction(self, **kwargs):
        self.transaction_args = kwargs
        return _NullContext(None)

    async def fetch(self, query, *args):
        if "FROM zones" in query:
            return self.zones
        if "FROM lines" in query:
            return self.lines
        raise AssertionError(f"unexpected query: {query}")

    async def fetchval(self, query, *args):
        assert "GREATEST" in query
        return self.changed_at


class _NullContext:
    def __init__(self, value):
        self.value = value

    async def __aenter__(self):
        return self.value

    async def __aexit__(self, *exc):
        return False


class FakeZonePool:
    def __init__(self, connection):
        self.connection = connection

    def acquire(self):
        return _NullContext(self.connection)


@pytest.mark.anyio
async def test_get_zone_config_maps_zones_and_lines():
    """JSONB polygon and points (text from asyncpg) become points."""
    connection = FakeZoneConnection(
        zones=[
            {
                "zone_id": ZONE_ID,
                "camera_id": CAMERA_ID,
                "channel_id": "1",
                "polygon": json.dumps(
                    [
                        {"x": 0.1, "y": 0.2},
                        {"x": 0.5, "y": 0.2},
                        {"x": 0.3, "y": 0.8},
                    ]
                ),
            }
        ],
        lines=[
            {
                "line_id": LINE_ID,
                "camera_id": CAMERA_ID,
                "channel_id": "1",
                "points": json.dumps(
                    [{"x": 0.0, "y": 0.5}, {"x": 1.0, "y": 0.5}]
                ),
            }
        ],
        changed_at=datetime(
            2026, 11, 17, 12, 0, 0, 123456, tzinfo=timezone.utc
        ),
    )

    config = await repo_with(FakeZonePool(connection)).get_zone_config()

    assert [z.zone_id for z in config.zones] == [ZONE_ID]
    assert [(p.x, p.y) for p in config.zones[0].polygon] == [
        (0.1, 0.2),
        (0.5, 0.2),
        (0.3, 0.8),
    ]
    assert config.lines[0].line_id == LINE_ID
    assert [(p.x, p.y) for p in config.lines[0].points] == [
        (0.0, 0.5),
        (1.0, 0.5),
    ]
    # Unix milliseconds, sub-millisecond part dropped.
    assert config.version == 1_794_916_800_123


@pytest.mark.anyio
async def test_get_zone_config_reads_in_one_read_only_snapshot():
    """Zones, lines and version come from the same snapshot."""
    connection = FakeZoneConnection([], [], None)

    await repo_with(FakeZonePool(connection)).get_zone_config()

    assert connection.transaction_args == {
        "isolation": "repeatable_read",
        "readonly": True,
    }


@pytest.mark.anyio
async def test_get_zone_config_version_is_0_when_nothing_is_drawn():
    connection = FakeZoneConnection([], [], None)

    config = await repo_with(FakeZonePool(connection)).get_zone_config()

    assert config.zones == []
    assert config.lines == []
    assert config.version == 0


@pytest.mark.anyio
async def test_get_zone_config_raises_when_database_fails():
    """An error is raised, never an empty config."""

    class BrokenPool:
        def acquire(self):
            raise OSError("connection refused")

    with pytest.raises(OSError):
        await repo_with(BrokenPool()).get_zone_config()


@pytest.mark.anyio
async def test_postgres_zone_config_active_versions_and_version():
    """Run the zone config SQL with TEST_POSTGRES_DSN on temp tables.

    The temporary tables shadow the real ones, so nothing is written.
    """
    import os

    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )

    connection = await asyncpg.connect(dsn)
    try:
        await connection.execute("""
            CREATE TEMP TABLE zones (
                zone_id uuid, camera_id uuid, channel_id text);
            CREATE TEMP TABLE zone_versions (
                zone_id uuid, polygon jsonb, created_at timestamptz,
                valid_from timestamptz, valid_to timestamptz);
            CREATE TEMP TABLE lines (
                line_id uuid, camera_id uuid, channel_id text);
            CREATE TEMP TABLE line_versions (
                line_id uuid, points jsonb, created_at timestamptz,
                valid_from timestamptz, valid_to timestamptz);
        """)
        repo = repo_with(FakeZonePool(connection))

        # Nothing drawn.
        empty = await repo.get_zone_config()
        assert (empty.zones, empty.lines, empty.version) == ([], [], 0)

        square = json.dumps(
            [{"x": 0, "y": 0}, {"x": 1, "y": 0}, {"x": 1, "y": 1}]
        )
        drawn = datetime(2026, 11, 1, 8, tzinfo=timezone.utc)
        redrawn = datetime(2026, 11, 2, 8, tzinfo=timezone.utc)
        await connection.execute(
            "INSERT INTO zones VALUES ($1, $2, '1')", ZONE_ID, CAMERA_ID
        )
        await connection.execute(
            "INSERT INTO zone_versions VALUES ($1, $2, $3, $3, NULL)",
            ZONE_ID,
            square,
            drawn,
        )
        after_draw = await repo.get_zone_config()
        assert [z.zone_id for z in after_draw.zones] == [ZONE_ID]
        assert after_draw.version == _millis(drawn)

        # Redraw: the old version ends and a new one starts. The zone id
        # stays the same and only the new polygon is active.
        await connection.execute(
            "UPDATE zone_versions SET valid_to = $1", redrawn
        )
        await connection.execute(
            "INSERT INTO zone_versions VALUES ($1, $2, $3, $3, NULL)",
            ZONE_ID,
            json.dumps(
                [{"x": 0, "y": 0}, {"x": 0.5, "y": 0}, {"x": 0, "y": 0.5}]
            ),
            redrawn,
        )
        after_redraw = await repo.get_zone_config()
        assert [z.zone_id for z in after_redraw.zones] == [ZONE_ID]
        assert after_redraw.zones[0].polygon[1].x == 0.5
        assert after_redraw.version == _millis(redrawn)

        # A line, then remove the zone: its version ends now, so the
        # version grows past the line's created_at.
        await connection.execute(
            "INSERT INTO lines VALUES ($1, $2, '1')", LINE_ID, CAMERA_ID
        )
        await connection.execute(
            "INSERT INTO line_versions VALUES ($1, $2, $3, $3, NULL)",
            LINE_ID,
            json.dumps([{"x": 0, "y": 0.5}, {"x": 1, "y": 0.5}]),
            redrawn,
        )
        removed_at = await connection.fetchval(
            "UPDATE zone_versions SET valid_to = now() "
            "WHERE valid_to IS NULL RETURNING valid_to"
        )
        after_remove = await repo.get_zone_config()
        assert after_remove.zones == []
        assert [line.line_id for line in after_remove.lines] == [LINE_ID]
        assert after_remove.version == _millis(removed_at)
        assert after_remove.version > after_redraw.version
    finally:
        await connection.close()


def _millis(moment):
    epoch = datetime(1970, 1, 1, tzinfo=timezone.utc)
    return (moment - epoch) // timedelta(milliseconds=1)


# --------------------------------------------------------------------
# get_camera_zones
# --------------------------------------------------------------------


@pytest.mark.anyio
async def test_u3_14_07_get_camera_zones_maps_rows_to_zones():
    """The JSONB polygon (text from asyncpg) becomes points."""
    pool = FakePool(
        rows=[
            {
                "zone_id": ZONE_ID,
                "name": "Entrance",
                "channel_id": "1",
                "polygon": json.dumps(
                    [
                        {"x": 0.1, "y": 0.2},
                        {"x": 0.9, "y": 0.2},
                        {"x": 0.5, "y": 1},
                    ]
                ),
            }
        ]
    )

    [zone] = await repo_with(pool).get_camera_zones(CAMERA_ID)

    assert zone.zone_id == ZONE_ID
    assert zone.name == "Entrance"
    assert zone.channel_id == "1"
    assert [(p.x, p.y) for p in zone.polygon] == [
        (0.1, 0.2),
        (0.9, 0.2),
        (0.5, 1),
    ]
    assert pool.args == (CAMERA_ID,)
    assert "z.camera_id = $1" in pool.query
    assert "zv.valid_from <= now()" in pool.query
    assert "zv.valid_to > now()" in pool.query


@pytest.mark.anyio
async def test_get_camera_zones_raises_when_database_fails():
    """A database that cannot be read is not reported as no zones."""
    repo = repo_with(FakePool(error=RuntimeError("connection lost")))

    with pytest.raises(RuntimeError):
        await repo.get_camera_zones(CAMERA_ID)


@pytest.mark.anyio
async def test_u3_14_07_postgres_camera_zones_are_the_active_versions():
    """Run the camera zones SQL with TEST_POSTGRES_DSN on temp tables.

    The temporary tables shadow the real ones, so nothing is written.
    """
    import os

    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )

    connection = await asyncpg.connect(dsn)
    try:
        await connection.execute("""
            CREATE TEMP TABLE zones (
                zone_id uuid, camera_id uuid, channel_id text, name text,
                created_at timestamptz);
            CREATE TEMP TABLE zone_versions (
                zone_id uuid, polygon jsonb,
                valid_from timestamptz, valid_to timestamptz);
        """)
        other_camera = UUID("00000000-0000-0000-0000-0000000000c2")
        empty_camera = UUID("00000000-0000-0000-0000-0000000000c3")
        day = timedelta(days=1)

        def polygon(x):
            return json.dumps(
                [{"x": x, "y": 0}, {"x": 1, "y": 0}, {"x": 1, "y": 1}]
            )

        async def add_zone(number, camera_id, name, created_days_ago):
            zone_id = UUID(f"00000000-0000-0000-0000-00000000a00{number}")
            await connection.execute(
                "INSERT INTO zones VALUES "
                "($1, $2, '1', $3, now() - $4::interval)",
                zone_id,
                camera_id,
                name,
                created_days_ago * day,
            )
            return zone_id

        async def add_version(zone_id, x, start, end):
            await connection.execute(
                "INSERT INTO zone_versions VALUES ("
                "$1, $2, now() + $3::interval, now() + $4::interval)",
                zone_id,
                polygon(x),
                start,
                end,
            )

        entrance = await add_zone(1, CAMERA_ID, "Entrance", 5)
        await add_version(entrance, 0.1, -5 * day, None)
        # Redrawn: the old version ended yesterday; the new one is on.
        dock = await add_zone(2, CAMERA_ID, "Dock", 4)
        await add_version(dock, 0.2, -4 * day, -day)
        await add_version(dock, 0.3, -day, None)
        removed = await add_zone(3, CAMERA_ID, "Removed", 3)
        await add_version(removed, 0.4, -3 * day, -day)
        later = await add_zone(4, CAMERA_ID, "Not valid yet", 2)
        await add_version(later, 0.5, day, None)
        other = await add_zone(5, other_camera, "Other camera", 1)
        await add_version(other, 0.6, -day, None)

        repo = PostgresRepo(connection)
        zones = await repo.get_camera_zones(CAMERA_ID)

        assert [(z.zone_id, z.name) for z in zones] == [
            (entrance, "Entrance"),
            (dock, "Dock"),
        ]
        assert zones[1].polygon[0].x == 0.3
        assert await repo.get_camera_zones(empty_camera) == []
    finally:
        await connection.close()


# --------------------------------------------------------------------
# get_camera_lines
# --------------------------------------------------------------------


@pytest.mark.anyio
async def test_u3_23_02_get_camera_lines_maps_rows_to_lines():
    """The JSONB points (text from asyncpg) become [start, end]."""
    pool = FakePool(
        rows=[
            {
                "line_id": LINE_ID,
                "name": "Doorway",
                "channel_id": "1",
                "points": json.dumps(
                    [{"x": 0.1, "y": 0.5}, {"x": 0.9, "y": 0.4}]
                ),
            }
        ]
    )

    [line] = await repo_with(pool).get_camera_lines(CAMERA_ID)

    assert line.line_id == LINE_ID
    assert line.name == "Doorway"
    assert line.channel_id == "1"
    assert [(p.x, p.y) for p in line.points] == [(0.1, 0.5), (0.9, 0.4)]
    assert pool.args == (CAMERA_ID,)
    assert "l.camera_id = $1" in pool.query
    assert "lv.valid_from <= now()" in pool.query
    assert "lv.valid_to > now()" in pool.query


@pytest.mark.anyio
async def test_get_camera_lines_raises_when_database_fails():
    """A database that cannot be read is not reported as no lines."""
    repo = repo_with(FakePool(error=RuntimeError("connection lost")))

    with pytest.raises(RuntimeError):
        await repo.get_camera_lines(CAMERA_ID)


@pytest.mark.anyio
async def test_u3_23_02_postgres_camera_lines_are_the_active_versions():
    """Run the camera lines SQL with TEST_POSTGRES_DSN on temp tables.

    The temporary tables shadow the real ones, so nothing is written.
    """
    import os

    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )

    connection = await asyncpg.connect(dsn)
    try:
        await connection.execute("""
            CREATE TEMP TABLE lines (
                line_id uuid, camera_id uuid, channel_id text, name text,
                created_at timestamptz,
                tailgating_enabled boolean NOT NULL DEFAULT false);
            CREATE TEMP TABLE line_versions (
                line_id uuid, points jsonb,
                valid_from timestamptz, valid_to timestamptz);
        """)
        other_camera = UUID("00000000-0000-0000-0000-0000000000c2")
        empty_camera = UUID("00000000-0000-0000-0000-0000000000c3")
        day = timedelta(days=1)

        def points(x):
            return json.dumps([{"x": x, "y": 0}, {"x": 1, "y": 1}])

        async def add_line(number, camera_id, name, created_days_ago):
            line_id = UUID(f"00000000-0000-0000-0000-00000000b00{number}")
            await connection.execute(
                "INSERT INTO lines VALUES "
                "($1, $2, '1', $3, now() - $4::interval)",
                line_id,
                camera_id,
                name,
                created_days_ago * day,
            )
            return line_id

        async def add_version(line_id, x, start, end):
            await connection.execute(
                "INSERT INTO line_versions VALUES ("
                "$1, $2, now() + $3::interval, now() + $4::interval)",
                line_id,
                points(x),
                start,
                end,
            )

        doorway = await add_line(1, CAMERA_ID, "Doorway", 5)
        await add_version(doorway, 0.1, -5 * day, None)
        # Redrawn: the old version ended yesterday; the new one is on.
        gate = await add_line(2, CAMERA_ID, "Gate", 4)
        await add_version(gate, 0.2, -4 * day, -day)
        await add_version(gate, 0.3, -day, None)
        removed = await add_line(3, CAMERA_ID, "Removed", 3)
        await add_version(removed, 0.4, -3 * day, -day)
        later = await add_line(4, CAMERA_ID, "Not valid yet", 2)
        await add_version(later, 0.5, day, None)
        other = await add_line(5, other_camera, "Other camera", 1)
        await add_version(other, 0.6, -day, None)

        repo = PostgresRepo(connection)
        lines = await repo.get_camera_lines(CAMERA_ID)

        assert [(line.line_id, line.name) for line in lines] == [
            (doorway, "Doorway"),
            (gate, "Gate"),
        ]
        assert lines[1].points[0].x == 0.3
        assert await repo.get_camera_lines(empty_camera) == []
    finally:
        await connection.close()


# --------------------------------------------------------------------
# save_camera_zones
# --------------------------------------------------------------------


@pytest.mark.anyio
async def test_u3_14_06_postgres_save_camera_zones_versions():
    """Run the save SQL with TEST_POSTGRES_DSN on temp tables.

    The temporary tables shadow the real ones, so nothing is written.
    Each save is its own transaction, as in the API.
    """
    import os
    from typing import List

    import asyncpg
    from pydantic import TypeAdapter

    from domain.zone_input import ZoneSave
    from domain.zone_save import UnknownIdError

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )

    connection = await asyncpg.connect(dsn)
    try:
        await connection.execute("""
            CREATE TEMP TABLE cameras (camera_id uuid PRIMARY KEY);
            CREATE TEMP TABLE zones (
                zone_id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
                camera_id uuid NOT NULL, channel_id text NOT NULL,
                name text NOT NULL,
                created_at timestamptz NOT NULL DEFAULT now());
            CREATE TEMP TABLE zone_versions (
                zone_version_id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
                zone_id uuid NOT NULL REFERENCES zones (zone_id),
                version_number integer NOT NULL,
                polygon jsonb NOT NULL,
                origin text NOT NULL DEFAULT 'manual',
                created_at timestamptz NOT NULL DEFAULT now(),
                confirmed_at timestamptz,
                valid_from timestamptz NOT NULL DEFAULT now(),
                valid_to timestamptz,
                UNIQUE (zone_id, version_number));
        """)
        # Zones are saved only for a camera in the database.
        await connection.execute("INSERT INTO cameras VALUES ($1)", CAMERA_ID)
        repo = repo_with(FakeZonePool(connection))
        triangle = [
            {"x": 0.1, "y": 0.1},
            {"x": 0.9, "y": 0.1},
            {"x": 0.5, "y": 0.9},
        ]
        square = [
            {"x": 0.2, "y": 0.2},
            {"x": 0.6, "y": 0.2},
            {"x": 0.6, "y": 0.6},
            {"x": 0.2, "y": 0.6},
        ]

        def zones(*items):
            return TypeAdapter(List[ZoneSave]).validate_python(list(items))

        async def versions(zone_id):
            return await connection.fetch(
                "SELECT version_number, polygon, origin, confirmed_at, "
                "valid_from, valid_to FROM zone_versions "
                "WHERE zone_id = $1 ORDER BY version_number",
                zone_id,
            )

        # Draw two zones.
        drawn, changed = await repo.save_camera_zones(
            CAMERA_ID,
            zones(
                {"name": "Dock", "channel_id": "1", "polygon": triangle},
                {"name": "Gate", "channel_id": "1", "polygon": square},
            ),
        )
        assert changed
        assert sorted(z.name for z in drawn) == ["Dock", "Gate"]
        dock = next(z for z in drawn if z.name == "Dock")
        gate = next(z for z in drawn if z.name == "Gate")
        [first] = await versions(dock.zone_id)
        assert (first["version_number"], first["origin"]) == (1, "manual")
        assert first["confirmed_at"] is not None
        assert json.loads(first["polygon"]) == triangle

        # Redraw Dock and rename Gate. Dock keeps its id and gets
        # version 2, starting when version 1 ends. A rename alone is no
        # new version.
        after_edit, changed = await repo.save_camera_zones(
            CAMERA_ID,
            zones(
                {
                    "zone_id": str(dock.zone_id),
                    "name": "Dock",
                    "channel_id": "1",
                    "polygon": square,
                },
                {
                    "zone_id": str(gate.zone_id),
                    "name": "Main gate",
                    "channel_id": "1",
                    "polygon": square,
                },
            ),
        )
        assert changed
        old, new = await versions(dock.zone_id)
        assert (old["version_number"], new["version_number"]) == (1, 2)
        assert old["valid_to"] == new["valid_from"]
        assert new["valid_to"] is None
        assert len(await versions(gate.zone_id)) == 1
        by_id = {z.zone_id: z for z in after_edit}
        assert by_id[dock.zone_id].polygon[1].x == 0.6
        assert by_id[gate.zone_id].name == "Main gate"

        # The same list again changes nothing.
        _, changed = await repo.save_camera_zones(
            CAMERA_ID,
            zones(*[z.model_dump(mode="json") for z in after_edit]),
        )
        assert not changed
        assert len(await versions(dock.zone_id)) == 2

        # Leave Gate out: its version ends, its rows stay.
        after_remove, changed = await repo.save_camera_zones(
            CAMERA_ID,
            zones(
                {
                    "zone_id": str(dock.zone_id),
                    "name": "Dock",
                    "channel_id": "1",
                    "polygon": square,
                }
            ),
        )
        assert changed
        assert [z.zone_id for z in after_remove] == [dock.zone_id]
        [gate_version] = await versions(gate.zone_id)
        assert gate_version["valid_to"] is not None
        assert await connection.fetchval("SELECT count(*) FROM zones") == 2
        listed = await repo_with(connection).get_camera_zones(CAMERA_ID)
        assert listed == after_remove

        # A removed zone is no longer one of the camera's zones, and a
        # refused save writes nothing.
        with pytest.raises(UnknownIdError):
            await repo.save_camera_zones(
                CAMERA_ID,
                zones(
                    {
                        "zone_id": str(gate.zone_id),
                        "name": "Main gate",
                        "channel_id": "1",
                        "polygon": square,
                    }
                ),
            )
        assert (
            await connection.fetchval("SELECT count(*) FROM zone_versions")
            == 3
        )
    finally:
        await connection.close()


# --------------------------------------------------------------------
# save_camera_lines
# --------------------------------------------------------------------


@pytest.mark.anyio
async def test_u3_27_06_postgres_save_camera_lines_versions():
    """Run the line save SQL with TEST_POSTGRES_DSN on temp tables.

    The temporary tables shadow the real ones, so nothing is written.
    A zone is there too, to show that saving lines leaves zones alone.
    """
    import os
    from typing import List

    import asyncpg
    from pydantic import TypeAdapter

    from domain.zone_input import LineSave
    from domain.zone_save import UnknownIdError

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )

    connection = await asyncpg.connect(dsn)
    try:
        await connection.execute("""
            CREATE TEMP TABLE cameras (camera_id uuid PRIMARY KEY);
            CREATE TEMP TABLE lines (
                line_id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
                camera_id uuid NOT NULL, channel_id text NOT NULL,
                name text NOT NULL,
                created_at timestamptz NOT NULL DEFAULT now(),
                tailgating_enabled boolean NOT NULL DEFAULT false);
            CREATE TEMP TABLE line_versions (
                line_version_id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
                line_id uuid NOT NULL REFERENCES lines (line_id),
                version_number integer NOT NULL,
                points jsonb NOT NULL,
                origin text NOT NULL DEFAULT 'manual',
                created_at timestamptz NOT NULL DEFAULT now(),
                confirmed_at timestamptz,
                valid_from timestamptz NOT NULL DEFAULT now(),
                valid_to timestamptz,
                UNIQUE (line_id, version_number));
            CREATE TEMP TABLE zones (
                zone_id uuid PRIMARY KEY, camera_id uuid, channel_id text,
                name text);
            CREATE TEMP TABLE zone_versions (
                zone_id uuid, version_number integer, polygon jsonb,
                valid_from timestamptz, valid_to timestamptz);
        """)
        # Lines are saved only for a camera in the database.
        await connection.execute("INSERT INTO cameras VALUES ($1)", CAMERA_ID)
        await connection.execute(
            "INSERT INTO zones VALUES ($1, $2, '1', 'Dock')",
            ZONE_ID,
            CAMERA_ID,
        )
        await connection.execute(
            "INSERT INTO zone_versions VALUES ($1, 1, '[]', now(), NULL)",
            ZONE_ID,
        )
        zones_before = await connection.fetch(
            "SELECT * FROM zones NATURAL JOIN zone_versions"
        )
        repo = repo_with(FakeZonePool(connection))
        across = [{"x": 0.1, "y": 0.5}, {"x": 0.9, "y": 0.5}]
        down = [{"x": 0.5, "y": 0.1}, {"x": 0.5, "y": 0.9}]

        def lines(*items):
            return TypeAdapter(List[LineSave]).validate_python(list(items))

        async def versions(line_id):
            return await connection.fetch(
                "SELECT version_number, points, origin, confirmed_at, "
                "valid_from, valid_to FROM line_versions "
                "WHERE line_id = $1 ORDER BY version_number",
                line_id,
            )

        def line(saved, **changes):
            return {
                "line_id": str(saved.line_id),
                "name": saved.name,
                "channel_id": "1",
                "points": [p.model_dump() for p in saved.points],
                **changes,
            }

        # Draw three lines: each is a line and its first version.
        drawn, changed = await repo.save_camera_lines(
            CAMERA_ID,
            lines(
                {"name": "Gate", "channel_id": "1", "points": across},
                {"name": "Exit", "channel_id": "1", "points": down},
                {"name": "Door", "channel_id": "1", "points": down},
            ),
        )
        assert changed
        by_name = {saved.name: saved for saved in drawn}
        gate, exit_, door = by_name["Gate"], by_name["Exit"], by_name["Door"]
        [first] = await versions(gate.line_id)
        assert (first["version_number"], first["origin"]) == (1, "manual")
        assert first["confirmed_at"] is not None
        assert json.loads(first["points"]) == across

        # Move Gate, swap Exit's start and end, rename Door. The first
        # two keep their ids and get version 2, starting when version 1
        # ends; a rename alone is no new version.
        after_edit, changed = await repo.save_camera_lines(
            CAMERA_ID,
            lines(
                line(gate, points=down),
                line(exit_, points=down[::-1]),
                line(door, name="Side door"),
            ),
        )
        assert changed
        for moved in (gate, exit_):
            old, new = await versions(moved.line_id)
            assert (old["version_number"], new["version_number"]) == (1, 2)
            assert old["valid_to"] == new["valid_from"]
            assert new["valid_to"] is None
        assert len(await versions(door.line_id)) == 1
        by_id = {saved.line_id: saved for saved in after_edit}
        assert by_id[exit_.line_id].points[0].y == 0.9
        assert by_id[door.line_id].name == "Side door"

        # The same list again changes nothing.
        _, changed = await repo.save_camera_lines(
            CAMERA_ID, lines(*[s.model_dump(mode="json") for s in after_edit])
        )
        assert not changed
        assert len(await versions(gate.line_id)) == 2

        # Leave Door out: its version ends, its rows stay.
        after_remove, changed = await repo.save_camera_lines(
            CAMERA_ID,
            lines(*[line(by_id[gate.line_id]), line(by_id[exit_.line_id])]),
        )
        assert changed
        assert {s.line_id for s in after_remove} == {
            gate.line_id,
            exit_.line_id,
        }
        [door_version] = await versions(door.line_id)
        assert door_version["valid_to"] is not None
        assert await connection.fetchval("SELECT count(*) FROM lines") == 3
        listed = await repo_with(connection).get_camera_lines(CAMERA_ID)
        assert listed == after_remove

        # A removed line is no longer one of the camera's lines, and a
        # refused save writes nothing.
        with pytest.raises(UnknownIdError):
            await repo.save_camera_lines(
                CAMERA_ID, lines(line(by_id[door.line_id]))
            )
        assert (
            await connection.fetchval("SELECT count(*) FROM line_versions")
            == 5
        )
        # Saving lines did not touch the zone.
        assert (
            await connection.fetch(
                "SELECT * FROM zones NATURAL JOIN zone_versions"
            )
            == zones_before
        )
    finally:
        await connection.close()


def normal_event_row(**overrides):
    """A normal (non-anomaly) row shaped like the /events query."""
    row = {
        "event_id": EVENT_ID,
        "is_anomaly": False,
        "occurred_at": datetime(2026, 10, 12, 8, 10, 45, tzinfo=timezone.utc),
        "anomaly_id": None,
        "baseline_id": None,
        "anomaly_type": None,
        "observed_value": None,
        "threshold_value": None,
        "score": None,
        "score_method": None,
        "rule_version": None,
        "explanation": None,
        "detected_at": None,
        "saved": False,
        "saved_at": None,
        "camera_id": CAMERA_ID,
        "camera_name": "Entrance camera",
        "location": "Main entrance",
        "channel_id": "1",
        "event_type": "Stationary object",
        "object_type": "human",
        "track_id": "axis-1002",
    }
    row.update(overrides)
    return row


@pytest.mark.anyio
async def test_u3_26_01_get_events_maps_normal_and_anomalous_rows():
    """get_events returns EventRecord items from events LEFT JOIN."""
    anomalous = normal_event_row(
        is_anomaly=True,
        anomaly_id=ANOMALY_ID,
        anomaly_type="unusually_long_duration",
        observed_value=45.0,
        score=0.97,
        score_method="percentile",
        rule_version="v1",
        explanation="Person stationary for 45 s",
        detected_at=datetime(2026, 10, 12, 8, 10, 47, tzinfo=timezone.utc),
    )
    normal = normal_event_row(
        event_id=UUID("00000000-0000-0000-0000-000000000203")
    )
    pool = FakePool(rows=[anomalous, normal])

    result = await repo_with(pool).get_events(limit=25, offset=10, order="asc")

    assert [type(r) for r in result] == [EventRecord, EventRecord]
    assert result[0].anomaly_id == ANOMALY_ID
    assert result[1].is_anomaly is False
    assert result[1].anomaly_id is None
    assert "WITH page_events AS" in pool.query
    assert _event_filters(13) in pool.query
    assert "LIMIT $11 OFFSET $12" in pool.query.split("FROM page_events")[0]
    assert "ORDER BY occurred_at ASC, event_id DESC" in pool.query


@pytest.mark.anyio
async def test_u3_26_01_count_and_hourly_counts_use_event_queries():
    """count_events and hourly counts query events directly."""
    pool = FakePool(rows=[{"total": 5}])
    assert await repo_with(pool).count_events(camera_id=CAMERA_ID) == 5
    assert _EVENT_FILTERS in pool.query
    assert "JOIN tracks" not in pool.query

    hourly_pool = FakePool(rows=[{"hour": 10, "count": 4}])
    counts = await repo_with(hourly_pool).get_event_hourly_counts(
        date(2026, 10, 12)
    )
    assert len(counts) == 24
    assert counts[10] == HourlyCount(hour=10, count=4)
    assert _event_filters(12) in hourly_pool.query
    assert (
        f"{_EVENT_OCCURRED_AT}\n          >= "
        "($11::date::timestamp AT TIME ZONE 'Europe/Stockholm')"
    ) in hourly_pool.query
    assert "JOIN tracks" not in hourly_pool.query


@pytest.mark.anyio
async def test_u3_26_01_get_event_maps_normal_detail_and_unknown_none():
    """get_event maps normal detail and filters event_id inside CTE."""
    detail = normal_event_row(
        event_start=datetime(2026, 10, 12, 8, 10, 0, tzinfo=timezone.utc),
        event_end=datetime(2026, 10, 12, 8, 10, 45, tzinfo=timezone.utc),
        metrics=json.dumps(
            [{"name": "stationary_duration", "value": 12.0, "unit": "seconds"}]
        ),
        object_types=["human"],
        attributes=json.dumps({"position": {"x": 0.4, "y": 0.6}}),
        tracks=json.dumps(
            [{"role": "subject", "object_type": "human", "track_id": "t1"}]
        ),
    )
    pool = FakePool(rows=[detail])
    loaded = await repo_with(pool).get_event(EVENT_ID)
    assert isinstance(loaded, EventDetail)
    assert loaded.metrics[0].value == 12.0
    assert loaded.tracks[0].track_id == "t1"
    assert "WHERE e.event_id = $1" in pool.query.split("SELECT event_row.*")[0]
    assert await repo_with(FakePool(rows=[])).get_event(EVENT_ID) is None


class EventFilterOptionsPool(FakePool):
    """FakePool returning zone rows for _EVENT_FILTER_ZONES."""

    def __init__(self, rows=None, zones=None):
        super().__init__(rows)
        self.zones = zones or []
        self.queries = []

    async def fetch(self, query, *args):
        self.queries.append(query)
        rows = await super().fetch(query, *args)
        return self.zones if query == _EVENT_FILTER_ZONES else rows


@pytest.mark.anyio
async def test_u3_26_01_event_filter_options_include_non_anomaly_events():
    """get_event_filter_options deduplicates events dimensions first."""
    pool = EventFilterOptionsPool(
        rows=[
            {
                "camera_id": CAMERA_ID,
                "camera_name": "Entrance camera",
                "location": "Main entrance",
                "zone_id": ZONE_ID,
                "event_type_id": 3,
                "event_type": "Normal crossing",
                "anomaly_type": None,
            }
        ],
        zones=[
            {
                "zone_id": ZONE_ID,
                "camera_id": CAMERA_ID,
                "name": "Gate",
                "camera_name": "Entrance camera",
            }
        ],
    )
    options = await repo_with(pool).get_event_filter_options()
    assert options["event_types"] == [{"id": 3, "name": "Normal crossing"}]
    assert options["anomaly_types"] == []
    assert options["zones"][0]["camera_id"] == str(CAMERA_ID)
    assert "z.camera_id" in _EVENT_FILTER_ZONES.split("FROM zones")[0]
    assert (
        "SELECT DISTINCT camera_id, zone_version_id, event_type_id"
        in pool.queries[0]
    )


@pytest.mark.anyio
async def test_u3_26_01_postgres_event_hourly_counts_and_paging():
    """Run real /events* SQL against TEST_POSTGRES_DSN temp tables."""
    import os

    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )

    connection = await asyncpg.connect(dsn)
    try:
        await connection.execute("""
            CREATE TEMP TABLE cameras (
                camera_id uuid PRIMARY KEY, name text, location text
            );
            CREATE TEMP TABLE event_types (
                event_type_id smallint PRIMARY KEY, code text UNIQUE,
                display_name text, default_severity text, is_boolean boolean
            );
            CREATE TEMP TABLE zones (
                zone_id uuid PRIMARY KEY, camera_id uuid, name text,
                created_at timestamptz DEFAULT now()
            );
            CREATE TEMP TABLE zone_versions (
                zone_version_id uuid PRIMARY KEY, zone_id uuid,
                valid_from timestamptz, valid_to timestamptz
            );
            CREATE TEMP TABLE lines (line_id uuid PRIMARY KEY, name text);
            CREATE TEMP TABLE line_versions (
                line_version_id uuid PRIMARY KEY, line_id uuid
            );
            CREATE TEMP TABLE events (
                event_id uuid PRIMARY KEY, event_type_id smallint,
                camera_id uuid, channel_id text, start_time timestamptz,
                end_time timestamptz, zone_version_id uuid,
                attributes jsonb DEFAULT '{}'::jsonb,
                is_anomaly boolean DEFAULT false, line_version_id uuid
            );
            CREATE INDEX idx_events_occurred_at
                ON events (COALESCE(end_time, start_time) DESC, event_id ASC);
            CREATE TEMP TABLE anomalies (
                anomaly_id uuid PRIMARY KEY, event_id uuid, baseline_id uuid,
                anomaly_type text, observed_value double precision,
                threshold_value double precision, score double precision,
                score_method text, rule_version text, explanation text,
                detected_at timestamptz, object_type text,
                threshold_source text, default_threshold double precision,
                severity text
            );
            CREATE TEMP TABLE saved_anomalies (
                anomaly_id uuid PRIMARY KEY, saved_at timestamptz DEFAULT now()
            );
            CREATE TEMP TABLE saved_events (
                event_id uuid PRIMARY KEY, saved_at timestamptz DEFAULT now()
            );
            CREATE TEMP TABLE tracks (
                track_id uuid PRIMARY KEY, object_type text,
                source_track_id text, start_time timestamptz
            );
            CREATE TEMP TABLE event_tracks (
                event_id uuid, track_id uuid, role text
            );
            CREATE TEMP TABLE event_metrics (
                event_id uuid, metric_name text, value double precision,
                unit text
            );
        """)
        await connection.execute(
            "INSERT INTO cameras VALUES ($1, 'Entrance camera', 'Entrance')",
            CAMERA_ID,
        )
        await connection.execute(
            "INSERT INTO event_types VALUES "
            "(1, 'stationary_object', 'Stationary object')"
        )
        await connection.execute(
            "INSERT INTO zones VALUES ($1, $2, 'Gate')", ZONE_ID, CAMERA_ID
        )
        zv_id = UUID("00000000-0000-0000-0000-0000000000f1")
        await connection.execute(
            "INSERT INTO zone_versions VALUES ($1, $2, '2026-01-01', NULL)",
            zv_id,
            ZONE_ID,
        )
        instants = [
            "2026-11-08T23:59:59.999999+01:00",
            "2026-11-09T00:00:00+01:00",
            "2026-11-09T14:10:00+01:00",
            "2026-11-09T14:50:00+01:00",
            "2026-11-09T23:59:59.999999+01:00",
            "2026-11-10T00:00:00+01:00",
            "2026-03-29T01:30:00+01:00",
            "2026-03-29T03:00:00+02:00",
            "2026-10-25T02:30:00+02:00",
            "2026-10-25T02:30:00+01:00",
        ]
        for idx, value in enumerate(instants):
            ts = datetime.fromisoformat(value)
            eid = UUID(int=1000 + idx)
            await connection.execute(
                "INSERT INTO events VALUES ($1, 1, $2, '1', $3, $3, $4, "
                "'{}'::jsonb, $5)",
                eid,
                CAMERA_ID,
                ts,
                zv_id,
                idx == 2,
            )
            if idx == 2:
                await connection.execute(
                    "INSERT INTO anomalies VALUES ($1, $2, NULL, 'dwell', "
                    "30.0, 20.0, 0.9, 'percentile', 'v1', 'Long', $3, 'car')",
                    ANOMALY_ID,
                    eid,
                    ts,
                )

        clock = FakeClock()
        repo = PostgresRepo(connection, clock=clock)
        assert await repo.count_events() == 10
        assert await repo.count_events(anomaly_type="dwell") == 1
        assert [
            c.hour
            for c in await repo.get_event_hourly_counts(date(2026, 11, 9))
            if c.count
        ] == [0, 14, 23]
        assert {
            c.hour: c.count
            for c in await repo.get_event_hourly_counts(date(2026, 10, 25))
            if c.count
        } == {2: 2}
        assert len(await repo.get_events(order="desc", limit=5)) == 5
        assert len(await repo.get_events(order="asc", limit=5)) == 5
        # A normal event's detail also reads its baseline and the
        # user's rule (threshold_override_for), which temp tables
        # cannot provide. The test
        # test_579_postgres_saves_compares_and_notes_a_normal_event
        # covers it on the migrated tables.
        assert (await repo.get_event(UUID(int=1002))).event_id == UUID(
            int=1002
        )
        opts = await repo.get_event_filter_options()
        assert opts["event_types"] == [{"id": 1, "name": "Stationary object"}]
        assert opts["anomaly_types"] == ["dwell"]
        assert opts["anomaly_type_names"] == {}

        # An anomaly type that is an event type code gets its title.
        await connection.execute(
            "UPDATE anomalies SET anomaly_type = 'stationary_object'"
        )
        title = "Stationary object"
        for record in (
            (await repo.get_anomalies())[0],
            await repo.get_anomaly(ANOMALY_ID),
            await repo.get_event(UUID(int=1002)),
        ):
            assert record.anomaly_type_name == title
        # The Event log reads its options again after the TTL.
        clock.now += FILTER_OPTIONS_TTL
        for options in (
            await repo.get_event_filter_options(),
            await repo.get_anomaly_filter_options(),
        ):
            assert options["anomaly_type_names"] == {
                "stationary_object": title
            }

        # Without a track, the anomaly's own class is used ...
        async def object_types():
            listed = (await repo.get_anomalies())[0]
            event = await repo.get_event(UUID(int=1002))
            return listed.object_type, event.object_type

        assert await object_types() == ("car", "car")
        await connection.execute("UPDATE anomalies SET object_type = ''")
        assert await object_types() == (None, None)
        # ... and the track's class goes first.
        await connection.execute("UPDATE anomalies SET object_type = 'bag'")
        await connection.execute(
            "INSERT INTO tracks VALUES ($1, 'human', 't1', now())",
            UUID(int=1),
        )
        await connection.execute(
            "INSERT INTO event_tracks VALUES ($1, $2, 'subject')",
            UUID(int=1002),
            UUID(int=1),
        )
        assert await object_types() == ("human", "human")

        # Of two subject tracks the earliest goes first, unless the
        # event names its triggering track, such as the track that
        # braked in a suspected collision.
        async def chosen_tracks():
            listed = (await repo.get_anomalies())[0]
            detail = await repo.get_anomaly(ANOMALY_ID)
            event = await repo.get_event(UUID(int=1002))
            page = next(
                e
                for e in await repo.get_events(limit=50)
                if e.event_id == UUID(int=1002)
            )
            return {
                (r.track_id, r.object_type)
                for r in (listed, detail, event, page)
            }

        await connection.execute(
            "INSERT INTO tracks VALUES ($1, 'car', 't0', "
            "now() - interval '1 minute')",
            UUID(int=2),
        )
        await connection.execute(
            "INSERT INTO event_tracks VALUES ($1, $2, 'subject')",
            UUID(int=1002),
            UUID(int=2),
        )
        assert await chosen_tracks() == {("t0", "car")}
        await connection.execute(
            "UPDATE events SET attributes = "
            """'{"triggering_track_id": "t1"}'::jsonb WHERE event_id = $1""",
            UUID(int=1002),
        )
        assert await chosen_tracks() == {("t1", "human")}
        # A tailgating event stored before Part 2 wrote its triggering
        # track names the follower as its second track; the
        # triggering track wins over it.
        await connection.execute(
            "UPDATE events SET attributes = "
            """'{"first_track_id": "t0", "second_track_id": "t1"}'::jsonb """
            "WHERE event_id = $1",
            UUID(int=1002),
        )
        assert await chosen_tracks() == {("t1", "human")}
        await connection.execute(
            "UPDATE events SET attributes = attributes || "
            """'{"triggering_track_id": "t0"}'::jsonb WHERE event_id = $1""",
            UUID(int=1002),
        )
        assert await chosen_tracks() == {("t0", "car")}

        # The severity of an anomaly. A baseline anomaly keeps the
        # one its score gives, a boolean event (rule_trigger) is low
        # although its score is 1, and a user's Flag rule sets its own.
        # A normal event has none.
        async def severities():
            listed = (await repo.get_anomalies())[0]
            detail = await repo.get_anomaly(ANOMALY_ID)
            page = {e.event_id: e for e in await repo.get_events(limit=50)}
            assert page[UUID(int=1003)].severity is None
            event = page[UUID(int=1002)]
            return {listed.severity, detail.severity, event.severity}

        assert await severities() == {"medium"}
        # Medium from score 0.75, low below it.
        await connection.execute("UPDATE anomalies SET score = 0.75")
        assert await severities() == {"medium"}
        await connection.execute("UPDATE anomalies SET score = 0.74")
        assert await severities() == {"low"}
        await connection.execute("UPDATE anomalies SET score = 1.0")
        assert await severities() == {"high"}
        await connection.execute(
            "UPDATE anomalies SET score_method = 'rule_trigger'"
        )
        assert await severities() == {"low"}
        # A boolean event type's own default, such as high for a
        # possible fall.
        await connection.execute(
            "UPDATE event_types SET default_severity = 'high'"
        )
        assert await severities() == {"high"}
        await connection.execute("UPDATE anomalies SET severity = 'medium'")
        assert await severities() == {"medium"}
    finally:
        await connection.close()


@pytest.mark.anyio
@pytest.mark.parametrize("saved", [False, True])
async def test_zone_owner_camera_options_are_global_and_include_locations(
    saved,
):
    other_camera = UUID("00000000-0000-0000-0000-0000000000c2")
    other_zone = UUID("00000000-0000-0000-0000-0000000000a2")
    pool = FilterOptionsPool(
        zones=[
            {
                "zone_id": ZONE_ID,
                "camera_id": CAMERA_ID,
                "name": "Dock",
                "camera_name": "Dock cam",
                "camera_location": "Storage",
            },
            {
                "zone_id": other_zone,
                "camera_id": other_camera,
                "name": "Gate",
                "camera_name": "Gate cam",
                "camera_location": "Yard",
            },
        ]
    )
    repo = repo_with(pool)
    all_options = await repo.get_anomaly_filter_options(saved=saved)
    selected = await repo.get_anomaly_filter_options(
        camera_id=CAMERA_ID, saved=saved
    )
    location = await repo.get_anomaly_filter_options(
        location="Storage", saved=saved
    )
    assert selected["cameras"] == all_options["cameras"] == location["cameras"]
    assert selected["cameras"][0] == {
        "id": str(CAMERA_ID),
        "name": "Dock cam",
        "location": "Storage",
    }
    assert selected["locations"] == ["Storage", "Yard"]
    assert [zone["id"] for zone in selected["zones"]] == [str(ZONE_ID)]
    assert location["zones"] == selected["zones"]


# --------------------------------------------------------------------
# Reused filter options rows
# --------------------------------------------------------------------

OTHER_CAMERA_ID = UUID("00000000-0000-0000-0000-0000000000c2")


class OptionsReadsPool(FakePool):
    """FakePool that answers every zone options query with zones and
    counts the reads; each read of the options is two fetches."""

    def __init__(self, rows=None, zones=None):
        super().__init__(rows)
        self.zones = zones or []
        self.fetches = 0
        self.gate = None

    async def fetch(self, query, *args):
        self.fetches += 1
        if self.gate is not None:
            await self.gate.wait()
        rows = await super().fetch(query, *args)
        zone_queries = (
            _FILTER_ZONES,
            _EVENT_FILTER_ZONES,
            _SAVED_FILTER_ZONES,
        )
        return self.zones if query in zone_queries else rows


def option_row(camera, event_type_id, event_type, anomaly_type):
    return {
        "camera_id": camera,
        "camera_name": str(camera)[-2:],
        "location": None,
        "zone_id": None,
        "event_type_id": event_type_id,
        "event_type": event_type,
        "anomaly_type": anomaly_type,
    }


OPTION_ROWS = [
    option_row(CAMERA_ID, 1, "Loitering", "unusually_long_duration"),
    option_row(OTHER_CAMERA_ID, 7, "Fast movement", "fast_movement"),
]


def event_type_names(options):
    return [event_type["name"] for event_type in options["event_types"]]


@pytest.mark.anyio
async def test_u3_04_01_filter_options_are_read_once_within_the_ttl():
    """Selection changes within the TTL read the options once per mode
    and narrow them as reading them again would."""
    pool = OptionsReadsPool(rows=list(OPTION_ROWS))
    clock = FakeClock()
    repo = PostgresRepo(pool, clock=clock)

    await repo.get_anomaly_filter_options()
    clock.now = FILTER_OPTIONS_TTL - 1
    narrowed = await repo.get_anomaly_filter_options(camera_id=CAMERA_ID)
    assert pool.fetches == 2
    fresh = repo_with(OptionsReadsPool(rows=list(OPTION_ROWS)))
    assert narrowed == await fresh.get_anomaly_filter_options(
        camera_id=CAMERA_ID
    )
    assert event_type_names(narrowed) == ["Loitering"]
    assert len(narrowed["cameras"]) == 2

    # All events mode reads its own rows once.
    await repo.get_event_filter_options()
    await repo.get_event_filter_options(event_type_id=7)
    assert pool.fetches == 4


@pytest.mark.anyio
async def test_u3_04_01_filter_options_are_read_again_after_the_ttl():
    """A new event type shows in the Event log within the TTL."""
    pool = OptionsReadsPool(rows=OPTION_ROWS[:1])
    clock = FakeClock()
    repo = PostgresRepo(pool, clock=clock)
    await repo.get_event_filter_options()
    pool.rows = list(OPTION_ROWS)

    clock.now = FILTER_OPTIONS_TTL - 0.001
    options = await repo.get_event_filter_options()
    assert event_type_names(options) == ["Loitering"]

    clock.now = FILTER_OPTIONS_TTL
    options = await repo.get_event_filter_options()
    assert event_type_names(options) == ["Loitering", "Fast movement"]
    assert pool.fetches == 4


def camera_ids(options):
    return [camera["id"] for camera in options["cameras"]]


@pytest.mark.anyio
@pytest.mark.parametrize(
    "method", ["get_anomaly_filter_options", "get_event_filter_options"]
)
async def test_u3_04_01_a_link_offers_a_camera_newer_than_the_reused_rows(
    method,
):
    """A link to a camera whose first anomaly came after the rows were
    read asks for refresh and is offered it; later
    selection changes reuse the rows the link read."""
    pool = OptionsReadsPool(rows=OPTION_ROWS[:1])
    clock = FakeClock()
    repo = PostgresRepo(pool, clock=clock)
    options = getattr(repo, method)
    await options()

    clock.now = 10
    pool.rows = list(OPTION_ROWS)
    clock.now = 20
    stale = await options(camera_id=OTHER_CAMERA_ID)
    assert camera_ids(stale) == [str(CAMERA_ID)]
    assert pool.fetches == 2

    link = await options(camera_id=OTHER_CAMERA_ID, refresh=True)
    assert camera_ids(link) == [str(CAMERA_ID), str(OTHER_CAMERA_ID)]
    assert event_type_names(link) == ["Fast movement"]
    assert pool.fetches == 4

    narrowed = await options(camera_id=OTHER_CAMERA_ID, event_type_id=7)
    assert narrowed["anomaly_types"] == ["fast_movement"]
    assert pool.fetches == 4


@pytest.mark.anyio
async def test_a_link_does_not_reuse_a_read_that_started_before_it():
    """A refresh that waits for a read started before it reads again,
    since that read may miss what the link shows; refreshes asked
    during the same read share one read."""
    import asyncio

    pool = OptionsReadsPool(rows=list(OPTION_ROWS))
    pool.gate = asyncio.Event()
    repo = PostgresRepo(pool, clock=FakeClock())

    async def links_during_read():
        await asyncio.sleep(0)
        assert pool.fetches == 1

        async def open_gate():
            await asyncio.sleep(0)
            pool.gate.set()

        return await asyncio.gather(
            repo.get_anomaly_filter_options(refresh=True),
            repo.get_anomaly_filter_options(
                camera_id=OTHER_CAMERA_ID, refresh=True
            ),
            open_gate(),
        )

    _, (first, second, _) = await asyncio.gather(
        repo.get_anomaly_filter_options(), links_during_read()
    )

    assert pool.fetches == 4
    assert event_type_names(first) == ["Loitering", "Fast movement"]
    assert event_type_names(second) == ["Fast movement"]


@pytest.mark.anyio
@pytest.mark.parametrize("normal", [True, False])
@pytest.mark.parametrize("has_anomalies", [True, False])
async def test_u3_04_01_marking_an_event_normal_reads_the_options_again(
    normal, has_anomalies
):
    """Marking an event as normal, or as an anomaly again, can take the
    last anomaly of a type with it, so the options are read again; with
    no anomaly row nothing changed, so they are reused."""
    pool = OptionsReadsPool(rows=list(OPTION_ROWS))
    repo = PostgresRepo(pool, clock=FakeClock())
    await repo.get_anomaly_filter_options()

    async def fetchrow(query, *args):
        return {"has_anomalies": has_anomalies}

    pool.fetchrow = fetchrow
    pool.rows = OPTION_ROWS[:1]
    await repo.set_event_normal(EVENT_ID, normal)
    options = await repo.get_anomaly_filter_options()

    if has_anomalies:
        assert event_type_names(options) == ["Loitering"]
        assert pool.fetches == 4
    else:
        assert event_type_names(options) == ["Loitering", "Fast movement"]
        assert pool.fetches == 2


@pytest.mark.anyio
async def test_a_selection_change_does_not_wait_for_a_links_read():
    """Rows within the TTL serve a selection change while a link's
    refresh reads the options again."""
    import asyncio

    pool = OptionsReadsPool(rows=list(OPTION_ROWS))
    repo = PostgresRepo(pool, clock=FakeClock())
    await repo.get_anomaly_filter_options()
    pool.gate = asyncio.Event()

    link = asyncio.ensure_future(repo.get_anomaly_filter_options(refresh=True))
    await asyncio.sleep(0)
    assert pool.fetches == 3
    narrowed = await asyncio.wait_for(
        repo.get_anomaly_filter_options(camera_id=OTHER_CAMERA_ID), 1
    )
    assert event_type_names(narrowed) == ["Fast movement"]
    assert not link.done()

    pool.gate.set()
    await link
    assert pool.fetches == 4


@pytest.mark.anyio
async def test_u3_20_06_saved_filter_options_show_a_new_save_at_once():
    """Saved's options are read on every request, so an anomaly saved
    within the TTL shows at once."""
    pool = OptionsReadsPool()
    repo = PostgresRepo(pool, clock=FakeClock())
    assert (await repo.get_anomaly_filter_options(saved=True))["cameras"] == []

    # The saved options query now finds the saved anomaly's row.
    pool.rows = OPTION_ROWS[:1]
    assert await repo.set_anomaly_saved(ANOMALY_ID, True)
    options = await repo.get_anomaly_filter_options(saved=True)

    assert [camera["id"] for camera in options["cameras"]] == [str(CAMERA_ID)]
    assert options["anomaly_types"] == ["unusually_long_duration"]


@pytest.mark.anyio
async def test_concurrent_filter_option_requests_share_one_read():
    """Requests that arrive while the options are read wait for that
    read instead of scanning the tables again."""
    import asyncio

    pool = OptionsReadsPool(rows=list(OPTION_ROWS))
    pool.gate = asyncio.Event()
    repo = PostgresRepo(pool, clock=FakeClock())

    async def open_gate():
        await asyncio.sleep(0)
        pool.gate.set()

    first, second, _ = await asyncio.gather(
        repo.get_anomaly_filter_options(),
        repo.get_anomaly_filter_options(camera_id=OTHER_CAMERA_ID),
        open_gate(),
    )

    assert pool.fetches == 2
    assert event_type_names(first) == ["Loitering", "Fast movement"]
    assert event_type_names(second) == ["Fast movement"]


@pytest.mark.anyio
async def test_a_failed_filter_options_read_is_not_reused():
    pool = OptionsReadsPool(rows=list(OPTION_ROWS))
    pool.error = RuntimeError("connection lost")
    repo = PostgresRepo(pool, clock=FakeClock())
    with pytest.raises(RuntimeError):
        await repo.get_event_filter_options()

    pool.error = None
    options = await repo.get_event_filter_options()

    assert event_type_names(options) == ["Loitering", "Fast movement"]


@pytest.mark.anyio
@pytest.mark.parametrize("changed", [False, True])
async def test_u3_04_01_saved_zones_show_in_the_zone_filter_at_once(
    monkeypatch, changed
):
    """Saving a camera's zones reads the options again, as the zone
    filter offers every zone drawn now; an unchanged save does not."""
    gate = {
        "zone_id": ZONE_ID,
        "camera_id": CAMERA_ID,
        "name": "Gate",
        "camera_name": "c1",
    }
    pool = OptionsReadsPool(zones=[gate])
    repo = PostgresRepo(pool, clock=FakeClock())
    await repo.get_anomaly_filter_options()

    async def save_camera_items(*_):
        return [], changed

    monkeypatch.setattr(repo, "_save_camera_items", save_camera_items)
    pool.zones = [gate, {**gate, "zone_id": UUID(int=2), "name": "Dock"}]
    assert await repo.save_camera_zones(CAMERA_ID, []) == ([], changed)
    options = await repo.get_anomaly_filter_options()

    names = [zone["name"] for zone in options["zones"]]
    assert names == (["Gate", "Dock"] if changed else ["Gate"])
    assert pool.fetches == (4 if changed else 2)


@pytest.mark.anyio
async def test_options_read_while_zones_are_saved_are_not_reused(
    monkeypatch,
):
    """Rows read before a zone save ends serve only the requests that
    waited for them; the next request reads them again."""
    import asyncio

    pool = OptionsReadsPool(rows=list(OPTION_ROWS))
    pool.gate = asyncio.Event()
    repo = PostgresRepo(pool, clock=FakeClock())

    async def save_camera_items(*_):
        return [], True

    monkeypatch.setattr(repo, "_save_camera_items", save_camera_items)

    async def save_during_read():
        await asyncio.sleep(0)
        await repo.save_camera_zones(CAMERA_ID, [])
        pool.gate.set()

    await asyncio.gather(repo.get_anomaly_filter_options(), save_during_read())
    pool.gate = None
    await repo.get_anomaly_filter_options()

    assert pool.fetches == 4


@pytest.mark.anyio
async def test_u3_04_01_postgres_filter_options_reused_until_the_ttl():
    """Run the filter options SQL with TEST_POSTGRES_DSN on temp tables.

    Reused rows give the same options as reading them again, for every
    selection. A new event type shows in the Event log after the TTL,
    and a newly saved anomaly or event in Saved at once (U3-20-06).
    """
    import os

    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )

    connection = await asyncpg.connect(dsn)
    try:
        # Temporary tables hide the real ones of the same name.
        await connection.execute("""
            CREATE TEMP TABLE cameras (
                camera_id uuid PRIMARY KEY, name text, location text
            );
            CREATE TEMP TABLE event_types (
                event_type_id smallint PRIMARY KEY, code text,
                display_name text
            );
            CREATE TEMP TABLE zones (zone_id uuid, camera_id uuid, name text);
            CREATE TEMP TABLE zone_versions (
                zone_version_id uuid, zone_id uuid,
                valid_from timestamptz, valid_to timestamptz
            );
            CREATE TEMP TABLE events (
                event_id uuid PRIMARY KEY, camera_id uuid,
                zone_version_id uuid, event_type_id smallint
            );
            CREATE TEMP TABLE anomalies (
                anomaly_id uuid PRIMARY KEY, event_id uuid, anomaly_type text
            );
            CREATE TEMP TABLE normal_marked_anomalies (
                anomaly_id uuid PRIMARY KEY
            );
            CREATE TEMP TABLE saved_anomalies (
                anomaly_id uuid PRIMARY KEY, saved_at timestamptz DEFAULT now()
            );
            CREATE TEMP TABLE saved_events (
                event_id uuid PRIMARY KEY, saved_at timestamptz DEFAULT now()
            );
            INSERT INTO event_types VALUES
                (1, 'loitering', 'Loitering'),
                (2, 'left_behind', 'Object left behind'),
                (7, 'fast_movement', 'Fast movement');
        """)
        dock = UUID("00000000-0000-0000-0000-0000000000a2")
        for camera, name, location, zone, zone_name in [
            (CAMERA_ID, "Entrance camera", "Hall", ZONE_ID, "Gate"),
            (OTHER_CAMERA_ID, "Dock camera", "Yard", dock, "Dock"),
        ]:
            await connection.execute(
                "INSERT INTO cameras VALUES ($1, $2, $3)",
                camera,
                name,
                location,
            )
            await connection.execute(
                "INSERT INTO zones VALUES ($1, $2, $3)",
                zone,
                camera,
                zone_name,
            )
            await connection.execute(
                "INSERT INTO zone_versions VALUES "
                "($1, $1, '2026-01-01', NULL)",
                zone,
            )

        async def add_event(number, camera, zone, event_type, anomaly=None):
            await connection.execute(
                "INSERT INTO events VALUES ($1, $2, $3, $4)",
                UUID(int=number),
                camera,
                zone,
                event_type,
            )
            if anomaly:
                await connection.execute(
                    "INSERT INTO anomalies VALUES ($1, $2, $3)",
                    UUID(int=100 + number),
                    UUID(int=number),
                    anomaly,
                )

        await add_event(1, CAMERA_ID, ZONE_ID, 1, "unusually_long_duration")
        await add_event(2, CAMERA_ID, None, 2)
        await add_event(3, OTHER_CAMERA_ID, dock, 1, "unattended_item")

        selections = [
            {},
            {"camera_id": CAMERA_ID},
            {"camera_id": CAMERA_ID, "zone_id": ZONE_ID},
            {"camera_id": CAMERA_ID, "zone_id": ZONE_ID, "event_type_id": 1},
            {"location": "Yard"},
        ]

        async def every_option(repo_for):
            """The options for each selection from repo_for()."""
            return [
                (
                    await repo_for().get_event_filter_options(**selection),
                    await repo_for().get_anomaly_filter_options(**selection),
                    await repo_for().get_anomaly_filter_options(
                        saved=True, **selection
                    ),
                )
                for selection in selections
            ]

        clock = FakeClock()
        repo = PostgresRepo(connection, clock=clock)
        # The first selection reads the rows; the others reuse them.
        reused = await every_option(lambda: repo)
        assert reused == await every_option(lambda: repo_with(connection))
        events, anomalies, saved = reused[1]
        assert event_type_names(events) == ["Loitering", "Object left behind"]
        assert event_type_names(anomalies) == ["Loitering"]
        assert anomalies["anomaly_types"] == ["unusually_long_duration"]
        assert [zone["name"] for zone in anomalies["zones"]] == ["Gate"]
        assert len(anomalies["cameras"]) == 2
        assert saved["cameras"] == saved["event_types"] == []

        # A new event type shows in the Event log after the TTL.
        await add_event(4, OTHER_CAMERA_ID, dock, 7, "fast_movement")
        for options in (
            await repo.get_event_filter_options(),
            await repo.get_anomaly_filter_options(),
        ):
            assert "Fast movement" not in event_type_names(options)
        # A link to it reads the options again at once.
        for options in (
            await repo.get_event_filter_options(event_type_id=7, refresh=True),
            await repo.get_anomaly_filter_options(
                event_type_id=7, refresh=True
            ),
        ):
            assert options["anomaly_types"] == ["fast_movement"]
        clock.now += FILTER_OPTIONS_TTL
        for options in (
            await repo.get_event_filter_options(),
            await repo.get_anomaly_filter_options(),
        ):
            assert "Fast movement" in event_type_names(options)

        # Saved shows a newly saved anomaly and normal event at once.
        saved = await repo.get_anomaly_filter_options(saved=True)
        assert saved["cameras"] == []
        assert await repo.set_anomaly_saved(UUID(int=103), True)
        assert await repo.set_event_saved(UUID(int=2), True) == "done"
        saved = await repo.get_anomaly_filter_options(saved=True)
        assert saved["cameras"] == [
            {
                "id": str(CAMERA_ID),
                "name": "Entrance camera",
                "location": "Hall",
            },
            {
                "id": str(OTHER_CAMERA_ID),
                "name": "Dock camera",
                "location": "Yard",
            },
        ]
        assert [zone["name"] for zone in saved["zones"]] == ["Dock"]
        assert event_type_names(saved) == ["Loitering", "Object left behind"]
        assert saved["anomaly_types"] == ["unattended_item"]
    finally:
        await connection.close()


# --------------------------------------------------------------------
# get_threshold_rules
# --------------------------------------------------------------------


class RulesPool(FakePool):
    """FakePool with the one connection get_threshold_rules acquires;
    every rule covers no baselines."""

    def acquire(self):
        return self

    async def __aenter__(self):
        return self

    async def __aexit__(self, *_):
        return False

    async def fetchval(self, query, *args):
        return 0


def rule_row(**overrides):
    """A row shaped like the active rules query: don't flag Posture
    change on one camera."""
    row = {
        "override_id": UUID("00000000-0000-0000-0000-00000000a011"),
        "event_type_id": 12,
        "camera_id": CAMERA_ID,
        "channel_id": None,
        "zone_id": None,
        "outside_zones": False,
        "object_type": None,
        "metric_name": None,
        "weekdays": None,
        "slot_from": None,
        "slot_to": None,
        "mode": "ignore",
        "value": None,
        "source": "manual",
        "created_at": datetime(2026, 12, 1, 9, 0, tzinfo=timezone.utc),
        "event_type": "Posture change",
        "is_boolean": True,
        "camera_name": "Entrance camera",
        "location": "Staging",
        "zone_name": None,
        "unit": None,
    }
    row.update(overrides)
    return row


@pytest.mark.anyio
@pytest.mark.parametrize(
    ("camera_name", "sentence"),
    [
        (
            "Entrance camera",
            "Don't flag Posture change on Entrance camera.",
        ),
        # No name, also Part 2's placeholder, which the query returns as
        # NULL: the end of the UUID, as the dashboard shows it.
        (None, "Don't flag Posture change on Camera …00c1."),
    ],
)
async def test_u3_31_06_your_rules_name_the_camera_as_shown(
    camera_name, sentence
):
    pool = RulesPool([rule_row(camera_name=camera_name)])

    rules = await repo_with(pool).get_threshold_rules()

    assert [rule.description for rule in rules] == [sentence]
    assert rules[0].camera_name == camera_name


@pytest.mark.anyio
@pytest.mark.parametrize(
    "mode, severity, default_severity, listed",
    [
        ("flag", "high", "low", "high"),  # the rule's own severity
        ("flag", None, "medium", "medium"),  # the event type's default
        ("flag", None, None, "low"),  # low without a default
        ("ignore", None, "medium", None),  # only a Flag rule has one
    ],
)
async def test_a_listed_rule_has_the_severity_it_flags_with(
    mode, severity, default_severity, listed
):
    """GET /threshold-overrides gives each Flag rule the severity
    of the events it flags, and null for any other rule."""
    row = rule_row(
        mode=mode, severity=severity, default_severity=default_severity
    )

    [rule] = await repo_with(RulesPool([row])).get_threshold_rules()

    assert rule.severity == listed


# --------------------------------------------------------------------
# Saved normal events and their bar
# --------------------------------------------------------------------


@pytest.mark.anyio
@pytest.mark.parametrize(
    "saved, statement",
    [(True, "INSERT INTO saved_events"), (False, "DELETE FROM saved_events")],
)
async def test_579_set_event_saved_writes_saved_events(saved, statement):
    pool = FakePool(rows=[{"has_anomaly": False}])

    result = await repo_with(pool).set_event_saved(EVENT_ID, saved)

    assert result == "done"
    assert pool.args == (EVENT_ID,)
    assert statement in pool.query
    # Only an event without an anomaly is written.
    assert "WHERE NOT has_anomaly" in pool.query


@pytest.mark.anyio
async def test_579_save_event_keeps_original_save_time():
    pool = FakePool(rows=[{"has_anomaly": False}])

    await repo_with(pool).set_event_saved(EVENT_ID, True)

    assert "ON CONFLICT (event_id) DO NOTHING" in pool.query


@pytest.mark.anyio
@pytest.mark.parametrize("saved", [True, False])
@pytest.mark.parametrize(
    "rows, result", [([{"has_anomaly": True}], "has_anomaly"), ([], "unknown")]
)
async def test_579_set_event_saved_tells_why_nothing_changed(
    saved, rows, result
):
    repo = repo_with(FakePool(rows=rows))

    assert await repo.set_event_saved(EVENT_ID, saved) == result


@pytest.mark.anyio
async def test_579_set_event_saved_database_error_is_raised():
    repo = repo_with(FakePool(error=RuntimeError("connection lost")))

    with pytest.raises(RuntimeError):
        await repo.set_event_saved(EVENT_ID, True)


@pytest.mark.parametrize(
    "query", [_events_page_query("DESC", "ASC"), _EVENT_DETAIL_SELECT]
)
def test_579_event_rows_are_saved_as_their_anomaly_or_themselves(query):
    """A normal event is saved in saved_events; an event with an anomaly
    shows a saved anomaly of it first, so its star agrees with Saved."""
    assert "LEFT JOIN saved_events se ON se.event_id = e.event_id" in query
    assert "AND a.anomaly_id IS NULL" in query
    assert "COALESCE(s.anomaly_id, se.event_id) IS NOT NULL AS saved" in query
    assert "COALESCE(s.saved_at, se.saved_at) AS saved_at" in query
    assert "ORDER BY e.event_id, s.anomaly_id IS NULL," in query


def test_579_saved_events_filter_includes_saved_normal_events():
    filters = _event_filters(13)
    saved_filter = filters[filters.index("$7::boolean") : filters.index("$8")]

    assert "JOIN saved_anomalies sf" in saved_filter
    assert "FROM saved_events sf WHERE sf.event_id = e.event_id" in (
        saved_filter
    )
    # A normal event's save counts only while it has no anomaly.
    assert "NOT EXISTS" in saved_filter


@pytest.mark.anyio
async def test_579_saved_normal_event_maps_as_saved():
    saved_at = datetime(2026, 12, 3, 9, 0, tzinfo=timezone.utc)
    pool = FakePool(rows=[normal_event_row(saved=True, saved_at=saved_at)])

    [event] = await repo_with(pool).get_events(saved=True)

    assert event.saved is True
    assert event.saved_at == saved_at
    assert pool.args[6] is True


@pytest.mark.parametrize(
    "mode, value, p95, p99, default, is_boolean, expected",
    [
        (None, None, 40.0, 50.0, 30.0, False, (30.0, "default")),
        ("default", None, 40.0, 50.0, 30.0, False, (30.0, "default")),
        ("p95", None, 40.0, 50.0, 30.0, False, (40.0, "p95")),
        ("p99", None, 40.0, 50.0, 30.0, False, (50.0, "p99")),
        ("value", 12.0, 40.0, 50.0, 30.0, False, (12.0, "value")),
        # A percentile the baseline lacks, or no positive value, keeps
        # the default, as in Part 2.
        ("p99", None, 40.0, None, 30.0, False, (30.0, "default")),
        ("value", 0.0, 40.0, 50.0, 30.0, False, (30.0, "default")),
        ("ignore", None, 40.0, 50.0, 30.0, False, (None, None)),
        (None, None, 40.0, 50.0, None, False, (None, None)),
        (None, None, None, None, 1.0, True, (None, None)),
    ],
)
def test_579_applied_threshold_follows_the_rule(
    mode, value, p95, p99, default, is_boolean, expected
):
    assert (
        _applied_threshold(mode, value, p95, p99, default, is_boolean)
        == expected
    )


def normal_detail_row(**overrides):
    """A normal event row shaped like _EVENT_DETAIL_SELECT's."""
    return normal_event_row(
        metrics=None,
        object_types=[],
        attributes=json.dumps({}),
        tracks=None,
        **overrides,
    )


class ComparisonPool(FakePool):
    """FakePool that answers the comparison query with its own row."""

    def __init__(self, detail, comparison=None):
        super().__init__(rows=[detail])
        self.comparison = comparison
        self.calls = []

    async def fetchrow(self, query, *args):
        self.calls.append((query, args))
        if query == _NORMAL_EVENT_COMPARISON:
            return self.comparison
        return await super().fetchrow(query, *args)


def comparison_row(**overrides):
    """A row shaped like _NORMAL_EVENT_COMPARISON's."""
    row = {
        "observed_value": 34.0,
        "is_boolean": False,
        "default_threshold": 60.0,
        "p95": 50.0,
        "p99": 70.0,
        "rule_mode": None,
        "rule_value": None,
    }
    row.update(overrides)
    return row


@pytest.mark.anyio
async def test_579_normal_event_gets_the_threshold_it_was_compared_with():
    pool = ComparisonPool(normal_detail_row(), comparison_row())

    event = await repo_with(pool).get_event(EVENT_ID)

    assert event.observed_value == 34.0
    assert event.threshold_value == 60.0
    assert event.threshold_source == "default"
    assert event.default_threshold == 60.0
    assert pool.calls[-1] == (_NORMAL_EVENT_COMPARISON, (EVENT_ID,))


@pytest.mark.anyio
async def test_579_normal_event_threshold_follows_the_users_rule():
    comparison = comparison_row(rule_mode="p95")
    pool = ComparisonPool(normal_detail_row(), comparison)

    event = await repo_with(pool).get_event(EVENT_ID)

    assert event.threshold_value == 50.0
    assert event.threshold_source == "p95"
    assert event.default_threshold == 60.0


@pytest.mark.anyio
@pytest.mark.parametrize(
    "comparison",
    [
        None,  # no baseline evaluated the event
        comparison_row(observed_value=None),
        comparison_row(rule_mode="ignore"),
        comparison_row(is_boolean=True),
        comparison_row(default_threshold=None),
    ],
)
async def test_579_normal_event_without_a_comparison_has_no_values(comparison):
    pool = ComparisonPool(normal_detail_row(), comparison)

    event = await repo_with(pool).get_event(EVENT_ID)

    assert event.observed_value is None
    assert event.threshold_value is None
    assert event.threshold_source is None


@pytest.mark.anyio
async def test_579_event_with_an_anomaly_keeps_its_anomalys_values():
    detail = normal_detail_row(
        is_anomaly=True,
        anomaly_id=ANOMALY_ID,
        anomaly_type="unusually_long_duration",
        observed_value=45.0,
        threshold_value=20.0,
    )
    pool = ComparisonPool(detail, comparison_row())

    event = await repo_with(pool).get_event(EVENT_ID)

    assert event.threshold_value == 20.0
    assert _NORMAL_EVENT_COMPARISON not in [q for q, _ in pool.calls]


def test_579_comparison_uses_the_rule_of_the_events_time():
    """The user's rule that applied when the event happened, not now."""
    rule = _NORMAL_EVENT_COMPARISON[
        _NORMAL_EVENT_COMPARISON.index("threshold_override_for(") :
    ]
    assert _EVENT_OCCURRED_AT in rule.split(") o ON true")[0]
    assert "now()" not in _NORMAL_EVENT_COMPARISON
    # The baseline Part 2 evaluated the event with.
    assert "FROM event_baselines eb" in _NORMAL_EVENT_COMPARISON
    assert "WHERE eb.event_id = e.event_id" in _NORMAL_EVENT_COMPARISON


def test_579_event_detail_names_its_event_type_code():
    """The code, not the display name: the dashboard reads a normal
    event's value by it, so without it no bar is drawn."""
    assert (
        "(SELECT ety.code FROM event_types ety\n"
        "             WHERE ety.event_type_id = e.event_type_id)"
        " AS event_type_code"
    ) in _EVENT_DETAIL_SELECT


def test_579_comparison_reads_each_percentile_and_prefers_a_threshold():
    """P95 and P99 come from their own keys. Of the baselines an event
    was evaluated with, the triggering track's comes first (a collision
    links both tracks'), then one with a default threshold."""
    sql = _NORMAL_EVENT_COMPARISON
    assert "THEN (b.statistics ->> 'p95')::double precision END AS p95" in sql
    assert "THEN (b.statistics ->> 'p99')::double precision END AS p99" in sql
    assert (
        "ORDER BY (b.baseline_id::text = e.attributes ->> 'baseline_id')\n"
        "                     DESC NULLS LAST,\n"
        "                 b.default_threshold IS NULL, b.metric_name,"
        " b.baseline_id"
    ) in sql


@pytest.mark.anyio
@pytest.mark.parametrize("saved, restricted", [(True, True), (False, False)])
async def test_579_only_saved_lists_start_from_the_saved_set(
    saved, restricted
):
    """The Saved page reads only the few saved items, not every event;
    other lists are unchanged. $7 still decides either way."""
    pool = FakePool(rows=[])
    await repo_with(pool).get_events(saved=saved)
    page_events = pool.query.split("SELECT * FROM (")[0]
    assert (_SAVED_EVENT_SET in page_events) is restricted
    assert "($7::boolean IS NULL OR" in page_events
    assert pool.args[6] is saved

    pool = FakePool(rows=[{"total": 0}])
    await repo_with(pool).count_events(saved=saved)
    assert pool.query == (_SAVED_EVENT_COUNT if restricted else _EVENT_COUNT)
    assert _SAVED_EVENT_SET in _SAVED_EVENT_COUNT


def test_579_the_saved_set_holds_saved_anomalies_and_saved_events():
    assert (
        f"SELECT a.event_id FROM {_ANOMALIES} a\n"
        "        JOIN saved_anomalies s ON s.anomaly_id = a.anomaly_id\n"
        "        UNION ALL\n"
        "        SELECT event_id FROM saved_events"
    ) in _SAVED_EVENT_SET


@pytest.mark.anyio
async def test_579_unfiltered_lists_do_not_start_from_the_saved_set():
    pool = FakePool(rows=[])
    await repo_with(pool).get_events()
    assert _SAVED_EVENT_SET not in pool.query


@pytest.mark.anyio
async def test_579_postgres_saves_compares_and_notes_a_normal_event():
    """Save a normal event, draw its bar and add notes on real tables,
    then roll back."""
    import os

    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip("Set TEST_POSTGRES_DSN to run PostgreSQL coverage")
    connection = await asyncpg.connect(dsn)
    if not await connection.fetchval(
        "SELECT EXISTS (SELECT 1 FROM information_schema.columns"
        " WHERE table_name = 'event_comments'"
        " AND column_name = 'comment_id')"
    ):
        await connection.close()
        pytest.skip("Migrations 000037 and 000038 are not applied")
    transaction = connection.transaction()
    try:
        await transaction.start()
        camera = await connection.fetchval(
            "INSERT INTO cameras (name) VALUES ('Normal event test')"
            " RETURNING camera_id"
        )
        await connection.execute(
            "INSERT INTO camera_channels (camera_id, channel_id)"
            " VALUES ($1, '1')",
            camera,
        )
        moment = datetime(2031, 3, 4, 10, 0, tzinfo=timezone.utc)

        async def event(is_anomaly=False):
            return await connection.fetchval(
                "INSERT INTO events (event_type_id, camera_id, channel_id,"
                " start_time, end_time, is_anomaly)"
                " VALUES (7, $1, '1', $2, $2, $3) RETURNING event_id",
                camera,
                moment,
                is_anomaly,
            )

        normal = await event()
        await connection.execute(
            "INSERT INTO event_metrics (event_id, metric_name, value, unit)"
            " VALUES ($1, 'top_speed', 0.8, 'normalised_image_units_per_s')",
            normal,
        )
        baseline = await connection.fetchval(
            "INSERT INTO baselines (camera_id, channel_id, object_type,"
            " event_type_id, metric_name, unit, weekday, time_slot,"
            " training_start, training_end, sample_count, statistics,"
            " calculation_version, valid_from, default_threshold)"
            " VALUES ($1, '1', 'human', 7, 'top_speed',"
            " 'normalised_image_units_per_s', 2, 20, $2, $2, 50,"
            " '{\"p95\": 1.2, \"p99\": 2.0}', 'test', $2, 1.5)"
            " RETURNING baseline_id",
            camera,
            moment - timedelta(days=30),
        )
        await connection.execute(
            "INSERT INTO event_baselines (event_id, baseline_id)"
            " VALUES ($1, $2)",
            normal,
            baseline,
        )
        with_anomaly = await event(is_anomaly=True)
        await connection.execute(
            "INSERT INTO anomalies (event_id, anomaly_type, observed_value,"
            " score, score_method, rule_version, explanation)"
            " VALUES ($1, 'fast_movement', 2, 0.9, 'percentile', 'v1', 't')",
            with_anomaly,
        )

        class OneConnection:
            fetch = connection.fetch
            fetchrow = connection.fetchrow
            fetchval = connection.fetchval

        repo = PostgresRepo(OneConnection())

        # The bar: the value against the baseline's default threshold.
        detail = await repo.get_event(normal)
        assert detail.event_type_code == "fast_movement"
        assert (detail.observed_value, detail.threshold_value) == (0.8, 1.5)
        assert detail.threshold_source == "default"

        # A user's P95 rule that applied when the event happened.
        await connection.execute(
            "INSERT INTO threshold_overrides"
            " (event_type_id, camera_id, mode, valid_from)"
            " VALUES (7, $1, 'p95', $2)",
            camera,
            moment - timedelta(days=1),
        )
        detail = await repo.get_event(normal)
        assert (detail.threshold_value, detail.threshold_source) == (
            1.2,
            "p95",
        )
        assert detail.default_threshold == 1.5

        # Saving: listed and counted as saved, refused with an anomaly.
        assert await repo.set_event_saved(normal, True) == "done"
        assert await repo.set_event_saved(with_anomaly, True) == (
            "has_anomaly"
        )
        [listed] = await repo.get_events(camera_id=camera, saved=True)
        assert (listed.event_id, listed.saved) == (normal, True)
        assert await repo.count_events(camera_id=camera, saved=True) == 1
        assert (await repo.get_event(normal)).saved is True
        assert await repo.set_event_saved(normal, False) == "done"
        assert await repo.count_events(camera_id=camera, saved=True) == 0

        # A normal collision links both tracks' baselines; its bar uses
        # the triggering track's, named in its attributes, even when the
        # other one's id comes first.
        collision = await connection.fetchval(
            "INSERT INTO events (event_type_id, camera_id, channel_id,"
            " start_time, end_time, attributes)"
            " VALUES (8, $1, '1', $2, $2,"
            " jsonb_build_object('baseline_id', $3::text))"
            " RETURNING event_id",
            camera,
            moment,
            str(UUID(int=0xFF)),
        )
        await connection.execute(
            "INSERT INTO event_metrics (event_id, metric_name, value, unit)"
            " VALUES ($1, 'braking_magnitude', 3.0,"
            " 'normalised_image_units_per_s2')",
            collision,
        )
        for baseline_id, object_type, threshold in [
            (UUID(int=0x01), "car", 2.5),
            (UUID(int=0xFF), "human", 4.0),
        ]:
            await connection.execute(
                "INSERT INTO baselines (baseline_id, camera_id, channel_id,"
                " object_type, event_type_id, metric_name, unit, weekday,"
                " time_slot, training_start, training_end, sample_count,"
                " statistics, calculation_version, valid_from,"
                " default_threshold)"
                " VALUES ($1, $2, '1', $3, 8, 'braking_magnitude',"
                " 'normalised_image_units_per_s2', 2, 20, $4, $4, 50, '{}',"
                " 'test', $4, $5)",
                baseline_id,
                camera,
                object_type,
                moment - timedelta(days=30),
                threshold,
            )
            await connection.execute(
                "INSERT INTO event_baselines (event_id, baseline_id)"
                " VALUES ($1, $2)",
                collision,
                baseline_id,
            )
        detail = await repo.get_event(collision)
        assert (detail.observed_value, detail.threshold_value) == (3.0, 4.0)

        # Notes, oldest first; an event with an anomaly has none itself.
        assert await repo.get_event_comments(normal) == []
        first = await repo.add_event_comment(normal, "First")
        await repo.add_event_comment(normal, "Second")
        notes = await repo.get_event_comments(normal)
        assert first in notes
        assert sorted(note.text for note in notes) == ["First", "Second"]
        # One transaction gives both the same time, so the id decides.
        assert notes == sorted(
            notes, key=lambda note: (note.created_at, note.comment_id)
        )
        assert await repo.add_event_comment(with_anomaly, "x") == (
            "has_anomaly"
        )
    finally:
        await transaction.rollback()
        await connection.close()


# --------------------------------------------------------------------
# Marking an anomalous event as normal
# --------------------------------------------------------------------


@pytest.mark.anyio
@pytest.mark.parametrize(
    "normal, statement",
    [
        (True, "INSERT INTO normal_marked_anomalies"),
        (False, "DELETE FROM normal_marked_anomalies"),
    ],
)
async def test_set_event_normal_writes_normal_marked_anomalies(
    normal, statement
):
    pool = FakePool(rows=[{"has_anomalies": True}])

    result = await repo_with(pool).set_event_normal(EVENT_ID, normal)

    assert result == "done"
    assert pool.args == (EVENT_ID,)
    assert statement in pool.query


@pytest.mark.anyio
@pytest.mark.parametrize("normal", [True, False])
@pytest.mark.parametrize(
    "rows, result",
    [([{"has_anomalies": False}], "no_anomaly"), ([], "unknown")],
)
async def test_set_event_normal_tells_why_nothing_changed(
    normal, rows, result
):
    repo = repo_with(FakePool(rows=rows))

    assert await repo.set_event_normal(EVENT_ID, normal) == result


def test_every_anomaly_query_leaves_out_marked_anomalies():
    """Each query that shows or counts anomalies reads them through
    _ANOMALIES, never the anomalies table itself, so an event marked as
    normal is a normal event everywhere."""
    import repositories.postgres_repo as repo_module

    for name in (
        "_ANOMALY_COUNT",
        "_HOURLY_COUNTS",
        "_ANOMALY_DETAIL_SELECT",
        "_EVENT_COUNT",
        "_SAVED_EVENT_COUNT",
        "_EVENT_DETAIL_SELECT",
        "_FILTER_ZONES",
        "_SAVED_FILTER_ZONES",
        "_DAY_GROUPS",
        "_DAY_HIGH",
        "_EARLIER_DAYS",
        "_DAY_SAVED_EVENTS",
        "_STATISTICS",
        "_SAVE_EVENT",
        "_EVENT_COMMENTS",
        "_ADD_EVENT_COMMENT",
    ):
        query = getattr(repo_module, name)
        assert "normal_marked_anomalies" in query, name


@pytest.mark.anyio
async def test_postgres_marks_an_event_as_normal_and_back():
    """Mark an anomalous event as normal on real tables: it leaves the
    anomaly lists, counts, day data and statistics, keeps its save and
    notes, and comes back when marked as an anomaly again. Rolled
    back."""
    import contextlib
    import os

    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip("Set TEST_POSTGRES_DSN to run PostgreSQL coverage")
    connection = await asyncpg.connect(dsn)
    if not await connection.fetchval(
        "SELECT to_regclass('public.normal_marked_anomalies') IS NOT NULL"
    ):
        await connection.close()
        pytest.skip("Migration 000040 is not applied")
    transaction = connection.transaction()
    try:
        await transaction.start()
        camera = await connection.fetchval(
            "INSERT INTO cameras (name) VALUES ('Mark as normal test')"
            " RETURNING camera_id"
        )
        await connection.execute(
            "INSERT INTO camera_channels (camera_id, channel_id)"
            " VALUES ($1, '1')",
            camera,
        )
        moment = datetime(2031, 3, 4, 10, 0, tzinfo=timezone.utc)

        async def event(is_anomaly=False):
            return await connection.fetchval(
                "INSERT INTO events (event_type_id, camera_id, channel_id,"
                " start_time, end_time, is_anomaly)"
                " VALUES (7, $1, '1', $2, $2, $3) RETURNING event_id",
                camera,
                moment,
                is_anomaly,
            )

        normal = await event()
        marked = await event(is_anomaly=True)
        anomaly_id = await connection.fetchval(
            "INSERT INTO anomalies (event_id, anomaly_type, observed_value,"
            " score, score_method, rule_version, explanation, detected_at)"
            " VALUES ($1, 'fast_movement', 2, 1.2, 'percentile', 'v1', 't',"
            " $2) RETURNING anomaly_id",
            marked,
            moment,
        )

        class OneConnection:
            fetch = connection.fetch
            fetchrow = connection.fetchrow
            fetchval = connection.fetchval

            @contextlib.asynccontextmanager
            async def acquire(self):
                yield connection

        repo = PostgresRepo(OneConnection())
        assert await repo.set_anomaly_saved(anomaly_id, True)
        note = await repo.add_comment(anomaly_id, "Checked on camera")

        async def anomaly_ids():
            return [
                a.anomaly_id
                for a in await repo.get_anomalies(camera_id=camera)
            ]

        async def statistics():
            return (
                await repo.get_statistics(moment.date(), moment.date(), camera)
            ).totals

        async def day():
            return await repo.get_day_data(
                moment - timedelta(hours=1),
                moment + timedelta(hours=1),
                [(moment - timedelta(hours=1), moment + timedelta(hours=1))],
                5,
                5,
            )

        async def anomaly_types():
            options = await repo.get_anomaly_filter_options(camera_id=camera)
            return options["anomaly_types"]

        assert await anomaly_ids() == [anomaly_id]
        assert (await statistics()).anomalies == 1
        assert sum(g.count for g in (await day()).groups) == 1
        assert await anomaly_types() == ["fast_movement"]

        # Nothing to mark on a normal event or an unknown one.
        assert await repo.set_event_normal(normal, True) == "no_anomaly"
        assert await repo.set_event_normal(UUID(int=7), True) == "unknown"

        assert await repo.set_event_normal(marked, True) == "done"
        # Marking again changes nothing.
        assert await repo.set_event_normal(marked, True) == "done"

        # Gone from the anomaly log, its filter options, its
        # counts and its detail.
        assert await anomaly_ids() == []
        assert await anomaly_types() == []
        assert await repo.count_anomalies(camera_id=camera) == 0
        assert await repo.get_anomaly(anomaly_id) is None
        # Not an anomaly in the day summary or the statistics.
        data = await day()
        assert data.groups == [] and data.high == []
        assert data.earlier[0].count == 0
        assert data.saved_events == 1
        totals = await statistics()
        assert (totals.events, totals.anomalies, totals.high) == (2, 0, 0)

        # A normal event among all events, still saved, with its notes.
        listed = {
            e.event_id: e for e in await repo.get_events(camera_id=camera)
        }
        assert listed[marked].is_anomaly is False
        assert listed[marked].anomaly_id is None
        assert listed[marked].saved is True
        assert await repo.count_events(camera_id=camera, saved=True) == 1
        assert (
            await repo.count_events(
                camera_id=camera, anomaly_type="fast_movement"
            )
            == 0
        )
        detail = await repo.get_event(marked)
        assert (detail.is_anomaly, detail.marked_normal) == (False, True)
        assert detail.severity is None and detail.saved is True
        # Its bar still shows the value Part 2 flagged.
        assert detail.observed_value == 2
        assert (await repo.get_event(normal)).marked_normal is False
        assert await repo.get_event_comments(marked) == [note]
        later = await repo.add_event_comment(marked, "Was a cleaner")
        assert later.text == "Was a cleaner"
        # Saved as a normal event now, so unsaving works on the event.
        assert await repo.set_event_saved(marked, False) == "done"
        assert await repo.count_events(camera_id=camera, saved=True) == 0
        assert await repo.set_event_saved(marked, True) == "done"

        # An anomaly again: back in the log, saved, with both notes.
        assert await repo.set_event_normal(marked, False) == "done"
        assert await anomaly_ids() == [anomaly_id]
        assert await anomaly_types() == ["fast_movement"]
        [again] = await repo.get_anomalies(camera_id=camera)
        assert again.saved is True
        detail = await repo.get_event(marked)
        assert (detail.is_anomaly, detail.marked_normal) == (True, False)
        assert detail.anomaly_id == anomaly_id
        # Both notes are from this one transaction, so share a time.
        assert sorted(n.text for n in await repo.get_comments(anomaly_id)) == [
            "Checked on camera",
            "Was a cleaner",
        ]
        assert await repo.count_events(camera_id=camera, saved=True) == 1
        assert (
            await connection.fetchval(
                "SELECT count(*) FROM saved_events WHERE event_id = $1", marked
            )
            == 0
        )
        assert (await statistics()).anomalies == 1
    finally:
        await transaction.rollback()
        await connection.close()
