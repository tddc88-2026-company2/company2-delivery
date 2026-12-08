"""Camera image health from AXIS Image Health Analytics (story T1-19).

The application on the camera publishes one property event per type
under TOPIC_PREFIX, with data {"active": "0" | "1"}. When a client
subscribes, the camera first sends the current value of every type, with
the camera time of its last change, and then each change.

stream_camera_health() follows one camera and sends its full state to
Part 1: on every change, and every HEARTBEAT_SECONDS so that Part 1 can
tell a camera it no longer hears from. When the event stream breaks it
sends the camera as unavailable and connects again.
"""

import asyncio
import json
import logging
from datetime import datetime, timezone
from typing import Any, Awaitable, Callable, Optional
from urllib.parse import urlencode

import aiohttp
from aiohttp import WSMsgType

from camera_login import camera_session_token
from camera_snapshot import camera_tls
from config import CameraConfig
from domain import CameraHealth, HealthCondition

logger = logging.getLogger(__name__)

TOPIC_PREFIX = "tnsaxis:CameraApplicationPlatform/AXISImageHealthAnalytics/"
TOPIC_FILTER = TOPIC_PREFIX.rstrip("/") + "//."

# The camera's topic names, and the types Part 1 and Part 3 use. The
# summary topic Any-Active-Events is not used.
TYPE_BY_TOPIC = {
    "Block": "block",
    "Redirect": "redirect",
    "Blur": "blur",
    "Under-Exposure": "underexposure",
    "Unsuitability": "unsuitability",
}
HEALTH_TYPES = tuple(TYPE_BY_TOPIC.values())

HEARTBEAT_SECONDS = 10.0
# After a send to Part 1 fails, the state is sent again this soon
# instead of with the next heartbeat.
RETRY_SECONDS = 1.0
RECONNECT_SECONDS = 5.0
# WebSocket ping interval; without a pong within half of it the stream
# is closed and the camera sent as unavailable.
PING_SECONDS = 10.0
# The camera sends the current state of every type right after the
# subscription, one event each. Waiting this long before the first send
# sends them together instead of one at a time.
FIRST_SEND_DELAY_SECONDS = 1.0

_ACTIVE_VALUES = {"1": True, "true": True, "0": False, "false": False}


def camera_time(timestamp_ms: Any) -> str:
    """The camera's epoch milliseconds as RFC 3339 in UTC, e.g.
    2026-11-18T14:49:11.114Z. Now, if the camera sent no usable time."""
    try:
        moment = datetime.fromtimestamp(int(timestamp_ms) / 1000, timezone.utc)
    except (TypeError, ValueError, OverflowError, OSError):
        moment = datetime.now(timezone.utc)
    return moment.isoformat(timespec="milliseconds").replace("+00:00", "Z")


def parse_health_notification(
    message: dict[str, Any],
) -> Optional[HealthCondition]:
    """The condition in an events:notify message, or None when the
    message is not an image health event this service uses."""
    if message.get("method") != "events:notify":
        return None
    notification = (message.get("params") or {}).get("notification") or {}
    topic = notification.get("topic")
    if not isinstance(topic, str) or not topic.startswith(TOPIC_PREFIX):
        return None
    health_type = TYPE_BY_TOPIC.get(topic[len(TOPIC_PREFIX) :])
    if health_type is None:
        return None
    data = (notification.get("message") or {}).get("data") or {}
    active = _ACTIVE_VALUES.get(str(data.get("active")).lower())
    if active is None:
        logger.warning("Image health event without active 0 or 1: %s", data)
        return None
    return HealthCondition(
        type=health_type,
        active=active,
        changed_at=camera_time(notification.get("timestamp")),
    )


class HealthTracker:
    """The latest condition of each type for one camera."""

    def __init__(self, camera_id: str) -> None:
        self.camera_id = camera_id
        self._conditions: dict[str, HealthCondition] = {}

    def apply(self, condition: HealthCondition) -> bool:
        """Store condition and return True if it is new or its active
        value changed. The same active value again keeps the stored
        condition, time included, so Part 1 sees no change either."""
        old = self._conditions.get(condition.type)
        if old is not None and old.active == condition.active:
            return False
        self._conditions[condition.type] = condition
        return True

    def reset(self) -> None:
        """Forget every condition, as when the stream breaks."""
        self._conditions.clear()

    def state(self) -> CameraHealth:
        """The camera's state, available once all five types are known,
        as the contract has one entry per type."""
        if any(t not in self._conditions for t in HEALTH_TYPES):
            return CameraHealth(camera_id=self.camera_id, available=False)
        return CameraHealth(
            camera_id=self.camera_id,
            available=True,
            conditions=[self._conditions[t] for t in HEALTH_TYPES],
        )


# Sends a state to Part 1; returns False when the send failed.
SendHealth = Callable[[CameraHealth], Awaitable[Any]]


async def follow_health_events(
    websocket: aiohttp.ClientWebSocketResponse,
    tracker: HealthTracker,
    send: SendHealth,
    heartbeat: float = HEARTBEAT_SECONDS,
    first_send_delay: float = FIRST_SEND_DELAY_SECONDS,
) -> None:
    """Subscribe on an open event stream and send the camera's state.

    Returns when the stream closes, and raises when the camera rejects
    the subscription.
    """
    await websocket.send_json(
        {
            "apiVersion": "1.0",
            "context": f"camera-health-{tracker.camera_id}",
            "method": "events:configure",
            "params": {"eventFilterList": [{"topicFilter": TOPIC_FILTER}]},
        }
    )
    loop = asyncio.get_running_loop()
    deadline = loop.time() + first_send_delay
    ready = False

    async def send_state() -> float:
        """Send the state; returns the time of the next send."""
        sent = await send(tracker.state())
        return loop.time() + (RETRY_SECONDS if sent is False else heartbeat)

    while True:
        try:
            message = await websocket.receive(
                timeout=max(deadline - loop.time(), 0.001)
            )
        except asyncio.TimeoutError:
            # Heartbeat, retry, or the first send after the initial
            # values
            deadline = await send_state()
            ready = True
            continue
        if message.type != WSMsgType.TEXT:
            logger.warning(
                "Event stream of %s ended: %s", tracker.camera_id, message.type
            )
            return
        data = json.loads(message.data)
        if data.get("error"):
            raise RuntimeError(f"Camera rejected the subscription: {data}")
        condition = parse_health_notification(data)
        if condition is not None and tracker.apply(condition) and ready:
            deadline = await send_state()


async def stream_camera_health(
    camera: CameraConfig,
    session: aiohttp.ClientSession,
    send: SendHealth,
    reconnect: float = RECONNECT_SECONDS,
) -> None:
    """Follow one camera's image health until cancelled."""
    if not camera.camera_id:
        logger.warning(
            "Camera %s has no camera_id; its image health is not sent",
            camera.host,
        )
        return
    tracker = HealthTracker(camera.camera_id)
    while True:
        try:
            token = await camera_session_token(camera, session)
            query = urlencode({"wssession": token, "sources": "events"})
            url = f"wss://{camera.host}/vapix/ws-data-stream?{query}"
            # The camera only sends on a change, so silence is normal
            # and a pulled cable would go unnoticed. A ping every
            # PING_SECONDS closes the stream when the camera stops
            # answering.
            async with session.ws_connect(
                url, ssl=camera_tls(camera), heartbeat=PING_SECONDS
            ) as websocket:
                logger.info("Following image health of %s", camera.host)
                await follow_health_events(websocket, tracker, send)
        except asyncio.CancelledError:
            raise
        except Exception as exc:
            logger.warning(
                "Image health of %s unavailable: %s", camera.host, exc
            )
        # Part 1 and Part 3 show the camera as unknown until it is back.
        tracker.reset()
        try:
            await send(tracker.state())
        except Exception as exc:
            logger.warning("Could not send image health: %s", exc)
        await asyncio.sleep(reconnect)
