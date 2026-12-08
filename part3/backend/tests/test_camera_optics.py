"""Camera zoom and focus from the dashboard (story T1-21, AD-18)."""

import asyncio
import json
import os
from datetime import datetime, timedelta, timezone
from uuid import UUID, uuid4

import pytest
from fastapi.testclient import TestClient

import main
from camera_optics import CameraOpticsLink, ViewChanges, from_proto, to_proto
from domain.camera_optics import (
    ActualOptics,
    DesiredOptics,
    LineToCheck,
    ViewChange,
    ZoneToCheck,
    is_pending,
    view_change,
    zoom_unchanged,
)
from domain.zone_input import ZoneSave
from domain.zone_save import UnknownCameraError
from part1_part3 import part1_part3_pb2 as pb
from repositories.postgres_repo import PostgresRepo

CAMERA = UUID("00000000-0000-0000-0000-0000000000c2")
T0 = datetime(2026, 11, 24, 12, 0, tzinfo=timezone.utc)
ZONE = UUID("00000000-0000-0000-0000-00000000020e")
LINE = UUID("00000000-0000-0000-0000-00000000011e")

client = TestClient(main.app)


def desired(**values):
    return DesiredOptics(
        **{
            "camera_id": CAMERA,
            "magnification": None,
            "focus_position": None,
            "focus_request_id": 0,
            "focus_request": None,
            "updated_at": T0,
            **values,
        }
    )


def actual(**values):
    return ActualOptics(
        **{
            "camera_id": CAMERA,
            "available": True,
            "zoom_supported": True,
            "magnification": 1.28,
            "max_magnification": 2.4133,
            "focus_position": 0.63,
            **values,
        }
    )


# ============== The contract ==========================================


def test_u1_21_06_the_desired_optics_of_every_camera_go_to_part_1():
    # Arrange
    other = uuid4()
    cameras = [
        desired(magnification=1.5, focus_request_id=3, focus_request="reset"),
        desired(camera_id=other, updated_at=T0 + timedelta(seconds=5)),
    ]

    # Act
    config = to_proto(cameras)

    # Assert: the newest change is the version; unset stays unset
    assert config.version == int(
        (T0 + timedelta(seconds=5)).timestamp() * 1000
    )
    first, second = config.cameras
    assert first.camera_id == str(CAMERA) and first.magnification == 1.5
    assert first.focus_request == pb.FOCUS_REQUEST_RESET
    assert first.focus_request_id == 3
    assert not first.HasField("focus_position")
    assert not second.HasField("magnification")
    assert second.focus_request == pb.FOCUS_REQUEST_UNSPECIFIED


def test_u1_21_11_each_camera_carries_its_own_version():
    # Arrange: the same zoom set again later gets a newer version
    other = uuid4()
    cameras = [
        desired(magnification=1.5, updated_at=T0 + timedelta(seconds=9)),
        desired(camera_id=other, updated_at=T0),
    ]

    # Act
    first, second = to_proto(cameras).cameras

    # Assert
    assert first.version == int((T0 + timedelta(seconds=9)).timestamp() * 1000)
    assert second.version == int(T0.timestamp() * 1000)


def test_u1_21_06_no_optics_ever_set_is_version_0():
    assert to_proto([]).version == 0


def test_u1_21_05_actual_optics_from_part_1():
    got = from_proto(
        pb.CameraOptics(
            camera_id=str(CAMERA),
            available=True,
            zoom_supported=True,
            magnification=1.5,
            zoom_moving=True,
            applied_version=7,
            done_focus_request_id=2,
            error="Focus not found (1300)",
        )
    )
    assert got.magnification == 1.5 and got.zoom_moving
    assert got.focus_position is None and got.max_magnification is None
    assert (got.applied_version, got.done_focus_request_id) == (7, 2)
    assert got.error == "Focus not found (1300)"
    assert from_proto(pb.CameraOptics(camera_id="not-a-uuid")) is None


def test_u1_21_05_a_change_is_pending_until_the_camera_has_done_it():
    wanted = desired(magnification=1.5, focus_request_id=2)
    assert is_pending(
        wanted,
        actual(applied_version=wanted.version - 1, done_focus_request_id=2),
    )
    assert is_pending(
        wanted, actual(applied_version=wanted.version, done_focus_request_id=1)
    )
    assert not is_pending(
        wanted, actual(applied_version=wanted.version, done_focus_request_id=2)
    )
    assert not is_pending(wanted, actual(available=False))
    assert not is_pending(None, actual())


# ============== The link to Part 1 ====================================


class FakeCall:
    def __init__(self, messages):
        self._messages = list(messages)
        self.cancelled = False

    async def wait_for_connection(self):
        return None

    def __aiter__(self):
        return self

    async def __anext__(self):
        await asyncio.sleep(0)
        if not self._messages:
            raise StopAsyncIteration
        return self._messages.pop(0)

    def cancel(self):
        self.cancelled = True


class FakeStub:
    def __init__(self, call=None):
        self.call = call
        self.sent = []

    async def ReplaceCameraOptics(self, config, timeout=None):
        self.sent.append(config)
        return pb.ReplaceCameraOpticsResponse(applied_version=config.version)

    def SubscribeCameraOptics(self, request):
        return self.call


@pytest.mark.anyio
async def test_u1_21_06_a_new_subscription_sends_the_desired_optics_again():
    # Arrange: Part 1 restarted, so the stream opens again
    call = FakeCall(
        [
            pb.CameraOptics(
                camera_id=str(CAMERA), available=True, magnification=1.5
            )
        ]
    )
    stub = FakeStub(call)

    async def load():
        return [desired(magnification=1.5)]

    link = CameraOpticsLink(load, stub)
    seen = []
    link._actual = _Recording(link._actual, seen, link)

    # Act
    await link.follow_once()
    await link.wait()

    # Assert: sent to Part 1, the camera followed while connected, and
    # forgotten once the stream ended
    assert len(stub.sent) == 1 and stub.sent[0].cameras[0].magnification == 1.5
    assert seen == [(True, 1.5)]
    assert call.cancelled and not link.connected
    assert link.actual(CAMERA) is None


class _Recording(dict):
    def __init__(self, data, seen, link):
        super().__init__(data)
        self.seen = seen
        self.link = link

    def __setitem__(self, key, value):
        self.seen.append((self.link.connected, value.magnification))
        super().__setitem__(key, value)


@pytest.mark.anyio
async def test_u1_21_06_part_1_unavailable_is_retried():
    import grpc

    class Unavailable(grpc.aio.AioRpcError):
        def __init__(self):
            super().__init__(grpc.StatusCode.UNAVAILABLE, None, None, "down")

    class FlakyStub(FakeStub):
        async def ReplaceCameraOptics(self, config, timeout=None):
            self.sent.append(config)
            if len(self.sent) == 1:
                raise Unavailable()
            return pb.ReplaceCameraOpticsResponse(
                applied_version=config.version
            )

    async def load():
        return [desired(magnification=2.0)]

    stub = FlakyStub()
    link = CameraOpticsLink(load, stub, retry_interval=0)
    link.notify_changed()
    await link.wait()
    assert len(stub.sent) == 2


# ============== The API ===============================================


class FakeRepo:
    """The camera has the zone Door and the line Gate; unchecked holds
    those that need a check after the zoom."""

    def __init__(self, optics=None, need_check=False):
        self.optics = optics
        self.zones = {ZONE: "Door"}
        self.lines = {LINE: "Gate"}
        self.unchecked = set()
        self.need_check = need_check
        self.calls = []

    @property
    def need_check(self):
        return bool(self.unchecked)

    @need_check.setter
    def need_check(self, value):
        self.unchecked = set(self.zones) | set(self.lines) if value else set()

    async def get_camera_optics(self, camera_id):
        return self.optics

    async def get_view_change(self, camera_id):
        if not self.unchecked:
            return ViewChange()
        return ViewChange(
            changed_at=T0,
            zones=[
                ZoneToCheck(zone_id=i, name=n)
                for i, n in self.zones.items()
                if i in self.unchecked
            ],
            lines=[
                LineToCheck(line_id=i, name=n)
                for i, n in self.lines.items()
                if i in self.unchecked
            ],
        )

    async def set_camera_zoom(self, camera_id, magnification):
        self.calls.append(("zoom", magnification))
        self.optics = desired(magnification=magnification)
        return self.optics

    async def set_camera_focus(self, camera_id, position):
        self.calls.append(("focus", position))
        return desired(focus_position=position)

    async def request_camera_focus(self, camera_id, kind):
        self.calls.append((kind,))
        return desired(focus_request=kind, focus_request_id=1)

    async def mark_zones_checked(self, camera_id):
        self.calls.append(("checked",))
        self.need_check = False

    async def mark_zone_checked(self, camera_id, zone_id):
        self.calls.append(("checked", zone_id))
        self.unchecked.discard(zone_id)
        return zone_id in self.zones

    async def mark_line_checked(self, camera_id, line_id):
        self.calls.append(("checked", line_id))
        self.unchecked.discard(line_id)
        return line_id in self.lines


class FakeLink:
    def __init__(self, optics=None, connected=True):
        self.optics = optics
        self.connected = connected
        self.notified = 0

    def actual(self, camera_id):
        return self.optics

    def notify_changed(self):
        self.notified += 1


class FakeViewChanges:
    def __init__(self):
        self.changed_calls = []

    def changed(self, camera_id, before=None):
        self.changed_calls.append((camera_id, before))


@pytest.fixture
def optics_on(monkeypatch):
    repo, link = FakeRepo(), FakeLink(actual())
    monkeypatch.setattr(main, "pg_repo", repo)
    monkeypatch.setattr(main, "camera_optics_link", link)
    monkeypatch.setattr(main, "camera_view_changes", FakeViewChanges())
    monkeypatch.setattr(main.config, "camera_optics_enabled", True)
    return repo, link


def test_u1_21_13_zoom_and_focus_are_off_by_default(monkeypatch):
    monkeypatch.setattr(main, "pg_repo", FakeRepo())
    monkeypatch.setattr(main, "camera_optics_link", None)
    monkeypatch.setattr(main.config, "camera_optics_enabled", False)
    assert main.Config.camera_optics_enabled is False

    response = client.get(f"/cameras/{CAMERA}/optics")
    zoom = client.put(
        f"/cameras/{CAMERA}/optics/zoom",
        json={"magnification": 1.5, "confirmed": True},
    )

    assert response.status_code == 200 and response.json()["enabled"] is False
    assert zoom.status_code == 409 and "turned off" in zoom.json()["detail"]


def test_u1_21_13_zones_are_not_marked_checked_when_turned_off(
    monkeypatch,
):
    repo = FakeRepo(need_check=True)
    monkeypatch.setattr(main, "pg_repo", repo)
    monkeypatch.setattr(main, "camera_optics_link", None)
    monkeypatch.setattr(main.config, "camera_optics_enabled", False)

    response = client.post(f"/cameras/{CAMERA}/zones/checked")

    assert response.status_code == 409
    assert "turned off" in response.json()["detail"]
    assert repo.calls == []


def test_u1_21_05_the_controls_show_the_camera_actual_optics(optics_on):
    response = client.get(f"/cameras/{CAMERA}/optics").json()
    assert (
        response["enabled"] and response["connected"] and response["available"]
    )
    assert (
        response["magnification"],
        response["max_magnification"],
        response["focus_position"],
    ) == (
        1.28,
        2.4133,
        0.63,
    )
    assert response["zones_need_check"] is False


def test_u1_21_07_a_zoom_needs_confirmation(optics_on):
    repo, link = optics_on
    response = client.put(
        f"/cameras/{CAMERA}/optics/zoom", json={"magnification": 1.5}
    )
    assert (
        response.status_code == 422
        and "zones, lines and baselines" in response.json()["detail"]
    )
    assert repo.calls == [] and link.notified == 0


def test_u1_21_01_a_confirmed_zoom_is_stored_and_sent(optics_on):
    # Arrange
    repo, link = optics_on

    # Act
    response = client.put(
        f"/cameras/{CAMERA}/optics/zoom",
        json={"magnification": 1.5, "confirmed": True},
    )

    # Assert: stored and sent to Part 1; the zoom it replaces is kept
    # for the view change, which waits until the camera zoomed
    assert response.status_code == 200
    assert repo.calls == [("zoom", 1.5)]
    assert link.notified == 1
    assert main.camera_view_changes.changed_calls == [(CAMERA, 1.28)]
    body = response.json()
    assert (
        body["desired_magnification"] == 1.5
        and body["zones_need_check"] is False
    )


def test_u1_21_03_a_focus_change_makes_the_view_be_read_again(optics_on):
    # A focus change gives the camera a new version, so the stored
    # optics are read again for the next report.
    client.put(f"/cameras/{CAMERA}/optics/focus", json={"position": 0.4})
    assert main.camera_view_changes.changed_calls == [(CAMERA, None)]


def test_u1_21_07_a_zoom_to_the_current_zoom_changes_nothing(optics_on):
    # Arrange: the camera is at 1.28x
    repo, link = optics_on

    # Act: confirmed, and not even confirmed
    confirmed = client.put(
        f"/cameras/{CAMERA}/optics/zoom",
        json={"magnification": 1.285, "confirmed": True},
    )
    unconfirmed = client.put(
        f"/cameras/{CAMERA}/optics/zoom", json={"magnification": 1.28}
    )

    # Assert: no new view, nothing stored or sent, zones not marked
    assert confirmed.status_code == unconfirmed.status_code == 200
    assert repo.calls == [] and link.notified == 0
    assert confirmed.json()["zones_need_check"] is False


def test_u1_21_07_the_same_zoom_is_judged_by_the_camera_and_the_dashboard():
    at_128 = actual(magnification=1.28)
    assert zoom_unchanged(1.28, None, at_128)
    assert zoom_unchanged(1.29, desired(magnification=1.28), at_128)
    assert not zoom_unchanged(1.30, None, at_128)
    # Still on its way to 1.5x: going back to 1.28x is a change
    assert not zoom_unchanged(1.28, desired(magnification=1.5), at_128)
    # Nothing known about the zoom: treated as a change
    assert not zoom_unchanged(1.28, None, actual(magnification=None))


def test_u1_21_01_a_zoom_beyond_the_camera_range_is_refused(optics_on):
    response = client.put(
        f"/cameras/{CAMERA}/optics/zoom",
        json={"magnification": 3, "confirmed": True},
    )
    assert response.status_code == 422 and "2.41" in response.json()["detail"]
    assert (
        client.put(
            f"/cameras/{CAMERA}/optics/zoom",
            json={"magnification": 0.5, "confirmed": True},
        ).status_code
        == 422
    )


@pytest.mark.parametrize(
    "optics, connected, reason",
    [
        (actual(available=False), True, "cannot be reached"),
        (actual(zoom_supported=False), True, "no zoom lens"),
        (None, True, "not known"),
        (actual(), False, "not known"),
    ],
)
def test_u1_21_10_controls_that_cannot_work_say_why(
    monkeypatch, optics, connected, reason
):
    monkeypatch.setattr(main, "pg_repo", FakeRepo())
    monkeypatch.setattr(
        main, "camera_optics_link", FakeLink(optics, connected)
    )
    monkeypatch.setattr(main.config, "camera_optics_enabled", True)
    response = client.post(f"/cameras/{CAMERA}/optics/autofocus")
    assert response.status_code == 409 and reason in response.json()["detail"]


def test_u1_21_03_a_manual_focus_is_stored_and_sent(optics_on):
    repo, link = optics_on
    response = client.put(
        f"/cameras/{CAMERA}/optics/focus", json={"position": 0.4}
    )
    assert (
        response.status_code == 200
        and repo.calls == [("focus", 0.4)]
        and link.notified == 1
    )
    assert (
        client.put(
            f"/cameras/{CAMERA}/optics/focus", json={"position": 1.4}
        ).status_code
        == 422
    )


@pytest.mark.parametrize(
    "path, kind", [("autofocus", "autofocus"), ("reset-focus", "reset")]
)
def test_u1_21_02_autofocus_and_reset_focus_are_asked_for(
    optics_on, path, kind
):
    repo, link = optics_on
    response = client.post(f"/cameras/{CAMERA}/optics/{path}")
    assert (
        response.status_code == 200
        and repo.calls == [(kind,)]
        and link.notified == 1
    )


def test_u1_21_08_zones_still_fitting_are_marked_checked(optics_on):
    repo, _ = optics_on
    repo.need_check = True
    response = client.post(f"/cameras/{CAMERA}/zones/checked")
    assert response.status_code == 200
    assert response.json()["zones_need_check"] is False


def test_u1_21_08_the_dashboard_marks_zones_checked_through_nginx(optics_on):
    """The dashboard's own POST, from an Origin on its host, works."""
    repo, _ = optics_on
    repo.need_check = True

    response = client.post(
        f"/cameras/{CAMERA}/zones/checked",
        headers={"Origin": "http://testserver:8080"},
    )

    assert response.status_code == 200
    assert repo.calls == [("checked",)]


def test_u1_21_08_another_site_cannot_mark_zones_checked(optics_on):
    """A form on another site cannot clear the warning."""
    repo, _ = optics_on
    repo.need_check = True

    response = client.post(
        f"/cameras/{CAMERA}/zones/checked",
        headers={"Origin": "https://evil.example"},
    )

    assert response.status_code == 403
    assert repo.calls == []
    assert repo.need_check is True


def test_u1_21_08_after_a_zoom_each_zone_and_line_is_marked(optics_on):
    repo, _ = optics_on
    repo.need_check = True

    body = client.get(f"/cameras/{CAMERA}/optics").json()

    assert body["zones_need_check"] is True
    assert body["zones_to_check"] == [{"zone_id": str(ZONE), "name": "Door"}]
    assert body["lines_to_check"] == [{"line_id": str(LINE), "name": "Gate"}]


@pytest.mark.parametrize(
    "path, checked, still_marked",
    [
        (f"zones/{ZONE}/checked", ZONE, "lines_to_check"),
        (f"lines/{LINE}/checked", LINE, "zones_to_check"),
    ],
)
def test_u1_21_08_confirming_one_item_keeps_the_others_marked(
    optics_on, path, checked, still_marked
):
    # Arrange: a zoom marked the zone Door and the line Gate
    repo, _ = optics_on
    repo.need_check = True

    # Act: confirm one of them
    response = client.post(f"/cameras/{CAMERA}/{path}")

    # Assert: only that one is checked; the camera still needs a check
    assert response.status_code == 200
    assert repo.calls == [("checked", checked)]
    body = response.json()
    assert body["zones_need_check"] is True
    assert len(body[still_marked]) == 1
    assert len(body["zones_to_check"]) + len(body["lines_to_check"]) == 1


def test_u1_21_08_confirming_both_items_clears_the_camera(optics_on):
    repo, _ = optics_on
    repo.need_check = True

    client.post(f"/cameras/{CAMERA}/zones/{ZONE}/checked")
    body = client.post(f"/cameras/{CAMERA}/lines/{LINE}/checked").json()

    assert body["zones_need_check"] is False
    assert body["zones_to_check"] == [] and body["lines_to_check"] == []


@pytest.mark.parametrize("kind", ["zones", "lines"])
def test_u1_21_08_confirming_an_unknown_item_is_404(optics_on, kind):
    repo, _ = optics_on
    repo.need_check = True

    response = client.post(f"/cameras/{CAMERA}/{kind}/{uuid4()}/checked")

    assert response.status_code == 404
    assert repo.need_check is True


@pytest.mark.parametrize(
    "path", [f"zones/{ZONE}/checked", f"lines/{LINE}/checked"]
)
def test_u1_21_13_one_item_is_not_marked_checked_when_turned_off(
    monkeypatch, path
):
    repo = FakeRepo(need_check=True)
    monkeypatch.setattr(main, "pg_repo", repo)
    monkeypatch.setattr(main, "camera_optics_link", None)
    monkeypatch.setattr(main.config, "camera_optics_enabled", False)

    response = client.post(f"/cameras/{CAMERA}/{path}")

    assert response.status_code == 409
    assert repo.calls == []


@pytest.mark.parametrize(
    "path", [f"zones/{ZONE}/checked", f"lines/{LINE}/checked"]
)
def test_u1_21_08_another_site_cannot_confirm_one_item(optics_on, path):
    repo, _ = optics_on
    repo.need_check = True

    response = client.post(
        f"/cameras/{CAMERA}/{path}",
        headers={"Origin": "https://evil.example"},
    )

    assert response.status_code == 403
    assert repo.calls == [] and repo.need_check is True


def test_u1_21_10_an_unknown_camera_is_404(optics_on, monkeypatch):
    repo, _ = optics_on

    async def unknown(*_):
        raise UnknownCameraError(CAMERA)

    monkeypatch.setattr(repo, "request_camera_focus", unknown)
    assert (
        client.post(f"/cameras/{CAMERA}/optics/autofocus").status_code == 404
    )


@pytest.mark.parametrize(
    "method, path, body",
    [
        ("GET", "optics", None),
        ("PUT", "optics/zoom", {"magnification": 1.5, "confirmed": True}),
        # Even a zoom that changes nothing reads what was set.
        ("PUT", "optics/zoom", {"magnification": 1.28, "confirmed": False}),
    ],
)
def test_a_database_error_reading_the_optics_is_503(
    optics_on, monkeypatch, method, path, body
):
    # Arrange
    repo, link = optics_on

    async def broken(*_):
        raise RuntimeError("connection lost")

    monkeypatch.setattr(repo, "get_camera_optics", broken)

    # Act
    response = client.request(method, f"/cameras/{CAMERA}/{path}", json=body)

    # Assert
    assert response.status_code == 503
    assert response.json() == {"detail": "Could not load zoom and focus"}
    assert repo.calls == [] and link.notified == 0


# ============== PostgreSQL ============================================


@pytest.mark.anyio
async def test_u1_21_08_postgres_stores_zoom_focus_and_view_changes():
    """Zoom, focus and view changes on real tables, rolled back."""
    import asyncpg

    dsn = os.environ.get("TEST_POSTGRES_DSN")
    if not dsn:
        pytest.skip("Set TEST_POSTGRES_DSN to run PostgreSQL coverage")
    connection = await asyncpg.connect(dsn)
    if not await connection.fetchval(
        "SELECT to_regclass('public.camera_optics') IS NOT NULL"
    ):
        await connection.close()
        pytest.skip("Migration 000030 is not applied")
    transaction = connection.transaction()
    try:
        await transaction.start()
        camera = await connection.fetchval(
            "INSERT INTO cameras (name) VALUES ('Optics test')"
            " RETURNING camera_id"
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
            execute = connection.execute

        repo = PostgresRepo(OneConnection())

        # No zoom yet: nothing to check
        assert await repo.get_camera_optics(camera) is None
        assert await repo.get_view_change(camera) == ViewChange()

        # A manual focus, then a zoom, which clears it (autofocus)
        focused = await repo.set_camera_focus(camera, 0.4)
        assert focused.focus_position == 0.4 and focused.magnification is None
        zoomed = await repo.set_camera_zoom(camera, 1.5)
        assert zoomed.magnification == 1.5 and zoomed.focus_position is None
        assert zoomed.version >= focused.version
        # Not a new view until the camera has zoomed
        assert await repo.get_view_change(camera) == ViewChange()
        assert await repo.get_recorded_zoom(camera) is None
        await repo.add_view_change(camera, 1.28, 1.5)
        assert await repo.get_recorded_zoom(camera) == 1.5
        view = await repo.get_view_change(camera)
        # Without zones or lines there is nothing to check
        assert view.changed_at is not None
        assert view.zones == [] and view.lines == []

        # Two zones and a line drawn before the zoom. The test runs in
        # one transaction, where now() is the zoom's changed_at, so they
        # are drawn an hour earlier.
        triangle = [{"x": 0, "y": 0}, {"x": 1, "y": 0}, {"x": 1, "y": 1}]

        async def drawn_before(kind, name, shape):
            item = await connection.fetchval(
                f"INSERT INTO {kind}s (camera_id, channel_id, name)"
                f" VALUES ($1, '1', $2) RETURNING {kind}_id",
                camera,
                name,
            )
            column = "polygon" if kind == "zone" else "points"
            await connection.execute(
                f"INSERT INTO {kind}_versions"
                f" ({kind}_id, version_number, {column}, valid_from)"
                " VALUES ($1, 1, $2::jsonb, now() - interval '1 hour')",
                item,
                json.dumps(shape),
            )
            return item

        zone = await drawn_before("zone", "Door", triangle)
        hall = await drawn_before("zone", "Hall", triangle)
        line = await drawn_before(
            "line", "Gate", [{"x": 0, "y": 0}, {"x": 1, "y": 1}]
        )

        # After the zoom all of them need a check
        view = await repo.get_view_change(camera)
        assert [z.zone_id for z in view.zones] == [zone, hall]
        assert [x.line_id for x in view.lines] == [line]

        # Confirming the line clears only the line
        assert await repo.mark_line_checked(camera, line) is True
        view = await repo.get_view_change(camera)
        assert [z.name for z in view.zones] == ["Door", "Hall"]
        assert view.lines == []

        # Another camera's zone, or no zone at all, is not confirmed
        assert await repo.mark_zone_checked(uuid4(), zone) is False
        assert await repo.mark_line_checked(camera, uuid4()) is False
        assert len((await repo.get_view_change(camera)).zones) == 2

        # Saving the full list redraws Door and resends Hall unchanged
        # but renamed: only Door gets a new version, so only it is
        # cleared
        _, changed = await repo.save_camera_zones(
            camera,
            [
                ZoneSave(
                    zone_id=zone,
                    name="Door",
                    channel_id="1",
                    polygon=[
                        {"x": 0, "y": 0},
                        {"x": 1, "y": 0},
                        {"x": 0, "y": 1},
                    ],
                ),
                ZoneSave(
                    zone_id=hall,
                    name="Hall 2",
                    channel_id="1",
                    polygon=triangle,
                ),
            ],
        )
        assert changed is True
        view = await repo.get_view_change(camera)
        assert [z.name for z in view.zones] == ["Hall 2"]
        assert view.lines == []

        # "They all still fit" confirms everything at once
        await connection.execute(
            "UPDATE line_versions SET confirmed_at = NULL WHERE line_id = $1",
            line,
        )
        assert len((await repo.get_view_change(camera)).lines) == 1
        await repo.mark_zones_checked(camera)
        view = await repo.get_view_change(camera)
        assert view.zones == [] and view.lines == []

        # Each focus action gets the next number
        first = await repo.request_camera_focus(camera, "autofocus")
        second = await repo.request_camera_focus(camera, "reset")
        assert (first.focus_request_id, second.focus_request_id) == (1, 2)
        assert second.focus_request == "reset"
        everything = await repo.get_all_camera_optics()
        assert [o.camera_id for o in everything if o.camera_id == camera] == [
            camera
        ]

        # An unknown camera
        with pytest.raises(UnknownCameraError):
            await repo.set_camera_focus(uuid4(), 0.5)
    finally:
        await transaction.rollback()
        await connection.close()


@pytest.mark.parametrize("kind", ["zones", "lines"])
def test_u1_21_08_saving_zones_or_lines_does_not_check_the_whole_camera(
    optics_on, kind
):
    """A redrawn zone or line gets a new, confirmed version, which
    clears only its own mark; the save marks nothing else checked."""
    # Arrange: the operator saves a changed list after a zoom
    repo, _ = optics_on
    repo.need_check = True

    async def save(camera_id, items):
        return [], True

    setattr(repo, f"save_camera_{kind}", save)

    # Act
    response = client.put(f"/cameras/{CAMERA}/{kind}", json=[])

    # Assert
    assert response.status_code == 200
    assert repo.calls == [] and repo.need_check is True


# ============== A zoom becomes a new view once done ============

ZOOMED = desired(magnification=1.5)
DONE = ZOOMED.version


VIEW_CASES = [
    (
        "the camera zoomed",
        ZOOMED,
        1.0,
        None,
        actual(magnification=1.5, applied_version=DONE),
        1.5,
    ),
    (
        "the zoom failed: the camera stayed at 1.0",
        ZOOMED,
        1.0,
        None,
        actual(magnification=1.0, applied_version=DONE, error="HTTP 500"),
        None,
    ),
    (
        "still zooming",
        ZOOMED,
        1.0,
        None,
        actual(magnification=1.3, zoom_moving=True, applied_version=DONE),
        None,
    ),
    (
        "not handled by the camera yet",
        ZOOMED,
        1.0,
        None,
        actual(magnification=1.5, applied_version=DONE - 1),
        None,
    ),
    (
        "the camera cannot be reached",
        ZOOMED,
        1.0,
        None,
        actual(available=False, magnification=None, applied_version=DONE),
        None,
    ),
    (
        "already recorded",
        ZOOMED,
        1.5,
        None,
        actual(magnification=1.5, applied_version=DONE),
        None,
    ),
    (
        "back to the recorded zoom after a failed one",
        desired(magnification=1.0),
        1.0,
        None,
        actual(magnification=1.0, applied_version=DONE),
        None,
    ),
    (
        "stopped part of the way: that is the new view",
        desired(magnification=2.0),
        1.0,
        None,
        actual(magnification=1.4, applied_version=DONE, error="HTTP 500"),
        1.4,
    ),
    (
        "the camera's first zoom, from the zoom it replaced",
        ZOOMED,
        None,
        1.0,
        actual(magnification=1.5, applied_version=DONE),
        1.5,
    ),
    (
        "the camera's first zoom failed",
        ZOOMED,
        None,
        1.0,
        actual(magnification=1.0, applied_version=DONE, error="HTTP 500"),
        None,
    ),
    (
        "back to the zoom it had after a failed first zoom",
        desired(magnification=1.0),
        None,
        1.0,
        actual(magnification=1.0, applied_version=DONE),
        None,
    ),
    (
        "nothing known before (restart): reached what was asked",
        ZOOMED,
        None,
        None,
        actual(magnification=1.5, applied_version=DONE),
        1.5,
    ),
    (
        "nothing known before (restart): not reached",
        ZOOMED,
        None,
        None,
        actual(magnification=1.0, applied_version=DONE),
        None,
    ),
    (
        "no zoom set from the dashboard",
        desired(focus_position=0.4),
        None,
        None,
        actual(magnification=1.5, applied_version=DONE),
        None,
    ),
]


@pytest.mark.parametrize(
    "case, wanted, recorded, before, report, expected",
    VIEW_CASES,
    ids=[case[0] for case in VIEW_CASES],
)
def test_u1_21_08_a_zoom_is_a_new_view_once_the_camera_has_zoomed(
    case, wanted, recorded, before, report, expected
):
    assert view_change(wanted, recorded, before, report) == expected


class FakeViewStore:
    """The stored desired optics and recorded views of one camera."""

    def __init__(self, optics=None, recorded=None):
        self.optics = optics
        self.views = [] if recorded is None else [(None, recorded)]
        self.reads = 0

    async def load_desired(self, camera_id):
        self.reads += 1
        return self.optics

    async def load_recorded(self, camera_id):
        return self.views[-1][1] if self.views else None

    async def record(self, camera_id, before, magnification):
        self.views.append((before, magnification))

    def recorder(self):
        return ViewChanges(self.load_desired, self.load_recorded, self.record)


def zoom(store, recorder, magnification, before):
    """A confirmed zoom from the dashboard, as the API stores it."""
    store.optics = desired(
        magnification=magnification,
        updated_at=T0 + timedelta(seconds=len(store.views) + 1),
    )
    recorder.changed(CAMERA, before)
    return store.optics.version


@pytest.mark.anyio
async def test_u1_21_08_a_zoom_the_camera_did_is_recorded_once():
    # Arrange
    store = FakeViewStore(recorded=1.0)
    recorder = store.recorder()
    version = zoom(store, recorder, 1.5, before=1.0)

    # Act: on its way, then there, then reported again
    await recorder.check(
        actual(magnification=1.2, zoom_moving=True, applied_version=version)
    )
    await recorder.check(actual(magnification=1.5, applied_version=version))
    await recorder.check(actual(magnification=1.5, applied_version=version))

    # Assert
    assert store.views[1:] == [(1.0, 1.5)]


@pytest.mark.anyio
async def test_u1_21_11_a_failed_zoom_is_not_a_new_view():
    # Arrange
    store = FakeViewStore(recorded=1.0)
    recorder = store.recorder()
    failed = zoom(store, recorder, 1.5, before=1.0)

    # Act: the camera fails it, then the operator goes back to 1.0
    await recorder.check(
        actual(magnification=1.0, applied_version=failed, error="HTTP 500")
    )
    back = zoom(store, recorder, 1.0, before=1.0)
    await recorder.check(actual(magnification=1.0, applied_version=back))

    # Assert: no new view at all
    assert store.views == [(None, 1.0)]


@pytest.mark.anyio
async def test_u1_21_11_a_failed_zoom_done_later_is_a_new_view_then():
    # Arrange: the zoom fails
    store = FakeViewStore(recorded=1.0)
    recorder = store.recorder()
    version = zoom(store, recorder, 1.5, before=1.0)
    await recorder.check(
        actual(magnification=1.0, applied_version=version, error="HTTP 500")
    )

    # Act: ingestion sends it again after the camera comes back
    # (U1-21-06), or the operator retries it, and it works
    await recorder.check(actual(magnification=1.5, applied_version=version))

    # Assert
    assert store.views[1:] == [(1.0, 1.5)]


@pytest.mark.anyio
async def test_u1_21_08_the_camera_first_zoom_is_recorded_from_its_old_zoom():
    store = FakeViewStore()
    recorder = store.recorder()
    version = zoom(store, recorder, 1.5, before=1.28)

    await recorder.check(actual(magnification=1.5, applied_version=version))

    assert store.views == [(1.28, 1.5)]


@pytest.mark.anyio
async def test_u1_21_08_after_a_restart_a_zoom_done_meanwhile_is_recorded():
    # Arrange: zoom stored, then Part 3 restarted before the camera
    # reported it, so the zoom it replaced is not known
    store = FakeViewStore(recorded=1.0, optics=desired(magnification=1.5))
    recorder = store.recorder()

    # Act
    await recorder.check(
        actual(magnification=1.5, applied_version=store.optics.version)
    )

    # Assert: from the view recorded before
    assert store.views[1:] == [(1.0, 1.5)]


@pytest.mark.anyio
async def test_u1_21_08_the_stored_optics_are_read_once_until_set_again():
    store = FakeViewStore(recorded=1.0, optics=desired(magnification=1.0))
    recorder = store.recorder()
    report = actual(magnification=1.0, applied_version=DONE)

    for _ in range(3):
        await recorder.check(report)
    assert store.reads == 1

    recorder.changed(CAMERA)
    await recorder.check(report)
    assert store.reads == 2


@pytest.mark.anyio
async def test_u1_21_08_a_zoom_set_while_the_stored_optics_are_read():
    # Arrange: the operator zooms again while a report is being judged
    store = FakeViewStore(recorded=1.0, optics=desired(magnification=1.0))
    recorder = ViewChanges(
        store.load_desired, store.load_recorded, store.record
    )
    newer = desired(magnification=1.5, updated_at=T0 + timedelta(seconds=9))

    async def load_while_zooming(camera_id):
        loaded = await store.load_desired(camera_id)
        store.optics = newer
        recorder.changed(CAMERA, 1.0)
        return loaded

    recorder._load_desired = load_while_zooming

    # Act: the old reading is not kept; the next report reads again
    await recorder.check(actual(magnification=1.0, applied_version=DONE))
    recorder._load_desired = store.load_desired
    await recorder.check(
        actual(magnification=1.5, applied_version=newer.version)
    )

    # Assert
    assert store.views[1:] == [(1.0, 1.5)]


@pytest.mark.anyio
async def test_u1_21_08_a_zoom_shows_as_done_only_once_its_view_is_recorded():
    # Arrange: two reports; recording the first fails
    call = FakeCall(
        [
            pb.CameraOptics(
                camera_id=str(CAMERA), available=True, magnification=1.5
            ),
            pb.CameraOptics(
                camera_id=str(CAMERA), available=True, magnification=1.6
            ),
        ]
    )
    shown = []

    async def load():
        return []

    async def on_actual(optics):
        before = link.actual(CAMERA)
        shown.append(None if before is None else before.magnification)
        if optics.magnification == 1.5:
            raise RuntimeError("database down")

    link = CameraOpticsLink(load, FakeStub(call), on_actual=on_actual)

    # Act
    await link.follow_once()
    await link.wait()

    # Assert: each report is judged before it is shown, and a database
    # error neither stops the stream nor hides the report
    assert shown == [None, 1.5]
