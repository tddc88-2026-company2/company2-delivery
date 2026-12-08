"""Tests for camera configuration, status, and snapshots."""

import http.client
import json
import logging
import os
import ssl
from http.client import BadStatusLine, LineTooLong
from types import SimpleNamespace
from unittest.mock import patch
from urllib.error import HTTPError, URLError

import pytest
from fastapi import HTTPException
from uuid import UUID

import main
from repositories import axis_snapshot
from repositories.camera_config import camera_labels, configured_cameras


@pytest.fixture
def anyio_backend():
    return "asyncio"


@pytest.fixture
def camera_env(monkeypatch):
    monkeypatch.setenv("CAMERA_SNAPSHOTS_ENABLED", "false")
    monkeypatch.delenv("CAMERA_VERIFY_TLS", raising=False)
    monkeypatch.delenv("CAMERA_SNAPSHOT_UPSTREAM", raising=False)
    monkeypatch.setenv(
        "DASHBOARD_CAMERAS_JSON",
        json.dumps(
            [
                {
                    "id": "camera1",
                    "name": "Entrance",
                    "location": "Door",
                    "host": "192.168.0.91",
                    "stream_path": "camera1",
                },
                {
                    "id": "camera2",
                    "name": "Lab",
                    "location": "Room 2",
                    "host": "192.168.0.90",
                    "stream_path": "camera2",
                },
            ]
        ),
    )
    return monkeypatch


def test_camera_configuration(camera_env):
    records = configured_cameras()
    assert len(records) == 2
    assert records[1]["location"] == "Room 2"


def test_camera_configuration_rejects_remote_hosts(camera_env):
    camera_env.setenv(
        "DASHBOARD_CAMERAS_JSON", '[{"id":"bad","host":"8.8.8.8"}]'
    )
    with pytest.raises(ValueError):
        configured_cameras()


def test_dashboard_camera_registry_is_independent_of_ingestion(camera_env):
    camera_env.setenv(
        "CAMERAS_JSON",
        '[{"id":"ingestion-camera","host":"192.168.1.50",'
        '"channel_id":2,"username":"ingestion-user",'
        '"password":"ingestion-password"}]',
    )

    records = configured_cameras()

    assert len(records) == 2
    assert [camera["id"] for camera in records] == ["camera1", "camera2"]
    assert [camera["host"] for camera in records] == [
        "192.168.0.91",
        "192.168.0.90",
    ]


@pytest.mark.anyio
async def test_camera_statuses(camera_env, monkeypatch):
    async def fake_paths():
        return [
            {"name": "camera1", "ready": False},
            {"name": "camera2", "ready": True},
        ]

    monkeypatch.setattr(main, "get_camera_paths", fake_paths)
    result = await main.get_cameras()

    assert [item["status"] for item in result] == ["offline", "online"]
    assert result[0]["location"] == "Door"
    assert all(item["snapshot_url"] is None for item in result)


@pytest.mark.anyio
async def test_camera_snapshots_enabled(camera_env, monkeypatch):
    monkeypatch.setenv("CAMERA_SNAPSHOTS_ENABLED", "true")

    async def fake_paths():
        return [
            {"name": "camera1", "ready": False},
            {"name": "camera2", "ready": True},
        ]

    monkeypatch.setattr(main, "get_camera_paths", fake_paths)
    result = await main.get_cameras()

    assert result[1]["snapshot_url"] == "/api/cameras/camera2/snapshot"


@pytest.mark.anyio
async def test_snapshot_upstream_resolves_dashboard_id(camera_env):
    uuid = str(UUID(int=1))
    camera_env.delenv("CAMERA_SNAPSHOTS_ENABLED")
    camera_env.setenv("CAMERA_SNAPSHOT_UPSTREAM", "http://ingestion:8090/")
    camera_env.setenv(
        "DASHBOARD_CAMERAS_JSON",
        json.dumps(
            [
                {"id": "dashboard", "camera_id": uuid},
                {"id": "legacy", "host": "192.168.1.2"},
            ]
        ),
    )

    async def paths():
        return [{"name": "dashboard", "ready": False}]

    camera_env.setattr(main, "get_camera_paths", paths)
    camera_env.setattr(main, "zone_suggester", SimpleNamespace(enabled=True))
    with patch.object(
        axis_snapshot, "_fetch_upstream", return_value=True
    ) as head:
        dashboard, legacy = await main.get_cameras()
        head.assert_called_once_with("http://ingestion:8090", uuid, head=True)
    assert dashboard["zone_suggestions"] is True
    assert dashboard["status"] == "offline"
    assert dashboard["snapshot_url"] == "/api/cameras/dashboard/snapshot"
    assert legacy["snapshot_url"] is None

    with patch.object(
        axis_snapshot, "_fetch_upstream", return_value=b"jpeg"
    ) as fetch:
        response = await main.camera_snapshot("dashboard")
        fetch.assert_called_once_with("http://ingestion:8090", uuid)
        assert response.body == b"jpeg"
        assert response.headers["content-type"] == "image/jpeg"
        assert response.headers["cache-control"] == "no-store"

    with patch.object(axis_snapshot, "build_opener") as opener:
        opener.return_value.open.side_effect = URLError(
            ConnectionRefusedError()
        )
        dashboard, _ = await main.get_cameras()
        assert dashboard["snapshot_url"] is None
        assert dashboard["zone_suggestions"] is False
        with pytest.raises(HTTPException) as exc:
            await main.camera_snapshot("dashboard")
        assert exc.value.status_code == 404
        assert exc.value.headers["Cache-Control"] == "no-store"

    with patch.object(axis_snapshot, "_fetch_snapshot") as direct:
        with pytest.raises(HTTPException) as exc:
            await main.camera_snapshot("legacy")
        assert exc.value.status_code == 404
        direct.assert_not_called()


@pytest.mark.anyio
@pytest.mark.parametrize(
    "error",
    [
        BadStatusLine("garbage"),
        LineTooLong("header line"),
        http.client.HTTPException("got more than 100 headers"),
    ],
)
async def test_snapshot_upstream_invalid_answer_means_no_snapshot(
    camera_env, caplog, error
):
    uuids = [str(UUID(int=1)), str(UUID(int=2))]
    camera_env.delenv("CAMERA_SNAPSHOTS_ENABLED")
    camera_env.setenv("CAMERA_SNAPSHOT_UPSTREAM", "http://ingestion:8090")
    camera_env.setenv(
        "DASHBOARD_CAMERAS_JSON",
        json.dumps(
            [
                {"id": "broken", "camera_id": uuids[0]},
                {"id": "working", "camera_id": uuids[1]},
            ]
        ),
    )
    camera_env.setattr(axis_snapshot, "_failing", set())

    async def paths():
        return []

    def fetch(base, camera_uuid, *, head=False):
        if camera_uuid == uuids[0]:
            raise error
        return True

    camera_env.setattr(main, "get_camera_paths", paths)
    camera_env.setattr(main, "zone_suggester", SimpleNamespace(enabled=True))
    camera_env.setattr(axis_snapshot, "_fetch_upstream", fetch)

    with caplog.at_level(logging.DEBUG, logger=axis_snapshot.logger.name):
        broken, working = await main.get_cameras()
        await main.get_cameras()

    assert broken["snapshot_url"] is None
    assert broken["zone_suggestions"] is False
    assert working["snapshot_url"] == "/api/cameras/working/snapshot"
    assert working["zone_suggestions"] is True
    levels = [r.levelno for r in caplog.records if uuids[0] in r.getMessage()]
    assert levels == [logging.WARNING, logging.DEBUG]


@pytest.mark.anyio
async def test_snapshot_check_is_false_when_the_opener_raises_bad_status_line(
    camera_env,
):
    camera_env.setattr(axis_snapshot, "_failing", set())
    with patch.object(axis_snapshot, "build_opener") as opener:
        opener.return_value.open.side_effect = BadStatusLine("garbage")
        assert (
            await axis_snapshot.upstream_has_snapshot(
                "http://receiver:8090", UUID(int=1)
            )
            is False
        )


def test_snapshot_upstream_404_means_no_fresh_image():
    with patch.object(axis_snapshot, "build_opener") as opener:
        opener.return_value.open.side_effect = HTTPError(
            None, 404, "missing", None, None
        )
        assert (
            axis_snapshot._fetch_upstream("http://receiver:8090", UUID(int=1))
            is None
        )


def test_snapshot_head_checks_type_without_reading_the_image():
    with patch.object(axis_snapshot, "build_opener") as opener:
        request = opener.return_value.open
        response = request.return_value.__enter__.return_value
        response.headers.get_content_type.return_value = "image/jpeg"
        assert axis_snapshot._fetch_upstream(
            "http://receiver:8090", UUID(int=1), head=True
        )
        assert request.call_args.args[0].method == "HEAD"
        response.read.assert_not_called()


@pytest.mark.anyio
async def test_direct_snapshot_skips_cameras_with_disabled_verification(
    camera_env,
):
    camera_env.setenv("CAMERA_SNAPSHOTS_ENABLED", "true")
    camera_env.setenv("CAMERA_VERIFY_TLS", "false")
    assert all(
        camera["snapshot_url"] is None and not camera["zone_suggestions"]
        for camera in main.camera_overview(configured_cameras(), [], True)
    )
    with pytest.raises(HTTPException) as exc:
        await main.camera_snapshot("camera2")
    assert exc.value.status_code == 404


@pytest.mark.anyio
async def test_snapshot_disabled(camera_env, monkeypatch):
    async def forbidden_snapshot(camera_id):
        pytest.fail("Snapshot fetched while feature is disabled")

    monkeypatch.setattr(main, "get_snapshot", forbidden_snapshot)

    with pytest.raises(HTTPException) as exc:
        await main.camera_snapshot("camera2")

    assert exc.value.status_code == 404


@pytest.mark.anyio
async def test_snapshot_success_and_missing(camera_env, monkeypatch):
    monkeypatch.setenv("CAMERA_SNAPSHOTS_ENABLED", "true")

    async def fake_snapshot(camera_id):
        if camera_id == "missing":
            raise KeyError(camera_id)
        return b"\xff\xd8fakejpeg"

    monkeypatch.setattr(main, "get_snapshot", fake_snapshot)

    response = await main.camera_snapshot("camera2")
    assert response.media_type == "image/jpeg"
    assert response.body == b"\xff\xd8fakejpeg"

    with pytest.raises(HTTPException) as exc:
        await main.camera_snapshot("missing")

    assert exc.value.status_code == 404


@pytest.mark.anyio
async def test_snapshot_source_error(camera_env, monkeypatch):
    monkeypatch.setenv("CAMERA_SNAPSHOTS_ENABLED", "true")

    async def broken(camera_id):
        raise TimeoutError("camera offline")

    monkeypatch.setattr(main, "get_snapshot", broken)

    with pytest.raises(HTTPException) as exc:
        await main.camera_snapshot("camera2")

    assert exc.value.status_code == 502


@pytest.mark.anyio
async def test_snapshot_cache(camera_env, monkeypatch):
    hits = []

    def fetch(host):
        hits.append(host)
        return b"\xff\xd8test"

    monkeypatch.setattr(axis_snapshot, "_fetch_snapshot", fetch)
    axis_snapshot._cache.clear()

    first = await axis_snapshot.get_snapshot("camera2")
    second = await axis_snapshot.get_snapshot("camera2")

    assert first == second
    assert hits == ["192.168.0.90"]


@pytest.mark.anyio
async def test_first_browser_poll_fetches_fresh_jpeg(camera_env, monkeypatch):
    camera_env.setenv("CAMERA_SNAPSHOTS_ENABLED", "true")
    now = 0.0
    images = iter([b"\xff\xd8initial", b"\xff\xd8fresh"])

    def fetch(_host):
        nonlocal now
        now += 0.25
        return next(images)

    monkeypatch.setattr(
        axis_snapshot, "time", SimpleNamespace(monotonic=lambda: now)
    )
    monkeypatch.setattr(axis_snapshot, "_cache", {})
    monkeypatch.setattr(axis_snapshot, "_fetch_snapshot", fetch)

    first = await main.camera_snapshot("camera2")
    assert first.body == b"\xff\xd8initial"
    now = 19
    assert (await main.camera_snapshot("camera2")).body == first.body
    now = 30  # Measured from the initial request, before its fetch completed.
    assert (await main.camera_snapshot("camera2")).body == b"\xff\xd8fresh"
    assert now == 30.25


@pytest.mark.parametrize("ca", [None, "/run/camera-ca/ca.pem"])
def test_snapshot_uses_configured_ca_and_verifies_https(
    camera_env, monkeypatch, ca
):
    camera_env.setenv("CAMERA_USERNAME", "user")
    camera_env.setenv("CAMERA_PASSWORD", "password")
    camera_env.setenv("CAMERA_VERIFY_TLS", "false")
    camera_env.delenv("CAMERA_CA_CERT", raising=False)
    if ca:
        camera_env.setenv("CAMERA_CA_CERT", ca)

    default_context = ssl.create_default_context

    def create_context(*, cafile):
        assert cafile == ca
        return default_context()

    def verify_handlers(https, _redirects):
        assert https._context.verify_mode == ssl.CERT_REQUIRED
        assert https._context.check_hostname
        raise TimeoutError("stop before opening a network connection")

    monkeypatch.setattr(ssl, "create_default_context", create_context)
    monkeypatch.setattr(axis_snapshot, "build_opener", verify_handlers)
    with pytest.raises(TimeoutError, match="stop before"):
        axis_snapshot._fetch_snapshot("192.168.0.90")


@pytest.mark.anyio
@pytest.mark.parametrize("snapshots", ["false", "true"])
async def test_cameras_remain_visible_when_status_unavailable(
    camera_env, monkeypatch, snapshots
):
    monkeypatch.setenv("CAMERA_SNAPSHOTS_ENABLED", snapshots)

    async def unavailable():
        raise TimeoutError("MediaMTX restarting")

    monkeypatch.setattr(main, "get_camera_paths", unavailable)
    result = await main.get_cameras()

    assert [camera["id"] for camera in result] == ["camera1", "camera2"]
    assert [camera["name"] for camera in result] == ["Entrance", "Lab"]
    assert [camera["location"] for camera in result] == ["Door", "Room 2"]
    assert [camera["status"] for camera in result] == ["unknown", "unknown"]
    expected_url = (
        "/api/cameras/camera1/snapshot" if snapshots == "true" else None
    )
    assert result[0]["snapshot_url"] == expected_url


@pytest.mark.anyio
async def test_cameras_without_mediamtx_are_unknown_without_an_error(
    camera_env, monkeypatch, caplog
):
    async def not_configured():
        return None

    monkeypatch.setattr(main, "get_camera_paths", not_configured)
    with caplog.at_level("ERROR"):
        result = await main.get_cameras()

    assert [camera["id"] for camera in result] == ["camera1", "camera2"]
    assert [camera["status"] for camera in result] == ["unknown", "unknown"]
    assert caplog.records == []


CAMERA_1 = "00000000-0000-0000-0000-0000000000d1"
CAMERA_2 = "00000000-0000-0000-0000-0000000000d2"


def part1_health(connected, **available):
    """A camera health monitor as Part 3 has it: `available` maps a
    camera UUID to whether Part 1 has heard from it lately."""
    from domain.models import CameraHealth

    states = [
        CameraHealth(camera_id=UUID(camera_id), available=up, conditions=[])
        for camera_id, up in available.items()
    ]
    return SimpleNamespace(connected=connected, states=lambda: states)


@pytest.fixture
def cameras_with_uuids(camera_env):
    """Three cameras: two with a UUID, one without."""
    camera_env.setenv(
        "DASHBOARD_CAMERAS_JSON",
        json.dumps(
            [
                {"id": "d1", "name": "Dev 1", "camera_id": CAMERA_1},
                {"id": "d2", "name": "Dev 2", "camera_id": CAMERA_2},
                {"id": "lab", "name": "Lab", "host": "192.168.0.90"},
            ]
        ),
    )

    async def not_configured():
        return None

    camera_env.setattr(main, "get_camera_paths", not_configured)
    return camera_env


@pytest.mark.anyio
async def test_cameras_without_mediamtx_take_their_status_from_part1(
    cameras_with_uuids,
):
    # Unavailable also means no Image Health Analytics or a state not
    # fully known yet, so it is unknown, not offline.
    cameras_with_uuids.setattr(
        main,
        "camera_health_monitor",
        part1_health(True, **{CAMERA_1: True, CAMERA_2: False}),
    )

    result = await main.get_cameras()

    assert [camera["status"] for camera in result] == [
        "online",
        "unknown",
        "unknown",
    ]


@pytest.mark.anyio
async def test_mediamtx_outage_leaves_status_unknown(cameras_with_uuids):
    async def outage():
        raise TimeoutError("MediaMTX restarting")

    cameras_with_uuids.setattr(main, "get_camera_paths", outage)
    cameras_with_uuids.setattr(
        main,
        "camera_health_monitor",
        part1_health(True, **{CAMERA_1: True, CAMERA_2: True}),
    )

    result = await main.get_cameras()

    assert [camera["status"] for camera in result] == ["unknown"] * 3


@pytest.mark.anyio
async def test_camera_part1_has_not_sent_stays_unknown(cameras_with_uuids):
    cameras_with_uuids.setattr(
        main, "camera_health_monitor", part1_health(True, **{CAMERA_1: True})
    )

    result = await main.get_cameras()

    assert [camera["status"] for camera in result] == [
        "online",
        "unknown",
        "unknown",
    ]


@pytest.mark.anyio
async def test_cameras_are_unknown_without_a_stream_from_part1(
    cameras_with_uuids,
):
    cameras_with_uuids.setattr(
        main,
        "camera_health_monitor",
        part1_health(False, **{CAMERA_1: True, CAMERA_2: True}),
    )

    result = await main.get_cameras()

    assert [camera["status"] for camera in result] == ["unknown"] * 3


@pytest.mark.anyio
async def test_mediamtx_status_is_kept_when_mediamtx_answers(
    cameras_with_uuids,
):
    async def paths():
        return [{"name": "d1", "ready": False}]

    cameras_with_uuids.setattr(main, "get_camera_paths", paths)
    cameras_with_uuids.setattr(
        main, "camera_health_monitor", part1_health(True, **{CAMERA_1: True})
    )

    result = await main.get_cameras()

    assert result[0]["status"] == "offline"


@pytest.mark.anyio
async def test_camera_paths_skip_mediamtx_when_not_configured(monkeypatch):
    from repositories import mediamtx_repo

    def fail(base_url):
        raise AssertionError("MediaMTX must not be called")

    monkeypatch.setattr(mediamtx_repo, "_fetch_paths", fail)
    for value in (None, "", "  "):
        if value is None:
            monkeypatch.delenv("MEDIAMTX_API_URL", raising=False)
        else:
            monkeypatch.setenv("MEDIAMTX_API_URL", value)
        assert await mediamtx_repo.get_camera_paths() is None


@pytest.mark.anyio
async def test_camera_paths_ask_the_configured_mediamtx(monkeypatch):
    from repositories import mediamtx_repo

    asked = []

    def fetch(base_url):
        asked.append(base_url)
        return [{"name": "camera1", "ready": True}]

    monkeypatch.setattr(mediamtx_repo, "_fetch_paths", fetch)
    monkeypatch.setenv("MEDIAMTX_API_URL", "http://mediamtx:9997")

    paths = await mediamtx_repo.get_camera_paths()

    assert asked == ["http://mediamtx:9997"]
    assert paths == [{"name": "camera1", "ready": True}]


@pytest.mark.anyio
async def test_missing_stream_is_offline_and_unconfigured_stream_is_discovered(
    camera_env, monkeypatch
):
    async def paths():
        return [{"name": "camera3", "ready": True}]

    monkeypatch.setattr(main, "get_camera_paths", paths)
    result = await main.get_cameras()
    assert [camera["status"] for camera in result] == [
        "offline",
        "offline",
        "online",
    ]
    assert result[2]["id"] == "camera3"


@pytest.mark.anyio
async def test_invalid_camera_configuration_returns_service_error(camera_env):
    camera_env.setenv("DASHBOARD_CAMERAS_JSON", "invalid json")
    with pytest.raises(HTTPException) as exc:
        await main.get_cameras()
    assert exc.value.status_code == 503
    assert exc.value.detail == "Camera configuration unavailable"


C1 = "00000000-0000-0000-0000-0000000000c1"


def with_camera_ids(env, *camera_ids):
    """Link the configured cameras, in order, to these camera UUIDs."""
    cameras = json.loads(os.environ["DASHBOARD_CAMERAS_JSON"])
    for camera, camera_id in zip(cameras, camera_ids):
        if camera_id is not None:
            camera["camera_id"] = camera_id
    env.setenv("DASHBOARD_CAMERAS_JSON", json.dumps(cameras))


def test_u3_04_01_camera_id_links_a_camera_to_its_anomalies(camera_env):
    with_camera_ids(camera_env, None, C1.upper())

    records = configured_cameras()

    assert records[0]["camera_id"] is None
    # Normalised, so it matches the UUID in the anomaly data.
    assert records[1]["camera_id"] == C1
    assert camera_labels(records) == {
        C1: {"name": "Lab", "location": "Room 2"}
    }


@pytest.mark.parametrize("camera_id", ["camera2", "", 42])
def test_camera_id_must_be_a_uuid(camera_env, camera_id):
    with_camera_ids(camera_env, None, camera_id)
    with pytest.raises(ValueError, match="camera_id must be a UUID"):
        configured_cameras()


def test_camera_id_must_be_unique(camera_env):
    with_camera_ids(camera_env, C1, C1)
    with pytest.raises(ValueError, match="camera_id is not unique"):
        configured_cameras()


@pytest.mark.anyio
async def test_u3_04_01_camera_overview_returns_the_camera_id(
    camera_env, monkeypatch
):
    with_camera_ids(camera_env, None, C1)

    async def paths():
        return [{"name": "camera3", "ready": True}]

    monkeypatch.setattr(main, "get_camera_paths", paths)

    class FakeRepo:
        async def get_camera_zone_line_counts(self, camera_ids):
            return {}

    monkeypatch.setattr(main, "pg_repo", FakeRepo())
    result = await main.get_cameras()

    assert [camera["camera_id"] for camera in result] == [None, C1, None]


def test_configured_camera_labels_are_empty_for_invalid_config(camera_env):
    camera_env.setenv("DASHBOARD_CAMERAS_JSON", "invalid json")
    # The anomaly views fall back to the cameras table's names.
    assert main.configured_camera_labels() == {}


@pytest.mark.anyio
async def test_u3_22_02_camera_names_and_zone_line_counts(
    camera_env, monkeypatch
):
    with_camera_ids(camera_env, C1, None)

    class FakeRepo:
        async def get_camera_zone_line_counts(self, camera_ids):
            assert camera_ids == [UUID(C1)]
            return {C1: {"zone_count": 2, "line_count": 1}}

    async def paths():
        return []

    monkeypatch.setattr(main, "pg_repo", FakeRepo())
    monkeypatch.setattr(main, "get_camera_paths", paths)

    cameras = await main.get_cameras()

    assert [c["name"] for c in cameras] == ["Entrance", "Lab"]
    assert cameras[0]["zone_count"] == 2
    assert cameras[0]["line_count"] == 1
    assert cameras[1]["zone_count"] is None
    assert cameras[1]["line_count"] is None


@pytest.mark.anyio
async def test_u3_22_02_cameras_remain_available_when_count_query_fails(
    camera_env, monkeypatch
):
    with_camera_ids(camera_env, C1, None)

    class FailingRepo:
        async def get_camera_zone_line_counts(self, camera_ids):
            assert camera_ids == [UUID(C1)]
            raise RuntimeError("PostgreSQL unavailable")

    async def paths():
        return [{"name": "camera1", "ready": True}]

    monkeypatch.setattr(main, "pg_repo", FailingRepo())
    monkeypatch.setattr(main, "get_camera_paths", paths)

    cameras = await main.get_cameras()

    assert [c["name"] for c in cameras] == ["Entrance", "Lab"]
    assert [c["status"] for c in cameras] == ["online", "offline"]

    assert cameras[0]["zone_count"] is None
    assert cameras[0]["line_count"] is None
    assert cameras[1]["zone_count"] is None
    assert cameras[1]["line_count"] is None


@pytest.mark.anyio
async def test_u3_22_02_cameras_remain_available_without_postgres(
    camera_env, monkeypatch
):
    with_camera_ids(camera_env, C1, None)

    async def paths():
        return []

    monkeypatch.setattr(main, "pg_repo", None)
    monkeypatch.setattr(main, "get_camera_paths", paths)

    cameras = await main.get_cameras()

    assert len(cameras) == 2
    assert all(c["zone_count"] is None for c in cameras)
    assert all(c["line_count"] is None for c in cameras)
