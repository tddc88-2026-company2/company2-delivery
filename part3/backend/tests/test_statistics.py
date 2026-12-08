"""Tests for the Statistics view's numbers (T3-35).

The domain functions and the endpoints are tested without a database.
The SQL itself runs in the test at the end, against temporary tables
when TEST_POSTGRES_DSN is set.
"""

import json
import os
from datetime import date, datetime, time, timedelta, timezone
from uuid import UUID
from zoneinfo import ZoneInfo

import pytest
from fastapi.testclient import TestClient

import main
from domain.statistics import (
    DISTRIBUTION_BINS,
    MEASURED_UNITS,
    MEASURED_VALUES,
    Statistics,
    WhatIfResult,
    bucket_kind,
    build_statistics,
    build_what_if,
    check_period,
    fill_distribution,
    fill_heatmap,
    fill_trend,
    sum_totals,
    previous_period,
)
from repositories.postgres_repo import (
    _STATISTICS,
    _STATISTICS_FLAGS,
    _STATISTICS_PARTS,
    _STATISTICS_WHAT_IF,
    PostgresRepo,
    _measured_value_sql,
    _statistics_part_sql,
    _statistics_scope,
    _statistics_where,
    _stored_value_sql,
)

CAMERA_A = UUID("00000000-0000-0000-0000-0000000000a1")
CAMERA_B = UUID("00000000-0000-0000-0000-0000000000b1")
ZONE = UUID("00000000-0000-0000-0000-0000000000f1")
FROM = date(2026, 11, 17)
TO = date(2026, 11, 18)


@pytest.fixture
def anyio_backend():
    return "asyncio"


def counts(events=0, anomalies=0, high=0, medium=0, low=0, followed_up=0):
    return {
        "events": events,
        "anomalies": anomalies,
        "high": high,
        "medium": medium,
        "low": low,
        "followed_up": followed_up,
    }


def trend_row(current, day, hour, **numbers):
    return {
        "part": "trend",
        "current": current,
        "day": day,
        "hour": hour,
        **counts(**numbers),
    }


def part_row(part, **values):
    """A grouped row of the statistics query, with every column."""
    row = {
        "part": part,
        "current": None,
        "day": None,
        "weekday": None,
        "hour": None,
        "camera_id": None,
        "zone_id": None,
        "event_type_id": None,
        "object_type": None,
        "zone_name": None,
        "zone_camera_id": None,
        "camera_name": None,
        "event_type_name": None,
        "event_type_code": None,
        **counts(),
    }
    row.update(values)
    return row


# --------------------------------------------------------------------
# The period
# --------------------------------------------------------------------


def test_u3_35_01_previous_period_is_the_same_length_directly_before():
    assert previous_period(date(2026, 11, 17), date(2026, 11, 23)) == (
        date(2026, 11, 10),
        date(2026, 11, 16),
    )
    assert previous_period(date(2026, 11, 17), date(2026, 11, 17)) == (
        date(2026, 11, 16),
        date(2026, 11, 16),
    )


def test_u3_35_02_one_day_is_bucketed_by_hour_and_more_by_day():
    assert bucket_kind(date(2026, 11, 17), date(2026, 11, 17)) == "hour"
    assert bucket_kind(date(2026, 11, 17), date(2026, 11, 18)) == "day"


def test_u3_35_06_period_must_be_in_order_and_at_most_90_days():
    check_period(date(2026, 8, 26), date(2026, 11, 23))  # 90 days

    with pytest.raises(ValueError, match="before or equal"):
        check_period(date(2026, 11, 18), date(2026, 11, 17))
    with pytest.raises(ValueError, match="at most 90 days"):
        check_period(date(2026, 8, 25), date(2026, 11, 23))


# --------------------------------------------------------------------
# Trend and totals
# --------------------------------------------------------------------


def test_u3_35_02_trend_has_every_day_and_the_previous_days_values():
    rows = [
        trend_row(True, date(2026, 11, 17), 10, events=4, anomalies=2, high=2),
        trend_row(True, date(2026, 11, 17), 11, events=1, anomalies=1, low=1),
        trend_row(False, date(2026, 11, 16), 12, events=3, anomalies=1),
    ]

    trend, _ = fill_trend(rows, date(2026, 11, 17), date(2026, 11, 19))

    assert [bucket.bucket for bucket in trend] == [
        "2026-11-17",
        "2026-11-18",
        "2026-11-19",
    ]
    # Hours of one day are added together.
    assert (trend[0].events, trend[0].anomalies) == (5, 3)
    assert (trend[0].high, trend[0].medium, trend[0].low) == (2, 0, 1)
    # A day without events is 0.
    assert (trend[1].events, trend[1].anomalies) == (0, 0)
    # The previous period is 14 to 16 Nov: its third day pairs with the
    # period's third day.
    assert [bucket.previous_events for bucket in trend] == [0, 0, 3]
    assert [bucket.previous_anomalies for bucket in trend] == [0, 0, 1]


def test_u3_35_02_trend_of_one_day_has_24_hours():
    day = date(2026, 11, 17)
    rows = [
        trend_row(True, day, 0, events=2),
        trend_row(True, day, 23, events=1, anomalies=1, medium=1),
        trend_row(False, date(2026, 11, 16), 23, events=7, anomalies=2),
    ]

    trend, _ = fill_trend(rows, day, day)

    assert [bucket.bucket for bucket in trend] == [
        f"{hour:02d}" for hour in range(24)
    ]
    assert trend[0].events == 2
    assert (trend[23].events, trend[23].medium) == (1, 1)
    assert (trend[23].previous_events, trend[23].previous_anomalies) == (7, 2)
    assert trend[12].events == 0


def test_u3_35_01_totals_add_up_each_period():
    rows = [
        trend_row(
            True, FROM, 10, events=4, anomalies=2, high=1, low=1, followed_up=1
        ),
        trend_row(
            True, TO, 9, events=3, anomalies=2, medium=1, low=1, followed_up=1
        ),
        trend_row(
            False, date(2026, 11, 16), 12, events=1, anomalies=1, high=1
        ),
    ]

    _, totals = fill_trend(rows, FROM, TO)

    # The previous period's rows are only in the trend.
    assert totals.model_dump() == counts(7, 4, 1, 1, 2, 2)
    assert totals.high + totals.medium + totals.low == totals.anomalies


def test_u3_35_01_previous_totals_come_from_their_own_rows():
    # The trend has all of the previous period (5 events); the
    # previous_totals rows only what is comparable (2).
    rows = [
        trend_row(True, FROM, 10, events=4),
        trend_row(False, date(2026, 11, 16), 12, events=5),
        {
            **trend_row(False, None, None, events=2, anomalies=1, high=1),
            "part": "previous_totals",
        },
    ]

    statistics = build_statistics(FROM, TO, rows, today=TO)

    assert statistics.totals.events == 4
    assert statistics.previous_totals.model_dump() == counts(2, 1, 1, 0, 0, 0)
    assert sum(bucket.previous_events for bucket in statistics.trend) == 5


def test_u3_35_01_a_period_that_includes_today_is_in_progress():
    def in_progress(today):
        return build_statistics(FROM, TO, [], today=today).period.in_progress

    assert in_progress(FROM) is True
    assert in_progress(TO) is True
    assert in_progress(TO + timedelta(days=1)) is False


def test_u3_35_01_a_period_without_events_has_zero_totals():
    trend, totals = fill_trend([], FROM, TO)

    assert totals.model_dump() == counts()
    assert sum_totals([]).model_dump() == counts()
    assert len(trend) == 2


# --------------------------------------------------------------------
# Heatmap and lists
# --------------------------------------------------------------------


def test_u3_35_03_heatmap_has_168_cells_with_zeros():
    rows = [{"weekday": 2, "hour": 10, "events": 3, "anomalies": 1}]

    cells = fill_heatmap(rows)

    assert len(cells) == 168
    assert [(cell.weekday, cell.hour) for cell in cells[:2]] == [
        (1, 0),
        (1, 1),
    ]
    assert (cells[-1].weekday, cells[-1].hour) == (7, 23)
    tuesday_ten = cells[24 + 10]
    assert (tuesday_ten.events, tuesday_ten.anomalies) == (3, 1)
    assert sum(cell.events for cell in cells) == 3


def test_u3_35_04_lists_are_sorted_by_anomalies_events_then_name():
    rows = [
        part_row(
            "cameras",
            camera_id=CAMERA_B,
            camera_name="Yard",
            events=5,
            anomalies=1,
        ),
        part_row(
            "cameras",
            camera_id=CAMERA_A,
            camera_name="Entrance",
            events=9,
            anomalies=1,
        ),
        part_row("object_types", object_type="car", events=2, anomalies=2),
        part_row("object_types", object_type="bike", events=2, anomalies=2),
        part_row("object_types", object_type="human", events=9, anomalies=3),
        part_row("zones", zone_id=None, events=5, anomalies=0),
        part_row(
            "zones",
            zone_id=ZONE,
            zone_name="Doorway",
            zone_camera_id=CAMERA_A,
            camera_name="Entrance",
            events=2,
            anomalies=1,
        ),
    ]

    statistics = build_statistics(FROM, TO, rows)

    assert [camera.name for camera in statistics.cameras] == [
        "Entrance",
        "Yard",
    ]
    assert [entry.object_type for entry in statistics.object_types] == [
        "human",
        "bike",
        "car",
    ]
    doorway, no_zone = statistics.zones
    assert (doorway.name, doorway.camera_id, doorway.camera_name) == (
        "Doorway",
        CAMERA_A,
        "Entrance",
    )
    assert (no_zone.zone_id, no_zone.name, no_zone.events) == (None, None, 5)


def test_u3_35_22_event_types_say_whether_they_are_measurable():
    rows = [
        part_row(
            "event_types",
            event_type_id=1,
            event_type_name="Loitering",
            event_type_code="loitering",
            events=5,
            anomalies=2,
            high=1,
            medium=1,
            followed_up=2,
        ),
        part_row(
            "event_types",
            event_type_id=2,
            event_type_name="Object left behind",
            event_type_code="left_behind",
            events=1,
            anomalies=1,
            low=1,
        ),
    ]

    statistics = build_statistics(FROM, TO, rows)

    loitering, left_behind = statistics.event_types
    assert (loitering.name, loitering.measurable) == ("Loitering", True)
    assert (loitering.high, loitering.medium, loitering.followed_up) == (
        1,
        1,
        2,
    )
    assert left_behind.measurable is False
    assert statistics.what_if is None


def test_u3_35_01_answer_names_the_period_with_from_and_to():
    statistics = build_statistics(FROM, FROM, [])

    body = statistics.model_dump(mode="json", by_alias=True)

    assert body["period"] == {
        "from": "2026-11-17",
        "to": "2026-11-17",
        "previous_from": "2026-11-16",
        "previous_to": "2026-11-16",
        "bucket": "hour",
        "in_progress": False,
    }
    assert len(body["trend"]) == 24
    assert len(body["heatmap"]) == 168


# --------------------------------------------------------------------
# Which filters each part applies
# --------------------------------------------------------------------


def test_u3_35_05_each_part_leaves_out_only_its_own_filter():
    every = set(_STATISTICS_FLAGS.values())
    left_out = {part: flag for part, _, flag, _ in _STATISTICS_PARTS}

    assert left_out == {
        "trend": None,
        "previous_totals": None,
        "heatmap": "time",
        "cameras": "camera",
        "zones": "zone",
        "object_types": "object",
        "event_types": "type",
    }
    for part, keys, name, which in _STATISTICS_PARTS:
        where = _statistics_part_sql(part, keys, name, which)
        # The condition after the last WHERE; the counts have their own.
        where = where.rsplit("WHERE", 1)[1].split("GROUP BY")[0]
        applied = {flag for flag in every if flag in where}
        own = {_STATISTICS_FLAGS[name]} if name else set()
        assert applied == every - own, part
        # Only the trend also counts the previous period, and
        # previous_totals only what of it can be compared.
        assert ("current" in where.split()) is (part != "trend"), part
        assert ("comparable" in where) is (part == "previous_totals"), part


def test_u3_35_05_totals_and_what_if_apply_every_filter():
    where = _statistics_where(None, "current")

    for flag in _STATISTICS_FLAGS.values():
        assert flag in where
    assert where in _STATISTICS_WHAT_IF


def test_sound_events_count_as_sound_not_as_unknown_objects():
    # An event without a subject is unknown, unless its type has
    # no object, as a sound has; the event's own object comes first.
    sql = _statistics_scope()
    sound = "WHEN 'unusual_sound_level' THEN 'sound'"
    assert sound in sql
    assert (
        sql.index("NULLIF(subject.object_type, '')")
        < sql.index(sound)
        < sql.index("'unknown'")
    )
    assert "LEFT JOIN event_types ety ON ety.event_type_id" in sql


def test_u3_35_20_the_query_counts_in_sql_on_the_event_time():
    assert "GROUP BY" in _STATISTICS
    assert "count(*) FILTER (WHERE anomaly)" in _STATISTICS
    # The range is on the indexed event time, from Stockholm midnights.
    assert (
        "WHERE COALESCE(e.end_time, e.start_time) >= "
        "($1::date::timestamp AT TIME ZONE 'Europe/Stockholm')"
    ) in _STATISTICS
    assert (
        "COALESCE(e.end_time, e.start_time) < "
        "(($3::date + 1)::timestamp AT TIME ZONE 'Europe/Stockholm')"
    ) in _STATISTICS
    # Filter values are parameters, never part of the text.
    for parameter in (
        "$4::uuid",
        "$5::uuid",
        "$6::smallint",
        "$7::text",
        "$8::int",
        "$9::int",
    ):
        assert parameter in _STATISTICS


# --------------------------------------------------------------------
# What-if: measured values
# --------------------------------------------------------------------


def test_u3_35_22_every_measurable_event_type_has_a_place_and_a_unit():
    assert set(MEASURED_VALUES) == {
        "loitering",
        "after_hours_loitering",
        "fast_movement",
        "suspected_collision",
        "sudden_movement",
        "sudden_direction_change",
    }
    assert set(MEASURED_UNITS) == set(MEASURED_VALUES)
    sql = _measured_value_sql()
    for code, places in MEASURED_VALUES.items():
        assert places, code
        assert f"WHEN '{code}' THEN" in sql
        for _, name in places:
            assert f"'{name}'" in sql
    # An anomaly's own value comes first.
    assert "top.observed_value" in sql


def test_u3_35_22_a_stored_name_cannot_change_the_query():
    with pytest.raises(ValueError):
        _stored_value_sql("attribute", "x' OR '1'='1")


def test_u3_35_22_distribution_has_40_bins_of_equal_width():
    bins = fill_distribution(50.0, 200.0, {0: 1, 13: 1, 18: 1, 39: 1})

    assert len(bins) == DISTRIBUTION_BINS == 40
    assert (bins[0].lower, bins[0].upper) == (50.0, 53.75)
    assert bins[1].lower == bins[0].upper
    # The last bin ends at the highest value exactly.
    assert bins[-1].upper == 200.0
    assert [bin.events for bin in bins if bin.events] == [1, 1, 1, 1]
    assert (bins[13].events, bins[14].events) == (1, 0)
    body = bins[0].model_dump(by_alias=True)
    assert set(body) == {"from", "to", "events"}


def test_u3_35_22_distribution_of_one_value_is_one_bin_and_none_is_empty():
    assert [
        (bin.lower, bin.upper, bin.events)
        for bin in fill_distribution(7.0, 7.0, {0: 3})
    ] == [(7.0, 7.0, 3)]
    assert fill_distribution(None, None, {}) == []


def what_if_row(bin=None, bin_events=None, **summary):
    return {
        "measured": 4,
        "unmeasured": 1,
        "flagged": 2,
        "lowest": 50.0,
        "highest": 200.0,
        "typical_threshold": 100.0,
        "would_flag": 0,
        "bin": bin,
        "bin_events": bin_events,
        **summary,
    }


def test_u3_35_22_what_if_describes_the_measured_values():
    rows = [what_if_row(0, 1), what_if_row(13, 1), what_if_row(39, 2)]

    what_if = build_what_if(rows, "seconds", "Two measures.")

    assert what_if.unit == "seconds"
    assert what_if.note == "Two measures."
    assert build_what_if(rows, "seconds").note is None
    assert (what_if.measured, what_if.unmeasured, what_if.flagged) == (4, 1, 2)
    assert (what_if.min, what_if.max) == (50.0, 200.0)
    assert what_if.typical_threshold == 100.0
    assert len(what_if.distribution) == 40
    assert sum(bin.events for bin in what_if.distribution) == 4


def test_u3_35_22_what_if_without_measured_events_is_empty():
    row = what_if_row(
        measured=0,
        unmeasured=3,
        flagged=0,
        lowest=None,
        highest=None,
        typical_threshold=None,
    )

    what_if = build_what_if([row], "seconds")

    assert (what_if.measured, what_if.unmeasured) == (0, 3)
    assert (what_if.min, what_if.max, what_if.typical_threshold) == (
        None,
        None,
        None,
    )
    assert what_if.distribution == []


def test_u3_35_23_only_a_value_greater_than_the_threshold_is_flagged():
    assert "WHERE value > $10::double precision" in _STATISTICS_WHAT_IF
    assert "value >= $10" not in _STATISTICS_WHAT_IF


# --------------------------------------------------------------------
# The repository, with a fake pool
# --------------------------------------------------------------------


class StatisticsPool:
    """asyncpg pool replacement that answers the statistics queries."""

    def __init__(self, event_type=None, rows=None, what_if=None):
        self.event_type = event_type
        self.rows = rows or []
        self.what_if = what_if or [what_if_row()]
        self.calls = []

    async def fetch(self, query, *args):
        self.calls.append((query, args))
        return self.what_if if query == _STATISTICS_WHAT_IF else self.rows

    async def fetchrow(self, query, *args):
        self.calls.append((query, args))
        return self.event_type


@pytest.mark.anyio
async def test_u3_35_01_repository_reads_both_periods_with_the_filters():
    pool = StatisticsPool()
    repo = PostgresRepo(pool, {str(CAMERA_A): {"name": "Entrance"}})

    statistics = await repo.get_statistics(
        FROM, TO, camera_id=CAMERA_A, object_type="human", weekday=2, hour=10
    )

    query, args = pool.calls[0]
    assert query == _STATISTICS
    # Read from the previous period's first day; then the period, the
    # filters and the camera labels.
    assert args == (
        date(2026, 11, 15),
        FROM,
        TO,
        CAMERA_A,
        None,
        None,
        "human",
        2,
        10,
        json.dumps({str(CAMERA_A): {"name": "Entrance"}}),
        False,
    )
    assert statistics.what_if is None
    # Without an event type nothing more is asked.
    assert len(pool.calls) == 1


@pytest.mark.anyio
async def test_u3_35_22_repository_adds_what_if_for_a_measurable_type():
    pool = StatisticsPool(event_type={"code": "loitering", "unit": "seconds"})
    repo = PostgresRepo(pool)

    statistics = await repo.get_statistics(FROM, TO, event_type_id=1)

    assert statistics.what_if.unit == "seconds"
    assert statistics.what_if.measured == 4
    query, args = pool.calls[-1]
    assert query == _STATISTICS_WHAT_IF
    # The previous period is not read, and no threshold is tried.
    assert args[:3] == (FROM, FROM, TO)
    assert args[5] == 1
    assert args[-2:] == (None, False)


@pytest.mark.anyio
@pytest.mark.parametrize(
    "event_type", [None, {"code": "left_behind", "unit": None}]
)
async def test_u3_35_22_no_what_if_for_other_event_types(event_type):
    pool = StatisticsPool(event_type=event_type)
    repo = PostgresRepo(pool)

    statistics = await repo.get_statistics(FROM, TO, event_type_id=2)

    assert statistics.what_if is None
    assert (
        await repo.get_statistics_what_if(FROM, TO, 10.0, event_type_id=2)
        is None
    )


@pytest.mark.anyio
async def test_u3_35_22_unit_falls_back_when_the_database_has_none():
    pool = StatisticsPool(event_type={"code": "fast_movement", "unit": None})
    repo = PostgresRepo(pool)

    statistics = await repo.get_statistics(FROM, TO, event_type_id=7)

    assert statistics.what_if.unit == "normalised_image_units_per_s"


@pytest.mark.anyio
async def test_u3_35_23_repository_returns_the_tried_thresholds_count():
    pool = StatisticsPool(
        event_type={"code": "loitering", "unit": "seconds"},
        what_if=[what_if_row(0, 1, would_flag=3)],
    )
    repo = PostgresRepo(pool)

    result = await repo.get_statistics_what_if(
        FROM, TO, 120.0, camera_id=CAMERA_A, event_type_id=1, hour=10
    )

    assert result == WhatIfResult(
        threshold=120.0,
        unit="seconds",
        measured=4,
        unmeasured=1,
        flagged=2,
        would_flag=3,
    )
    _, args = pool.calls[-1]
    assert args == (
        FROM,
        FROM,
        TO,
        CAMERA_A,
        None,
        1,
        None,
        None,
        10,
        120.0,
        False,
    )


# --------------------------------------------------------------------
# The endpoints
# --------------------------------------------------------------------


class FakeStatisticsRepo:
    def __init__(self, what_if=None, error=None):
        self.what_if = what_if
        self.error = error
        self.filters = None
        self.threshold = None

    async def get_statistics(self, **filters):
        self.filters = filters
        if self.error:
            raise self.error
        return build_statistics(filters["from_date"], filters["to_date"], [])

    async def get_statistics_what_if(self, threshold, **filters):
        self.filters = filters
        self.threshold = threshold
        if self.error:
            raise self.error
        return self.what_if


client = TestClient(main.app)
PERIOD = "from=2026-11-17&to=2026-11-23"


def test_u3_35_01_endpoint_returns_every_part(monkeypatch):
    repo = FakeStatisticsRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(f"/statistics?{PERIOD}")

    assert response.status_code == 200
    body = response.json()
    assert set(body) == {
        "period",
        "totals",
        "previous_totals",
        "trend",
        "heatmap",
        "cameras",
        "zones",
        "object_types",
        "event_types",
        "what_if",
    }
    assert body["period"]["from"] == "2026-11-17"
    assert body["period"]["previous_to"] == "2026-11-16"
    assert len(body["trend"]) == 7
    assert body["what_if"] is None
    assert repo.filters == {
        "from_date": date(2026, 11, 17),
        "to_date": date(2026, 11, 23),
        "camera_id": None,
        "zone_id": None,
        "event_type_id": None,
        "object_type": None,
        "weekday": None,
        "hour": None,
        "outside_zones": False,
    }


def test_u3_35_05_endpoint_passes_every_filter(monkeypatch):
    repo = FakeStatisticsRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(
        f"/statistics?{PERIOD}&camera_id={CAMERA_A}&zone_id={ZONE}"
        "&event_type_id=1&object_type=unknown&weekday=7&hour=0"
    )

    assert response.status_code == 200
    assert repo.filters["camera_id"] == CAMERA_A
    assert repo.filters["zone_id"] == ZONE
    assert repo.filters["event_type_id"] == 1
    assert repo.filters["object_type"] == "unknown"
    assert (repo.filters["weekday"], repo.filters["hour"]) == (7, 0)
    assert repo.filters["outside_zones"] is False


@pytest.mark.parametrize("path", ["/statistics", "/statistics/what-if"])
def test_no_zone_can_be_chosen_as_a_filter(monkeypatch, path):
    # "No zone" filters on the events outside every zone.
    repo = FakeStatisticsRepo(
        what_if=WhatIfResult(
            threshold=5.0,
            unit="seconds",
            measured=0,
            unmeasured=0,
            flagged=0,
            would_flag=0,
        )
    )
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(
        f"{path}?{PERIOD}&outside_zones=true&event_type_id=1&threshold=5"
    )

    assert response.status_code == 200
    assert repo.filters["outside_zones"] is True
    assert repo.filters["zone_id"] is None


@pytest.mark.parametrize("path", ["/statistics", "/statistics/what-if"])
def test_a_zone_and_no_zone_together_is_422(monkeypatch, path):
    repo = FakeStatisticsRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(
        f"{path}?{PERIOD}&zone_id={ZONE}&outside_zones=true"
        "&event_type_id=1&threshold=5"
    )

    assert response.status_code == 422
    assert response.json() == {
        "detail": "choose either a zone or outside_zones, not both"
    }
    assert repo.filters is None


@pytest.mark.parametrize(
    "query",
    [
        "from=2026-11-18&to=2026-11-17",  # from after to
        "from=2026-08-25&to=2026-11-23",  # 91 days
        "to=2026-11-23",  # no from
        "from=2026-11-17",  # no to
        "from=17-11-2026&to=2026-11-23",
        f"{PERIOD}&weekday=0",
        f"{PERIOD}&weekday=8",
        f"{PERIOD}&hour=24",
        f"{PERIOD}&hour=-1",
        f"{PERIOD}&camera_id=not-a-uuid",
        f"{PERIOD}&event_type_id=one",
        # Does not fit the database's smallint.
        f"{PERIOD}&event_type_id=99999",
        f"{PERIOD}&event_type_id=-1",
    ],
)
def test_u3_35_06_invalid_period_or_filter_is_422(monkeypatch, query):
    repo = FakeStatisticsRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(f"/statistics?{query}")

    assert response.status_code == 422
    assert repo.filters is None


def test_u3_35_06_a_period_of_90_days_is_accepted(monkeypatch):
    monkeypatch.setattr(main, "pg_repo", FakeStatisticsRepo())

    response = client.get("/statistics?from=2026-08-26&to=2026-11-23")

    assert response.status_code == 200
    assert len(response.json()["trend"]) == 90


@pytest.mark.parametrize("path", ["/statistics", "/statistics/what-if"])
def test_u3_35_06_database_failure_is_503(monkeypatch, path):
    repo = FakeStatisticsRepo(error=RuntimeError("database down"))
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(f"{path}?{PERIOD}&event_type_id=1&threshold=5")

    assert response.status_code == 503
    assert response.json() == {"detail": "Could not load statistics"}


@pytest.mark.parametrize("path", ["/statistics", "/statistics/what-if"])
def test_u3_35_06_missing_repository_is_503(monkeypatch, path):
    monkeypatch.setattr(main, "pg_repo", None)

    response = client.get(f"{path}?{PERIOD}&event_type_id=1&threshold=5")

    assert response.status_code == 503


def test_u3_35_23_what_if_endpoint_returns_the_count(monkeypatch):
    result = WhatIfResult(
        threshold=120.0,
        unit="seconds",
        measured=1204,
        unmeasured=3,
        flagged=58,
        would_flag=97,
    )
    repo = FakeStatisticsRepo(what_if=result)
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(
        f"/statistics/what-if?{PERIOD}&event_type_id=1&threshold=120"
        f"&camera_id={CAMERA_A}"
    )

    assert response.status_code == 200
    assert response.json() == {
        "threshold": 120.0,
        "unit": "seconds",
        "measured": 1204,
        "unmeasured": 3,
        "flagged": 58,
        "would_flag": 97,
    }
    assert repo.threshold == 120.0
    assert repo.filters["event_type_id"] == 1
    assert repo.filters["camera_id"] == CAMERA_A


@pytest.mark.parametrize(
    "query",
    [
        f"{PERIOD}&threshold=120",  # no event type
        f"{PERIOD}&event_type_id=1",  # no threshold
        f"{PERIOD}&event_type_id=1&threshold=0",
        f"{PERIOD}&event_type_id=1&threshold=-5",
        f"{PERIOD}&event_type_id=1&threshold=inf",
        f"{PERIOD}&event_type_id=1&threshold=nan",
        f"{PERIOD}&event_type_id=1&threshold=many",
        "from=2026-11-18&to=2026-11-17&event_type_id=1&threshold=5",
    ],
)
def test_u3_35_23_what_if_without_type_or_valid_threshold_is_422(
    monkeypatch, query
):
    repo = FakeStatisticsRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(f"/statistics/what-if?{query}")

    assert response.status_code == 422
    assert repo.threshold is None


def test_u3_35_23_what_if_for_a_type_without_threshold_is_422(monkeypatch):
    # The repository answers None when the type is not measurable.
    monkeypatch.setattr(main, "pg_repo", FakeStatisticsRepo(what_if=None))

    response = client.get(
        f"/statistics/what-if?{PERIOD}&event_type_id=2&threshold=5"
    )

    assert response.status_code == 422
    assert "no threshold" in response.json()["detail"]


# --------------------------------------------------------------------
# The SQL itself
# --------------------------------------------------------------------


class ConnectionPool:
    """Lets the repository use one connection and its temp tables."""

    def __init__(self, connection):
        self.connection = connection

    async def fetch(self, query, *args):
        return await self.connection.fetch(query, *args)

    async def fetchrow(self, query, *args):
        return await self.connection.fetchrow(query, *args)


_TEMP_TABLES = """
    CREATE TEMP TABLE cameras (camera_id uuid, name text, location text);
    CREATE TEMP TABLE zones (zone_id uuid, camera_id uuid, name text);
    CREATE TEMP TABLE zone_versions (zone_version_id uuid, zone_id uuid);
    CREATE TEMP TABLE event_types (
        event_type_id smallint, code text, display_name text,
        default_severity text
    );
    CREATE TEMP TABLE event_type_metrics (
        event_type_id smallint, metric_name text, unit text
    );
    CREATE TEMP TABLE events (
        event_id uuid, event_type_id smallint, camera_id uuid,
        start_time timestamptz, end_time timestamptz,
        attributes jsonb, is_anomaly boolean, zone_version_id uuid
    );
    CREATE TEMP TABLE tracks (
        track_id uuid, source_track_id text, object_type text,
        start_time timestamptz
    );
    CREATE TEMP TABLE event_tracks (event_id uuid, track_id uuid, role text);
    CREATE TEMP TABLE event_metrics (
        event_id uuid, metric_name text, value double precision
    );
    CREATE TEMP TABLE anomalies (
        anomaly_id uuid, event_id uuid, score double precision,
        observed_value double precision, threshold_value double precision,
        score_method text, severity text
    );
    CREATE TEMP TABLE saved_anomalies (anomaly_id uuid);
    CREATE TEMP TABLE anomaly_comments (anomaly_id uuid);
    INSERT INTO event_types VALUES
        (1, 'loitering', 'Loitering'),
        (2, 'left_behind', 'Object left behind'),
        (7, 'fast_movement', 'Fast movement'),
        (21, 'unusual_sound_level', 'Unusual sound level');
    INSERT INTO event_type_metrics VALUES
        (1, 'stationary_duration', 'seconds'),
        (1, 'zone_dwell_duration', 'seconds');
"""


def utc(text):
    return datetime.fromisoformat(text).replace(tzinfo=timezone.utc)


@pytest.mark.anyio
async def test_u3_35_statistics_sql_counts_as_the_story_defines():
    """Run the real SQL with TEST_POSTGRES_DSN using temporary tables.

    The period is Tue 17 and Wed 18 Nov 2026; Stockholm is UTC+1.
    """
    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )

    connection = await asyncpg.connect(dsn)
    numbers = iter(range(1, 1000))

    async def event(
        when,
        event_type=1,
        camera=CAMERA_A,
        zone_version=None,
        scores=None,
        object_type=None,
        attributes=None,
        metric=None,
        observed=None,
        threshold=None,
        saved=False,
        comment=False,
        anomaly=None,
    ):
        """One event at a UTC time; scores make it an anomaly."""
        event_id = UUID(int=next(numbers))
        is_anomaly = bool(scores) if anomaly is None else anomaly
        await connection.execute(
            "INSERT INTO events "
            "VALUES ($1, $2, $3, $4, $4, $5::jsonb, $6, $7)",
            event_id,
            event_type,
            camera,
            utc(when),
            json.dumps(attributes or {}),
            is_anomaly,
            zone_version,
        )
        if object_type is not None:
            track = UUID(int=next(numbers))
            await connection.execute(
                "INSERT INTO tracks VALUES ($1, 't', $2, $3)",
                track,
                object_type,
                utc(when),
            )
            await connection.execute(
                "INSERT INTO event_tracks VALUES ($1, $2, 'subject')",
                event_id,
                track,
            )
        if metric:
            await connection.execute(
                "INSERT INTO event_metrics VALUES ($1, $2, $3)",
                event_id,
                *metric,
            )
        for score in scores or []:
            anomaly_id = UUID(int=next(numbers))
            await connection.execute(
                "INSERT INTO anomalies VALUES ($1, $2, $3, $4, $5)",
                anomaly_id,
                event_id,
                score,
                observed,
                threshold,
            )
            if saved:
                await connection.execute(
                    "INSERT INTO saved_anomalies VALUES ($1)", anomaly_id
                )
            if comment:
                await connection.execute(
                    "INSERT INTO anomaly_comments VALUES ($1)", anomaly_id
                )

    try:
        # Temporary tables hide the real ones of the same name.
        await connection.execute(_TEMP_TABLES)
        await connection.execute(
            "INSERT INTO cameras VALUES ($1, 'Entrance', 'Hall'), "
            "($2, 'Yard', 'Outside')",
            CAMERA_A,
            CAMERA_B,
        )
        first_version, redrawn = UUID(int=9001), UUID(int=9002)
        await connection.execute(
            "INSERT INTO zones VALUES ($1, $2, 'Doorway')", ZONE, CAMERA_A
        )
        await connection.execute(
            "INSERT INTO zone_versions VALUES ($1, $3), ($2, $3)",
            first_version,
            redrawn,
            ZONE,
        )

        # Tuesday 10:00, a saved high anomaly in the zone.
        await event(
            "2026-11-17T09:00:00",
            zone_version=first_version,
            scores=[1.0],
            object_type="human",
            observed=200.0,
            threshold=100.0,
            saved=True,
        )
        # Tuesday 10:30, normal, in the redrawn version of that zone.
        await event(
            "2026-11-17T09:30:00",
            zone_version=redrawn,
            object_type="human",
            attributes={"observed_duration": 50.0},
        )
        # Tuesday 10:15, normal, exactly at the threshold of 100; its
        # track has no object type.
        await event(
            "2026-11-17T09:15:00",
            object_type="",
            attributes={"zone_dwell_seconds": 100},
        )
        # Tuesday 00:30 in Stockholm, Monday evening in UTC: in the
        # period. Two anomaly rows make one low anomaly.
        await event(
            "2026-11-16T23:30:00",
            event_type=7,
            scores=[0.6, 0.7],
            object_type="car",
            observed=0.9,
            threshold=0.5,
        )
        # Wednesday 23:30, a commented medium anomaly on the other
        # camera.
        await event(
            "2026-11-18T22:30:00",
            camera=CAMERA_B,
            scores=[0.8],
            observed=120.0,
            threshold=100.0,
            comment=True,
        )
        # Wednesday 08:00, normal, without a stored value.
        await event("2026-11-18T07:00:00", attributes={"note": "x"})
        # Wednesday 09:00, flagged when it happened, with no anomaly
        # row.
        await event("2026-11-18T08:00:00", event_type=2, anomaly=True)
        # Thursday 00:30 Stockholm: after the period.
        await event("2026-11-18T23:30:00", scores=[1.0], observed=999.0)
        # Monday 12:00: the previous period's second day.
        await event("2026-11-16T11:00:00", scores=[1.0], observed=300.0)

        repo = PostgresRepo(
            ConnectionPool(connection),
            {str(CAMERA_B): {"name": "Back yard"}},
        )

        statistics = await repo.get_statistics(FROM, TO)

        assert statistics.totals.model_dump() == counts(7, 4, 1, 1, 2, 2)
        assert statistics.previous_totals.model_dump() == counts(
            1, 1, 1, 0, 0, 0
        )
        assert [
            (
                bucket.bucket,
                bucket.events,
                bucket.anomalies,
                bucket.high,
                bucket.medium,
                bucket.low,
                bucket.previous_events,
                bucket.previous_anomalies,
            )
            for bucket in statistics.trend
        ] == [
            ("2026-11-17", 4, 2, 1, 0, 1, 0, 0),
            ("2026-11-18", 3, 2, 0, 1, 1, 1, 1),
        ]
        cells = {
            (cell.weekday, cell.hour): (cell.events, cell.anomalies)
            for cell in statistics.heatmap
            if cell.events
        }
        assert cells == {
            (2, 0): (1, 1),
            (2, 10): (3, 1),
            (3, 8): (1, 0),
            (3, 9): (1, 1),
            (3, 23): (1, 1),
        }
        # The dashboard's own camera name comes before the table's.
        assert [
            (camera.name, camera.events, camera.anomalies)
            for camera in statistics.cameras
        ] == [("Entrance", 6, 3), ("Back yard", 1, 1)]
        # Both versions of the zone count as the zone.
        assert [
            (zone.name, zone.camera_name, zone.events, zone.anomalies)
            for zone in statistics.zones
        ] == [(None, None, 5, 3), ("Doorway", "Entrance", 2, 1)]
        assert [
            (entry.object_type, entry.events, entry.anomalies)
            for entry in statistics.object_types
        ] == [("unknown", 4, 2), ("human", 2, 1), ("car", 1, 1)]
        assert [
            (
                entry.name,
                entry.events,
                entry.anomalies,
                entry.high,
                entry.medium,
                entry.low,
                entry.followed_up,
                entry.measurable,
            )
            for entry in statistics.event_types
        ] == [
            ("Loitering", 5, 2, 1, 1, 0, 2, True),
            ("Fast movement", 1, 1, 0, 0, 1, 0, True),
            ("Object left behind", 1, 1, 0, 0, 1, 0, False),
        ]
        assert statistics.what_if is None

        # A filter narrows the totals; each part keeps its alternatives.
        by_camera = await repo.get_statistics(FROM, TO, camera_id=CAMERA_A)
        assert by_camera.totals.events == 6
        assert len(by_camera.cameras) == 2
        assert [zone.events for zone in by_camera.zones] == [4, 2]

        by_zone = await repo.get_statistics(FROM, TO, zone_id=ZONE)
        assert by_zone.totals.model_dump() == counts(2, 1, 1, 0, 0, 1)
        assert len(by_zone.zones) == 2
        assert [camera.name for camera in by_zone.cameras] == ["Entrance"]

        by_time = await repo.get_statistics(FROM, TO, weekday=2, hour=10)
        assert by_time.totals.events == 3
        assert sum(cell.events for cell in by_time.heatmap) == 7
        assert [bucket.events for bucket in by_time.trend] == [3, 0]

        # "No zone": only the events outside every zone; the
        # zones part keeps its alternatives.
        no_zone = await repo.get_statistics(FROM, TO, outside_zones=True)
        assert no_zone.totals.model_dump() == counts(5, 3, 0, 1, 2, 1)
        assert len(no_zone.zones) == 2
        assert (
            await repo.get_statistics_what_if(
                FROM, TO, 49.0, event_type_id=1, outside_zones=True
            )
        ).would_flag == 2

        by_object = await repo.get_statistics(FROM, TO, object_type="unknown")
        assert by_object.totals.events == 4
        assert len(by_object.object_types) == 3
        assert [entry.name for entry in by_object.event_types] == [
            "Loitering",
            "Object left behind",
        ]

        # One day is shown by hour, against the day before.
        one_day = await repo.get_statistics(TO, TO)
        assert one_day.period.bucket == "hour"
        assert [
            (bucket.bucket, bucket.events)
            for bucket in one_day.trend
            if bucket.events
        ] == [("08", 1), ("09", 1), ("23", 1)]
        assert one_day.trend[10].previous_events == 3
        assert one_day.previous_totals.events == 4

        # What-if for loitering: values 200 (the anomaly's own), 50, 100
        # and 120; one event has none.
        loitering = await repo.get_statistics(FROM, TO, event_type_id=1)
        what_if = loitering.what_if
        assert loitering.totals.events == 5
        assert len(loitering.event_types) == 3
        assert (what_if.unit, what_if.measured, what_if.unmeasured) == (
            "seconds",
            4,
            1,
        )
        assert (what_if.flagged, what_if.min, what_if.max) == (2, 50.0, 200.0)
        assert what_if.typical_threshold == 100.0
        assert {
            number: bin.events
            for number, bin in enumerate(what_if.distribution)
            if bin.events
        } == {0: 1, 13: 1, 18: 1, 39: 1}

        async def would_flag(threshold, **filters):
            result = await repo.get_statistics_what_if(
                FROM, TO, threshold, event_type_id=1, **filters
            )
            return result.would_flag

        # Equal to the threshold is not flagged.
        assert await would_flag(100.0) == 2
        assert await would_flag(99.9) == 3
        assert await would_flag(50.0) == 3
        assert await would_flag(49.0) == 4
        assert await would_flag(200.0) == 0
        assert await would_flag(49.0, camera_id=CAMERA_A) == 3
        assert await would_flag(49.0, zone_id=ZONE) == 2

        fast = await repo.get_statistics(FROM, TO, event_type_id=7)
        assert fast.what_if.unit == "normalised_image_units_per_s"
        assert (fast.what_if.measured, fast.what_if.min) == (1, 0.9)
        assert len(fast.what_if.distribution) == 1

        left_behind = await repo.get_statistics(FROM, TO, event_type_id=2)
        assert left_behind.what_if is None
        assert (
            await repo.get_statistics_what_if(FROM, TO, 5.0, event_type_id=2)
            is None
        )
        assert loitering.what_if.note and fast.what_if.note is None

        # A day that is not over is compared with the day before up to
        # the same time of day: of yesterday's first and last second,
        # only the first has been reached today. The trend keeps both.
        stockholm = ZoneInfo("Europe/Stockholm")
        today = datetime.now(stockholm).date()
        yesterday = today - timedelta(days=1)
        for moment in (time(0, 0, 1), time(23, 59, 58)):
            local = datetime.combine(yesterday, moment, stockholm)
            await event(
                local.astimezone(timezone.utc).replace(tzinfo=None).isoformat()
            )
        ongoing = await repo.get_statistics(today, today)
        assert ongoing.period.in_progress is True
        assert ongoing.previous_totals.events == 1
        assert sum(bucket.previous_events for bucket in ongoing.trend) == 2
        assert statistics.period.in_progress is False

        # A sound alarm has no object: it counts as a sound, not as an
        # unknown object. Wednesday 11:00, on the other camera.
        await event(
            "2026-11-18T10:00:00",
            event_type=21,
            camera=CAMERA_B,
            scores=[1.0],
        )
        with_sound = await repo.get_statistics(FROM, TO)
        assert [
            (entry.object_type, entry.events, entry.anomalies)
            for entry in with_sound.object_types
        ] == [
            ("unknown", 4, 2),
            ("human", 2, 1),
            ("car", 1, 1),
            ("sound", 1, 1),
        ]
        by_sound = await repo.get_statistics(FROM, TO, object_type="sound")
        assert by_sound.totals.model_dump() == counts(1, 1, 1, 0, 0, 0)
        assert [entry.name for entry in by_sound.event_types] == [
            "Unusual sound level"
        ]
        unknown = await repo.get_statistics(FROM, TO, object_type="unknown")
        assert unknown.totals.events == 4
    finally:
        await connection.close()


@pytest.mark.anyio
async def test_statistics_count_boolean_events_by_their_severity():
    """A boolean event (score 1, rule_trigger) counts with its
    event type's default severity, low without one, or with the severity
    a user's Flag rule gave it; a baseline anomaly with score 1 is still
    high. Real SQL with TEST_POSTGRES_DSN on temporary tables."""
    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )

    connection = await asyncpg.connect(dsn)
    try:
        await connection.execute(_TEMP_TABLES)
        await connection.execute(
            "UPDATE event_types SET default_severity = 'medium'"
            " WHERE event_type_id = 2"
        )
        cases = [
            # (event type, score method, stored severity)
            (1, "percentile", None),  # high from its score
            (2, "rule_trigger", None),  # medium, its type's default
            (21, "rule_trigger", None),  # low: no default
            (2, "rule_trigger", "high"),  # high from a Flag rule
        ]
        for number, (event_type, method, severity) in enumerate(cases):
            event_id = UUID(int=100 + number)
            await connection.execute(
                "INSERT INTO events VALUES"
                " ($1, $2, $3, $4, $4, '{}'::jsonb, true, NULL)",
                event_id,
                event_type,
                CAMERA_A,
                utc("2026-11-17T09:00:00"),
            )
            await connection.execute(
                "INSERT INTO anomalies VALUES"
                " ($1, $2, 1.0, 1.0, NULL, $3, $4)",
                UUID(int=200 + number),
                event_id,
                method,
                severity,
            )

        statistics = await PostgresRepo(
            ConnectionPool(connection)
        ).get_statistics(FROM, TO)

        assert statistics.totals.model_dump() == counts(4, 4, 2, 1, 1, 0)
    finally:
        await connection.close()


@pytest.mark.anyio
@pytest.mark.parametrize("low_first", [True, False])
async def test_statistics_count_an_event_with_its_most_severe_anomaly(
    low_first,
):
    """A boolean event with two anomaly rows of the same score but
    different severity, as after a rule-version rewrite under a changed
    Flag rule, counts as its most severe one, whichever row's anomaly_id
    sorts first. Real SQL with TEST_POSTGRES_DSN on temporary tables."""
    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip(
            "Set TEST_POSTGRES_DSN to run PostgreSQL integration coverage"
        )

    connection = await asyncpg.connect(dsn)
    try:
        await connection.execute(_TEMP_TABLES)
        event_id = UUID(int=100)
        await connection.execute(
            "INSERT INTO events VALUES"
            " ($1, 2, $2, $3, $3, '{}'::jsonb, true, NULL)",
            event_id,
            CAMERA_A,
            utc("2026-11-17T09:00:00"),
        )
        low, high = (200, 201) if low_first else (201, 200)
        for anomaly_id, severity in ((low, "low"), (high, "high")):
            await connection.execute(
                "INSERT INTO anomalies VALUES"
                " ($1, $2, 1.0, 1.0, NULL, 'rule_trigger', $3)",
                UUID(int=anomaly_id),
                event_id,
                severity,
            )

        statistics = await PostgresRepo(
            ConnectionPool(connection)
        ).get_statistics(FROM, TO)

        assert statistics.totals.model_dump() == counts(1, 1, 1, 0, 0, 0)
    finally:
        await connection.close()


def test_statistics_model_is_the_endpoints_response():
    assert main.app.openapi()["paths"]["/statistics"]["get"]["responses"][
        "200"
    ]["content"]["application/json"]["schema"]["$ref"].endswith(
        Statistics.__name__
    )
