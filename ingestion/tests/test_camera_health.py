"""Unit tests for camera image health (story T1-19).

tests/fixtures/image_health_events.jsonl is a real recording from the
team's camera: the subscription reply, the initial value of every type,
then a covered lens (block, underexposure, unsuitability) and uncovered.
"""

import asyncio
import json
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import AsyncMock, MagicMock

import pytest
from aiohttp import WSMsgType

import camera_health
import camera_login
import grpc_client
from camera_health import (
    HEALTH_TYPES,
    TOPIC_FILTER,
    HealthTracker,
    camera_time,
    follow_health_events,
    parse_health_notification,
    stream_camera_health,
)
from config import CameraConfig, Config
from domain import CameraHealth, HealthCondition
from grpc_client import GrpcClient

FIXTURE = Path(__file__).parent / "fixtures" / "image_health_events.jsonl"
CAMERA_ID = "00000000-0000-0000-0000-0000000000c1"


def recorded_messages():
    return [json.loads(line) for line in FIXTURE.read_text().splitlines()]


def notify(topic, active, timestamp=1795013351114):
    return {
        "apiVersion": "1.0",
        "method": "events:notify",
        "params": {
            "notification": {
                "topic": camera_health.TOPIC_PREFIX + topic,
                "timestamp": timestamp,
                "message": {
                    "source": {},
                    "key": {},
                    "data": {"active": active},
                },
            }
        },
    }


def camera(camera_id=CAMERA_ID):
    return CameraConfig(
        host="192.168.0.90",
        username="operator",
        password="fixture",
        verify_tls=False,
        channel_id=1,
        topic="com.axis.scene.frame.v1",
        camera_id=camera_id,
    )


TIMEOUT = object()
CLOSED = object()


class FakeWebSocket:
    """Replays messages. TIMEOUT times out receive, CLOSED ends."""

    def __init__(self, items):
        self._items = list(items)
        self.send_json = AsyncMock()
        self.timeouts = []

    async def receive(self, timeout=None):
        self.timeouts.append(timeout)
        item = self._items.pop(0) if self._items else CLOSED
        if item is TIMEOUT:
            raise asyncio.TimeoutError
        if item is CLOSED:
            return SimpleNamespace(type=WSMsgType.CLOSED, data=None)
        return SimpleNamespace(type=WSMsgType.TEXT, data=json.dumps(item))


def follow(items, results=()):
    """Run follow_health_events over items; returns what was sent.

    results are what the sends return in turn (True after they run out).
    """
    sent = []
    outcomes = list(results)

    async def send(state):
        sent.append(state)
        return outcomes.pop(0) if outcomes else True

    websocket = FakeWebSocket(items)
    asyncio.run(
        follow_health_events(websocket, HealthTracker(CAMERA_ID), send)
    )
    return websocket, sent


def active_types(state):
    return [c.type for c in state.conditions if c.active]


# ============== U1-19-01: parse the camera's events ============


def test_u1_19_01_recorded_events_are_parsed():
    # Arrange
    messages = recorded_messages()

    # Act
    parsed = [parse_health_notification(m) for m in messages]

    # Assert: the reply and the six Any-Active-Events give nothing
    conditions = [c for c in parsed if c is not None]
    assert len(conditions) == 10
    assert {c.type for c in conditions} == set(HEALTH_TYPES)
    block = [c for c in conditions if c.type == "block"]
    assert [c.active for c in block] == [False, True, False]
    assert block[1].changed_at == "2026-11-18T14:49:11.114Z"


@pytest.mark.parametrize(
    "topic,expected",
    [
        ("Block", "block"),
        ("Redirect", "redirect"),
        ("Blur", "blur"),
        ("Under-Exposure", "underexposure"),
        ("Unsuitability", "unsuitability"),
        ("Any-Active-Events", None),
        ("SomethingNew", None),
    ],
)
def test_u1_19_01_topic_gives_type(topic, expected):
    # Act
    condition = parse_health_notification(notify(topic, "1"))

    # Assert
    assert (condition.type if condition else None) == expected


@pytest.mark.parametrize(
    "message",
    [
        {"method": "events:configure", "data": {}},
        {"method": "events:notify", "params": {}},
        {
            "method": "events:notify",
            "params": {
                "notification": {
                    "topic": "tnsaxis:CameraApplicationPlatform/"
                    "ObjectAnalytics/Device1Scenario1",
                    "message": {"data": {"active": "1"}},
                }
            },
        },
        notify("Block", "maybe"),
        notify("Block", None),
    ],
)
def test_u1_19_01_other_messages_give_nothing(message):
    assert parse_health_notification(message) is None


def test_u1_19_04_camera_time_is_rfc3339_utc():
    assert camera_time(1795012456190) == "2026-11-18T14:34:16.190Z"


def test_u1_19_04_missing_camera_time_is_now():
    # Act
    value = camera_time(None)

    # Assert: a valid time, not an error
    assert value.endswith("Z") and value[:2] == "20"


# ============== HealthTracker ========================


def test_u1_19_01_tracker_reports_changes_only():
    # Arrange
    tracker = HealthTracker(CAMERA_ID)
    first = HealthCondition("block", False, "2026-11-18T14:34:16.190Z")
    same_later = HealthCondition("block", False, "2026-11-18T14:50:00.000Z")
    changed = HealthCondition("block", True, "2026-11-18T14:49:11.114Z")

    # Act and assert
    assert tracker.apply(first) is True
    assert tracker.apply(same_later) is False
    assert tracker._conditions["block"].changed_at == first.changed_at
    assert tracker.apply(changed) is True
    assert tracker._conditions["block"].changed_at == changed.changed_at


def test_u1_19_03_camera_is_unavailable_until_all_types_are_known():
    # Arrange
    tracker = HealthTracker(CAMERA_ID)

    # Act: every type but the last
    for health_type in HEALTH_TYPES[:-1]:
        tracker.apply(HealthCondition(health_type, False, "t"))
    partial = tracker.state()
    tracker.apply(HealthCondition(HEALTH_TYPES[-1], False, "t"))
    complete = tracker.state()

    # Assert
    assert partial == CameraHealth(CAMERA_ID, False, [])
    assert complete.available and len(complete.conditions) == 5


def test_u1_19_01_tracker_state_is_in_type_order():
    # Arrange
    tracker = HealthTracker(CAMERA_ID)
    for health_type in reversed(HEALTH_TYPES):
        tracker.apply(HealthCondition(health_type, False, "t"))

    # Act
    state = tracker.state()

    # Assert
    assert state.available is True
    assert [c.type for c in state.conditions] == list(HEALTH_TYPES)


def test_u1_19_03_tracker_without_conditions_is_unavailable():
    # Arrange
    tracker = HealthTracker(CAMERA_ID)
    tracker.apply(HealthCondition("block", True, "t"))

    # Act
    tracker.reset()

    # Assert
    assert tracker.state() == CameraHealth(CAMERA_ID, False, [])


# ============== U1-19-01: follow the event stream ============


def test_u1_19_01_subscribes_to_image_health_only():
    # Act
    websocket, _ = follow([])

    # Assert
    request = websocket.send_json.await_args.args[0]
    assert request["method"] == "events:configure"
    assert request["params"]["eventFilterList"] == [
        {"topicFilter": TOPIC_FILTER}
    ]
    assert TOPIC_FILTER == (
        "tnsaxis:CameraApplicationPlatform/AXISImageHealthAnalytics//."
    )


def test_u1_19_01_recording_gives_initial_state_then_each_change():
    # Arrange: the initial values arrive before the first send, and the
    # rest of the recording after it
    messages = recorded_messages()
    initial, changes = messages[:7], messages[7:]

    # Act
    _, sent = follow([*initial, TIMEOUT, *changes])

    # Assert
    assert [active_types(s) for s in sent] == [
        [],
        ["block"],
        ["block", "underexposure"],
        ["block", "underexposure", "unsuitability"],
        ["block", "unsuitability"],
        ["unsuitability"],
    ]
    assert all(s.available and len(s.conditions) == 5 for s in sent)


def test_u1_19_03_heartbeat_resends_the_state():
    # Arrange
    initial = recorded_messages()[:7]

    # Act: two heartbeats without changes
    _, sent = follow([*initial, TIMEOUT, TIMEOUT, TIMEOUT])

    # Assert
    assert len(sent) == 3
    assert sent[0] == sent[1] == sent[2]


def test_u1_19_01_values_before_first_send_are_not_sent_one_by_one():
    # Act: only the initial values, then the stream closes
    _, sent = follow(recorded_messages()[:7])

    # Assert
    assert sent == []


def test_u1_19_01_rejected_subscription_raises():
    with pytest.raises(RuntimeError):
        follow([{"method": "events:configure", "error": {"code": 1}}])


# ============== stream_camera_health ========================


def test_u1_19_01_camera_without_id_is_skipped():
    # Arrange
    send = AsyncMock()
    session = MagicMock()

    # Act
    asyncio.run(stream_camera_health(camera(camera_id=""), session, send))

    # Assert
    send.assert_not_awaited()
    session.get.assert_not_called()


def test_u1_19_03_broken_connection_sends_unavailable(monkeypatch):
    # Arrange: the token request fails, and the wait before reconnecting
    # stops the loop
    async def fail_token(*_):
        raise ConnectionError("camera unreachable")

    async def stop(_):
        raise asyncio.CancelledError

    monkeypatch.setattr(camera_health, "camera_session_token", fail_token)
    monkeypatch.setattr(camera_health.asyncio, "sleep", stop)
    send = AsyncMock()

    # Act
    with pytest.raises(asyncio.CancelledError):
        asyncio.run(stream_camera_health(camera(), MagicMock(), send))

    # Assert
    send.assert_awaited_once_with(CameraHealth(CAMERA_ID, False, []))


class StalledLogin:
    """A camera that accepts the login request and never answers it.
    The second attempt stops the loop."""

    def __init__(self):
        self.attempts = 0

    def get(self, url, **kwargs):
        login = self

        class Response:
            async def __aenter__(self):
                login.attempts += 1
                if login.attempts == 2:
                    raise asyncio.CancelledError
                await asyncio.Event().wait()

            async def __aexit__(self, *exc):
                return False

        return Response()


def test_u1_19_03_stalled_login_is_retried(monkeypatch):
    # Arrange: the camera accepts the login and never answers it, as
    # half-way through a reboot
    monkeypatch.setattr(camera_login, "CAMERA_LOGIN_TIMEOUT_SEC", 0.05)
    session = StalledLogin()
    send = AsyncMock()

    # Act
    with pytest.raises(asyncio.CancelledError):
        asyncio.run(
            asyncio.wait_for(
                stream_camera_health(camera(), session, send, reconnect=0),
                timeout=5,
            )
        )

    # Assert: the login timed out, was reported, and was tried again
    send.assert_awaited_once_with(CameraHealth(CAMERA_ID, False, []))
    assert session.attempts == 2


# ============== gRPC client and configuration ========================


def test_u1_19_01_grpc_client_sends_full_state(monkeypatch):
    # Arrange
    stub = MagicMock()
    stub.SendCameraHealth.return_value = SimpleNamespace(success=True)
    client = GrpcClient("localhost:50051")
    client._stub = stub
    health = CameraHealth(
        CAMERA_ID,
        True,
        [HealthCondition("block", True, "2026-11-18T14:49:11.114Z")],
    )

    # Act
    result = client.send_camera_health(health)

    # Assert
    assert result is True
    request = stub.SendCameraHealth.call_args.args[0]
    assert isinstance(request, grpc_client.pb2.CameraHealth)
    assert request.camera_id == CAMERA_ID and request.available
    assert request.conditions[0].type == "block"
    assert request.conditions[0].active
    assert request.conditions[0].changed_at == "2026-11-18T14:49:11.114Z"


def test_u1_19_01_grpc_client_without_connection_returns_false():
    client = GrpcClient("localhost:50051")
    assert client.send_camera_health(CameraHealth(CAMERA_ID, False)) is False


@pytest.mark.parametrize(
    "value,expected", [(None, True), ("true", True), ("false", False)]
)
def test_u1_19_01_camera_health_enabled_setting(monkeypatch, value, expected):
    # Arrange
    monkeypatch.delenv("CAMERA_HEALTH_ENABLED", raising=False)
    if value is not None:
        monkeypatch.setenv("CAMERA_HEALTH_ENABLED", value)

    # Act
    config = Config.from_env(require_cameras=False)

    # Assert
    assert config.camera_health_enabled is expected


def test_u1_19_03_lost_camera_is_detected_by_ping(monkeypatch):
    # Arrange: the stream opens, then aiohttp closes it, as when the
    # camera stops answering pings, for example after a pulled cable
    async def token(*_):
        return "a+b/c="

    async def stop(_):
        raise asyncio.CancelledError

    monkeypatch.setattr(camera_health, "camera_session_token", token)
    monkeypatch.setattr(camera_health.asyncio, "sleep", stop)
    connect_kwargs = {}

    class Connect:
        def __init__(self, url, **kwargs):
            connect_kwargs.update(kwargs, url=url)

        async def __aenter__(self):
            return FakeWebSocket([*recorded_messages()[:7], TIMEOUT, CLOSED])

        async def __aexit__(self, *exc):
            return False

    session = MagicMock()
    session.ws_connect = Connect
    sent = []

    async def send(state):
        sent.append(state)

    # Act
    with pytest.raises(asyncio.CancelledError):
        asyncio.run(stream_camera_health(camera(), session, send))

    # Assert: pings are on, the token is URL-encoded, and the camera
    # went known, then unavailable
    assert connect_kwargs["heartbeat"] == camera_health.PING_SECONDS
    assert connect_kwargs["url"] == (
        "wss://192.168.0.90/vapix/ws-data-stream"
        "?wssession=a%2Bb%2Fc%3D&sources=events"
    )
    assert [s.available for s in sent] == [True, False]


def test_u1_19_11_failed_send_is_retried_after_a_second():
    # Arrange: the first send after the initial values fails
    initial = recorded_messages()[:7]

    # Act
    websocket, sent = follow([*initial, TIMEOUT, TIMEOUT], results=[False])

    # Assert: the next send is scheduled 1 s later instead of 10 s
    assert len(sent) == 2
    after_failure = websocket.timeouts[len(initial) + 1]
    after_success = websocket.timeouts[len(initial) + 2]
    assert after_failure <= camera_health.RETRY_SECONDS + 0.1
    assert after_success > camera_health.HEARTBEAT_SECONDS - 1
