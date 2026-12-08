"""Unit tests for camera JSON-RPC communication."""

import asyncio
import json
from types import SimpleNamespace
from unittest.mock import AsyncMock

import pytest
from aiohttp import WSMsgType

from main import request_json


# ============== Check client request ========================
def test_request_json_returns_successful_response():
    websocket = AsyncMock()
    expected = {"jsonrpc": "2.0", "result": {"status": "ok"}}

    websocket.receive.return_value = SimpleNamespace(
        type=WSMsgType.TEXT,
        data=json.dumps(expected),
    )

    request = {"jsonrpc": "2.0", "method": "test"}

    result = asyncio.run(request_json(websocket, request))

    assert result == expected
    websocket.send_json.assert_awaited_once_with(request)
    websocket.receive.assert_awaited_once_with(timeout=10)


# ============== Reject binary message ========================
def test_request_json_raises_error_on_camera_rejection():
    websocket = AsyncMock()

    websocket.receive.return_value = SimpleNamespace(
        type=WSMsgType.TEXT,
        data=json.dumps({"error": {"code": -1, "message": "Rejected"}}),
    )

    with pytest.raises(RuntimeError, match="JSON-RPC request failed"):
        asyncio.run(request_json(websocket, {"method": "test"}))


# ============== Reject invalid JSON formaat ========================
def test_request_json_rejects_non_text_response():
    websocket = AsyncMock()

    websocket.receive.return_value = SimpleNamespace(
        type=WSMsgType.BINARY,
        data=b"invalid response",
    )

    with pytest.raises(RuntimeError, match="Expected JSON response"):
        asyncio.run(request_json(websocket, {"method": "test"}))


def test_request_json_rejects_invalid_json():
    websocket = AsyncMock()

    websocket.receive.return_value = SimpleNamespace(
        type=WSMsgType.TEXT,
        data='{"status": invalid}',
    )

    with pytest.raises(json.JSONDecodeError):
        asyncio.run(request_json(websocket, {"method": "test"}))
