"""Tests for camera image health in Part 3 (story T1-19)."""

import asyncio
from datetime import datetime, timedelta, timezone
from uuid import UUID, uuid4

import pytest
from fastapi.testclient import TestClient

import main
from camera_health import RETENTION, CameraHealthMonitor, from_proto
from domain.models import (
    HEALTH_TYPES,
    CameraHealth,
    CameraHealthPeriod,
    HealthCondition,
)
from part1_part3 import part1_part3_pb2 as pb
from repositories.postgres_repo import PostgresRepo

CAMERA = UUID("00000000-0000-0000-0000-0000000000c1")
T0 = "2026-11-18T14:34:16.190Z"
T1 = "2026-11-18T14:49:11.114Z"


def message(camera_id=str(CAMERA), available=True, active=()):
    """A CameraHealth from Part 1 with these types active since T1."""
    return pb.CameraHealth(
        camera_id=camera_id,
        available=available,
        conditions=[
            pb.HealthCondition(
                type=t,
                active=t in active,
                changed_at=T1 if t in active else T0,
            )
            for t in HEALTH_TYPES
        ],
    )


class FakeRepo:
    def __init__(self, error=None):
        self.error = error
        self.reconciled = []
        self.cutoffs = []
        self.periods = []
        self.unseen = 0
        self.seen = []
        self.marked_all = []

    async def reconcile_camera_health(self, camera_id, conditions):
        if self.error:
            raise self.error
        self.reconciled.append((camera_id, list(conditions)))

    async def delete_camera_health_periods_ended_before(self, cutoff):
        self.cutoffs.append(cutoff)
        return 0

    async def get_camera_health_periods(self, camera_id=None, limit=100):
        if self.error:
            raise self.error
        self.periods_query = (camera_id, limit)
        return [p.model_copy() for p in self.periods]

    async def count_unseen_camera_health_periods(self):
        return self.unseen

    async def mark_camera_health_period_seen(self, period_id):
        self.seen.append(period_id)
        return period_id != UUID(int=0)

    async def mark_all_camera_health_periods_seen(self, up_to=None):
        if self.error:
            raise self.error
        self.marked_all.append(up_to)
        marked = [
            p
            for p in self.periods
            if not p.seen and (up_to is None or p.started_at <= up_to)
        ]
        for p in marked:
            p.seen = True
        self.unseen -= len(marked)
        return len(marked)


class FakeCall:
    """A SubscribeCameraHealth call that yields messages, then ends."""

    def __init__(self, messages, monitor=None):
        self._messages = list(messages)
        self.monitor = monitor
        self.connected_while_reading = []
        self.cancelled = False

    async def wait_for_connection(self):
        return None

    def __aiter__(self):
        return self

    async def __anext__(self):
        if self.monitor is not None:
            self.connected_while_reading.append(self.monitor.connected)
        if not self._messages:
            raise StopAsyncIteration
        return self._messages.pop(0)

    def cancel(self):
        self.cancelled = True


class FakeStub:
    def __init__(self, call):
        self.call = call

    def SubscribeCameraHealth(self, request):
        return self.call


# ============== from_proto ========================


def test_u1_19_01_message_becomes_state():
    # Act
    state = from_proto(message(active=("block",)))

    # Assert
    assert state.camera_id == CAMERA and state.available
    assert [c.type for c in state.conditions] == list(HEALTH_TYPES)
    block = state.conditions[0]
    assert block.active
    assert block.changed_at == datetime(
        2026, 11, 18, 14, 49, 11, 114000, tzinfo=timezone.utc
    )


def test_u1_19_03_unavailable_message_has_no_conditions():
    # Act
    state = from_proto(message(available=False))

    # Assert
    assert not state.available and state.conditions == []


@pytest.mark.parametrize("camera_id", ["", "camera2", "not-a-uuid"])
def test_u1_19_01_message_without_camera_uuid_is_ignored(camera_id):
    assert from_proto(message(camera_id=camera_id)) is None


def test_u1_19_01_unknown_type_is_dropped():
    # Arrange
    msg = message()
    msg.conditions.append(
        pb.HealthCondition(type="tilt", active=True, changed_at=T1)
    )

    # Act
    state = from_proto(msg)

    # Assert
    assert [c.type for c in state.conditions] == list(HEALTH_TYPES)


# ============== CameraHealthMonitor ========================


@pytest.mark.anyio
async def test_u1_19_04_available_state_is_stored():
    # Arrange
    repo = FakeRepo()
    monitor = CameraHealthMonitor(lambda: repo, stub=None)
    state = from_proto(message(active=("block",)))

    # Act
    await monitor.apply(state)

    # Assert
    assert monitor.states() == [state]
    assert repo.reconciled == [(CAMERA, state.conditions)]


@pytest.mark.anyio
async def test_u1_19_03_unavailable_state_closes_nothing():
    # Arrange: an unknown camera may still have the problem
    repo = FakeRepo()
    monitor = CameraHealthMonitor(lambda: repo, stub=None)

    # Act
    await monitor.apply(from_proto(message(available=False)))

    # Assert
    assert repo.reconciled == []
    assert not monitor.states()[0].available


@pytest.mark.anyio
async def test_u1_19_04_failed_write_keeps_the_state():
    # Arrange
    repo = FakeRepo(error=RuntimeError("database down"))
    monitor = CameraHealthMonitor(lambda: repo, stub=None)

    # Act
    await monitor.apply(from_proto(message(active=("blur",))))

    # Assert: shown now, stored by maintain_once later
    assert monitor.states()[0].conditions[2].active


@pytest.mark.anyio
async def test_u1_19_06_stream_applies_snapshot_and_clears_on_end():
    # Arrange
    repo = FakeRepo()
    monitor = CameraHealthMonitor(lambda: repo, stub=None)
    call = FakeCall([message(), message(active=("block",))], monitor)
    monitor._stub = FakeStub(call)

    # Act
    await monitor.follow_once()

    # Assert
    assert all(call.connected_while_reading)
    assert len(repo.reconciled) == 2
    assert repo.reconciled[1][1][0].active
    assert monitor.connected is False
    assert monitor.states() == []
    assert call.cancelled


@pytest.mark.anyio
async def test_u1_19_06_maintenance_stores_failed_states_deletes_old():
    # Arrange: the write fails while the database is down
    repo = FakeRepo(error=RuntimeError("database down"))
    monitor = CameraHealthMonitor(lambda: repo, stub=None)
    await monitor.apply(from_proto(message(active=("block",))))
    await monitor.apply(
        from_proto(message(camera_id=str(uuid4()), available=False))
    )
    repo.error = None
    now = datetime(2026, 12, 18, 12, 0, tzinfo=timezone.utc)

    # Act
    await monitor.maintain_once(now)
    await monitor.maintain_once(now)

    # Assert: stored once, the unavailable camera not at all
    assert [camera for camera, _ in repo.reconciled] == [CAMERA]
    assert repo.cutoffs == [now - RETENTION, now - RETENTION]
    assert RETENTION == timedelta(days=30)


class PeriodRepo:
    """Keeps periods by the rules of _END_EARLIER_HEALTH_PERIOD,
    _OPEN_HEALTH_PERIOD and _CLOSE_HEALTH_PERIOD. The next `failures`
    writes fail. A write for the camera in block_camera waits until
    release is set."""

    def __init__(self, failures=0):
        self.periods = []  # dicts: camera_id, type, started_at, ended_at
        self.failures = failures
        self.block_camera = None
        self.writing = asyncio.Event()
        self.release = asyncio.Event()

    async def reconcile_camera_health(self, camera_id, conditions):
        if self.failures:
            self.failures -= 1
            raise RuntimeError("database down")
        if camera_id == self.block_camera:
            self.block_camera = None
            self.writing.set()
            await self.release.wait()
        for c in conditions:
            same = [
                p
                for p in self.periods
                if p["camera_id"] == camera_id and p["type"] == c.type
            ]
            if c.active:
                for p in same:
                    if (
                        p["ended_at"] is None
                        and p["started_at"] < c.changed_at
                    ):
                        p["ended_at"] = c.changed_at
                if not any(
                    p["ended_at"] is None or p["started_at"] == c.changed_at
                    for p in same
                ):
                    self.periods.append(
                        {
                            "camera_id": camera_id,
                            "type": c.type,
                            "started_at": c.changed_at,
                            "ended_at": None,
                        }
                    )
            else:
                for p in same:
                    if p["ended_at"] is None:
                        p["ended_at"] = max(p["started_at"], c.changed_at)

    async def delete_camera_health_periods_ended_before(self, cutoff):
        return 0

    def of(self, camera_id, health_type):
        return [
            (p["started_at"], p["ended_at"])
            for p in self.periods
            if p["camera_id"] == camera_id and p["type"] == health_type
        ]


def at(text):
    return datetime.fromisoformat(text)


def blur_state(active, changed_at):
    """CAMERA with only blur set, changed at changed_at."""
    return CameraHealth(
        camera_id=CAMERA,
        available=True,
        conditions=[
            HealthCondition(
                type=t,
                active=active and t == "blur",
                changed_at=at(changed_at) if t == "blur" else at(T0),
            )
            for t in HEALTH_TYPES
        ],
    )


@pytest.mark.anyio
async def test_u1_19_04_maintenance_does_not_close_a_period_opened_meanwhile():
    # Arrange: two cameras without problems; camera 1's write failed,
    # and maintenance stops in the middle of writing it again
    other = UUID("00000000-0000-0000-0000-0000000000c2")
    repo = PeriodRepo()
    monitor = CameraHealthMonitor(lambda: repo, stub=None)
    await monitor.apply(from_proto(message(camera_id=str(other))))
    repo.failures = 1
    await monitor.apply(from_proto(message()))
    repo.block_camera = CAMERA
    maintenance = asyncio.create_task(monitor.maintain_once())
    await repo.writing.wait()

    # Act: blur starts on camera 2 while maintenance is still running
    blur = asyncio.create_task(
        monitor.apply(
            from_proto(message(camera_id=str(other), active=("blur",)))
        )
    )
    await asyncio.sleep(0)
    repo.release.set()
    await asyncio.gather(maintenance, blur)
    await monitor.maintain_once()

    # Assert: the blur period is still open
    assert repo.of(other, "blur") == [(at(T1), None)]


@pytest.mark.anyio
async def test_u1_19_04_failed_start_is_not_lost_when_the_type_stops():
    # Arrange: the database is down while blur starts and stops
    repo = PeriodRepo(failures=2)
    monitor = CameraHealthMonitor(lambda: repo, stub=None)
    await monitor.apply(blur_state(True, "2026-11-20T10:00:00Z"))
    await monitor.apply(blur_state(False, "2026-11-20T10:02:00Z"))
    assert repo.periods == []

    # Act: the database is back
    await monitor.maintain_once()

    # Assert: the period is stored with its start and end
    assert repo.of(CAMERA, "blur") == [
        (at("2026-11-20T10:00:00Z"), at("2026-11-20T10:02:00Z"))
    ]


@pytest.mark.anyio
async def test_u1_19_06_a_restart_missed_while_disconnected_is_a_new_period():
    # Arrange: blur started at 10:00; then the stream broke, and blur
    # stopped and started again before Part 1's snapshot came
    repo = PeriodRepo()
    monitor = CameraHealthMonitor(lambda: repo, stub=None)
    await monitor.apply(blur_state(True, "2026-11-20T10:00:00Z"))

    # Act: the snapshot after reconnecting, twice as after a restart
    await monitor.apply(blur_state(True, "2026-11-20T10:07:00Z"))
    await monitor.apply(blur_state(True, "2026-11-20T10:07:00Z"))

    # Assert: the first period ends at the latest at the new start, and
    # the new start has its own period
    assert repo.of(CAMERA, "blur") == [
        (at("2026-11-20T10:00:00Z"), at("2026-11-20T10:07:00Z")),
        (at("2026-11-20T10:07:00Z"), None),
    ]


@pytest.mark.anyio
async def test_u1_19_04_no_repository_is_not_an_error():
    # Arrange
    monitor = CameraHealthMonitor(lambda: None, stub=None)

    # Act
    await monitor.apply(from_proto(message(active=("block",))))
    await monitor.maintain_once()

    # Assert
    assert monitor.states()[0].available


# ============== Repository ========================


class RecordingConnection:
    def __init__(self):
        self.executed = []

    async def execute(self, query, *args):
        self.executed.append((query, args))

    def transaction(self):
        return _NullContext()


class _NullContext:
    async def __aenter__(self):
        return self

    async def __aexit__(self, *exc):
        return False


class RecordingPool:
    def __init__(self, rows=None, status="DELETE 0"):
        self.connection = RecordingConnection()
        self.rows = rows or []
        self.status = status
        self.query = None
        self.args = None

    def acquire(self):
        pool = self

        class _Acquire:
            async def __aenter__(self):
                return pool.connection

            async def __aexit__(self, *exc):
                return False

        return _Acquire()

    async def fetch(self, query, *args):
        self.query, self.args = query, args
        return self.rows

    async def fetchrow(self, query, *args):
        self.query, self.args = query, args
        return self.rows[0] if self.rows else None

    async def fetchval(self, query, *args):
        self.query, self.args = query, args
        return 3

    async def execute(self, query, *args):
        self.query, self.args = query, args
        return self.status


@pytest.mark.anyio
async def test_u1_19_04_active_type_opens_and_inactive_closes_a_period():
    # Arrange
    pool = RecordingPool()
    repo = PostgresRepo(pool)
    state = from_proto(message(active=("block",)))

    # Act
    await repo.reconcile_camera_health(CAMERA, state.conditions)

    # Assert: an active type ends an earlier open period, then opens
    executed = pool.connection.executed
    assert len(executed) == len(HEALTH_TYPES) + 1
    block_args = (CAMERA, "block", state.conditions[0].changed_at)
    end_query, end_args = executed[0]
    assert "SET ended_at = $3" in end_query
    assert "started_at < $3" in end_query
    assert end_args == block_args
    open_query, open_args = executed[1]
    assert "INSERT INTO camera_health_periods" in open_query
    assert open_args == block_args
    for query, args in executed[2:]:
        assert "SET ended_at = GREATEST(started_at, $3)" in query
        assert args[2] == state.conditions[1].changed_at


@pytest.mark.anyio
async def test_u1_19_05_periods_are_newest_first():
    # Arrange
    pool = RecordingPool()

    # Act
    await PostgresRepo(pool).get_camera_health_periods(CAMERA, 20)

    # Assert
    assert "ORDER BY started_at DESC" in pool.query
    assert pool.args == (CAMERA, 20)


@pytest.mark.anyio
async def test_u1_19_12_delete_returns_number_of_periods():
    # Arrange
    pool = RecordingPool(status="DELETE 4")
    cutoff = datetime(2026, 10, 19, tzinfo=timezone.utc)

    # Act
    deleted = await PostgresRepo(
        pool
    ).delete_camera_health_periods_ended_before(cutoff)

    # Assert
    assert deleted == 4
    assert "ended_at < $1" in pool.query and pool.args == (cutoff,)


@pytest.mark.anyio
async def test_u1_19_10_seen_keeps_the_first_time():
    # Arrange
    pool = RecordingPool(rows=[{"period_id": uuid4()}])

    # Act
    found = await PostgresRepo(pool).mark_camera_health_period_seen(uuid4())

    # Assert
    assert found
    assert "COALESCE(seen_at, now())" in pool.query


@pytest.mark.anyio
async def test_u1_19_10_mark_all_seen_has_no_limit_and_counts():
    # Arrange: more unseen periods than the 50 the bell lists
    pool = RecordingPool(status="UPDATE 120")

    # Act
    marked = await PostgresRepo(pool).mark_all_camera_health_periods_seen()

    # Assert: only unseen periods change, so a seen_at is never replaced
    assert marked == 120
    assert "SET seen_at = now()" in pool.query
    assert "WHERE seen_at IS NULL" in pool.query
    assert "LIMIT" not in pool.query and "started_at" not in pool.query
    assert pool.args == ()


@pytest.mark.anyio
async def test_u1_19_10_mark_all_seen_up_to_a_start_time():
    # Arrange
    pool = RecordingPool(status="UPDATE 0")
    up_to = datetime(2026, 11, 18, 10, 30, tzinfo=timezone.utc)

    # Act
    marked = await PostgresRepo(pool).mark_all_camera_health_periods_seen(
        up_to
    )

    # Assert
    assert marked == 0
    assert "WHERE seen_at IS NULL AND started_at <= $1" in pool.query
    assert pool.args == (up_to,)


# ============== Endpoints ========================

client = TestClient(main.app)


def period(**overrides):
    values = {
        "period_id": uuid4(),
        "camera_id": CAMERA,
        "health_type": "block",
        "started_at": datetime(2026, 11, 18, 10, 30, tzinfo=timezone.utc),
        "ended_at": datetime(2026, 11, 18, 11, 0, tzinfo=timezone.utc),
        "seen": False,
    }
    values.update(overrides)
    return CameraHealthPeriod(**values)


@pytest.fixture
def labels(monkeypatch):
    monkeypatch.setattr(
        main,
        "configured_camera_labels",
        lambda: {str(CAMERA): {"name": "Camera 2", "location": "Office"}},
    )


def test_u1_19_02_current_health_with_camera_names(monkeypatch, labels):
    # Arrange
    monitor = CameraHealthMonitor(lambda: None, stub=None)
    monitor._states[CAMERA] = from_proto(message(active=("block",)))
    monitor._connected = True
    monkeypatch.setattr(main, "camera_health_monitor", monitor)

    # Act
    response = client.get("/camera-health")

    # Assert
    assert response.status_code == 200
    body = response.json()
    assert body["connected"] is True
    camera = body["cameras"][0]
    assert camera["camera_name"] == "Camera 2"
    assert camera["available"] is True
    assert camera["conditions"][0] == {
        "type": "block",
        "active": True,
        "changed_at": "2026-11-18T14:49:11.114000Z",
    }


def test_u1_19_03_without_monitor_nothing_is_known(monkeypatch):
    # Arrange
    monkeypatch.setattr(main, "camera_health_monitor", None)

    # Act
    response = client.get("/camera-health")

    # Assert
    assert response.json() == {"connected": False, "cameras": []}


def test_u1_19_05_periods_of_a_camera(monkeypatch, labels):
    # Arrange
    repo = FakeRepo()
    repo.periods = [period(ended_at=None)]
    monkeypatch.setattr(main, "pg_repo", repo)

    # Act
    response = client.get(f"/camera-health/periods?camera_id={CAMERA}")

    # Assert
    assert response.status_code == 200
    assert repo.periods_query == (CAMERA, 100)
    body = response.json()[0]
    assert body["camera_name"] == "Camera 2"
    assert body["ended_at"] is None


def test_u1_19_09_notifications_have_unseen_count(monkeypatch, labels):
    # Arrange
    repo = FakeRepo()
    repo.periods = [period(), period(seen=True)]
    repo.unseen = 1
    monkeypatch.setattr(main, "pg_repo", repo)

    # Act
    response = client.get("/camera-health/notifications")

    # Assert
    assert response.status_code == 200
    body = response.json()
    assert body["unseen_count"] == 1
    assert [p["seen"] for p in body["periods"]] == [False, True]
    assert repo.periods_query == (None, 50)


def test_u1_19_10_mark_period_seen(monkeypatch):
    # Arrange
    repo = FakeRepo()
    monkeypatch.setattr(main, "pg_repo", repo)
    period_id = uuid4()

    # Act
    response = client.put(f"/camera-health/periods/{period_id}/seen")

    # Assert
    assert response.status_code == 204
    assert repo.seen == [period_id]


def test_u1_19_10_mark_all_seen_clears_periods_beyond_the_list(
    monkeypatch, labels
):
    # Arrange: 60 unseen periods, of which the bell lists the newest 50
    repo = FakeRepo()
    start = datetime(2026, 11, 18, 10, 0, tzinfo=timezone.utc)
    repo.periods = [
        period(started_at=start + timedelta(minutes=i)) for i in range(60)
    ]
    repo.unseen = 60
    monkeypatch.setattr(main, "pg_repo", repo)

    # Act
    response = client.put("/camera-health/periods/seen")

    # Assert
    assert response.status_code == 204
    assert repo.marked_all == [None]
    body = client.get("/camera-health/notifications").json()
    assert body["unseen_count"] == 0


def test_u1_19_10_mark_all_seen_keeps_a_newer_period_unseen(
    monkeypatch, labels
):
    # Arrange: the list was shown before the newer period started
    repo = FakeRepo()
    shown = period()
    newer = period(started_at=shown.started_at + timedelta(seconds=1))
    repo.periods = [newer, shown]
    repo.unseen = 2
    monkeypatch.setattr(main, "pg_repo", repo)

    # Act
    response = client.put(
        "/camera-health/periods/seen",
        params={"up_to": shown.started_at.isoformat()},
    )

    # Assert
    assert response.status_code == 204
    assert repo.marked_all == [shown.started_at]
    body = client.get("/camera-health/notifications").json()
    assert body["unseen_count"] == 1
    assert [p["seen"] for p in body["periods"]] == [False, True]


def test_u1_19_10_mark_all_seen_rejects_a_bad_time(monkeypatch):
    # Arrange
    repo = FakeRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    # Act
    response = client.put("/camera-health/periods/seen?up_to=yesterday")

    # Assert
    assert response.status_code == 422
    assert repo.marked_all == []


def test_u1_19_10_mark_all_seen_database_error_is_503(monkeypatch):
    # Arrange
    monkeypatch.setattr(main, "pg_repo", FakeRepo(error=RuntimeError("x")))

    # Act
    response = client.put("/camera-health/periods/seen")

    # Assert
    assert response.status_code == 503


def test_u1_19_10_mark_all_seen_without_database_is_503(monkeypatch):
    monkeypatch.setattr(main, "pg_repo", None)
    assert client.put("/camera-health/periods/seen").status_code == 503


def test_u1_19_10_unknown_period_is_404(monkeypatch):
    # Arrange
    monkeypatch.setattr(main, "pg_repo", FakeRepo())

    # Act
    response = client.put(f"/camera-health/periods/{UUID(int=0)}/seen")

    # Assert
    assert response.status_code == 404


@pytest.mark.parametrize(
    "path",
    ["/camera-health/periods", "/camera-health/notifications"],
)
def test_u1_19_05_database_errors_are_503(monkeypatch, path):
    # Arrange
    monkeypatch.setattr(main, "pg_repo", FakeRepo(error=RuntimeError("x")))

    # Act
    response = client.get(path)

    # Assert
    assert response.status_code == 503


def test_u1_19_05_without_database_is_503(monkeypatch):
    monkeypatch.setattr(main, "pg_repo", None)
    assert client.get("/camera-health/notifications").status_code == 503


def test_u1_19_02_health_conditions_keep_type_order():
    # A guard that the dashboard's order is the documented one
    assert HEALTH_TYPES == (
        "block",
        "redirect",
        "blur",
        "underexposure",
        "unsuitability",
    )
    assert (
        CameraHealth(
            camera_id=CAMERA,
            available=True,
            conditions=[
                HealthCondition(type="block", active=False, changed_at=T0)
            ],
        )
        .conditions[0]
        .type
        == "block"
    )
