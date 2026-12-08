"""Unit tests for unusual sound level (story T1-20).

tests/fixtures/sound_pressure_level_events.jsonl is a real recording
from Camera 1 with the upper threshold at 54 dBA while people talked:
the subscription reply, the state on subscribe (above the threshold),
then each change of tnsaxis:SoundPressureLevel/AboveThresholdUpper.
"""

import asyncio
import json
from collections import deque
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import MagicMock

import pytest
from aiohttp import WSMsgType

import grpc

import camera_login
import camera_snapshot
import grpc_client
import sound_level
from config import CameraConfig, Config
from domain import SendResult, SoundLevel
from grpc_client import GrpcClient
from sound_level import (
    TOPIC,
    LevelChange,
    SoundTracker,
    follow_sound_events,
    parse_sound_notification,
    stream_sound_level,
)

FIXTURE = (
    Path(__file__).parent / "fixtures" / "sound_pressure_level_events.jsonl"
)
CAMERA_ID = "00000000-0000-0000-0000-0000000000c2"
SOURCE = "AudioDevice0Input0"
MERGE, MAX_LENGTH = 5.0, 30.0
T0 = 1795441000000  # camera time, epoch ms


def recorded_messages():
    return [json.loads(line) for line in FIXTURE.read_text().splitlines()]


def notify(detected, timestamp, max_spl="54.000000", topic=TOPIC):
    return {
        "apiVersion": "1.0",
        "method": "events:notify",
        "params": {
            "notification": {
                "topic": topic,
                "timestamp": timestamp,
                "message": {
                    "source": {"AudioSource": SOURCE},
                    "key": {},
                    "data": {"Detected": detected, "MaxSPL": max_spl},
                },
            }
        },
    }


def change(detected, at_ms, level=None):
    return LevelChange(detected, at_ms, SOURCE, level)


def tracker():
    return SoundTracker(CAMERA_ID, MERGE, MAX_LENGTH)


def started_tracker():
    """A tracker that has had the state on subscribe: below."""
    t = tracker()
    t.apply(change(False, T0 - 60_000), T0)
    return t


def run(t, changes, poll_at=None):
    """Apply changes with the local clock equal to the camera's, then
    poll at poll_at; returns every finished sound."""
    finished = []
    for c in changes:
        finished += t.apply(c, c.time_ms)
    if poll_at is not None:
        finished += t.poll(poll_at)
    return finished


def camera(camera_id=CAMERA_ID, verify_tls=False):
    return CameraConfig(
        host="192.168.0.91",
        username="operator",
        password="fixture",
        verify_tls=verify_tls,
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
        self.sent_json = []

    async def send_json(self, data):
        self.sent_json.append(data)

    async def receive(self, timeout=None):
        item = self._items.pop(0) if self._items else CLOSED
        if item is TIMEOUT:
            raise asyncio.TimeoutError
        if item is CLOSED:
            return SimpleNamespace(type=WSMsgType.CLOSED, data=None)
        return SimpleNamespace(type=WSMsgType.TEXT, data=json.dumps(item))


def follow(items, clock_ms, results=(), unsent=None, step_ms=0):
    """Run follow_sound_events over items with a local clock that starts
    at clock_ms and moves step_ms each time it is read; returns the
    websocket, what was sent and what is still unsent."""
    sent = []
    outcomes = list(results)
    unsent = deque() if unsent is None else unsent

    async def send(sound):
        sent.append(sound)
        return outcomes.pop(0) if outcomes else SendResult.SENT

    readings = iter(
        range(clock_ms, clock_ms + 10_000 * step_ms + 1, step_ms or 1)
    )

    def clock():
        return next(readings) if step_ms else clock_ms

    websocket = FakeWebSocket(items)
    asyncio.run(
        follow_sound_events(
            websocket, tracker(), send, unsent, poll=0, clock=clock
        )
    )
    return websocket, sent, unsent


# ============== Parsing the camera's events ===========================


def test_u1_20_01_recorded_events_are_parsed():
    # Act
    changes = [parse_sound_notification(m) for m in recorded_messages()]

    # Assert: the subscription reply is no change, every event is
    assert changes[0] is None
    assert [c.detected for c in changes[1:]] == [
        True,
        False,
        True,
        False,
        True,
        False,
        True,
    ]
    assert changes[2] == LevelChange(False, 1795441231994, SOURCE, 64.535248)


@pytest.mark.parametrize(
    "message",
    [
        {"method": "events:configure", "data": {}},
        notify(
            "1", T0, topic="tnsaxis:SoundPressureLevel/BelowThresholdLower"
        ),
        notify("1", T0, topic="tnsaxis:SoundPressureLevel/Summary"),
        notify("maybe", T0),
        notify("1", None),
    ],
)
def test_u1_20_01_other_messages_give_nothing(message):
    assert parse_sound_notification(message) is None


def test_u1_20_02_missing_level_is_none():
    # Arrange
    message = notify("0", T0, max_spl="")

    # Act
    parsed = parse_sound_notification(message)

    # Assert
    assert parsed.max_level_dba is None


# ============== U1-20-01 and U1-20-02: one event per sound ==========


def test_u1_20_01_recording_gives_one_sound_per_sound():
    # Arrange: the camera's time is the local time
    t = tracker()
    changes = [
        c for c in map(parse_sound_notification, recorded_messages()) if c
    ]

    # Act: 2 s after the last change, the last sound is still going on
    finished = run(t, changes, poll_at=changes[-1].time_ms + 2_000)

    # Assert: the sound going on at subscribe is not reported, the next
    # two periods 0.26 s apart are one sound
    assert finished == [
        SoundLevel(
            camera_id=CAMERA_ID,
            audio_source=SOURCE,
            started_at="2026-11-23T13:40:32.890Z",
            duration_seconds=27.541,
            max_level_dba=68.354507,
            reached_max_length=False,
        )
    ]


def test_u1_20_01_sound_is_sent_when_the_merge_time_has_passed():
    # Arrange
    t = started_tracker()
    run(t, [change(True, T0), change(False, T0 + 2_000, 70.0)])

    # Act
    before = t.poll(T0 + 2_000 + 4_999)
    at = t.poll(T0 + 2_000 + 5_000)

    # Assert
    assert before == []
    assert [s.duration_seconds for s in at] == [2.0]


def test_u1_20_02_payload_has_camera_source_start_level_and_length():
    # Arrange
    t = started_tracker()

    # Act
    finished = run(
        t,
        [change(True, 1795441206714), change(False, 1795441209214, 81.25)],
        poll_at=1795441209214 + 5_000,
    )

    # Assert
    assert finished == [
        SoundLevel(
            CAMERA_ID, SOURCE, "2026-11-23T13:40:06.714Z", 2.5, 81.25, False
        )
    ]


def test_u1_20_02_highest_level_of_merged_periods_is_kept():
    # Arrange
    t = started_tracker()

    # Act
    finished = run(
        t,
        [
            change(True, T0),
            change(False, T0 + 1_000, 72.0),
            change(True, T0 + 2_000),
            change(False, T0 + 3_000, 66.0),
        ],
        poll_at=T0 + 10_000,
    )

    # Assert
    assert [s.max_level_dba for s in finished] == [72.0]


# ============== U1-20-03: merge periods less than the merge time apart


@pytest.mark.parametrize(
    "gap_ms,sounds", [(4_999, 1), (5_000, 2), (11_000, 2)]
)
def test_u1_20_03_periods_merge_within_the_merge_time(gap_ms, sounds):
    # Arrange
    t = started_tracker()
    first_end = T0 + 1_000

    # Act
    finished = run(
        t,
        [
            change(True, T0),
            change(False, first_end, 60.0),
            change(True, first_end + gap_ms),
            change(False, first_end + gap_ms + 1_000, 61.0),
        ],
        poll_at=first_end + gap_ms + 1_000 + 5_000,
    )

    # Assert
    assert len(finished) == sounds


def test_u1_20_03_merge_time_comes_from_the_tracker():
    # Arrange: a merge time of 0 sends each period on its own
    t = SoundTracker(CAMERA_ID, 0, MAX_LENGTH)
    t.apply(change(False, T0 - 1), T0 - 1)

    # Act
    finished = run(
        t,
        [
            change(True, T0),
            change(False, T0 + 1_000, 60.0),
            change(True, T0 + 1_001),
            change(False, T0 + 2_000, 61.0),
        ],
        poll_at=T0 + 2_000,
    )

    # Assert
    assert len(finished) == 2


# ============== U1-20-04: the state on subscribe is no event =========


@pytest.mark.parametrize("detected", [True, False])
def test_u1_20_04_state_on_subscribe_gives_no_event(detected):
    # Arrange
    t = tracker()

    # Act: the camera sends its state with the time of its last change
    finished = run(t, [change(detected, T0 - 600_000, 70.0)], poll_at=T0)

    # Assert
    assert finished == []


def test_u1_20_04_sound_going_on_at_subscribe_is_not_reported():
    # Arrange
    t = tracker()

    # Act: above on subscribe, then below, then quiet
    finished = run(
        t,
        [change(True, T0 - 600_000), change(False, T0, 75.0)],
        poll_at=T0 + 60_000,
    )

    # Assert
    assert finished == []


def test_u1_20_04_reconnect_starts_from_the_new_state():
    # Arrange: a sound is going on when the stream breaks
    t = started_tracker()
    run(t, [change(True, T0)])

    # Act
    dropped = t.reset()
    after = run(
        t,
        [change(True, T0 + 10_000), change(False, T0 + 12_000, 70.0)],
        poll_at=T0 + 60_000,
    )

    # Assert: the sound without an end is dropped, and the state after
    # reconnecting is the starting state again
    assert dropped == []
    assert after == []


def test_u1_20_07_sound_that_fell_below_is_sent_when_the_stream_breaks():
    # Arrange
    t = started_tracker()
    run(t, [change(True, T0), change(False, T0 + 3_000, 70.0)])

    # Act
    finished = t.reset()

    # Assert
    assert [(s.duration_seconds, s.max_level_dba) for s in finished] == [
        (3.0, 70.0)
    ]


# ============== U1-20-08: the maximum length ==========================


def test_u1_20_08_sound_above_for_the_maximum_length_is_sent():
    # Arrange
    t = started_tracker()
    run(t, [change(True, T0)])

    # Act
    before = t.poll(T0 + 29_999)
    at = t.poll(T0 + 30_000)

    # Assert: the camera has reported no level yet
    assert before == []
    assert at == [
        SoundLevel(
            CAMERA_ID, SOURCE, "2026-11-23T13:36:40.000Z", 30.0, None, True
        )
    ]


def test_u1_20_08_sound_still_above_goes_on_as_a_new_sound():
    # Arrange
    t = started_tracker()
    run(t, [change(True, T0)])

    # Act: above for 70 s, then below
    finished = run(
        t, [change(False, T0 + 70_000, 90.0)], poll_at=T0 + 70_000 + 5_000
    )

    # Assert
    assert [(s.duration_seconds, s.reached_max_length) for s in finished] == [
        (30.0, True),
        (30.0, True),
        (10.0, False),
    ]
    assert [s.max_level_dba for s in finished] == [None, None, 90.0]


def test_u1_20_08_level_reported_so_far_is_included():
    # Arrange
    t = started_tracker()

    # Act
    finished = run(
        t,
        [
            change(True, T0),
            change(False, T0 + 4_000, 77.0),
            change(True, T0 + 6_000),
        ],
        poll_at=T0 + 30_000,
    )

    # Assert
    assert [(s.max_level_dba, s.reached_max_length) for s in finished] == [
        (77.0, True)
    ]


def test_u1_20_08_maximum_length_ends_a_sound_waiting_for_the_merge_time():
    # Arrange
    t = started_tracker()
    run(t, [change(True, T0), change(False, T0 + 28_000, 70.0)])

    # Act: the maximum length comes before the merge time has passed
    finished = t.poll(T0 + 30_000)

    # Assert: it ended at its last fall below the threshold
    assert [(s.duration_seconds, s.reached_max_length) for s in finished] == [
        (28.0, False)
    ]


def test_u1_20_01_times_follow_the_camera_clock():
    # Arrange: the camera's clock is 3 s ahead of the local one
    t = started_tracker()
    ahead = 3_000
    t.apply(change(True, T0), T0 - ahead)
    t.apply(change(False, T0 + 1_000, 70.0), T0 + 1_000 - ahead)

    # Act
    before = t.poll(T0 + 1_000 + 5_000 - ahead - 1)
    at = t.poll(T0 + 1_000 + 5_000 - ahead)

    # Assert
    assert before == []
    assert len(at) == 1


# ============== follow_sound_events and stream_sound_level =========


def test_u1_20_01_subscribes_to_the_upper_threshold_only():
    # Act
    websocket, _, _ = follow([], clock_ms=T0)

    # Assert
    request = websocket.sent_json[0]
    assert request["method"] == "events:configure"
    assert request["params"]["eventFilterList"] == [
        {"topicFilter": "tnsaxis:SoundPressureLevel/AboveThresholdUpper"}
    ]


def test_u1_20_01_recording_sends_one_sound():
    # Arrange: the local clock is an hour off; the tracker follows the
    # camera's clock, so only the time between the changes counts
    messages = recorded_messages()

    # Act
    _, sent, unsent = follow([*messages, TIMEOUT], clock_ms=T0 + 3_600_000)

    # Assert: the merged sound; the last one is still going on
    assert [(s.started_at, s.duration_seconds) for s in sent] == [
        ("2026-11-23T13:40:32.890Z", 27.541)
    ]
    assert not unsent


def test_u1_20_01_rejected_subscription_raises():
    with pytest.raises(RuntimeError):
        follow([{"method": "events:configure", "error": {"code": 1}}], T0)


@pytest.mark.parametrize("timeouts, sends", [(9, 1), (10, 2)])
def test_u1_20_07_failed_send_is_sent_again_after_the_retry_time(
    timeouts, sends
):
    # Arrange: a sound that is due at local T0 + 7 s, and Part 1 fails
    # the first send; the local clock moves 1 s each loop and the retry
    # time is 5 s, so the second send is at T0 + 12 s
    items = [
        notify("0", T0 - 600_000),
        notify("1", T0),
        notify("0", T0 + 1_000, "70.0"),
    ] + [TIMEOUT] * timeouts

    # Act
    _, sent, unsent = follow(
        items, clock_ms=T0, results=[SendResult.RETRY], step_ms=1_000
    )

    # Assert: no send before the retry time, the same sound after it
    assert len(sent) == sends
    assert all(s == sent[0] for s in sent)
    assert len(unsent) == 2 - sends


def test_u1_20_07_rejected_sound_is_dropped_and_the_next_is_sent():
    # Arrange: Part 1 rejects the first of two waiting sounds
    first = SoundLevel(CAMERA_ID, SOURCE, "t1", 1.0, None, False)
    second = SoundLevel(CAMERA_ID, SOURCE, "t2", 1.0, None, False)
    unsent = deque([first, second])
    results = [SendResult.REJECTED, SendResult.SENT]
    sent = []

    async def send(sound):
        sent.append(sound)
        return results.pop(0)

    # Act
    all_sent = asyncio.run(sound_level._send_unsent(unsent, send))

    # Assert
    assert sent == [first, second]
    assert all_sent
    assert not unsent


def test_u1_20_07_failed_send_keeps_the_sounds_after_it():
    # Arrange
    sounds = [
        SoundLevel(CAMERA_ID, SOURCE, f"t{i}", 1.0, None, False)
        for i in range(2)
    ]
    unsent = deque(sounds)

    async def send(_):
        return SendResult.RETRY

    # Act
    all_sent = asyncio.run(sound_level._send_unsent(unsent, send))

    # Assert
    assert not all_sent
    assert list(unsent) == sounds


def test_u1_20_02_clock_set_back_gives_no_negative_length():
    # Arrange: the camera's clock goes back 3 s during the sound
    t = started_tracker()
    changes = [change(True, T0), change(False, T0 - 3_000, 70.0)]

    # Act
    sounds = run(t, changes, poll_at=T0 + 10_000)

    # Assert
    assert [s.duration_seconds for s in sounds] == [0.0]


def test_u1_20_07_unsent_sounds_are_capped(monkeypatch):
    # Arrange
    monkeypatch.setattr(sound_level, "MAX_UNSENT", 2)
    unsent = deque()
    sounds = [
        SoundLevel(CAMERA_ID, SOURCE, f"t{i}", 1.0, None, False)
        for i in range(3)
    ]

    # Act
    sound_level._keep(unsent, sounds)

    # Assert: the oldest went first
    assert [s.started_at for s in unsent] == ["t1", "t2"]


def test_u1_20_01_camera_without_id_is_skipped():
    # Arrange
    sent = []
    session = MagicMock()

    async def send(sound):
        sent.append(sound)

    # Act
    asyncio.run(
        stream_sound_level(
            camera(camera_id=""), session, send, MERGE, MAX_LENGTH
        )
    )

    # Assert
    assert sent == []
    session.get.assert_not_called()


def test_u1_20_07_lost_stream_is_reconnected_with_pings(monkeypatch):
    # Arrange: the stream opens with a finished period and closes; the
    # wait before reconnecting stops the loop
    async def token(*_):
        return "a+b/c="

    async def stop(_):
        raise asyncio.CancelledError

    monkeypatch.setattr(sound_level, "camera_session_token", token)
    monkeypatch.setattr(sound_level.asyncio, "sleep", stop)
    connect_kwargs = {}

    class Connect:
        def __init__(self, url, **kwargs):
            connect_kwargs.update(kwargs, url=url)

        async def __aenter__(self):
            return FakeWebSocket(
                [
                    notify("0", T0 - 1),
                    notify("1", T0),
                    notify("0", T0 + 2_000, "70.0"),
                    CLOSED,
                ]
            )

        async def __aexit__(self, *exc):
            return False

    session = MagicMock()
    session.ws_connect = Connect
    sent = []

    async def send(sound):
        sent.append(sound)
        return SendResult.SENT

    # Act
    with pytest.raises(asyncio.CancelledError):
        asyncio.run(
            stream_sound_level(camera(), session, send, MERGE, MAX_LENGTH)
        )

    # Assert: pings are on, and the period that had ended was sent when
    # the stream broke
    assert connect_kwargs["heartbeat"] == sound_level.PING_SECONDS
    assert connect_kwargs["url"] == (
        "wss://192.168.0.91/vapix/ws-data-stream"
        "?wssession=a%2Bb%2Fc%3D&sources=events"
    )
    assert [(s.duration_seconds, s.max_level_dba) for s in sent] == [
        (2.0, 70.0)
    ]


def test_u1_20_01_stream_uses_the_camera_ca(monkeypatch):
    # Arrange: verification on with a private CA, as for the other
    # camera connections; the wait before reconnecting stops the loop
    context = object()
    monkeypatch.setenv("CAMERA_CA_CERT", "/certs/camera-ca.pem")
    monkeypatch.setattr(camera_snapshot, "camera_context", lambda: context)

    async def token(*_):
        return "token"

    async def stop(_):
        raise asyncio.CancelledError

    monkeypatch.setattr(sound_level, "camera_session_token", token)
    monkeypatch.setattr(sound_level.asyncio, "sleep", stop)
    connect_kwargs = {}

    class Connect:
        def __init__(self, url, **kwargs):
            connect_kwargs.update(kwargs)

        async def __aenter__(self):
            return FakeWebSocket([CLOSED])

        async def __aexit__(self, *exc):
            return False

    session = MagicMock()
    session.ws_connect = Connect

    async def send(_):
        return SendResult.SENT

    # Act
    with pytest.raises(asyncio.CancelledError):
        asyncio.run(
            stream_sound_level(
                camera(verify_tls=True), session, send, MERGE, MAX_LENGTH
            )
        )

    # Assert
    assert connect_kwargs["ssl"] is context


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


def test_u1_20_07_stalled_login_is_retried(monkeypatch):
    # Arrange: the camera accepts the login and never answers it, as
    # half-way through a reboot
    monkeypatch.setattr(camera_login, "CAMERA_LOGIN_TIMEOUT_SEC", 0.05)
    session = StalledLogin()

    async def send(_):
        return SendResult.SENT

    # Act
    with pytest.raises(asyncio.CancelledError):
        asyncio.run(
            asyncio.wait_for(
                stream_sound_level(
                    camera(), session, send, MERGE, MAX_LENGTH, reconnect=0
                ),
                timeout=5,
            )
        )

    # Assert: the login timed out and was tried again
    assert session.attempts == 2


# ============== gRPC client ===========================================


def test_u1_20_02_grpc_client_sends_the_sound():
    # Arrange
    stub = MagicMock()
    stub.SendSoundLevel.return_value = SimpleNamespace(success=True)
    client = GrpcClient("localhost:50051")
    client._stub = stub
    sound = SoundLevel(
        CAMERA_ID, SOURCE, "2026-11-23T13:40:32.890Z", 27.541, 68.354507, False
    )

    # Act
    result = client.send_sound_level(sound)

    # Assert
    assert result is SendResult.SENT
    request = stub.SendSoundLevel.call_args.args[0]
    assert isinstance(request, grpc_client.pb2.SoundLevel)
    assert request.camera_id == CAMERA_ID
    assert request.audio_source == SOURCE
    assert request.started_at == "2026-11-23T13:40:32.890Z"
    assert request.duration_seconds == 27.541
    assert request.HasField("max_level_dba")
    assert request.max_level_dba == 68.354507
    assert not request.reached_max_length


def test_u1_20_02_grpc_client_leaves_a_missing_level_unset():
    # Arrange
    stub = MagicMock()
    stub.SendSoundLevel.return_value = SimpleNamespace(success=True)
    client = GrpcClient("localhost:50051")
    client._stub = stub

    # Act
    client.send_sound_level(
        SoundLevel(CAMERA_ID, SOURCE, "t", 30.0, None, True)
    )

    # Assert
    request = stub.SendSoundLevel.call_args.args[0]
    assert not request.HasField("max_level_dba")
    assert request.reached_max_length


def test_u1_20_02_grpc_client_without_connection_returns_false():
    client = GrpcClient("localhost:50051")
    sound = SoundLevel(CAMERA_ID, SOURCE, "t", 1.0, None, False)
    assert client.send_sound_level(sound) is SendResult.RETRY


class FakeRpcError(grpc.RpcError):
    def __init__(self, code):
        self._code = code

    def code(self):
        return self._code

    def details(self):
        return "duration_seconds must not be negative"


@pytest.mark.parametrize(
    "code, result",
    [
        (grpc.StatusCode.INVALID_ARGUMENT, SendResult.REJECTED),
        (grpc.StatusCode.UNAVAILABLE, SendResult.RETRY),
        (grpc.StatusCode.DEADLINE_EXCEEDED, SendResult.RETRY),
        (grpc.StatusCode.INTERNAL, SendResult.RETRY),
    ],
)
def test_u1_20_07_grpc_client_rejects_only_invalid_sounds(code, result):
    # Arrange
    stub = MagicMock()
    stub.SendSoundLevel.side_effect = FakeRpcError(code)
    client = GrpcClient("localhost:50051")
    client._stub = stub
    sound = SoundLevel(CAMERA_ID, SOURCE, "t", 1.0, None, False)

    # Act / Assert
    assert client.send_sound_level(sound) is result


# ============== U1-20-05: configuration ==============================


def test_u1_20_05_defaults(monkeypatch):
    # Arrange
    for name in (
        "SOUND_LEVEL_ENABLED",
        "SOUND_MERGE_SECONDS",
        "SOUND_MAX_LENGTH_SECONDS",
    ):
        monkeypatch.delenv(name, raising=False)

    # Act
    config = Config.from_env(require_cameras=False)

    # Assert
    assert config.sound_level_enabled is True
    assert config.sound_merge_seconds == 5.0
    assert config.sound_max_length_seconds == 30.0


def test_u1_20_05_values_from_the_environment(monkeypatch):
    # Arrange
    monkeypatch.setenv("SOUND_LEVEL_ENABLED", "false")
    monkeypatch.setenv("SOUND_MERGE_SECONDS", "0")
    monkeypatch.setenv("SOUND_MAX_LENGTH_SECONDS", "12.5")

    # Act
    config = Config.from_env(require_cameras=False)

    # Assert
    assert config.sound_level_enabled is False
    assert config.sound_merge_seconds == 0.0
    assert config.sound_max_length_seconds == 12.5


@pytest.mark.parametrize(
    "name,value",
    [
        ("SOUND_MERGE_SECONDS", "-1"),
        ("SOUND_MERGE_SECONDS", "five"),
        ("SOUND_MERGE_SECONDS", "nan"),
        ("SOUND_MAX_LENGTH_SECONDS", "0"),
        ("SOUND_MAX_LENGTH_SECONDS", "inf"),
    ],
)
def test_u1_20_05_invalid_values_are_rejected(monkeypatch, name, value):
    # Arrange
    monkeypatch.setenv(name, value)

    # Act and assert
    with pytest.raises(ValueError, match=name):
        Config.from_env(require_cameras=False)
