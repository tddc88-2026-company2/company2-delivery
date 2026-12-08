"""Unit tests for reconnecting the camera metadata stream."""

import asyncio
import json
from types import SimpleNamespace
from unittest.mock import AsyncMock, MagicMock

import pytest
from aiohttp import WSMsgType

import main
from config import CameraConfig


def camera():
    return CameraConfig(
        host="192.168.0.90",
        username="operator",
        password="fixture",
        verify_tls=False,
        channel_id=1,
        topic="com.axis.scene.frame.v1",
        camera_id="camera1",
    )


class FakeWebSocket:
    """Answers the subscription, then yields messages and closes."""

    def __init__(self, messages):
        self._messages = list(messages)
        self.send_json = AsyncMock()
        self.close_code = 1000

    async def receive(self, timeout=None):
        reply = {"jsonrpc": "2.0", "result": {}}
        return SimpleNamespace(type=WSMsgType.TEXT, data=json.dumps(reply))

    def __aiter__(self):
        return self

    async def __anext__(self):
        if not self._messages:
            raise StopAsyncIteration
        return SimpleNamespace(type=WSMsgType.TEXT, data=self._messages.pop(0))


def fake_session(websocket, connect_kwargs):
    class Connect:
        def __init__(self, url, **kwargs):
            connect_kwargs.update(kwargs)

        async def __aenter__(self):
            return websocket

        async def __aexit__(self, *exc):
            return False

    session = MagicMock()
    session.ws_connect = Connect
    return session


def test_stream_camera_pings_and_reports_subscription(monkeypatch, caplog):
    # Arrange: the camera sends one message, then closes the stream
    monkeypatch.setattr(main, "camera_session_token", AsyncMock())
    connect_kwargs = {}
    session = fake_session(FakeWebSocket(['{"a": 1}']), connect_kwargs)
    handle = AsyncMock()

    # Act
    subscribed = asyncio.run(main.stream_camera(camera(), session, handle))

    # Assert: pings end a half-open stream, and the close is logged
    assert subscribed is True
    assert connect_kwargs["heartbeat"] == main.METADATA_PING_SECONDS
    handle.assert_awaited_once_with('{"a": 1}')
    assert "Metadata stream from 192.168.0.90 closed" in caplog.text


def test_stream_camera_without_login_reports_no_subscription(monkeypatch):
    # Arrange
    async def fail_login(*_):
        raise ConnectionError("camera unreachable")

    monkeypatch.setattr(main, "camera_session_token", fail_login)
    session = MagicMock()

    # Act
    subscribed = asyncio.run(
        main.stream_camera(camera(), session, AsyncMock())
    )

    # Assert
    assert subscribed is False
    session.ws_connect.assert_not_called()


def test_follow_camera_metadata_reconnects_with_backoff(monkeypatch):
    # Arrange: two failed attempts, one subscribed stream that ends,
    # then failures until the wait cap is reached
    results = [False, False, True, False, False, False, False, False]
    attempts = []
    delays = []

    async def fake_stream_camera(camera, session, handle):
        attempts.append(camera.host)
        return results[len(attempts) - 1]

    async def record_sleep(delay):
        delays.append(delay)
        if len(delays) == len(results):
            raise asyncio.CancelledError

    monkeypatch.setattr(main, "stream_camera", fake_stream_camera)
    monkeypatch.setattr(main.asyncio, "sleep", record_sleep)

    # Act
    with pytest.raises(asyncio.CancelledError):
        asyncio.run(
            main.follow_camera_metadata(camera(), MagicMock(), AsyncMock())
        )

    # Assert: the wait doubles up to the cap and starts over after a
    # successful subscription
    assert len(attempts) == len(results)
    assert delays == [2.0, 4.0, 2.0, 4.0, 8.0, 16.0, 30.0, 30.0]
