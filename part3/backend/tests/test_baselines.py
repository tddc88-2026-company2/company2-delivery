"""Tests for the Baselines list and its filters (T3-25).

The selector and its SQL are checked without a database; the last test
runs the queries against PostgreSQL when TEST_POSTGRES_DSN is set.
"""

import os
import re
from uuid import UUID

import pytest
from fastapi.testclient import TestClient
from pydantic import ValidationError

import main
from domain.baseline_selector import BaselineSelector, baseline_conditions
from repositories.postgres_repo import (
    _BASELINE_FILTER_OPTIONS,
    _CAMERA_OPTIONS,
    _SETTABLE_EVENT_TYPES,
    _ZONE_OPTIONS,
    FIXED_OBJECT_TYPES,
    KNOWN_OBJECT_TYPES,
    PostgresRepo,
)
from tests.test_main import FakePostgresRepo, make_baseline
from tests.test_postgres_repo import FakePool

CAMERA_ID = UUID("00000000-0000-0000-0000-0000000000c1")
OTHER_CAMERA_ID = UUID("00000000-0000-0000-0000-0000000000c2")
ZONE_ID = UUID("00000000-0000-0000-0000-0000000000a1")
OTHER_ZONE_ID = UUID("00000000-0000-0000-0000-0000000000a2")

client = TestClient(main.app)


def conditions(**fields):
    """The SQL and parameters of a selector with these fields."""
    args = []
    sql = baseline_conditions(BaselineSelector(**fields), args)
    return sql, args


# --------------------------------------------------------------------
# The selector
# --------------------------------------------------------------------


def test_u3_25_01_only_active_baselines():
    sql, args = conditions()

    assert sql == "b.valid_to IS NULL"
    assert args == []


def test_u3_25_02_every_filter_becomes_a_condition():
    sql, args = conditions(
        camera_id=CAMERA_ID,
        zone_id=ZONE_ID,
        weekdays=[5, 1],
        slot_from=20,
        slot_to=25,
        event_type_id=1,
        object_type="human",
    )

    assert "b.camera_id = $1" in sql
    assert "WHERE zv.zone_id = $2" in sql
    assert "b.weekday = ANY($3::smallint[])" in sql
    assert "b.time_slot BETWEEN $4 AND $5" in sql
    assert "b.event_type_id = $6" in sql
    assert "b.object_type = $7" in sql
    assert args == [
        CAMERA_ID,
        ZONE_ID,
        [1, 5],
        20,
        25,
        1,
        "human",
    ]


def test_u3_25_03_filters_combine_with_and():
    sql, _ = conditions(camera_id=CAMERA_ID, event_type_id=7)

    assert " OR " not in sql
    assert sql.count("\n      AND ") == 2


def test_u3_25_02_outside_zones_means_no_zone():
    sql, args = conditions(outside_zones=True)

    assert "b.zone_version_id IS NULL" in sql
    assert args == []


def test_u3_25_02_a_zone_matches_every_version_of_it():
    # A redrawn zone keeps its id; each version trains baselines.
    sql, _ = conditions(zone_id=ZONE_ID)

    assert "b.zone_version_id IN (SELECT zv.zone_version_id" in sql


def test_u3_25_05_no_filters_match_every_active_baseline():
    selector = BaselineSelector()

    assert selector.is_empty()
    assert "AND" not in conditions()[0]


@pytest.mark.parametrize("weekdays", [[], [1, 2, 3, 4, 5, 6, 7]])
def test_u3_25_02_no_weekday_or_all_seven_is_every_day(weekdays):
    assert BaselineSelector(weekdays=weekdays).weekdays is None


def test_u3_25_02_the_whole_day_is_no_time_filter():
    selector = BaselineSelector(slot_from=0, slot_to=47)

    assert selector.slot_from is None and selector.slot_to is None
    assert selector.is_empty()


def test_u3_25_02_weekdays_are_sorted_once():
    assert BaselineSelector(weekdays=[3, 1, 3]).weekdays == [1, 3]


@pytest.mark.parametrize(
    "fields",
    [
        {"weekdays": [0]},
        {"weekdays": [8]},
        {"slot_from": 3},
        {"slot_to": 3},
        {"slot_from": 10, "slot_to": 9},
        {"slot_from": -1, "slot_to": 2},
        {"slot_from": 0, "slot_to": 48},
        {"zone_id": ZONE_ID, "outside_zones": True},
        {"event_type_id": 0},
        {"event_type_id": 32768},
        {"object_type": ""},
    ],
)
def test_u3_25_02_invalid_selector_is_refused(fields):
    with pytest.raises(ValidationError):
        BaselineSelector(**fields)


# --------------------------------------------------------------------
# GET /baselines, /baselines/count and /baselines/filter-options
# --------------------------------------------------------------------


def test_u3_25_03_list_passes_every_filter(monkeypatch):
    repo = FakePostgresRepo(baselines=[make_baseline()])
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(
        "/baselines",
        params={
            "camera_id": str(CAMERA_ID),
            "zone_id": str(ZONE_ID),
            "weekdays": "1,2,3,4,5",
            "slot_from": 20,
            "slot_to": 25,
            "event_type_id": 1,
            "object_type": "human",
            "limit": 25,
            "offset": 50,
        },
    )

    assert response.status_code == 200
    assert len(response.json()) == 1
    assert repo.selector == BaselineSelector(
        camera_id=CAMERA_ID,
        zone_id=ZONE_ID,
        weekdays=[1, 2, 3, 4, 5],
        slot_from=20,
        slot_to=25,
        event_type_id=1,
        object_type="human",
    )
    assert (repo.limit, repo.offset) == (25, 50)


def test_u3_25_05_list_without_filters_selects_everything(monkeypatch):
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get("/baselines")

    assert response.status_code == 200
    assert repo.selector.is_empty()
    assert (repo.limit, repo.offset) == (50, 0)


def test_u3_25_02_list_outside_zones(monkeypatch):
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    client.get("/baselines", params={"outside_zones": "true"})

    assert repo.selector.outside_zones is True


@pytest.mark.parametrize(
    "params",
    [
        {"weekdays": "mon"},
        {"weekdays": "1,,2"},
        {"weekdays": "8"},
        {"slot_from": 4},
        {"slot_from": 9, "slot_to": 4},
        {"zone_id": str(ZONE_ID), "outside_zones": "true"},
        {"camera_id": "not-a-uuid"},
    ],
)
@pytest.mark.parametrize("path", ["/baselines", "/baselines/count"])
def test_u3_25_02_invalid_filters_are_http_422(monkeypatch, path, params):
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(path, params=params)

    assert response.status_code == 422
    assert repo.limit is None and not repo.counted


# A selector's event type is 1 to 32767; the options take 0 to 32767
# like the other filters. A smallint holds at most 32767.
@pytest.mark.parametrize(
    "path, event_type_id",
    [
        (path, event_type_id)
        for path in ["/baselines", "/baselines/count", "/baselines/summary"]
        for event_type_id in [-1, 0, 32768, 40000]
    ]
    + [("/baselines/filter-options", value) for value in [-1, 32768, 40000]],
)
def test_an_event_type_id_that_is_no_event_type_is_http_422(
    monkeypatch, path, event_type_id
):
    # Arrange
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    # Act
    response = client.get(path, params={"event_type_id": event_type_id})

    # Assert
    assert response.status_code == 422
    assert repo.limit is None and not repo.counted and repo.filters == {}


@pytest.mark.parametrize("path", ["/baselines", "/baselines/count"])
def test_the_largest_event_type_id_reaches_the_selector(monkeypatch, path):
    # Arrange
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    # Act
    response = client.get(path, params={"event_type_id": 32767})

    # Assert
    assert response.status_code == 200
    assert repo.selector.event_type_id == 32767


def test_u3_25_02_refusal_explains_the_selector():
    response = client.get("/baselines", params={"slot_from": 9, "slot_to": 4})

    assert response.json() == {"detail": "slot_from must not be after slot_to"}


def test_u3_25_03_count_uses_the_same_filters(monkeypatch):
    repo = FakePostgresRepo()
    repo.total = 48
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(
        "/baselines/count", params={"event_type_id": 6, "weekdays": "5"}
    )

    assert response.json() == {"total": 48}
    assert repo.selector == BaselineSelector(event_type_id=6, weekdays=[5])


def test_u3_25_02_filter_options_pass_the_narrowing(monkeypatch):
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(
        "/baselines/filter-options",
        params={"camera_id": str(CAMERA_ID), "event_type_id": 7},
    )

    assert response.status_code == 200
    assert repo.filters == {
        "camera_id": CAMERA_ID,
        "zone_id": None,
        "event_type_id": 7,
        "outside_zones": False,
    }


def test_u3_25_02_filter_options_pass_outside_zones(monkeypatch):
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(
        "/baselines/filter-options", params={"outside_zones": "true"}
    )

    assert response.status_code == 200
    assert repo.filters["outside_zones"] is True


@pytest.mark.parametrize(
    "path, detail",
    [
        ("/baselines/count", "Could not count baselines"),
        (
            "/baselines/filter-options",
            "Could not load baseline filter options",
        ),
    ],
)
def test_baseline_database_error_is_503(monkeypatch, path, detail):
    repo = FakePostgresRepo(error=RuntimeError("connection lost"))
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(path)

    assert response.status_code == 503
    assert response.json() == {"detail": detail}


@pytest.mark.parametrize(
    "path", ["/baselines/count", "/baselines/filter-options"]
)
def test_baseline_endpoints_unavailable_before_repo_ready(monkeypatch, path):
    monkeypatch.setattr(main, "pg_repo", None)

    assert client.get(path).status_code == 503


# --------------------------------------------------------------------
# The repository
# --------------------------------------------------------------------


@pytest.mark.anyio
async def test_u3_25_03_count_runs_the_selector_sql():
    pool = FakePool(rows=[{"total": 12}])
    repo = PostgresRepo(pool)

    total = await repo.count_baselines(BaselineSelector(event_type_id=7))

    assert total == 12
    assert "count(*)" in pool.query
    assert "b.event_type_id = $1" in pool.query
    assert pool.args == (7,)


@pytest.mark.anyio
async def test_u3_25_03_list_numbers_the_page_after_the_filters():
    pool = FakePool()
    repo = PostgresRepo(pool)

    await repo.get_baselines(
        BaselineSelector(camera_id=CAMERA_ID, weekdays=[6, 7]),
        limit=50,
        offset=100,
    )

    assert "b.camera_id = $2" in pool.query
    assert "b.weekday = ANY($3::smallint[])" in pool.query
    assert re.search(r"LIMIT \$4 OFFSET \$5\s*$", pool.query)
    assert pool.args[1:] == (CAMERA_ID, [6, 7], 50, 100)


def option_row(camera_id, zone_id, event_type_id, object_type, **names):
    return {
        "camera_id": camera_id,
        "camera_name": names.get("camera_name", "Entrance camera"),
        "location": names.get("location"),
        "zone_id": zone_id,
        "zone_name": names.get("zone_name", zone_id and "Parking"),
        "event_type_id": event_type_id,
        "event_type": names.get("event_type", f"Type {event_type_id}"),
        "object_type": object_type,
    }


def options_pool(rows, settable=(), cameras=(), zones=()):
    """A pool with these baseline option rows and, for the values a rule
    can be set for without baselines, these rows (T3-31)."""
    pool = FakePool(rows=rows)
    answers = {
        _SETTABLE_EVENT_TYPES: list(settable),
        _CAMERA_OPTIONS: list(cameras),
        _ZONE_OPTIONS: list(zones),
        _BASELINE_FILTER_OPTIONS: list(rows),
    }

    async def fetch_options(query, *args):
        pool.query, pool.args = query, args
        return answers[query]

    pool.fetch = fetch_options
    return pool


OPTION_ROWS = [
    option_row(CAMERA_ID, None, 1, "human"),
    option_row(CAMERA_ID, ZONE_ID, 1, "car"),
    option_row(CAMERA_ID, ZONE_ID, 7, "human"),
    option_row(
        OTHER_CAMERA_ID,
        OTHER_ZONE_ID,
        8,
        "bike",
        camera_name="Loading bay",
        zone_name="Dock",
    ),
]


@pytest.mark.anyio
async def test_u3_25_02_filter_options_list_every_value():
    repo = PostgresRepo(options_pool(OPTION_ROWS))

    options = await repo.get_baseline_filter_options()

    assert [camera["id"] for camera in options["cameras"]] == [
        str(CAMERA_ID),
        str(OTHER_CAMERA_ID),
    ]
    assert [zone["name"] for zone in options["zones"]] == ["Dock", "Parking"]
    assert options["outside_zones"] is True
    assert [t["id"] for t in options["event_types"]] == [1, 7, 8]
    assert options["object_types"] == sorted(KNOWN_OBJECT_TYPES)


@pytest.mark.anyio
async def test_u3_25_02_a_camera_narrows_zones_types_and_objects():
    repo = PostgresRepo(options_pool(OPTION_ROWS))

    options = await repo.get_baseline_filter_options(camera_id=OTHER_CAMERA_ID)

    # Every camera stays offered, so another one can be chosen.
    assert len(options["cameras"]) == 2
    assert [zone["id"] for zone in options["zones"]] == [str(OTHER_ZONE_ID)]
    assert options["outside_zones"] is False
    assert [t["id"] for t in options["event_types"]] == [8]
    assert options["object_types"] == sorted(KNOWN_OBJECT_TYPES)


@pytest.mark.anyio
async def test_u3_25_02_zone_and_event_type_narrow_the_objects():
    repo = PostgresRepo(options_pool(OPTION_ROWS))

    options = await repo.get_baseline_filter_options(
        camera_id=CAMERA_ID, zone_id=ZONE_ID, event_type_id=1
    )

    assert [t["id"] for t in options["event_types"]] == [1, 7]
    assert options["object_types"] == sorted(KNOWN_OBJECT_TYPES)


@pytest.mark.anyio
async def test_u3_25_02_a_selection_no_longer_offered_narrows_nothing():
    repo = PostgresRepo(options_pool(OPTION_ROWS))

    # The zone of the other camera is about to be reset in the page.
    options = await repo.get_baseline_filter_options(
        camera_id=CAMERA_ID, zone_id=OTHER_ZONE_ID
    )

    assert [t["id"] for t in options["event_types"]] == [1, 7]


NEW_CAMERA_ID = UUID("00000000-0000-0000-0000-0000000000c9")
NEW_ZONE_ID = UUID("00000000-0000-0000-0000-0000000000a9")
SETTABLE = [
    {
        "event_type_id": 7,
        "code": "fast_movement",
        "event_type": "Fast movement",
        "is_boolean": False,
        "units": ["normalised_image_units_per_s"],
        "limit_without_baseline": True,
    },
    {
        "event_type_id": 16,
        "code": "unusual_direction",
        "event_type": "Unusual direction",
        "is_boolean": False,
        "units": ["degrees"],
        "limit_without_baseline": False,
    },
    {
        "event_type_id": 18,
        "code": "entered_zone",
        "event_type": "Zone entry",
        "is_boolean": True,
        "units": None,
        "limit_without_baseline": None,
    },
]


def new_camera_pool():
    return options_pool(
        OPTION_ROWS,
        settable=SETTABLE,
        cameras=[
            {
                "camera_id": NEW_CAMERA_ID,
                "camera_name": "New camera",
                "location": "Gate",
            }
        ],
        zones=[
            {
                "zone_id": NEW_ZONE_ID,
                "camera_id": NEW_CAMERA_ID,
                "zone_name": "Car lane",
                "camera_name": "New camera",
            }
        ],
    )


@pytest.mark.anyio
async def test_u3_31_01_a_camera_without_baselines_is_offered():
    options = await PostgresRepo(
        new_camera_pool()
    ).get_baseline_filter_options(camera_id=NEW_CAMERA_ID)

    assert str(NEW_CAMERA_ID) in [c["id"] for c in options["cameras"]]
    assert [z["name"] for z in options["zones"]] == ["Car lane"]
    # The whole image outside its zones can get a rule too.
    assert options["outside_zones"] is True
    types = {t["id"]: t for t in options["event_types"]}
    assert set(types) == {7, 16, 18}
    assert types[7] == {
        "id": 7,
        "name": "Fast movement",
        "is_boolean": False,
        "unit": "normalised_image_units_per_s",
        "limit_without_baseline": True,
    }
    assert types[16]["limit_without_baseline"] is False
    # Without its own default severity in the row, low.
    assert types[18] == {
        "id": 18,
        "name": "Zone entry",
        "is_boolean": True,
        "default_severity": "low",
    }
    # Without baselines, the classes the system tracks are offered.
    assert options["object_types"] == sorted(KNOWN_OBJECT_TYPES)


@pytest.mark.anyio
async def test_u3_31_01_a_new_zone_narrows_to_the_settable_types():
    options = await PostgresRepo(
        new_camera_pool()
    ).get_baseline_filter_options(
        camera_id=NEW_CAMERA_ID, zone_id=NEW_ZONE_ID, event_type_id=18
    )

    assert {t["id"] for t in options["event_types"]} == {7, 16, 18}
    assert options["object_types"] == sorted(KNOWN_OBJECT_TYPES)


SOUND = {
    "event_type_id": 21,
    "code": "unusual_sound_level",
    "event_type": "Unusual sound level",
    "is_boolean": True,
    "units": None,
    "limit_without_baseline": None,
}


def sound_pool():
    # The camera has heard sounds, so Part 2 has a sound baseline for
    # it, without a zone.
    return options_pool(
        [*OPTION_ROWS, option_row(NEW_CAMERA_ID, None, 21, "sound")],
        settable=[*SETTABLE, SOUND],
        cameras=[
            {
                "camera_id": NEW_CAMERA_ID,
                "camera_name": "New camera",
                "location": "Gate",
            }
        ],
        zones=[
            {
                "zone_id": NEW_ZONE_ID,
                "camera_id": NEW_CAMERA_ID,
                "zone_name": "Car lane",
                "camera_name": "New camera",
            }
        ],
    )


@pytest.mark.anyio
@pytest.mark.parametrize(
    "narrowing",
    [{"zone_id": NEW_ZONE_ID}, {"outside_zones": True}],
)
async def test_u3_31_01_a_zone_does_not_offer_a_camera_wide_event_type(
    narrowing,
):
    # Arrange: a sound has no zone, so its rule covers the camera
    repo = PostgresRepo(sound_pool())

    # Act: sound was chosen before the zone
    whole = await repo.get_baseline_filter_options(camera_id=NEW_CAMERA_ID)
    narrowed = await repo.get_baseline_filter_options(
        camera_id=NEW_CAMERA_ID, event_type_id=21, **narrowing
    )

    # Assert: sound is left out, and its baseline narrows nothing
    assert 21 in {t["id"] for t in whole["event_types"]}
    assert {t["id"] for t in narrowed["event_types"]} == {7, 16, 18}
    assert narrowed["object_types"] == sorted(KNOWN_OBJECT_TYPES)


def test_u2_24_01_a_sound_rule_names_the_class_sound():
    # Part 2's booleanObjectType names a sound "sound", so a rule set
    # before the camera has sound baselines must name the same class.
    assert FIXED_OBJECT_TYPES["unusual_sound_level"] == "sound"


@pytest.mark.anyio
async def test_u3_31_01_a_possible_fall_rule_is_offered_only_for_humans():
    # Part 2's booleanObjectType names a possible fall "human",
    # so a rule set before the camera has fall baselines must name the
    # same class, not every known class.
    fall = {
        **SOUND,
        "event_type_id": 22,
        "code": "possible_fall",
        "event_type": "Possible fall",
    }
    pool = options_pool(
        OPTION_ROWS,
        settable=[*SETTABLE, fall],
        cameras=[
            {
                "camera_id": NEW_CAMERA_ID,
                "camera_name": "New camera",
                "location": "Gate",
            }
        ],
    )

    options = await PostgresRepo(pool).get_baseline_filter_options(
        camera_id=NEW_CAMERA_ID, event_type_id=22
    )

    assert 22 in {t["id"] for t in options["event_types"]}
    assert options["object_types"] == ["human"]


@pytest.mark.anyio
async def test_u3_31_01_every_object_type_is_offered_beside_baselines():
    # Only car has a baseline here, but a rule can be set for every
    # class before it first appears (Part 2 writes its baseline then).
    options = await PostgresRepo(
        new_camera_pool()
    ).get_baseline_filter_options(
        camera_id=CAMERA_ID, zone_id=ZONE_ID, event_type_id=1
    )
    assert options["object_types"] == sorted(KNOWN_OBJECT_TYPES)
    # The camera's zones from the zones table join its baselines' zones.
    assert [z["name"] for z in options["zones"]] == ["Parking"]


# --------------------------------------------------------------------
# Against PostgreSQL
# --------------------------------------------------------------------


@pytest.mark.anyio
async def test_u3_25_03_postgres_filters_active_baselines():
    """The selector SQL on real tables, rolled back afterwards."""
    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip("Set TEST_POSTGRES_DSN to run PostgreSQL coverage")

    connection = await asyncpg.connect(dsn)
    transaction = connection.transaction()
    try:
        await transaction.start()
        camera = await connection.fetchval(
            "INSERT INTO cameras (name) VALUES ('Baseline filter test')"
            " RETURNING camera_id"
        )
        await connection.execute(
            "INSERT INTO camera_channels (camera_id, channel_id)"
            " VALUES ($1, '1')",
            camera,
        )
        zone = await connection.fetchval(
            "INSERT INTO zones (camera_id, channel_id, name)"
            " VALUES ($1, '1', 'Parking') RETURNING zone_id",
            camera,
        )
        # Version 1 was redrawn a day ago as version 2.
        versions = [
            await connection.fetchval(
                "INSERT INTO zone_versions (zone_id, version_number, polygon,"
                " origin, valid_from, valid_to)"
                ' VALUES ($1, $2, \'[{"x":0,"y":0},{"x":1,"y":0},'
                '{"x":1,"y":1}]\', \'manual\','
                " now() - make_interval(days => 3 - $2),"
                " CASE WHEN $2 = 1 THEN now() - interval '1 day' END)"
                " RETURNING zone_version_id",
                zone,
                number,
            )
            for number in (1, 2)
        ]

        async def baseline(**fields):
            row = {
                "zone_version_id": None,
                "object_type": "human",
                "event_type_id": 1,
                "weekday": 1,
                "time_slot": 20,
                "calculation_version": "v1",
                "valid_to": None,
                **fields,
            }
            await connection.execute(
                "INSERT INTO baselines (camera_id, channel_id,"
                " zone_version_id, object_type, event_type_id, metric_name,"
                " unit, weekday, time_slot, training_start, training_end,"
                " sample_count, statistics, calculation_version, valid_from,"
                " valid_to)"
                " VALUES ($1, '1', $2, $3, $4, 'm', 's', $5, $6,"
                " now() - interval '30 days', now(), 10, '{\"p95\": 1}',"
                " $7, now() - interval '1 day', $8)",
                camera,
                row["zone_version_id"],
                row["object_type"],
                row["event_type_id"],
                row["weekday"],
                row["time_slot"],
                row["calculation_version"],
                row["valid_to"],
            )

        await baseline()
        await baseline(time_slot=21)
        await baseline(weekday=6)
        await baseline(object_type="car")
        await baseline(event_type_id=7)
        await baseline(zone_version_id=versions[0], weekday=2)
        await baseline(zone_version_id=versions[1], weekday=3)
        # Never listed: a closed baseline. A demo baseline is active
        # and is the one Part 2 uses, so it is listed.
        await baseline(
            time_slot=22, valid_to=await connection.fetchval("SELECT now()")
        )
        await baseline(time_slot=23, calculation_version="demo-stub-v1")

        class OneConnectionPool:
            fetch = connection.fetch
            fetchrow = connection.fetchrow

        repo = PostgresRepo(OneConnectionPool())

        async def count(**fields):
            return await repo.count_baselines(
                BaselineSelector(camera_id=camera, **fields)
            )

        assert await count() == 8
        assert await count(slot_from=20, slot_to=20) == 6
        assert await count(weekdays=[6, 7]) == 1
        assert await count(object_type="car") == 1
        assert await count(event_type_id=7) == 1
        assert await count(zone_id=zone) == 2
        assert await count(outside_zones=True) == 6
        assert (
            await count(
                outside_zones=True,
                weekdays=[1],
                event_type_id=1,
                object_type="human",
            )
            == 3
        )
        assert await count(event_type_id=99) == 0

        page = await repo.get_baselines(
            BaselineSelector(camera_id=camera, zone_id=zone), limit=1
        )
        assert len(page) == 1
        assert page[0].zone_id == zone
        assert page[0].zone_name == "Parking"
        assert page[0].event_type == "Loitering"

        options = await repo.get_baseline_filter_options(camera_id=camera)
        assert [z["name"] for z in options["zones"]] == ["Parking"]
        assert options["outside_zones"] is True
        assert options["object_types"] == sorted(KNOWN_OBJECT_TYPES)
    finally:
        await transaction.rollback()
        await connection.close()
