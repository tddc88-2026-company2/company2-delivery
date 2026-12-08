"""Tests for adjusting the thresholds of baselines (T3-24).

The change model, its SQL and the endpoints are checked without a
database; the last test saves rules in PostgreSQL when TEST_POSTGRES_DSN
is set and migration 000023 is applied, and rolls them back.
"""

import json
import math
import os
from contextlib import asynccontextmanager
from uuid import UUID, uuid4

import anyio
import pytest
from fastapi.testclient import TestClient
from pydantic import ValidationError

import main
from domain.baseline_selector import BaselineSelector
from domain.threshold_rules import (
    INSERT_RULE,
    ActiveRule,
    RuleCount,
    rule_overlap_conditions,
    rule_selector,
    ThresholdChange,
    ThresholdChangeError,
    ThresholdChangeResult,
    ThresholdPreview,
    check_change,
    rule_values,
    rule_within_conditions,
)
from repositories.postgres_repo import (
    _SETTABLE_EVENT_TYPES,
    _THRESHOLD_SAVE_LOCK,
    _THRESHOLD_SAVE_UNLOCK,
    PostgresRepo,
    _baseline_record,
)
from tests.test_postgres_repo import DURATION_STATS, FakePool, baseline_row

CAMERA_ID = UUID("00000000-0000-0000-0000-0000000000c1")
ZONE_ID = UUID("00000000-0000-0000-0000-0000000000a1")

client = TestClient(main.app)


def change(mode="p95", value=None, **selector):
    return ThresholdChange(
        selector=BaselineSelector(**{"event_type_id": 1, **selector}),
        mode=mode,
        value=value,
    )


# --------------------------------------------------------------------
# The change
# --------------------------------------------------------------------


def test_u3_24_03_a_value_change_keeps_its_value():
    assert change("value", 20.5).value == 20.5


def test_u3_24_03_a_value_of_0_is_accepted():
    # 0 flags every value above 0, such as every zone entry.
    assert change("value", 0).value == 0


@pytest.mark.parametrize(
    "mode, value",
    [
        ("value", None),
        ("value", -5),
        ("value", math.inf),
        ("value", math.nan),
        ("p95", 10),
        ("sometimes", None),
    ],
)
def test_u3_24_04_an_invalid_value_is_refused(mode, value):
    with pytest.raises(ValidationError):
        change(mode, value)


def test_u3_24_04_a_change_needs_one_event_type():
    with pytest.raises(ValidationError, match="choose one event type"):
        ThresholdChange(selector=BaselineSelector(), mode="p95")


@pytest.mark.parametrize("mode", ["default", "p95", "p99", "value"])
def test_u3_24_02_threshold_modes_fit_a_baseline_with_a_threshold(mode):
    check_change(change(mode, 5 if mode == "value" else None), False, set())


@pytest.mark.parametrize("mode", ["default", "flag", "ignore"])
def test_u3_24_05_flag_modes_fit_a_boolean_event(mode):
    check_change(change(mode), True, {"events_per_30min"})


@pytest.mark.parametrize(
    "mode, is_boolean", [("ignore", False), ("flag", False), ("p95", True)]
)
def test_u3_24_04_a_mode_that_does_not_fit_is_refused(mode, is_boolean):
    with pytest.raises(ThresholdChangeError, match="does not apply"):
        check_change(change(mode), is_boolean, set())


def test_u3_24_04_a_direction_deviates_at_most_180_degrees():
    check_change(change("value", 180), False, {"degrees"})
    with pytest.raises(ThresholdChangeError, match="180"):
        check_change(change("value", 181), False, {"degrees"})


@pytest.mark.parametrize(
    "selector",
    [{"zone_id": ZONE_ID}, {"outside_zones": True}],
)
def test_u3_24_04_a_camera_wide_event_rule_with_a_zone_is_refused(selector):
    # Arrange: a sound has no zone, so its rule is for the whole camera;
    # outside zones would name the same sounds differently
    on_zone = change(
        "ignore", event_type_id=21, camera_id=CAMERA_ID, **selector
    )

    # Act / Assert
    with pytest.raises(ThresholdChangeError, match="whole camera"):
        check_change(on_zone, True, set(), camera_wide=True)


def test_u3_24_04_a_camera_wide_event_rule_for_the_camera_is_kept():
    check_change(
        change("ignore", event_type_id=21, camera_id=CAMERA_ID),
        True,
        set(),
        camera_wide=True,
    )


class SoundRulePool:
    """One connection that knows unusual_sound_level (21) and has no
    baselines or rules for it."""

    def acquire(self):
        return self

    async def __aenter__(self):
        return self

    async def __aexit__(self, *_):
        return False

    async def fetchrow(self, query, *args):
        if "FROM event_types" in query:
            return {"is_boolean": True, "code": "unusual_sound_level"}
        return {"baselines": 0, "evaluated": 0, "units": []}

    async def fetchval(self, query, *args):
        return 0


@pytest.mark.anyio
@pytest.mark.parametrize(
    "selector",
    [{"zone_id": ZONE_ID}, {"outside_zones": True}],
)
async def test_u3_24_04_the_repository_refuses_a_zone_rule_for_a_sound(
    selector,
):
    # Arrange
    repo = PostgresRepo(SoundRulePool())
    on_zone = change(
        "ignore", event_type_id=21, camera_id=CAMERA_ID, **selector
    )

    # Act / Assert: the event type's code reaches the check
    with pytest.raises(ThresholdChangeError, match="whole camera"):
        await repo.preview_threshold_change(on_zone)


@pytest.mark.anyio
async def test_u3_24_04_the_repository_takes_a_camera_rule_for_a_sound():
    repo = PostgresRepo(SoundRulePool())

    preview = await repo.preview_threshold_change(
        change("ignore", event_type_id=21, camera_id=CAMERA_ID)
    )

    assert preview.is_boolean and preview.baselines == 0


class RecordingPool(SoundRulePool):
    """SoundRulePool that records each statement of a save in order,
    with BEGIN for the start of the transaction."""

    def __init__(self):
        self.statements = []

    @asynccontextmanager
    async def _transaction(self):
        self.statements.append(("BEGIN", ()))
        yield

    def transaction(self):
        return self._transaction()

    async def execute(self, query, *args):
        self.statements.append((query, args))

    async def fetchrow(self, query, *args):
        self.statements.append((query, args))
        return await super().fetchrow(query, *args)

    async def fetchval(self, query, *args):
        self.statements.append((query, args))
        return uuid4() if query == INSERT_RULE else 0


@pytest.mark.anyio
async def test_a_save_locks_its_event_type_before_its_transaction():
    """Concurrent saves for one event type run one at a time, and a
    save that waited starts its transaction after the other's."""
    pool = RecordingPool()

    await PostgresRepo(pool).save_threshold_change(
        change("ignore", event_type_id=21, camera_id=CAMERA_ID)
    )

    assert pool.statements[0] == (_THRESHOLD_SAVE_LOCK, (21,))
    assert pool.statements[1] == ("BEGIN", ())
    assert pool.statements[-1] == (_THRESHOLD_SAVE_UNLOCK, (21,))
    assert "pg_advisory_lock(" in _THRESHOLD_SAVE_LOCK
    assert "'threshold_overrides:'" in _THRESHOLD_SAVE_LOCK


@pytest.mark.anyio
async def test_a_refused_save_unlocks_its_event_type():
    pool = RecordingPool()

    with pytest.raises(ThresholdChangeError):
        await PostgresRepo(pool).save_threshold_change(
            change("ignore", event_type_id=21, zone_id=ZONE_ID)
        )

    assert pool.statements[-1] == (_THRESHOLD_SAVE_UNLOCK, (21,))


class SlowConnection(RecordingPool):
    """A RecordingPool connection that takes a while to add its rule."""

    async def fetchval(self, query, *args):
        if query == INSERT_RULE:
            await anyio.sleep(0.05)
        return await super().fetchval(query, *args)


class CountingPool:
    """Gives each save its own SlowConnection and counts the
    connections in use at the same time."""

    def __init__(self):
        self.in_use = 0
        self.most_in_use = 0

    @asynccontextmanager
    async def acquire(self):
        self.in_use += 1
        self.most_in_use = max(self.most_in_use, self.in_use)
        try:
            yield SlowConnection()
        finally:
            self.in_use -= 1


@pytest.mark.anyio
@pytest.mark.parametrize("event_types, most", [((21,), 1), ((21, 22), 2)])
async def test_waiting_saves_do_not_hold_connections(event_types, most):
    """Saves that wait for the same event type wait without a
    connection, so they cannot take the whole pool."""
    pool = CountingPool()
    repo = PostgresRepo(pool)

    async with anyio.create_task_group() as saves:
        for event_type in event_types:
            for _ in range(4):
                saves.start_soon(
                    repo.save_threshold_change,
                    change(
                        "ignore", event_type_id=event_type, camera_id=CAMERA_ID
                    ),
                )

    assert pool.most_in_use == most


def test_u3_24_04_a_zone_rule_for_other_event_types_is_kept():
    check_change(
        change("ignore", event_type_id=18, zone_id=ZONE_ID), True, set()
    )


def test_u3_24_04_a_value_needs_one_unit():
    with pytest.raises(ThresholdChangeError, match="different units"):
        check_change(change("value", 5), False, {"seconds", "degrees"})


def test_u3_24_02_the_rule_stores_the_selector_and_mode():
    c = change(
        "value",
        30,
        camera_id=CAMERA_ID,
        zone_id=ZONE_ID,
        weekdays=[5],
        slot_from=30,
        slot_to=33,
        object_type="human",
    )

    assert rule_values(c) == (
        1,
        CAMERA_ID,
        None,
        ZONE_ID,
        False,
        "human",
        None,
        [5],
        30,
        33,
        "value",
        30,
        "manual",
        None,
    )


# A Flag rule can give the boolean events it flags a severity.
def test_a_flag_rule_stores_its_severity():
    c = ThresholdChange(
        selector=BaselineSelector(event_type_id=5),
        mode="flag",
        severity="medium",
    )

    check_change(c, True, {"events_per_30min"})
    assert rule_values(c)[-1] == "medium"


@pytest.mark.parametrize("mode", ["default", "ignore", "p95"])
def test_a_severity_is_only_given_with_flag(mode):
    with pytest.raises(ValidationError, match="only given with mode flag"):
        ThresholdChange(
            selector=BaselineSelector(event_type_id=5),
            mode=mode,
            severity="high",
        )


def test_a_severity_is_low_medium_or_high():
    with pytest.raises(ValidationError):
        ThresholdChange(
            selector=BaselineSelector(event_type_id=5),
            mode="flag",
            severity="urgent",
        )


def test_a_change_replaces_the_rules_inside_its_selector():
    args = []
    sql = rule_within_conditions(
        BaselineSelector(
            event_type_id=1,
            camera_id=CAMERA_ID,
            outside_zones=True,
            weekdays=[1, 2, 3, 4, 5],
            slot_from=20,
            slot_to=25,
        ),
        args,
    )

    assert "r.valid_to IS NULL" in sql
    assert "r.event_type_id = $1" in sql
    assert "r.camera_id = $2" in sql
    assert "r.outside_zones" in sql
    # A rule for every day is not inside a filter for weekdays.
    assert "r.weekdays IS NOT NULL AND r.weekdays <@ $3::smallint[]" in sql
    assert "r.slot_from >= $4 AND r.slot_to <= $5" in sql
    assert args == [1, CAMERA_ID, [1, 2, 3, 4, 5], 20, 25]


# --------------------------------------------------------------------
# The threshold that applies to a baseline now
# --------------------------------------------------------------------


def applying(**fields):
    row = baseline_row(DURATION_STATS, default_threshold=35.0)
    row.update(fields)
    return _baseline_record(row)


def test_u3_24_01_without_a_rule_the_default_applies():
    record = applying()

    assert record.threshold == 35.0
    assert record.flagged and not record.changed and record.rule is None


@pytest.mark.parametrize(
    "mode, value, threshold",
    [("p95", None, 20.0), ("p99", None, 35.0), ("value", 12.5, 12.5)],
)
def test_u3_24_01_a_rule_sets_the_threshold(mode, value, threshold):
    record = applying(
        rule_id=uuid4(), rule_mode=mode, rule_value=value, rule_source="manual"
    )

    assert record.threshold == threshold
    assert record.changed and record.rule.mode == mode


def test_u3_24_01_a_default_rule_is_not_a_change():
    record = applying(rule_id=uuid4(), rule_mode="default")

    assert record.threshold == 35.0 and not record.changed


def test_u3_24_05_a_boolean_event_is_flagged_or_not():
    flagged = applying(is_boolean=True)
    ignored = applying(is_boolean=True, rule_id=uuid4(), rule_mode="ignore")

    assert flagged.flagged and flagged.threshold is None
    assert not ignored.flagged and ignored.changed


# A Flag rule changes what the default does when its severity is
# not the event type's default severity (low without one).
@pytest.mark.parametrize(
    "default, severity, changed",
    [
        (None, None, False),
        (None, "low", False),
        (None, "medium", True),
        ("low", "high", True),
        ("high", None, False),
        ("high", "high", False),
        ("high", "low", True),
        ("medium", "medium", False),
    ],
)
def test_a_flag_rule_with_a_severity_is_a_change(default, severity, changed):
    record = applying(
        is_boolean=True,
        default_severity=default,
        rule_id=uuid4(),
        rule_mode="flag",
        rule_severity=severity,
    )

    assert record.flagged and record.changed is changed
    assert record.rule.severity == severity
    assert record.default_severity == default


def test_a_percentile_the_baseline_lacks_keeps_the_default():
    row = baseline_row({"p99": 35.0}, default_threshold=35.0)
    row.update(rule_id=uuid4(), rule_mode="p95")

    assert _baseline_record(row).threshold == 35.0


@pytest.mark.anyio
async def test_u3_24_01_the_list_joins_the_applying_rule():
    pool = FakePool()
    await PostgresRepo(pool).get_baselines(changed_only=True)

    assert "LEFT JOIN LATERAL threshold_override_for(" in pool.query
    assert "changed.mode NOT IN ('default', 'flag')" in pool.query
    assert "changed.severity <> COALESCE((SELECT et.default_severity" in (
        pool.query
    )


# --------------------------------------------------------------------
# Endpoints
# --------------------------------------------------------------------


class FakeRuleRepo:
    def __init__(self, error=None):
        self.error = error
        self.saved = None
        self.previewed = None

    async def preview_threshold_change(self, change):
        self.previewed = change
        if self.error:
            raise self.error
        return ThresholdPreview(
            baselines=48, replaced_rules=2, is_boolean=False
        )

    async def save_threshold_change(self, change):
        self.saved = change
        if self.error:
            raise self.error
        return ThresholdChangeResult(
            baselines=48,
            replaced_rules=2,
            is_boolean=False,
            override_id=UUID("00000000-0000-0000-0000-000000000501"),
        )

    async def get_baselines_summary(self, selector):
        self.selector = selector
        return {"total": 3, "changed": 1, "by_mode": {"default": 2, "p95": 1}}


BODY = {
    "selector": {"event_type_id": 1, "weekdays": [5], "object_type": "human"},
    "mode": "value",
    "value": 180,
}


def test_u3_24_03_saving_a_change_returns_201(monkeypatch):
    repo = FakeRuleRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.post("/threshold-overrides", json=BODY)

    assert response.status_code == 201
    assert response.json()["override_id"] == (
        "00000000-0000-0000-0000-000000000501"
    )
    assert repo.saved.value == 180
    assert repo.saved.selector.weekdays == [5]


def test_a_flag_rule_with_a_severity_reaches_the_repository(monkeypatch):
    repo = FakeRuleRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.post(
        "/threshold-overrides",
        json={
            "selector": {"event_type_id": 5},
            "mode": "flag",
            "severity": "high",
        },
    )

    assert response.status_code == 201
    assert (repo.saved.mode, repo.saved.severity) == ("flag", "high")


def test_preview_says_how_many_baselines_change(monkeypatch):
    monkeypatch.setattr(main, "pg_repo", FakeRuleRepo())

    response = client.post("/threshold-overrides/preview", json=BODY)

    assert response.json() == {
        "baselines": 48,
        "replaced_rules": 2,
        "is_boolean": False,
    }


@pytest.mark.parametrize(
    "body",
    [
        {**BODY, "value": -1},
        {**BODY, "value": "abc"},
        {**BODY, "selector": {"weekdays": [5]}},
        # A smallint holds at most 32767.
        {**BODY, "selector": {"event_type_id": 32768}},
        {**BODY, "mode": "p95"},
        # A severity only with Flag, and only low, medium or high.
        {**BODY, "severity": "high"},
        {"selector": {"event_type_id": 5}, "mode": "flag", "severity": "x"},
    ],
)
def test_u3_24_04_an_invalid_change_is_422_and_not_saved(monkeypatch, body):
    repo = FakeRuleRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.post("/threshold-overrides", json=body)

    assert response.status_code == 422
    assert repo.saved is None


def test_u3_24_04_a_misfit_explains_itself(monkeypatch):
    error = ThresholdChangeError("a direction deviates at most 180°")
    monkeypatch.setattr(main, "pg_repo", FakeRuleRepo(error=error))

    response = client.post("/threshold-overrides", json=BODY)

    assert response.status_code == 422
    assert response.json() == {"detail": "a direction deviates at most 180°"}


def test_a_database_error_is_503(monkeypatch):
    monkeypatch.setattr(
        main, "pg_repo", FakeRuleRepo(error=RuntimeError("lost"))
    )

    response = client.post("/threshold-overrides/preview", json=BODY)

    assert response.status_code == 503


def test_summary_describes_the_filtered_baselines(monkeypatch):
    repo = FakeRuleRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(
        "/baselines/summary", params={"event_type_id": 7, "weekdays": "4"}
    )

    assert response.json()["changed"] == 1
    assert repo.selector == BaselineSelector(event_type_id=7, weekdays=[4])


def test_u3_24_01_show_only_changed_reaches_the_list(monkeypatch):
    from tests.test_main import FakePostgresRepo

    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    client.get("/baselines", params={"changed": "true"})

    assert repo.changed_only is True


# --------------------------------------------------------------------
# Against PostgreSQL
# --------------------------------------------------------------------


@pytest.mark.anyio
async def test_u3_24_02_postgres_saves_replaces_and_resets_rules():
    """Save, replace and reset rules on real tables, then roll back."""
    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip("Set TEST_POSTGRES_DSN to run PostgreSQL coverage")
    connection = await asyncpg.connect(dsn)
    if not await connection.fetchval(
        "SELECT to_regclass('public.threshold_overrides') IS NOT NULL"
    ):
        await connection.close()
        pytest.skip("Migration 000023 is not applied")
    transaction = connection.transaction()
    try:
        await transaction.start()
        camera = await connection.fetchval(
            "INSERT INTO cameras (name) VALUES ('Threshold test')"
            " RETURNING camera_id"
        )
        await connection.execute(
            "INSERT INTO camera_channels (camera_id, channel_id)"
            " VALUES ($1, '1')",
            camera,
        )
        for weekday in (4, 5):
            for slot in (30, 31):
                await connection.execute(
                    "INSERT INTO baselines (camera_id, channel_id,"
                    " object_type, event_type_id, metric_name, unit,"
                    " weekday, time_slot, training_start, training_end,"
                    " sample_count, statistics, calculation_version,"
                    " valid_from, default_threshold)"
                    " VALUES ($1, '1', 'human', 1, 'stationary_duration',"
                    " 'seconds', $2, $3, now() - interval '30 days', now(),"
                    " 10, $4, 'v1', now() - interval '1 day', 35)",
                    camera,
                    weekday,
                    slot,
                    json.dumps(DURATION_STATS),
                )

        class OneConnection:
            def acquire(self):
                return self

            async def __aenter__(self):
                return connection

            async def __aexit__(self, *_):
                return False

            fetch = connection.fetch
            fetchrow = connection.fetchrow

        repo = PostgresRepo(OneConnection())
        camera_baselines = BaselineSelector(camera_id=camera, event_type_id=1)
        friday = BaselineSelector(
            camera_id=camera, event_type_id=1, weekdays=[5]
        )

        one = ThresholdChange(
            selector=BaselineSelector(
                camera_id=camera,
                channel_id="1",
                outside_zones=True,
                event_type_id=1,
                metric_name="stationary_duration",
                object_type="human",
                weekdays=[5],
                slot_from=30,
                slot_to=30,
            ),
            mode="value",
            value=20,
        )
        saved = await repo.save_threshold_change(one)
        assert saved.baselines == 1 and saved.override_id is not None

        rows = await repo.get_baselines(camera_baselines, limit=10)
        thresholds = {(r.weekday, r.time_slot): r.threshold for r in rows}
        assert thresholds == {
            (4, 30): 35,
            (4, 31): 35,
            (5, 30): 20,
            (5, 31): 35,
        }
        assert await repo.count_baselines(camera_baselines, True) == 1

        # The whole Friday replaces the one-slot change inside it.
        preview = await repo.preview_threshold_change(
            ThresholdChange(selector=friday, mode="p95")
        )
        assert (preview.baselines, preview.replaced_rules) == (2, 1)
        await repo.save_threshold_change(
            ThresholdChange(selector=friday, mode="p95")
        )
        rows = await repo.get_baselines(friday)
        assert [r.threshold for r in rows] == [20.0, 20.0]  # their P95

        summary = await repo.get_baselines_summary(camera_baselines)
        assert summary == {
            "total": 4,
            "changed": 2,
            "by_mode": {"default": 2, "p95": 2},
        }

        # Resetting a slot inside the Friday rule needs a default rule.
        reset = await repo.save_threshold_change(
            ThresholdChange(selector=one.selector, mode="default")
        )
        assert reset.override_id is not None
        assert await repo.count_baselines(camera_baselines, True) == 1

        # Resetting the whole Friday closes both and adds nothing.
        reset = await repo.save_threshold_change(
            ThresholdChange(selector=friday, mode="default")
        )
        assert reset.override_id is None and reset.replaced_rules == 2
        assert await repo.count_baselines(camera_baselines, True) == 0

        with pytest.raises(ThresholdChangeError):
            await repo.save_threshold_change(
                ThresholdChange(selector=friday, mode="ignore")
            )
    finally:
        await transaction.rollback()
        await connection.close()


def test_a_baseline_part_2_does_not_evaluate_has_no_threshold():
    record = applying(
        default_threshold=None,
        rule_id=uuid4(),
        rule_mode="value",
        rule_value=3,
    )

    # Part 2 never applies the rule, so the view must not claim it does.
    assert record.threshold is None


def test_a_change_part_2_would_not_apply_is_refused():
    with pytest.raises(ThresholdChangeError, match="adjustable threshold"):
        check_change(change("p95"), False, set(), evaluated=0, baselines=4)
    # Resetting such baselines is still allowed.
    check_change(change("default"), False, set(), evaluated=0, baselines=4)


def test_u3_31_02_without_baselines_only_an_own_limit_applies():
    """Before a baseline exists, a measured event type takes an own
    limit, but no percentile, which needs the baseline."""
    for mode in ("p95", "p99"):
        with pytest.raises(ThresholdChangeError, match="learned baseline"):
            check_change(
                change(mode),
                False,
                {"seconds"},
                evaluated=0,
                baselines=0,
                settable_without_baselines=True,
            )
    check_change(
        change("value", 45),
        False,
        {"seconds"},
        evaluated=0,
        baselines=0,
        settable_without_baselines=True,
    )
    check_change(change("default"), False, set(), evaluated=0, baselines=0)
    # An event type without a metric in event_type_metrics, such as zone
    # occupancy, has nothing to set.
    with pytest.raises(ThresholdChangeError, match="no limit"):
        check_change(
            change("value", 3),
            False,
            set(),
            evaluated=0,
            baselines=0,
            settable_without_baselines=False,
        )
    # A boolean event is flagged or not, baselines or not.
    check_change(change("ignore"), True, set(), evaluated=0, baselines=0)


@pytest.mark.anyio
async def test_boolean_event_types_are_offered_without_baselines():
    pool = FakePool(rows=[])

    async def fetch(query, *args):
        if query == _SETTABLE_EVENT_TYPES:
            return [
                {
                    "event_type_id": 2,
                    "code": "left_behind",
                    "event_type": "Object left behind",
                    "is_boolean": True,
                    "default_severity": "medium",
                    "units": None,
                    "limit_without_baseline": None,
                }
            ]
        return []

    pool.fetch = fetch
    options = await PostgresRepo(pool).get_baseline_filter_options()

    # With the severity a Flag rule starts from.
    assert options["event_types"] == [
        {
            "id": 2,
            "name": "Object left behind",
            "is_boolean": True,
            "default_severity": "medium",
        }
    ]
    # A bag event names the bag, whatever the track.
    options = await PostgresRepo(pool).get_baseline_filter_options(
        event_type_id=2
    )
    assert options["object_types"] == ["bag"]


_BASELINE_TYPES = "baselines"


@pytest.mark.parametrize(
    "path", ["/threshold-overrides", "/threshold-overrides/preview"]
)
def test_changes_are_503_before_the_repository_is_ready(monkeypatch, path):
    monkeypatch.setattr(main, "pg_repo", None)

    response = client.post(path, json=BODY)

    assert response.status_code == 503
    assert response.json() == {"detail": "PostgreSQL repository not ready"}


@pytest.mark.anyio
async def test_u3_31_02_postgres_offers_and_saves_limits_without_baselines():
    """A new camera and zone without baselines on real tables: the
    filters offer them, an own limit is saved and a percentile is
    refused, then everything is rolled back."""
    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip("Set TEST_POSTGRES_DSN to run PostgreSQL coverage")
    connection = await asyncpg.connect(dsn)
    if not await connection.fetchval(
        "SELECT to_regclass('public.event_type_metrics') IS NOT NULL"
    ):
        await connection.close()
        pytest.skip("Migration 000024 is not applied")
    transaction = connection.transaction()
    try:
        await transaction.start()
        camera = await connection.fetchval(
            "INSERT INTO cameras (name) VALUES ('Limit test')"
            " RETURNING camera_id"
        )
        await connection.execute(
            "INSERT INTO camera_channels (camera_id, channel_id)"
            " VALUES ($1, '1')",
            camera,
        )
        zone = await connection.fetchval(
            "INSERT INTO zones (camera_id, channel_id, name)"
            " VALUES ($1, '1', 'Car lane') RETURNING zone_id",
            camera,
        )
        await connection.execute(
            "INSERT INTO zone_versions (zone_id, version_number, polygon)"
            ' VALUES ($1, 1, \'[{"x":0,"y":0},{"x":1,"y":0},'
            '{"x":1,"y":1}]\'::jsonb)',
            zone,
        )

        class OneConnection:
            def acquire(self):
                return self

            async def __aenter__(self):
                return connection

            async def __aexit__(self, *_):
                return False

            fetch = connection.fetch
            fetchrow = connection.fetchrow
            fetchval = connection.fetchval

        repo = PostgresRepo(OneConnection())
        options = await repo.get_baseline_filter_options(camera_id=camera)
        assert [z["id"] for z in options["zones"]] == [str(zone)]
        assert "Limit test" in [c["name"] for c in options["cameras"]]
        types = {t["id"]: t for t in options["event_types"]}
        assert types[7]["unit"] == "normalised_image_units_per_s"
        assert types[7]["limit_without_baseline"] is True
        assert types[16]["limit_without_baseline"] is False
        assert types[18]["is_boolean"] and types[20]["is_boolean"]
        # The zone counts take a limit, and an unexpected class is
        # flagged or not (migration 000034).
        assert types[13]["unit"] == "objects"
        assert types[13]["limit_without_baseline"] is True
        assert types[14]["unit"] == "objects_per_20s_window"
        assert types[14]["limit_without_baseline"] is True
        assert types[12]["is_boolean"]

        lane = BaselineSelector(
            camera_id=camera, zone_id=zone, event_type_id=7
        )
        preview = await repo.preview_threshold_change(
            ThresholdChange(selector=lane, mode="value", value=0.4)
        )
        assert preview.baselines == 0
        saved = await repo.save_threshold_change(
            ThresholdChange(selector=lane, mode="value", value=0.4)
        )
        assert saved.override_id is not None
        with pytest.raises(ThresholdChangeError, match="learned baseline"):
            await repo.preview_threshold_change(
                ThresholdChange(selector=lane, mode="p95")
            )
        for event_type, value in ((13, 3), (14, 4)):
            counts = BaselineSelector(
                camera_id=camera, zone_id=zone, event_type_id=event_type
            )
            saved = await repo.save_threshold_change(
                ThresholdChange(selector=counts, mode="value", value=value)
            )
            assert saved.override_id is not None
        unexpected = BaselineSelector(
            camera_id=camera, zone_id=zone, event_type_id=12
        )
        saved = await repo.save_threshold_change(
            ThresholdChange(selector=unexpected, mode="ignore")
        )
        assert saved.override_id is not None and saved.is_boolean
        # A zone entry rule needs no baseline either.
        entries = BaselineSelector(
            camera_id=camera, zone_id=zone, event_type_id=18
        )
        saved = await repo.save_threshold_change(
            ThresholdChange(selector=entries, mode="ignore")
        )
        assert saved.override_id is not None and saved.is_boolean

        # A sound belongs to the whole camera: not offered for
        # the zone, refused with it, and saved for the camera.
        sound = await connection.fetchval(
            "SELECT event_type_id FROM event_types"
            " WHERE code = 'unusual_sound_level'"
        )
        assert sound is not None
        in_zone = await repo.get_baseline_filter_options(
            camera_id=camera, zone_id=zone
        )
        outside = await repo.get_baseline_filter_options(
            camera_id=camera, outside_zones=True
        )
        assert sound in [t["id"] for t in options["event_types"]]
        assert sound not in [t["id"] for t in in_zone["event_types"]]
        assert sound not in [t["id"] for t in outside["event_types"]]
        for place in ({"zone_id": zone}, {"outside_zones": True}):
            with pytest.raises(ThresholdChangeError, match="whole camera"):
                await repo.save_threshold_change(
                    ThresholdChange(
                        selector=BaselineSelector(
                            camera_id=camera, event_type_id=sound, **place
                        ),
                        mode="ignore",
                    )
                )
        saved = await repo.save_threshold_change(
            ThresholdChange(
                selector=BaselineSelector(
                    camera_id=camera, event_type_id=sound
                ),
                mode="ignore",
            )
        )
        assert saved.override_id is not None
    finally:
        await transaction.rollback()
        await connection.close()


@pytest.mark.anyio
async def test_u3_24_02_postgres_takes_rules_for_learned_zone_counts():
    """Zone occupancy and crowd baselines as Part 2 writes them, on
    real tables: each carries its P99 as default threshold
    (none for an occupancy P99 of 0), so a value rule is taken and the
    view shows the threshold. Everything is rolled back."""
    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip("Set TEST_POSTGRES_DSN to run PostgreSQL coverage")
    connection = await asyncpg.connect(dsn)
    if not await connection.fetchval(
        "SELECT count(*) = 2 FROM event_type_metrics"
        " WHERE event_type_id IN (13, 14)"
    ):
        await connection.close()
        pytest.skip("Migration 000034 is not applied")
    transaction = connection.transaction()
    try:
        await transaction.start()
        camera = await connection.fetchval(
            "INSERT INTO cameras (name) VALUES ('Zone count test')"
            " RETURNING camera_id"
        )
        await connection.execute(
            "INSERT INTO camera_channels (camera_id, channel_id)"
            " VALUES ($1, '1')",
            camera,
        )
        for event_type, metric, unit, slot, p99 in (
            (13, "max_zone_occupancy", "objects", 30, 3.0),
            (13, "max_zone_occupancy", "objects", 31, 0.0),
            (
                14,
                "crowd_disappearance_decrease",
                "objects_per_20s_window",
                30,
                4.0,
            ),
        ):
            default = p99 if p99 > 0 else None
            await connection.execute(
                "INSERT INTO baselines (camera_id, channel_id,"
                " object_type, event_type_id, metric_name, unit,"
                " weekday, time_slot, training_start, training_end,"
                " sample_count, statistics, calculation_version,"
                " valid_from, default_threshold)"
                " VALUES ($1, '1', 'human', $2, $3, $4, 4, $5,"
                " now() - interval '30 days', now(), 10, $6, 'v1',"
                " now() - interval '1 day', $7)",
                camera,
                event_type,
                metric,
                unit,
                slot,
                json.dumps({"p50": 1, "p95": p99, "p99": p99}),
                default,
            )

        class OneConnection:
            def acquire(self):
                return self

            async def __aenter__(self):
                return connection

            async def __aexit__(self, *_):
                return False

            fetch = connection.fetch
            fetchrow = connection.fetchrow
            fetchval = connection.fetchval

        repo = PostgresRepo(OneConnection())
        for event_type, value, baselines in ((13, 5, 2), (14, 6, 1)):
            counts = ThresholdChange(
                selector=BaselineSelector(
                    camera_id=camera, event_type_id=event_type
                ),
                mode="value",
                value=value,
            )
            preview = await repo.preview_threshold_change(counts)
            assert preview.baselines == baselines
            assert not preview.is_boolean
            assert (await repo.save_threshold_change(counts)).override_id

        rows = await repo.get_baselines(
            BaselineSelector(camera_id=camera), limit=10, offset=0
        )
        thresholds = {
            (r.event_type_id, r.time_slot): r.threshold for r in rows
        }
        assert thresholds == {(13, 30): 5, (13, 31): None, (14, 30): 6}
    finally:
        await transaction.rollback()
        await connection.close()


# --------------------------------------------------------------------
# The Rules list (U3-31-06, U3-31-07)
# --------------------------------------------------------------------


def test_u3_31_06_a_stored_rule_gives_the_selector_it_covers():
    row = {
        "camera_id": UUID(int=1),
        "channel_id": None,
        "zone_id": UUID(int=2),
        "outside_zones": False,
        "weekdays": [6, 7],
        "slot_from": 20,
        "slot_to": 25,
        "event_type_id": 18,
        "metric_name": None,
        "object_type": "human",
    }
    assert rule_selector(row) == BaselineSelector(
        camera_id=UUID(int=1),
        zone_id=UUID(int=2),
        weekdays=[6, 7],
        slot_from=20,
        slot_to=25,
        event_type_id=18,
        object_type="human",
    )
    # A rule for every day covers every day.
    assert rule_selector({**row, "weekdays": None}).weekdays is None


class RulesRepo:
    def __init__(self, rules=(), removable=()):
        self.rules = list(rules)
        self.removable = set(removable)
        self.removed = []
        self.asked = []

    async def get_threshold_rules(self, selector=None, limit=20, offset=0):
        self.asked.append((selector, limit, offset))
        return self.rules

    async def count_threshold_rules(self, selector=None):
        self.asked.append((selector, None, None))
        return RuleCount(total=len(self.rules), all=120)

    async def remove_threshold_rule(self, override_id):
        self.removed.append(override_id)
        return override_id in self.removable


RULE_ID = UUID("00000000-0000-0000-0000-00000000a011")


def test_u3_31_06_get_lists_the_active_rules(monkeypatch):
    rule = ActiveRule(
        override_id=RULE_ID,
        selector=BaselineSelector(event_type_id=7, camera_id=UUID(int=1)),
        mode="value",
        value=0.3,
        unit="normalised_image_units_per_s",
        created_at="2026-11-22T14:00:00Z",
        event_type="Fast movement",
        camera_name="North Entrance",
        baselines=0,
    )
    monkeypatch.setattr(main, "pg_repo", RulesRepo([rule]))

    answer = client.get("/threshold-overrides")

    assert answer.status_code == 200
    [listed] = answer.json()
    assert listed["override_id"] == str(RULE_ID)
    assert listed["selector"]["event_type_id"] == 7
    assert listed["mode"] == "value" and listed["value"] == 0.3
    assert listed["unit"] == "normalised_image_units_per_s"
    assert listed["baselines"] == 0


def test_u3_31_06_the_list_takes_the_filters_and_a_page(monkeypatch):
    repo = RulesRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    client.get(
        "/threshold-overrides",
        params={
            "camera_id": str(UUID(int=1)),
            "event_type_id": 7,
            "weekdays": "6,7",
            "limit": 20,
            "offset": 40,
        },
    )
    answer = client.get(
        "/threshold-overrides/count", params={"event_type_id": 7}
    )

    selector, limit, offset = repo.asked[0]
    assert selector == BaselineSelector(
        camera_id=UUID(int=1), event_type_id=7, weekdays=[6, 7]
    )
    assert (limit, offset) == (20, 40)
    assert repo.asked[1][0] == BaselineSelector(event_type_id=7)
    assert answer.json() == {"total": 0, "all": 120}


def test_u3_31_06_overlapping_rules_include_broader_ones():
    args: list = []
    sql = rule_overlap_conditions(
        BaselineSelector(
            camera_id=UUID(int=1),
            zone_id=UUID(int=2),
            weekdays=[6],
            slot_from=20,
            slot_to=25,
            event_type_id=7,
        ),
        args,
    )
    # A rule for all cameras, every zone and outside, every day or all
    # day applies to the filters too.
    assert "(r.camera_id IS NULL OR r.camera_id = $" in sql
    assert "(r.zone_id IS NULL AND NOT r.outside_zones)" in sql
    assert "r.weekdays IS NULL OR r.weekdays &&" in sql
    assert "r.slot_from IS NULL" in sql
    assert args == [7, UUID(int=1), UUID(int=2), [6], 25, 20]
    # No filters: every active rule.
    assert rule_overlap_conditions(BaselineSelector(), []) == (
        "r.valid_to IS NULL"
    )


def test_u3_31_07_delete_removes_an_active_rule(monkeypatch):
    repo = RulesRepo(removable=[RULE_ID])
    monkeypatch.setattr(main, "pg_repo", repo)

    assert client.delete(f"/threshold-overrides/{RULE_ID}").status_code == 204
    missing = client.delete(f"/threshold-overrides/{uuid4()}")
    assert missing.status_code == 404
    assert missing.json() == {"detail": "No such active rule"}
    assert repo.removed[0] == RULE_ID


@pytest.mark.anyio
async def test_u3_31_06_postgres_lists_and_removes_rules():
    """List rules with and without baselines on real tables, remove one,
    and roll back."""
    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip("Set TEST_POSTGRES_DSN to run PostgreSQL coverage")
    connection = await asyncpg.connect(dsn)
    if not await connection.fetchval(
        "SELECT to_regclass('public.event_type_metrics') IS NOT NULL"
    ):
        await connection.close()
        pytest.skip("Migration 000024 is not applied")
    transaction = connection.transaction()
    try:
        await transaction.start()
        await connection.execute(
            "UPDATE threshold_overrides SET valid_to = now()"
            " WHERE valid_to IS NULL"
        )
        camera = await connection.fetchval(
            "INSERT INTO cameras (name) VALUES ('Rules test')"
            " RETURNING camera_id"
        )
        await connection.execute(
            "INSERT INTO camera_channels (camera_id, channel_id)"
            " VALUES ($1, '1')",
            camera,
        )
        await connection.execute(
            "INSERT INTO baselines (camera_id, channel_id, object_type,"
            " event_type_id, metric_name, unit, weekday, time_slot,"
            " training_start, training_end, sample_count, statistics,"
            " calculation_version, valid_from, default_threshold)"
            " VALUES ($1, '1', 'human', 1, 'stationary_duration',"
            " 'seconds', 5, 30, now() - interval '30 days', now(),"
            " 10, $2, 'v1', now() - interval '1 day', 35)",
            camera,
            json.dumps(DURATION_STATS),
        )

        class OneConnection:
            def acquire(self):
                return self

            async def __aenter__(self):
                return connection

            async def __aexit__(self, *_):
                return False

            fetch = connection.fetch
            fetchrow = connection.fetchrow
            fetchval = connection.fetchval

        async def saved_minutes_ago(rule, minutes):
            # A user saves rules one at a time, so they get different
            # times; here they share one transaction, and with it now(),
            # so the newest-first order would fall back to their random
            # ids. Give each its own time, as Part 2's tests do.
            await connection.execute(
                "UPDATE threshold_overrides"
                " SET created_at = now() - make_interval(mins => $2)"
                " WHERE override_id = $1",
                rule.override_id,
                minutes,
            )

        repo = PostgresRepo(OneConnection())
        loitering = await repo.save_threshold_change(
            ThresholdChange(
                selector=BaselineSelector(camera_id=camera, event_type_id=1),
                mode="value",
                value=60,
            )
        )
        await saved_minutes_ago(loitering, 3)
        speed = await repo.save_threshold_change(
            ThresholdChange(
                selector=BaselineSelector(
                    camera_id=camera,
                    event_type_id=7,
                    weekdays=[6, 7],
                    slot_from=20,
                    slot_to=25,
                ),
                mode="value",
                value=0.3,
            )
        )
        await saved_minutes_ago(speed, 2)

        rules = {r.override_id: r for r in await repo.get_threshold_rules()}
        assert set(rules) == {loitering.override_id, speed.override_id}
        # The filters list the rules that apply to them (U3-31-06): a
        # rule for every camera on weekdays applies to this camera too.
        everywhere = await repo.save_threshold_change(
            ThresholdChange(
                selector=BaselineSelector(
                    event_type_id=7, weekdays=[1, 2, 3, 4, 5]
                ),
                mode="value",
                value=0.5,
            )
        )
        await saved_minutes_ago(everywhere, 1)

        async def listed(**filters):
            return [
                r.override_id
                for r in await repo.get_threshold_rules(
                    BaselineSelector(**filters)
                )
            ]

        assert await listed(camera_id=camera, event_type_id=7) == [
            everywhere.override_id,
            speed.override_id,
        ]
        assert await listed(camera_id=camera, weekdays=[1]) == [
            everywhere.override_id,
            loitering.override_id,
        ]
        assert speed.override_id not in await listed(
            event_type_id=7, slot_from=30, slot_to=31
        )
        assert speed.override_id in await listed(
            event_type_id=7, slot_from=24, slot_to=31
        )
        count = await repo.count_threshold_rules(
            BaselineSelector(event_type_id=1)
        )
        assert (count.total, count.all) == (1, 3)
        page = await repo.get_threshold_rules(limit=1, offset=1)
        assert [r.override_id for r in page] == [speed.override_id]
        await repo.remove_threshold_rule(everywhere.override_id)
        assert rules[loitering.override_id].baselines == 1
        assert rules[loitering.override_id].unit == "seconds"
        assert rules[loitering.override_id].event_type == "Loitering"
        fast = rules[speed.override_id]
        assert fast.baselines == 0
        assert fast.unit == "normalised_image_units_per_s"
        assert fast.camera_name == "Rules test"
        assert fast.selector.weekdays == [6, 7]
        assert (fast.selector.slot_from, fast.selector.slot_to) == (20, 25)

        assert await repo.remove_threshold_rule(speed.override_id)
        assert not await repo.remove_threshold_rule(speed.override_id)
        rules = await repo.get_threshold_rules()
        assert [r.override_id for r in rules] == [loitering.override_id]
        # It is closed, not deleted: the history keeps it.
        assert await connection.fetchval(
            "SELECT valid_to IS NOT NULL FROM threshold_overrides"
            " WHERE override_id = $1",
            speed.override_id,
        )
    finally:
        await transaction.rollback()
        await connection.close()


@asynccontextmanager
async def severity_db(camera_name):
    """A connection with migration 000035, in a transaction that
    is rolled back, without active rules, and a camera with channel 1.
    Yields the connection, a PostgresRepo on it and the camera."""
    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip("Set TEST_POSTGRES_DSN to run PostgreSQL coverage")
    connection = await asyncpg.connect(dsn)
    transaction = connection.transaction()
    started = False
    try:
        if not await connection.fetchval(
            "SELECT EXISTS (SELECT 1 FROM information_schema.columns"
            " WHERE table_name = 'event_types'"
            " AND column_name = 'default_severity')"
        ):
            pytest.skip("Migration 000035 is not applied")
        await transaction.start()
        started = True
        await connection.execute(
            "UPDATE threshold_overrides SET valid_to = now()"
            " WHERE valid_to IS NULL"
        )
        camera = await connection.fetchval(
            "INSERT INTO cameras (name) VALUES ($1) RETURNING camera_id",
            camera_name,
        )
        await connection.execute(
            "INSERT INTO camera_channels (camera_id, channel_id)"
            " VALUES ($1, '1')",
            camera,
        )

        class OneConnection:
            def acquire(self):
                return self

            async def __aenter__(self):
                return connection

            async def __aexit__(self, *_):
                return False

            fetch = connection.fetch
            fetchrow = connection.fetchrow
            fetchval = connection.fetchval

        yield connection, PostgresRepo(OneConnection()), camera
    finally:
        if started:
            await transaction.rollback()
        await connection.close()


async def insert_rate_baseline(connection, camera, event_type, slot):
    """A boolean event type's occurrence-rate baseline on Fridays."""
    await connection.execute(
        "INSERT INTO baselines (camera_id, channel_id, object_type,"
        " event_type_id, metric_name, unit, weekday, time_slot,"
        " training_start, training_end, sample_count, statistics,"
        " calculation_version, valid_from)"
        " VALUES ($1, '1', 'bag', $2, 'occurrence_rate',"
        " 'events_per_30min', 5, $3, now() - interval '30 days',"
        " now(), 10, $4, 'v1', now() - interval '1 day')",
        camera,
        event_type,
        slot,
        json.dumps({"avg": 1.0}),
    )


@pytest.mark.anyio
async def test_postgres_saves_and_lists_the_severity_of_flag_rules():
    """A Flag rule with a severity is saved, changes its baselines
    and is listed with its severity; Flag as the event type's default
    severity needs no rule of its own once a broader rule is gone."""
    async with severity_db("Severity test") as (connection, repo, camera):
        # Bags picked up (event type 6, low), Friday 00:00–01:00.
        for slot in (0, 1):
            await insert_rate_baseline(connection, camera, 6, slot)
        night = BaselineSelector(
            camera_id=camera, event_type_id=6, slot_from=0, slot_to=1
        )
        saved = await repo.save_threshold_change(
            ThresholdChange(selector=night, mode="flag", severity="medium")
        )
        assert saved.override_id is not None
        stored = await connection.fetchval(
            "SELECT severity FROM threshold_overrides WHERE override_id = $1",
            saved.override_id,
        )
        assert stored == "medium"

        rows = await repo.get_baselines(night)
        assert [(r.changed, r.flagged) for r in rows] == [(True, True)] * 2
        assert {r.rule.severity for r in rows} == {"medium"}
        assert await repo.count_baselines(night, True) == 2

        [listed] = await repo.get_threshold_rules(night)
        assert listed.description.startswith(
            "Flag Bag picked up as medium severity"
        )
        assert listed.severity == "medium"

        # Back to low, the default, for the same filters: the medium
        # rule is closed and no rule is needed.
        low = await repo.save_threshold_change(
            ThresholdChange(selector=night, mode="flag", severity="low")
        )
        assert low.override_id is None and low.replaced_rules == 1
        assert await repo.count_baselines(night, True) == 0

        # A possible fall (event type 22) is high by default: Flag as
        # high needs no rule, Flag as low does, and the rule list says
        # each Flag rule's severity, the default when it sets none.
        falls = BaselineSelector(camera_id=camera, event_type_id=22)
        high = await repo.save_threshold_change(
            ThresholdChange(selector=falls, mode="flag", severity="high")
        )
        assert high.override_id is None
        await repo.save_threshold_change(
            ThresholdChange(selector=falls, mode="flag", severity="low")
        )
        [fall_rule] = await repo.get_threshold_rules(falls)
        assert "as low severity on" in fall_rule.description
        assert fall_rule.severity == "low"
        await connection.execute(
            "UPDATE threshold_overrides SET severity = NULL"
            " WHERE override_id = $1",
            fall_rule.override_id,
        )
        [fall_rule] = await repo.get_threshold_rules(falls)
        # The default says so, as in the AI's proposal.
        assert "as high severity (the default)" in fall_rule.description
        assert fall_rule.severity == "high"

        # An object left behind (event type 2) is medium by default: its
        # baselines say so, Flag as medium changes nothing and Flag as
        # low does.
        await insert_rate_baseline(connection, camera, 2, 0)
        left = BaselineSelector(camera_id=camera, event_type_id=2)
        [row] = await repo.get_baselines(left)
        assert (row.default_severity, row.changed) == ("medium", False)
        medium = await repo.save_threshold_change(
            ThresholdChange(selector=left, mode="flag", severity="medium")
        )
        assert medium.override_id is None
        # A stored Flag as medium rule, as one under a broader rule
        # would be, keeps the default.
        await connection.execute(
            "INSERT INTO threshold_overrides"
            " (event_type_id, camera_id, mode, severity)"
            " VALUES (2, $1, 'flag', 'medium')",
            camera,
        )
        [row] = await repo.get_baselines(left)
        assert (row.rule.severity, row.changed) == ("medium", False)
        await repo.save_threshold_change(
            ThresholdChange(selector=left, mode="flag", severity="low")
        )
        [row] = await repo.get_baselines(left)
        assert (row.default_severity, row.changed) == ("medium", True)


@pytest.mark.anyio
async def test_postgres_keeps_a_default_rule_under_a_broader_one():
    """A change back to the default for one camera is saved as a rule
    when a broader rule still changes it, also before any baseline
    exists: the camera's events get the default, not the broader
    rule's choice."""
    async with severity_db("Broader rule test") as (connection, repo, camera):

        async def applies(event_type):
            # The rule Part 2 would use for a person on the camera.
            return await connection.fetchrow(
                "SELECT mode, severity FROM threshold_override_for("
                "$1::smallint, $2, '1', NULL, 'human', 'occurrence_rate',"
                " 1::smallint, 0::smallint, now())",
                event_type,
                camera,
            )

        async def save(mode, severity=None, **selector):
            return await repo.save_threshold_change(
                ThresholdChange(
                    selector=BaselineSelector(**selector),
                    mode=mode,
                    severity=severity,
                )
            )

        # Possible falls (22, no baselines) are low everywhere, but
        # high, their default, on this camera.
        await save("flag", "low", event_type_id=22)
        here = await save("flag", "high", camera_id=camera, event_type_id=22)
        assert here.override_id is not None
        assert (await applies(22))["severity"] == "high"

        # Postures (17) are not flagged anywhere, but flagged here.
        await save("ignore", event_type_id=17)
        flagged = await save("flag", camera_id=camera, event_type_id=17)
        assert flagged.override_id is not None
        assert (await applies(17))["mode"] == "flag"


@pytest.mark.anyio
async def test_postgres_concurrent_saves_leave_one_active_rule():
    """Two saves for the same filters at the same time run one after
    the other and leave one active rule, from the later save; a save for
    another event type does not wait. The saves must commit, so
    the test makes its own camera and deletes it and its rules."""
    import asyncio

    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip("Set TEST_POSTGRES_DSN to run PostgreSQL coverage")
    pool = await asyncpg.create_pool(dsn, min_size=3, max_size=3)
    if not await pool.fetchval(
        "SELECT to_regclass('public.event_type_metrics') IS NOT NULL"
    ):
        await pool.close()
        pytest.skip("Migration 000024 is not applied")
    camera = await pool.fetchval(
        "INSERT INTO cameras (name) VALUES ('Concurrent threshold test')"
        " RETURNING camera_id"
    )

    class SlowInsert:
        """Waits before adding the rule, so that without the lock both
        saves close the old rules before either commits."""

        def __init__(self, connection):
            self._connection = connection

        def __getattr__(self, name):
            return getattr(self._connection, name)

        async def fetchval(self, query, *args):
            if query == INSERT_RULE:
                await asyncio.sleep(0.5)
            return await self._connection.fetchval(query, *args)

    class SlowPool:
        @asynccontextmanager
        async def acquire(self):
            async with pool.acquire() as connection:
                yield SlowInsert(connection)

    def limit(event_type, value):
        return ThresholdChange(
            selector=BaselineSelector(
                camera_id=camera, event_type_id=event_type
            ),
            mode="value",
            value=value,
        )

    async def active(event_type):
        return await pool.fetch(
            "SELECT override_id, value FROM threshold_overrides"
            " WHERE camera_id = $1 AND event_type_id = $2"
            " AND valid_to IS NULL",
            camera,
            event_type,
        )

    repo = PostgresRepo(SlowPool())
    try:
        # Act: the same filters, saved at the same time
        first, second = await asyncio.gather(
            repo.save_threshold_change(limit(7, 0.4)),
            repo.save_threshold_change(limit(7, 0.6)),
        )

        # Assert: the later save saw and replaced the earlier rule
        rules = await active(7)
        assert len(rules) == 1
        later = (
            first if rules[0]["override_id"] == first.override_id else second
        )
        assert later.replaced_rules == 1
        assert {first.replaced_rules, second.replaced_rules} == {0, 1}

        # A save waits while its event type is locked, another does not.
        async with pool.acquire() as holder:
            await holder.execute(_THRESHOLD_SAVE_LOCK, 7)
            try:
                other = await asyncio.wait_for(
                    repo.save_threshold_change(limit(13, 3)), timeout=5
                )
                assert other.override_id is not None
                same = asyncio.ensure_future(
                    repo.save_threshold_change(limit(7, 0.8))
                )
                done, _ = await asyncio.wait({same}, timeout=1)
                assert not done
            finally:
                await holder.execute(_THRESHOLD_SAVE_UNLOCK, 7)
        await asyncio.wait_for(same, timeout=5)
        assert [r["value"] for r in await active(7)] == [0.8]
    finally:
        await pool.execute(
            "DELETE FROM threshold_overrides WHERE camera_id = $1", camera
        )
        await pool.execute("DELETE FROM cameras WHERE camera_id = $1", camera)
        await pool.close()
