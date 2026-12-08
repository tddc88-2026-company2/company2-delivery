"""Tests for Part 3 video endpoints and VideoServiceClient."""

from datetime import datetime, timezone
from types import SimpleNamespace
from unittest.mock import MagicMock
from uuid import uuid4

import pytest
from fastapi.testclient import TestClient

import main
from main import app, video_service_client


class FakeAnomalyRepo:
    """Minimal repo double for video endpoint tests."""

    def __init__(self, anomaly=None):
        self.anomaly = anomaly
        self.requested_id = None

    async def get_anomaly(self, anomaly_id):
        self.requested_id = anomaly_id
        return self.anomaly


def _make_anomaly(
    anomaly_id=None,
    camera_id=None,
    event_start=None,
    event_end=None,
    detected_at=None,
):
    return SimpleNamespace(
        anomaly_id=anomaly_id or uuid4(),
        camera_id=camera_id or uuid4(),
        event_start=event_start,
        event_end=event_end,
        detected_at=detected_at
        or datetime(2026, 11, 14, 12, 0, 0, tzinfo=timezone.utc),
    )


@pytest.fixture(autouse=True)
def clear_clip_info_cache():
    main._clip_info_cache.clear()
    yield
    main._clip_info_cache.clear()


@pytest.fixture
def client():
    return TestClient(app)


def test_anomaly_video_requires_db_and_known_anomaly(client, monkeypatch):
    test_id = uuid4()
    monkeypatch.setattr(main, "pg_repo", None)
    resp = client.get(f"/anomalies/{test_id}/video/info")
    assert resp.status_code == 503

    monkeypatch.setattr(main, "pg_repo", FakeAnomalyRepo(anomaly=None))
    resp = client.get(f"/anomalies/{test_id}/video/info")
    assert resp.status_code == 404


def test_get_anomaly_video_info_forwards_padded_window(client, monkeypatch):
    test_id = uuid4()
    cam_id = uuid4()
    start_dt = datetime(2026, 11, 14, 12, 0, 10, tzinfo=timezone.utc)
    end_dt = datetime(2026, 11, 14, 12, 0, 20, tzinfo=timezone.utc)
    anomaly = _make_anomaly(
        anomaly_id=test_id,
        camera_id=cam_id,
        event_start=start_dt,
        event_end=end_dt,
    )
    monkeypatch.setattr(main, "pg_repo", FakeAnomalyRepo(anomaly=anomaly))
    monkeypatch.setattr(main.config, "clip_padding_seconds", 5)

    captured = {}

    def fake_info(camera_id, start_ms, end_ms, anomaly_id=""):
        captured["args"] = (camera_id, start_ms, end_ms, anomaly_id)
        return {
            "camera_id": camera_id,
            "anomaly_id": anomaly_id,
            "available": False,
            "file_size": 0,
        }

    monkeypatch.setattr(video_service_client, "get_clip_info", fake_info)

    resp = client.get(f"/anomalies/{test_id}/video/info")
    assert resp.status_code == 200
    data = resp.json()
    assert data["available"] is False
    assert "exists" not in data
    assert captured["args"] == (
        str(cam_id),
        int(start_dt.timestamp() * 1000) - 5000,
        int(end_dt.timestamp() * 1000) + 5000,
        str(test_id),
    )


def test_get_anomaly_video_info_uses_detected_at_fallback(client, monkeypatch):
    test_id = uuid4()
    cam_id = uuid4()
    detected = datetime(2026, 11, 14, 12, 0, 15, tzinfo=timezone.utc)
    anomaly = _make_anomaly(
        anomaly_id=test_id, camera_id=cam_id, detected_at=detected
    )
    monkeypatch.setattr(main, "pg_repo", FakeAnomalyRepo(anomaly=anomaly))
    monkeypatch.setattr(main.config, "clip_padding_seconds", 3)

    captured = {}

    def fake_info(camera_id, start_ms, end_ms, anomaly_id=""):
        captured["window"] = (start_ms, end_ms)
        return {"available": True, "file_size": 100}

    monkeypatch.setattr(video_service_client, "get_clip_info", fake_info)
    resp = client.get(f"/anomalies/{test_id}/video/info")
    assert resp.status_code == 200
    det_ms = int(detected.timestamp() * 1000)
    assert captured["window"] == (det_ms - 3000, det_ms + 3000)


def test_get_anomaly_video_info_service_unavailable(client, monkeypatch):
    anomaly = _make_anomaly()
    monkeypatch.setattr(main, "pg_repo", FakeAnomalyRepo(anomaly=anomaly))
    monkeypatch.setattr(
        video_service_client, "get_clip_info", lambda *a, **kw: None
    )

    resp = client.get(f"/anomalies/{anomaly.anomaly_id}/video/info")
    assert resp.status_code == 503
    assert resp.json()["detail"] == "Video service unavailable"


def test_get_anomaly_video_clip_not_found(client, monkeypatch):
    anomaly = _make_anomaly()
    monkeypatch.setattr(main, "pg_repo", FakeAnomalyRepo(anomaly=anomaly))
    monkeypatch.setattr(
        video_service_client,
        "get_clip_info",
        lambda *a, **kw: {"available": False},
    )

    resp = client.get(f"/anomalies/{anomaly.anomaly_id}/video")
    assert resp.status_code == 404
    assert resp.json()["detail"] == "Clip not found for anomaly"


def test_get_anomaly_video_clip_stream_success(client, monkeypatch):
    anomaly = _make_anomaly()
    monkeypatch.setattr(main, "pg_repo", FakeAnomalyRepo(anomaly=anomaly))
    monkeypatch.setattr(
        video_service_client,
        "get_clip_info",
        lambda *a, **kw: {
            "available": True,
            "file_size": 18,
            "duration_ms": 3000,
        },
    )
    monkeypatch.setattr(
        video_service_client,
        "stream_clip",
        lambda *a, **kw: iter([b"fake-mp4-", b"chunk-data"]),
    )

    resp = client.get(f"/anomalies/{anomaly.anomaly_id}/video")
    assert resp.status_code == 200
    assert resp.headers["content-type"] == "video/mp4"
    assert resp.headers["accept-ranges"] == "bytes"
    assert resp.content == b"fake-mp4-chunk-data"


def test_get_anomaly_video_clip_range_and_suffix(client, monkeypatch):
    anomaly = _make_anomaly()
    dummy_data = b"0123456789abcdefgh"  # 18 bytes
    monkeypatch.setattr(main, "pg_repo", FakeAnomalyRepo(anomaly=anomaly))
    monkeypatch.setattr(
        video_service_client,
        "get_clip_info",
        lambda *a, **kw: {
            "available": True,
            "file_size": 18,
            "duration_ms": 3000,
        },
    )

    def fake_stream(
        camera_id, start_ms, end_ms, offset_bytes=0, anomaly_id=""
    ):
        yield dummy_data[offset_bytes:]

    monkeypatch.setattr(video_service_client, "stream_clip", fake_stream)

    resp = client.get(
        f"/anomalies/{anomaly.anomaly_id}/video",
        headers={"Range": "bytes=0-7"},
    )
    assert resp.status_code == 206
    assert resp.headers["content-range"] == "bytes 0-7/18"
    assert resp.headers["content-length"] == "8"
    assert resp.content == b"01234567"

    resp_suffix = client.get(
        f"/anomalies/{anomaly.anomaly_id}/video",
        headers={"Range": "bytes=-5"},
    )
    assert resp_suffix.status_code == 206
    assert resp_suffix.headers["content-range"] == "bytes 13-17/18"
    assert resp_suffix.content == b"defgh"

    resp_bad = client.get(
        f"/anomalies/{anomaly.anomaly_id}/video",
        headers={"Range": "bytes=100-200"},
    )
    assert resp_bad.status_code == 416
    assert resp_bad.headers["content-range"] == "bytes */18"


def test_video_service_client_calls_and_cancellation(monkeypatch):
    from services.video_service_client import VideoServiceClient

    client = VideoServiceClient(target="localhost:50053")
    mock_stub = MagicMock()
    mock_stub.GetVideoClipInfo.return_value = MagicMock(
        camera_id="cam-1",
        anomaly_id="anom-1",
        available=True,
        file_size=512,
        duration_ms=10000,
        content_type="video/mp4",
        message="",
    )
    mock_stream = MagicMock()
    mock_stream.__iter__.return_value = [
        MagicMock(data=b"chunk1"),
        MagicMock(data=b"chunk2"),
    ]
    mock_stub.StreamVideoClip.return_value = mock_stream
    monkeypatch.setattr(client, "_get_stub", lambda: mock_stub)

    info = client.get_clip_info("cam-1", 1000, 11000, anomaly_id="anom-1")
    assert info["available"] is True
    assert "exists" not in info
    assert info["file_size"] == 512
    assert mock_stub.GetVideoClipInfo.called

    gen = client.stream_clip("cam-1", 1000, 11000, offset_bytes=4)
    assert next(gen) == b"chunk1"
    gen.close()

    req_sent = mock_stub.StreamVideoClip.call_args.args[0]
    assert "timeout" not in mock_stub.StreamVideoClip.call_args.kwargs
    assert req_sent.camera_id == "cam-1"
    assert req_sent.start_time_ms == 1000
    assert req_sent.end_time_ms == 11000
    assert req_sent.offset_bytes == 4
    assert mock_stream.cancel.called


def test_video_service_client_grpc_error_mapping(client, monkeypatch):
    import grpc
    from services.video_service_client import VideoServiceClient

    class FakeRpcError(grpc.RpcError):
        def __init__(self, code, details=""):
            self._code = code
            self._details = details

        def code(self):
            return self._code

        def details(self):
            return self._details

    grpc_client = VideoServiceClient(target="localhost:50053")
    mock_stub = MagicMock()
    monkeypatch.setattr(grpc_client, "_get_stub", lambda: mock_stub)

    # NOT_FOUND (e.g. unconfigured camera) maps to available=False.
    mock_stub.GetVideoClipInfo.side_effect = FakeRpcError(
        grpc.StatusCode.NOT_FOUND, 'camera "c2" is not configured'
    )
    res = grpc_client.get_clip_info("c2", 1000, 5000, anomaly_id="a1")
    assert res["available"] is False
    assert "not configured" in res["message"]

    # Endpoint integration: NOT_FOUND -> 200 {available: False}, no 503.
    anomaly = _make_anomaly()
    monkeypatch.setattr(main, "pg_repo", FakeAnomalyRepo(anomaly=anomaly))
    monkeypatch.setattr(
        video_service_client,
        "get_clip_info",
        lambda *a, **kw: grpc_client.get_clip_info(*a, **kw),
    )
    resp_nf = client.get(f"/anomalies/{anomaly.anomaly_id}/video/info")
    assert resp_nf.status_code == 200
    assert resp_nf.json()["available"] is False

    # INVALID_ARGUMENT, UNAVAILABLE, DEADLINE_EXCEEDED keep 503.
    for status_code in (
        grpc.StatusCode.INVALID_ARGUMENT,
        grpc.StatusCode.UNAVAILABLE,
        grpc.StatusCode.DEADLINE_EXCEEDED,
    ):
        mock_stub.GetVideoClipInfo.side_effect = FakeRpcError(
            status_code, f"err {status_code}"
        )
        assert grpc_client.get_clip_info("c1", 1000, 5000) is None
        resp_err = client.get(f"/anomalies/{anomaly.anomaly_id}/video/info")
        assert resp_err.status_code == 503


def test_long_anomaly_window_clamped_around_detected_at(client, monkeypatch):
    from datetime import timedelta
    from main import MAX_CLIP_DURATION_MS

    detected = datetime(2026, 11, 15, 12, 30, 0, tzinfo=timezone.utc)
    # 30-minute dwell anomaly where detected_at is at event_end.
    dwell_anomaly = _make_anomaly(
        event_start=detected - timedelta(minutes=30),
        event_end=detected,
        detected_at=detected,
    )
    # 30-minute anomaly with detected_at in the middle.
    centered_anomaly = _make_anomaly(
        event_start=detected - timedelta(minutes=15),
        event_end=detected + timedelta(minutes=15),
        detected_at=detected,
    )

    anomalies = {
        dwell_anomaly.anomaly_id: dwell_anomaly,
        centered_anomaly.anomaly_id: centered_anomaly,
    }

    class MultiAnomalyRepo:
        async def get_anomaly(self, aid):
            return anomalies.get(aid)

    recorded_ranges = []

    def fake_info(cam_id, start_ms, end_ms, anomaly_id=""):
        recorded_ranges.append((anomaly_id, start_ms, end_ms))
        return {"available": True, "file_size": 100, "duration_ms": 600000}

    monkeypatch.setattr(main, "pg_repo", MultiAnomalyRepo())
    monkeypatch.setattr(video_service_client, "get_clip_info", fake_info)

    r1 = client.get(f"/anomalies/{dwell_anomaly.anomaly_id}/video/info")
    r2 = client.get(f"/anomalies/{centered_anomaly.anomaly_id}/video/info")
    assert r1.status_code == 200
    assert r2.status_code == 200

    _, dwell_s, dwell_e = recorded_ranges[0]
    _, mid_s, mid_e = recorded_ranges[1]
    detected_ms = int(detected.timestamp() * 1000)

    assert dwell_e - dwell_s == MAX_CLIP_DURATION_MS
    assert dwell_s <= detected_ms <= dwell_e

    assert mid_e - mid_s == MAX_CLIP_DURATION_MS
    assert mid_s == detected_ms - MAX_CLIP_DURATION_MS // 2
    assert mid_e == detected_ms + MAX_CLIP_DURATION_MS // 2


def test_consecutive_range_requests_reuse_clip_info_and_total_size(
    client, monkeypatch
):
    anomaly = _make_anomaly()
    monkeypatch.setattr(main, "pg_repo", FakeAnomalyRepo(anomaly=anomaly))

    info_calls = 0
    clip_bytes = b"0123456789abcdefgh"  # 18 bytes

    def growing_info(cam_id, start_ms, end_ms, anomaly_id=""):
        nonlocal info_calls
        info_calls += 1
        # Simulate growing segment if re-queried after initial call.
        size = 18 if info_calls == 1 else 25
        return {"available": True, "file_size": size, "duration_ms": 3000}

    def fake_stream(cam, s, e, offset_bytes=0, anomaly_id=""):
        yield clip_bytes[offset_bytes:]

    monkeypatch.setattr(video_service_client, "get_clip_info", growing_info)
    monkeypatch.setattr(video_service_client, "stream_clip", fake_stream)

    r_info = client.get(f"/anomalies/{anomaly.anomaly_id}/video/info")
    assert r_info.status_code == 200
    assert r_info.json()["file_size"] == 18

    r1 = client.get(
        f"/anomalies/{anomaly.anomaly_id}/video",
        headers={"Range": "bytes=0-5"},
    )
    r2 = client.get(
        f"/anomalies/{anomaly.anomaly_id}/video",
        headers={"Range": "bytes=6-11"},
    )
    assert info_calls == 1
    assert r1.status_code == 206
    assert r2.status_code == 206
    assert r1.headers["content-range"] == "bytes 0-5/18"
    assert r2.headers["content-range"] == "bytes 6-11/18"
    assert r1.content == b"012345"
    assert r2.content == b"6789ab"


def test_unavailable_clip_info_is_not_cached(client, monkeypatch):
    anomaly = _make_anomaly()
    monkeypatch.setattr(main, "pg_repo", FakeAnomalyRepo(anomaly=anomaly))

    calls = 0

    def flip_info(cam_id, start_ms, end_ms, anomaly_id=""):
        nonlocal calls
        calls += 1
        if calls == 1:
            return {"available": False, "file_size": 0, "duration_ms": 0}
        return {"available": True, "file_size": 10, "duration_ms": 1000}

    monkeypatch.setattr(video_service_client, "get_clip_info", flip_info)

    r1 = client.get(f"/anomalies/{anomaly.anomaly_id}/video/info")
    r2 = client.get(f"/anomalies/{anomaly.anomaly_id}/video/info")
    assert r1.status_code == 200 and r1.json()["available"] is False
    assert r2.status_code == 200 and r2.json()["available"] is True
    assert calls == 2


# --------------------------------------------------------------------
# Event video (T3-33)
# --------------------------------------------------------------------


class FakeEventRepo:
    """Repo double that only knows events."""

    def __init__(self, event=None, error=None):
        self.event = event
        self.error = error

    async def get_event(self, event_id):
        if self.error is not None:
            raise self.error
        return self.event


def _make_event(
    event_id=None,
    camera_id=None,
    event_start=None,
    event_end=None,
    occurred_at=None,
):
    return SimpleNamespace(
        event_id=event_id or uuid4(),
        camera_id=camera_id or uuid4(),
        event_start=event_start,
        event_end=event_end,
        occurred_at=occurred_at
        or datetime(2026, 11, 14, 12, 0, 0, tzinfo=timezone.utc),
    )


def test_u3_33_03_event_video_requires_db_and_known_event(client, monkeypatch):
    event_id = uuid4()
    monkeypatch.setattr(main, "pg_repo", None)
    assert client.get(f"/events/{event_id}/video/info").status_code == 503

    monkeypatch.setattr(main, "pg_repo", FakeEventRepo(event=None))
    resp = client.get(f"/events/{event_id}/video/info")
    assert resp.status_code == 404
    assert resp.json()["detail"] == "Event not found"
    assert client.get(f"/events/{event_id}/video").status_code == 404

    monkeypatch.setattr(
        main, "pg_repo", FakeEventRepo(error=RuntimeError("db down"))
    )
    resp = client.get(f"/events/{event_id}/video/info")
    assert resp.status_code == 503
    assert resp.json()["detail"] == "Could not load event"


def test_u3_33_03_event_video_info_forwards_padded_window(client, monkeypatch):
    cam_id = uuid4()
    start_dt = datetime(2026, 11, 14, 12, 0, 10, tzinfo=timezone.utc)
    end_dt = datetime(2026, 11, 14, 12, 0, 20, tzinfo=timezone.utc)
    event = _make_event(
        camera_id=cam_id,
        event_start=start_dt,
        event_end=end_dt,
        occurred_at=end_dt,
    )
    monkeypatch.setattr(main, "pg_repo", FakeEventRepo(event=event))
    monkeypatch.setattr(main.config, "clip_padding_seconds", 5)

    captured = {}

    def fake_info(camera_id, start_ms, end_ms, anomaly_id=""):
        captured["args"] = (camera_id, start_ms, end_ms, anomaly_id)
        return {"available": True, "file_size": 100}

    monkeypatch.setattr(video_service_client, "get_clip_info", fake_info)

    resp = client.get(f"/events/{event.event_id}/video/info")
    assert resp.status_code == 200
    assert resp.json()["available"] is True
    # A regular event has no anomaly to pass on to video-service.
    assert captured["args"] == (
        str(cam_id),
        int(start_dt.timestamp() * 1000) - 5000,
        int(end_dt.timestamp() * 1000) + 5000,
        "",
    )


def test_u3_33_03_event_without_end_uses_occurred_at(client, monkeypatch):
    occurred = datetime(2026, 11, 14, 12, 0, 15, tzinfo=timezone.utc)
    event = _make_event(event_start=occurred, occurred_at=occurred)
    monkeypatch.setattr(main, "pg_repo", FakeEventRepo(event=event))
    monkeypatch.setattr(main.config, "clip_padding_seconds", 3)

    captured = {}

    def fake_info(camera_id, start_ms, end_ms, anomaly_id=""):
        captured["window"] = (start_ms, end_ms)
        return {"available": False, "file_size": 0}

    monkeypatch.setattr(video_service_client, "get_clip_info", fake_info)
    resp = client.get(f"/events/{event.event_id}/video/info")
    assert resp.status_code == 200
    occ_ms = int(occurred.timestamp() * 1000)
    assert captured["window"] == (occ_ms - 3000, occ_ms + 3000)


def test_u3_33_03_long_event_window_clamped_around_occurred_at(
    client, monkeypatch
):
    from datetime import timedelta
    from main import MAX_CLIP_DURATION_MS

    occurred = datetime(2026, 11, 15, 12, 30, 0, tzinfo=timezone.utc)
    event = _make_event(
        event_start=occurred - timedelta(minutes=30),
        event_end=occurred,
        occurred_at=occurred,
    )
    monkeypatch.setattr(main, "pg_repo", FakeEventRepo(event=event))

    captured = {}

    def fake_info(camera_id, start_ms, end_ms, anomaly_id=""):
        captured["window"] = (start_ms, end_ms)
        return {"available": True, "file_size": 100}

    monkeypatch.setattr(video_service_client, "get_clip_info", fake_info)
    resp = client.get(f"/events/{event.event_id}/video/info")
    assert resp.status_code == 200

    start_ms, end_ms = captured["window"]
    occ_ms = int(occurred.timestamp() * 1000)
    assert end_ms - start_ms == MAX_CLIP_DURATION_MS
    assert start_ms <= occ_ms <= end_ms


def test_u3_33_03_event_video_info_service_unavailable(client, monkeypatch):
    event = _make_event()
    monkeypatch.setattr(main, "pg_repo", FakeEventRepo(event=event))
    monkeypatch.setattr(
        video_service_client, "get_clip_info", lambda *a, **kw: None
    )

    resp = client.get(f"/events/{event.event_id}/video/info")
    assert resp.status_code == 503
    assert resp.json()["detail"] == "Video service unavailable"


def test_u3_33_03_event_video_clip_not_found(client, monkeypatch):
    event = _make_event()
    monkeypatch.setattr(main, "pg_repo", FakeEventRepo(event=event))
    monkeypatch.setattr(
        video_service_client,
        "get_clip_info",
        lambda *a, **kw: {"available": False},
    )

    resp = client.get(f"/events/{event.event_id}/video")
    assert resp.status_code == 404
    assert resp.json()["detail"] == "Clip not found for event"


def test_u3_33_03_event_video_clip_streams_full_and_range(client, monkeypatch):
    event = _make_event()
    clip_bytes = b"0123456789abcdefgh"  # 18 bytes
    monkeypatch.setattr(main, "pg_repo", FakeEventRepo(event=event))
    monkeypatch.setattr(
        video_service_client,
        "get_clip_info",
        lambda *a, **kw: {"available": True, "file_size": 18},
    )

    def fake_stream(cam, s, e, offset_bytes=0, anomaly_id=""):
        yield clip_bytes[offset_bytes:]

    monkeypatch.setattr(video_service_client, "stream_clip", fake_stream)

    full = client.get(f"/events/{event.event_id}/video")
    assert full.status_code == 200
    assert full.headers["content-type"] == "video/mp4"
    assert full.headers["accept-ranges"] == "bytes"
    assert (
        f'filename="{event.event_id}.mp4"'
        in (full.headers["content-disposition"])
    )
    assert full.content == clip_bytes

    part = client.get(
        f"/events/{event.event_id}/video", headers={"Range": "bytes=0-7"}
    )
    assert part.status_code == 206
    assert part.headers["content-range"] == "bytes 0-7/18"
    assert part.content == b"01234567"
