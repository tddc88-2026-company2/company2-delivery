"""Tests for the markings in the video of an anomaly or a regular
event (T3-34)."""

from datetime import datetime, timezone
from types import SimpleNamespace
from uuid import uuid4

import pytest
from fastapi.testclient import TestClient

import main
from config import Config, InfluxSettings, max_box_gap_ms
from domain.models import OverlayLine, OverlayZone
from main import app
from repositories.postgres_repo import (
    _EVENT_ZONE,
    _PLACES_AT_LINES,
    _PLACES_AT_ZONES,
    PostgresRepo,
)
from repositories.track_positions import (
    TrackPositionsRepo,
    parse_positions,
    positions_query,
)

EVENT_START = datetime(2026, 11, 24, 12, 0, 10, tzinfo=timezone.utc)
EVENT_END = datetime(2026, 11, 24, 12, 0, 20, tzinfo=timezone.utc)
# With 5 seconds of padding the clip starts at 12:00:05.
CLIP_START_MS = int(EVENT_START.timestamp() * 1000) - 5000
CLIP_END_MS = int(EVENT_END.timestamp() * 1000) + 5000


class FakeRepo:
    """Stands in for PostgresRepo: one anomaly or one event, its zone
    and the camera's zones and lines."""

    def __init__(
        self,
        anomaly=None,
        event=None,
        zone=None,
        zone_error=None,
        places=None,
        places_error=None,
    ):
        self.anomaly = anomaly
        self.event = event
        self.zone = zone
        self.zone_error = zone_error
        self.places = places or ([], [])
        self.places_error = places_error
        self.zone_calls = []
        self.places_calls = []

    async def get_anomaly(self, anomaly_id):
        return self.anomaly

    async def get_event(self, event_id):
        return self.event

    async def get_event_zone(self, event_id):
        self.zone_calls.append(event_id)
        if self.zone_error:
            raise self.zone_error
        return self.zone

    async def get_places_at(self, camera_id, channel_id, at, event_id):
        self.places_calls.append((camera_id, channel_id, at, event_id))
        if self.places_error:
            raise self.places_error
        return self.places


class FakePositions:
    """Stands in for TrackPositionsRepo and keeps what it was asked."""

    def __init__(self, boxes=None, error=None):
        self._boxes = boxes or {}
        self._error = error
        self.calls = []

    async def boxes(self, camera_id, channel_id, track_ids, start_ms, end_ms):
        self.calls.append(
            (camera_id, channel_id, list(track_ids), start_ms, end_ms)
        )
        if self._error:
            raise self._error
        return self._boxes


def _track(track_id, role="subject", object_type="Human"):
    return SimpleNamespace(
        track_id=track_id, role=role, object_type=object_type
    )


def _anomaly(tracks, camera_id=None):
    return SimpleNamespace(
        anomaly_id=uuid4(),
        event_id=uuid4(),
        camera_id=camera_id or uuid4(),
        channel_id="1",
        event_start=EVENT_START,
        event_end=EVENT_END,
        detected_at=EVENT_END,
        tracks=tracks,
    )


def _event(tracks, camera_id=None, event_start=EVENT_START):
    """A regular event: it has no anomaly and no detection time."""
    return SimpleNamespace(
        event_id=uuid4(),
        anomaly_id=None,
        camera_id=camera_id or uuid4(),
        channel_id="1",
        event_start=event_start,
        event_end=EVENT_END,
        occurred_at=EVENT_END,
        tracks=tracks,
    )


@pytest.fixture
def client(monkeypatch):
    monkeypatch.setattr(main.config, "clip_padding_seconds", 5)
    monkeypatch.setattr(main.config, "overlay_time_offset_ms", 0)
    return TestClient(app)


def _use(
    monkeypatch,
    anomaly,
    positions=None,
    zone=None,
    zone_error=None,
    places=None,
    places_error=None,
    event=None,
):
    repo = FakeRepo(
        anomaly=anomaly,
        event=event,
        zone=zone,
        zone_error=zone_error,
        places=places,
        places_error=places_error,
    )
    monkeypatch.setattr(main, "pg_repo", repo)
    monkeypatch.setattr(main, "positions_repo", positions)
    return repo


def test_u3_34_02_overlay_returns_boxes_timed_from_clip_start(
    client, monkeypatch
):
    anomaly = _anomaly([_track("t1")])
    positions = FakePositions(
        {
            "t1": [
                [CLIP_START_MS + 1000, 0.1, 0.2, 0.3, 0.6],
                [CLIP_START_MS + 1200, 0.11, 0.2, 0.31, 0.6],
            ]
        }
    )
    _use(monkeypatch, anomaly, positions)

    resp = client.get(f"/anomalies/{anomaly.anomaly_id}/overlay")

    assert resp.status_code == 200
    body = resp.json()
    assert body["clip_start"] == "2026-11-24T12:00:05Z"
    assert body["clip_end"] == "2026-11-24T12:00:25Z"
    assert body["zone"] is None
    assert body["tracks"] == [
        {
            "track_id": "t1",
            "role": "subject",
            "object_type": "Human",
            "boxes": [
                [1000.0, 0.1, 0.2, 0.3, 0.6],
                [1200.0, 0.11, 0.2, 0.31, 0.6],
            ],
        }
    ]


def test_u3_34_02_overlay_reads_the_clip_window_with_a_margin(
    client, monkeypatch
):
    camera_id = uuid4()
    anomaly = _anomaly([_track("t1")], camera_id=camera_id)
    positions = FakePositions()
    _use(monkeypatch, anomaly, positions)

    client.get(f"/anomalies/{anomaly.anomaly_id}/overlay")

    assert positions.calls == [
        (
            str(camera_id),
            "1",
            ["t1"],
            CLIP_START_MS - 2000,
            CLIP_END_MS + 2000,
        )
    ]


def test_u3_34_02_overlay_returns_the_zone_of_the_event(client, monkeypatch):
    anomaly = _anomaly([])
    zone = OverlayZone(
        name="Entrance",
        polygon=[
            {"x": 0.1, "y": 0.1},
            {"x": 0.5, "y": 0.1},
            {"x": 0.5, "y": 0.5},
        ],
    )
    repo = _use(monkeypatch, anomaly, FakePositions(), zone=zone)

    body = client.get(f"/anomalies/{anomaly.anomaly_id}/overlay").json()

    assert repo.zone_calls == [anomaly.event_id]
    assert body["tracks"] == []
    assert body["zone"] == {
        "name": "Entrance",
        "polygon": [
            {"x": 0.1, "y": 0.1},
            {"x": 0.5, "y": 0.1},
            {"x": 0.5, "y": 0.5},
        ],
        "involved": False,
    }


def test_u3_34_02_overlay_returns_the_cameras_zones_and_lines_at_the_event(
    client, monkeypatch
):
    anomaly = _anomaly([])
    zone = OverlayZone(
        name="Left half",
        polygon=[
            {"x": 0, "y": 0},
            {"x": 0.5, "y": 0},
            {"x": 0.5, "y": 1},
            {"x": 0, "y": 1},
        ],
    )
    line = OverlayLine(
        name="Door",
        points=[{"x": 0.2, "y": 0.8}, {"x": 0.6, "y": 0.8}],
        involved=True,
    )
    repo = _use(monkeypatch, anomaly, FakePositions(), places=([zone], [line]))

    body = client.get(f"/anomalies/{anomaly.anomaly_id}/overlay").json()

    # The event's own zone and line are found from the event.
    assert repo.places_calls == [
        (anomaly.camera_id, "1", EVENT_START, anomaly.event_id)
    ]
    assert body["zones"] == [zone.model_dump()]
    assert body["lines"] == [
        {
            "name": "Door",
            "points": [{"x": 0.2, "y": 0.8}, {"x": 0.6, "y": 0.8}],
            "involved": True,
        }
    ]


def test_u3_34_02_overlay_without_zones_and_lines_when_reading_fails(
    client, monkeypatch
):
    anomaly = _anomaly([])
    _use(
        monkeypatch,
        anomaly,
        FakePositions(),
        places_error=RuntimeError("postgres is down"),
    )

    resp = client.get(f"/anomalies/{anomaly.anomaly_id}/overlay")

    assert resp.status_code == 200
    assert resp.json()["zones"] == []
    assert resp.json()["lines"] == []


def test_u3_34_02_overlay_unknown_anomaly_is_404(client, monkeypatch):
    _use(monkeypatch, None, FakePositions())

    resp = client.get(f"/anomalies/{uuid4()}/overlay")

    assert resp.status_code == 404


def test_u3_34_02_overlay_without_influxdb_is_empty(client, monkeypatch):
    anomaly = _anomaly([_track("t1")])
    _use(monkeypatch, anomaly, positions=None)

    resp = client.get(f"/anomalies/{anomaly.anomaly_id}/overlay")

    assert resp.status_code == 200
    assert resp.json()["tracks"] == []


def test_u3_34_02_overlay_is_empty_when_reading_fails(client, monkeypatch):
    anomaly = _anomaly([_track("t1")])
    _use(
        monkeypatch,
        anomaly,
        FakePositions(error=OSError("influxdb is down")),
        zone_error=RuntimeError("postgres is down"),
    )

    resp = client.get(f"/anomalies/{anomaly.anomaly_id}/overlay")

    assert resp.status_code == 200
    assert resp.json()["tracks"] == []
    assert resp.json()["zone"] is None


def test_u3_34_04_overlay_asks_only_for_the_tracks_of_the_event(
    client, monkeypatch
):
    anomaly = _anomaly(
        [_track("giver", role="giver"), _track("receiver", role="receiver")]
    )
    # A box of a track that is not in the event must not be returned,
    # and a track of the event without boxes is left out.
    positions = FakePositions(
        {
            "giver": [[CLIP_START_MS, 0.1, 0.1, 0.2, 0.2]],
            "bystander": [[CLIP_START_MS, 0.5, 0.5, 0.6, 0.6]],
        }
    )
    _use(monkeypatch, anomaly, positions)

    body = client.get(f"/anomalies/{anomaly.anomaly_id}/overlay").json()

    assert positions.calls[0][2] == ["giver", "receiver"]
    assert [track["track_id"] for track in body["tracks"]] == ["giver"]
    assert body["tracks"][0]["role"] == "giver"


def test_u3_34_02_overlay_time_offset_moves_the_boxes(client, monkeypatch):
    anomaly = _anomaly([_track("t1")])
    positions = FakePositions(
        {"t1": [[CLIP_START_MS + 1000, 0.1, 0.2, 0.3, 0.6]]}
    )
    _use(monkeypatch, anomaly, positions)
    monkeypatch.setattr(main.config, "overlay_time_offset_ms", 400)

    body = client.get(f"/anomalies/{anomaly.anomaly_id}/overlay").json()

    # The box is drawn 400 ms later, and the read window follows.
    assert body["tracks"][0]["boxes"][0][0] == 1400.0
    assert positions.calls[0][3] == CLIP_START_MS - 2000 - 400
    assert positions.calls[0][4] == CLIP_END_MS + 2000 - 400


def test_u3_34_09_overlay_returns_the_longest_gap_between_boxes(
    client, monkeypatch
):
    anomaly = _anomaly([_track("t1")])
    _use(monkeypatch, anomaly, FakePositions({}))
    monkeypatch.setattr(main.config, "overlay_max_box_gap_ms", 2500)

    body = client.get(f"/anomalies/{anomaly.anomaly_id}/overlay").json()

    assert body["max_box_age_ms"] == 2500


# ------------------------------------------------------------------
# A regular event's video is marked as an anomaly's is (U3-34-11)
# ------------------------------------------------------------------


def test_u3_34_11_event_overlay_returns_boxes_timed_from_clip_start(
    client, monkeypatch
):
    event = _event([_track("t1")])
    positions = FakePositions(
        {
            "t1": [
                [CLIP_START_MS + 1000, 0.1, 0.2, 0.3, 0.6],
                [CLIP_START_MS + 1200, 0.11, 0.2, 0.31, 0.6],
            ]
        }
    )
    _use(monkeypatch, None, positions, event=event)

    resp = client.get(f"/events/{event.event_id}/overlay")

    assert resp.status_code == 200
    body = resp.json()
    assert body["clip_start"] == "2026-11-24T12:00:05Z"
    assert body["clip_end"] == "2026-11-24T12:00:25Z"
    assert body["tracks"] == [
        {
            "track_id": "t1",
            "role": "subject",
            "object_type": "Human",
            "boxes": [
                [1000.0, 0.1, 0.2, 0.3, 0.6],
                [1200.0, 0.11, 0.2, 0.31, 0.6],
            ],
        }
    ]


def test_u3_34_11_event_overlay_is_timed_from_the_clip_the_video_serves(
    client, monkeypatch
):
    """The boxes are in step with the video only if both count from the
    same start: the overlay's clip is the one asked of video-service."""
    event = _event([_track("t1")])
    _use(monkeypatch, None, FakePositions(), event=event)
    asked = []

    async def fake_info(camera_id, start_ms, end_ms, **kwargs):
        asked.append((camera_id, start_ms, end_ms))
        return {"available": True, "file_size": 1}

    monkeypatch.setattr(main, "_get_or_fetch_clip_info", fake_info)

    client.get(f"/events/{event.event_id}/video/info")
    body = client.get(f"/events/{event.event_id}/overlay").json()

    (_, start_ms, end_ms) = asked[0]
    clip_start = datetime.fromisoformat(body["clip_start"])
    clip_end = datetime.fromisoformat(body["clip_end"])
    assert int(clip_start.timestamp() * 1000) == start_ms == CLIP_START_MS
    assert int(clip_end.timestamp() * 1000) == end_ms == CLIP_END_MS


def test_u3_34_11_event_overlay_reads_the_clip_window_with_a_margin(
    client, monkeypatch
):
    camera_id = uuid4()
    event = _event(
        [_track("giver", role="giver"), _track("receiver", role="receiver")],
        camera_id=camera_id,
    )
    positions = FakePositions(
        {
            "giver": [[CLIP_START_MS, 0.1, 0.1, 0.2, 0.2]],
            "bystander": [[CLIP_START_MS, 0.5, 0.5, 0.6, 0.6]],
        }
    )
    _use(monkeypatch, None, positions, event=event)

    body = client.get(f"/events/{event.event_id}/overlay").json()

    # Only the event's own tracks are asked for and returned.
    assert positions.calls == [
        (
            str(camera_id),
            "1",
            ["giver", "receiver"],
            CLIP_START_MS - 2000,
            CLIP_END_MS + 2000,
        )
    ]
    assert [track["track_id"] for track in body["tracks"]] == ["giver"]


def test_u3_34_11_event_overlay_time_offset_moves_the_boxes(
    client, monkeypatch
):
    event = _event([_track("t1")])
    positions = FakePositions(
        {"t1": [[CLIP_START_MS + 1000, 0.1, 0.2, 0.3, 0.6]]}
    )
    _use(monkeypatch, None, positions, event=event)
    monkeypatch.setattr(main.config, "overlay_time_offset_ms", 400)

    body = client.get(f"/events/{event.event_id}/overlay").json()

    assert body["tracks"][0]["boxes"][0][0] == 1400.0
    assert positions.calls[0][3] == CLIP_START_MS - 2000 - 400


def test_u3_34_11_event_overlay_returns_the_zone_zones_and_lines(
    client, monkeypatch
):
    event = _event([])
    zone = OverlayZone(
        name="Entrance",
        polygon=[
            {"x": 0.1, "y": 0.1},
            {"x": 0.5, "y": 0.1},
            {"x": 0.5, "y": 0.5},
        ],
        involved=True,
    )
    line = OverlayLine(
        name="Door",
        points=[{"x": 0.2, "y": 0.8}, {"x": 0.6, "y": 0.8}],
        involved=True,
    )
    repo = _use(
        monkeypatch,
        None,
        FakePositions(),
        zone=zone,
        places=([zone], [line]),
        event=event,
    )

    body = client.get(f"/events/{event.event_id}/overlay").json()

    assert repo.zone_calls == [event.event_id]
    assert repo.places_calls == [
        (event.camera_id, "1", EVENT_START, event.event_id)
    ]
    assert body["zone"] == zone.model_dump()
    assert body["zones"] == [zone.model_dump()]
    assert body["lines"] == [line.model_dump()]


def test_u3_34_11_event_overlay_without_a_start_uses_when_it_occurred(
    client, monkeypatch
):
    event = _event([], event_start=None)
    repo = _use(monkeypatch, None, FakePositions(), event=event)

    body = client.get(f"/events/{event.event_id}/overlay").json()

    assert repo.places_calls[0][2] == EVENT_END
    assert body["clip_start"] == "2026-11-24T12:00:15Z"


def test_u3_34_11_event_overlay_unknown_event_is_404(client, monkeypatch):
    _use(monkeypatch, None, FakePositions(), event=None)

    resp = client.get(f"/events/{uuid4()}/overlay")

    assert resp.status_code == 404


def test_u3_34_11_event_overlay_without_influxdb_is_empty(client, monkeypatch):
    event = _event([_track("t1")])
    _use(monkeypatch, None, positions=None, event=event)

    resp = client.get(f"/events/{event.event_id}/overlay")

    assert resp.status_code == 200
    assert resp.json()["tracks"] == []


def test_u3_34_11_event_overlay_is_empty_when_reading_fails(
    client, monkeypatch
):
    event = _event([_track("t1")])
    _use(
        monkeypatch,
        None,
        FakePositions(error=OSError("influxdb is down")),
        zone_error=RuntimeError("postgres is down"),
        places_error=RuntimeError("postgres is down"),
        event=event,
    )

    resp = client.get(f"/events/{event.event_id}/overlay")

    assert resp.status_code == 200
    body = resp.json()
    assert body["tracks"] == []
    assert body["zone"] is None
    assert body["zones"] == []
    assert body["lines"] == []


def test_u3_34_11_zone_and_line_queries_start_from_the_event():
    """A regular event has no row in anomalies, so the queries must not
    go through that table to find the event's zone and line."""
    for query in (_EVENT_ZONE, _PLACES_AT_ZONES, _PLACES_AT_LINES):
        assert "anomalies" not in query
    assert "WHERE e.event_id = $1" in _EVENT_ZONE
    assert "WHERE e.event_id = $4" in _PLACES_AT_ZONES
    assert "WHERE e.event_id = $4" in _PLACES_AT_LINES


_POLYGON = '[{"x": 0, "y": 0}, {"x": 1, "y": 0}, {"x": 1, "y": 1}]'


class _PlacesConnection:
    """Stands in for an asyncpg connection; keeps what it was asked."""

    def __init__(self):
        self.calls = []

    async def fetch(self, query, *args):
        self.calls.append((query, args))
        if query is _PLACES_AT_ZONES:
            return [
                {
                    "name": "Entrance",
                    "polygon": _POLYGON,
                    "involved": True,
                }
            ]
        return [
            {
                "name": "Door",
                "points": '[{"x": 0.2, "y": 0.8}, {"x": 0.6, "y": 0.8}]',
                "involved": False,
            }
        ]


class _PlacesPool:
    def __init__(self, zone_row=None):
        self.connection = _PlacesConnection()
        self.zone_row = zone_row
        self.zone_calls = []

    def acquire(self):
        connection = self.connection

        class _Acquired:
            async def __aenter__(self):
                return connection

            async def __aexit__(self, *exc):
                return False

        return _Acquired()

    async def fetchrow(self, query, *args):
        self.zone_calls.append((query, args))
        return self.zone_row


@pytest.mark.anyio
async def test_u3_34_11_places_at_asks_with_the_event():
    pool = _PlacesPool()
    camera_id, event_id = uuid4(), uuid4()

    zones, lines = await PostgresRepo(pool).get_places_at(
        camera_id, "1", EVENT_START, event_id
    )

    assert pool.connection.calls == [
        (_PLACES_AT_ZONES, (camera_id, "1", EVENT_START, event_id)),
        (_PLACES_AT_LINES, (camera_id, "1", EVENT_START, event_id)),
    ]
    assert zones[0].name == "Entrance" and zones[0].involved is True
    assert lines[0].name == "Door" and lines[0].involved is False


@pytest.mark.anyio
async def test_u3_34_11_event_zone_is_read_with_the_event():
    pool = _PlacesPool(zone_row={"name": "Entrance", "polygon": _POLYGON})
    event_id = uuid4()

    zone = await PostgresRepo(pool).get_event_zone(event_id)

    assert pool.zone_calls == [(_EVENT_ZONE, (event_id,))]
    assert zone.name == "Entrance"
    assert zone.involved is True
    assert await PostgresRepo(_PlacesPool()).get_event_zone(event_id) is None


def test_u3_34_02_positions_query_selects_camera_channel_and_tracks():
    flux = positions_query(
        "axis_data", "cam-1", "1", ["t1", "t2"], 1_000, 61_000
    )

    assert 'from(bucket: "axis_data")' in flux
    assert (
        "range(start: 1970-01-01T00:00:01.000Z, "
        "stop: 1970-01-01T00:01:01.000Z)" in flux
    )
    assert 'r._measurement == "track_positions"' in flux
    assert 'r.channel_id == "1"' in flux
    assert 'set: ["t1", "t2"]' in flux
    assert 'not exists r.camera_id or r.camera_id == "cam-1"' in flux


def test_u3_34_02_positions_query_quotes_its_values():
    flux = positions_query("b", "cam", "1", ['t"]) |> drop()'], 0, 1)

    assert r'"t\"]) |> drop()"' in flux


def test_u3_34_02_parse_positions_reads_boxes_per_track_oldest_first():
    text = (
        ",result,table,time_ms,track_id,bottom,left,right,top\r\n"
        ",_result,0,2000,t1,0.6,0.11,0.31,0.2\r\n"
        ",_result,0,1000,t1,0.6,0.1,0.3,0.2\r\n"
        ",_result,0,1500,t2,0.9,0.5,0.7,0.4\r\n"
        "\r\n"
    )

    assert parse_positions(text) == {
        "t1": [
            [1000.0, 0.1, 0.2, 0.3, 0.6],
            [2000.0, 0.11, 0.2, 0.31, 0.6],
        ],
        "t2": [[1500.0, 0.5, 0.4, 0.7, 0.9]],
    }


def test_u3_34_02_parse_positions_skips_rows_without_all_edges():
    text = (
        ",result,table,time_ms,track_id,bottom,left,right,top\r\n"
        ",_result,0,1000,t1,0.6,,0.3,0.2\r\n"
        "\r\n"
        ",result,table,time_ms,track_id,left,top\r\n"
        ",_result,1,1000,t2,0.1,0.2\r\n"
    )

    assert parse_positions(text) == {}
    assert parse_positions("") == {}


def test_u3_34_02_positions_repo_sends_a_read_query(monkeypatch):
    seen = {}

    class Response:
        def __enter__(self):
            return self

        def __exit__(self, *args):
            return False

        def read(self):
            return (
                b",result,table,time_ms,track_id,bottom,left,right,top\r\n"
                b",_result,0,1000,t1,0.6,0.1,0.3,0.2\r\n"
            )

    def fake_open(request, timeout):
        seen["url"] = request.full_url
        seen["method"] = request.get_method()
        seen["token"] = request.get_header("Authorization")
        seen["flux"] = request.data.decode()
        return Response()

    monkeypatch.setattr("repositories.track_positions._open", fake_open)
    repo = TrackPositionsRepo(
        InfluxSettings(
            url="http://influxdb:8086/",
            token="read-token",
            org="my org",
            bucket="axis_data",
        )
    )

    import asyncio

    boxes = asyncio.run(repo.boxes("cam", "1", ["t1"], 0, 5000))

    assert boxes == {"t1": [[1000.0, 0.1, 0.2, 0.3, 0.6]]}
    assert seen["url"] == "http://influxdb:8086/api/v2/query?org=my+org"
    assert seen["method"] == "POST"
    assert seen["token"] == "Token read-token"
    assert "track_positions" in seen["flux"]


@pytest.mark.parametrize("scheme", ["file", "ftp", "data"])
def test_positions_repo_refuses_urls_that_are_not_http(
    tmp_path, monkeypatch, scheme
):
    """INFLUXDB_URL is only ever sent over HTTP or HTTPS. A file:,
    ftp: or data: URL raises URLError instead of being opened, even
    when an ftp_proxy or file_proxy could carry it, so a wrong
    setting cannot read a local file or send the token elsewhere
    (bandit B310)."""
    import asyncio
    import socket
    import threading
    from urllib.error import URLError

    # A file exactly where a file: request would read, and a proxy
    # that records whether anything reached it.
    secret = tmp_path / "api" / "v2" / "query?org=o"
    secret.parent.mkdir(parents=True)
    secret.write_text(
        ",result,table,time_ms,track_id,bottom,left,right,top\r\n"
        ",_result,0,1000,t1,0.6,0.1,0.3,0.2\r\n"
    )
    proxy = socket.socket()
    proxy.bind(("127.0.0.1", 0))
    proxy.listen()
    proxy.settimeout(0.5)
    reached = []

    def accept():
        try:
            reached.append(proxy.accept())
        except OSError:
            pass

    waiter = threading.Thread(target=accept, daemon=True)
    waiter.start()
    proxy_url = f"http://127.0.0.1:{proxy.getsockname()[1]}"
    for name in ("ftp_proxy", "file_proxy", "data_proxy"):
        monkeypatch.setenv(name, proxy_url)
    # As if Part 3 had started with these settings.
    import repositories.track_positions as track_positions

    monkeypatch.setattr(
        track_positions, "_OPENER", track_positions._build_opener()
    )
    url = {
        "file": f"file://{tmp_path}",
        "ftp": "ftp://influxdb",
        "data": "data:text/plain,x",
    }[scheme]
    repo = TrackPositionsRepo(InfluxSettings(url, "t", "o", "b"))

    try:
        with pytest.raises(URLError, match="unknown url type"):
            asyncio.run(repo.boxes("cam", "1", ["t1"], 0, 5000))
    finally:
        proxy.close()
        waiter.join(timeout=3)

    assert reached == [], "the request reached the proxy"


def test_positions_opener_takes_only_http_and_https_proxies(monkeypatch):
    """Proxy settings for other schemes give the opener no way to open
    them, so neither a request nor a redirect can use them."""
    from repositories.track_positions import _build_opener

    for name in ("http_proxy", "https_proxy", "ftp_proxy", "file_proxy"):
        monkeypatch.setenv(name, "http://127.0.0.1:9")

    opener = _build_opener()

    assert set(opener.handle_open) <= {"http", "https", "unknown"}


def test_u3_34_02_positions_repo_without_tracks_asks_nothing(monkeypatch):
    def fail(*args, **kwargs):
        raise AssertionError("InfluxDB was queried without tracks")

    monkeypatch.setattr("repositories.track_positions._open", fail)
    repo = TrackPositionsRepo(InfluxSettings("u", "t", "o", "b"))

    import asyncio

    assert asyncio.run(repo.boxes("cam", "1", [], 0, 5000)) == {}


def test_u3_34_02_influx_settings_need_all_four_values(monkeypatch):
    for name in (
        "INFLUXDB_URL",
        "INFLUXDB_TOKEN",
        "PART3_INFLUXDB_TOKEN",
        "INFLUXDB_ORG",
        "INFLUXDB_BUCKET",
    ):
        monkeypatch.delenv(name, raising=False)
    assert not InfluxSettings.from_env().enabled

    monkeypatch.setenv("INFLUXDB_URL", "http://influxdb:8086")
    monkeypatch.setenv("INFLUXDB_ORG", "org")
    monkeypatch.setenv("INFLUXDB_BUCKET", "axis_data")
    assert not InfluxSettings.from_env().enabled

    monkeypatch.setenv("INFLUXDB_TOKEN", "shared")
    assert InfluxSettings.from_env().token == "shared"
    # The read-only token wins when both are set.
    monkeypatch.setenv("PART3_INFLUXDB_TOKEN", "read-only")
    settings = InfluxSettings.from_env()
    assert settings.enabled
    assert settings.token == "read-only"


def test_u3_34_02_overlay_time_offset_from_env(monkeypatch):
    monkeypatch.setenv("DATABASE_URL", "postgresql://x")
    monkeypatch.setenv("OVERLAY_TIME_OFFSET_MS", "-250")
    assert Config.from_env().overlay_time_offset_ms == -250

    monkeypatch.setenv("OVERLAY_TIME_OFFSET_MS", "soon")
    assert Config.from_env().overlay_time_offset_ms == 0


def test_u3_34_09_max_box_gap_follows_part1s_sample_rate():
    # A still object is stored once a second, a moving one at the rate.
    assert max_box_gap_ms(5) == 1000
    assert max_box_gap_ms(1) == 1000
    assert max_box_gap_ms(0.5) == 2000
    assert max_box_gap_ms(0.3) == 3333
    # 0 stores nothing; the value does not matter, but stays sane.
    assert max_box_gap_ms(0) == 1000


def test_u3_34_09_max_box_gap_from_position_sample_hz(monkeypatch):
    monkeypatch.setenv("DATABASE_URL", "postgresql://x")
    monkeypatch.delenv("POSITION_SAMPLE_HZ", raising=False)
    assert Config.from_env().overlay_max_box_gap_ms == 1000

    monkeypatch.setenv("POSITION_SAMPLE_HZ", "0.5")
    assert Config.from_env().overlay_max_box_gap_ms == 2000

    for bad in ("fast", "-1"):
        monkeypatch.setenv("POSITION_SAMPLE_HZ", bad)
        assert Config.from_env().overlay_max_box_gap_ms == 1000
