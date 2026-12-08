"""Unusual sound level from the camera's Sound Pressure Level (T1-20).

The camera measures the A-weighted sound pressure level and publishes
the property event TOPIC with data
{"Detected": "0" | "1", "MaxSPL": dBA}. "1" means the level went above
the upper threshold set in the camera, with the threshold as MaxSPL;
"0" means it fell below again, with the highest level of that period
as MaxSPL. When a client subscribes, the camera first sends the current
state with the camera time of its last change.

SoundTracker turns these changes into sounds: periods less than the
merge time apart are one sound, which is finished when the level has
stayed below the threshold for the merge time, or when it reaches the
maximum length. stream_sound_level() follows one camera and sends every
finished sound to Part 1.
"""

import asyncio
import json
import logging
import time
from collections import deque
from dataclasses import dataclass
from typing import Any, Awaitable, Callable, Optional
from urllib.parse import urlencode

import aiohttp
from aiohttp import WSMsgType

from camera_health import PING_SECONDS, camera_time
from camera_login import camera_session_token
from camera_snapshot import camera_tls
from config import CameraConfig
from domain import SendResult, SoundLevel

logger = logging.getLogger(__name__)

TOPIC = "tnsaxis:SoundPressureLevel/AboveThresholdUpper"

# How often finished sounds are looked for while the camera is silent.
POLL_SECONDS = 0.5
# How long to wait after a failed send before sending again, so that a
# Part 1 that is down is not called, and logged, twice a second.
RETRY_SECONDS = 5.0
RECONNECT_SECONDS = 5.0
# Sounds kept while Part 1 cannot be reached; the oldest go first.
MAX_UNSENT = 100

_DETECTED_VALUES = {"1": True, "true": True, "0": False, "false": False}


@dataclass
class LevelChange:
    """One Sound Pressure Level event: the level went above the
    threshold (detected) or fell below it, at time_ms camera time."""

    detected: bool
    time_ms: int
    audio_source: str
    max_level_dba: Optional[float]


def _number(value: Any) -> Optional[float]:
    try:
        return float(value)
    except (TypeError, ValueError):
        return None


def parse_sound_notification(message: dict[str, Any]) -> Optional[LevelChange]:
    """The change in an events:notify message, or None when the message
    is not a usable Sound Pressure Level event."""
    if message.get("method") != "events:notify":
        return None
    notification = (message.get("params") or {}).get("notification") or {}
    if notification.get("topic") != TOPIC:
        return None
    body = notification.get("message") or {}
    data = body.get("data") or {}
    detected = _DETECTED_VALUES.get(str(data.get("Detected")).lower())
    timestamp = _number(notification.get("timestamp"))
    if detected is None or timestamp is None:
        logger.warning("Sound level event without Detected or time: %s", data)
        return None
    return LevelChange(
        detected=detected,
        time_ms=int(timestamp),
        audio_source=str((body.get("source") or {}).get("AudioSource", "")),
        max_level_dba=_number(data.get("MaxSPL")),
    )


@dataclass
class _Sound:
    start_ms: int
    audio_source: str
    max_level_dba: Optional[float] = None
    # Camera time the level last fell below the threshold; None while
    # it is above.
    below_since_ms: Optional[int] = None


class SoundTracker:
    """The sound going on at one camera, in camera time.

    apply() and poll() take the local time in epoch milliseconds. The
    camera's clock can differ from it, so the tracker keeps the offset
    seen in the latest change and judges the merge time and the maximum
    length in camera time.
    """

    def __init__(
        self, camera_id: str, merge_seconds: float, max_length_seconds: float
    ) -> None:
        self.camera_id = camera_id
        self._merge_ms = int(merge_seconds * 1000)
        self._max_ms = int(max_length_seconds * 1000)
        self._started = False
        self._above = False
        self._offset_ms: Optional[int] = None
        self._sound: Optional[_Sound] = None

    def apply(self, change: LevelChange, local_ms: int) -> list[SoundLevel]:
        """Apply a change from the camera; returns the sounds it
        finished, including those finished by the time that passed."""
        if not self._started:
            # The current state, sent on subscribe, is the starting
            # state. A sound already going on is not reported, since its
            # start is unknown.
            self._started = True
            self._above = change.detected
            return []
        self._offset_ms = change.time_ms - local_ms
        finished = self._finish_due(change.time_ms)
        if change.detected and not self._above:
            self._above = True
            if self._sound is None:
                self._sound = _Sound(change.time_ms, change.audio_source)
            else:
                # Back above within the merge time: the same sound.
                self._sound.below_since_ms = None
        elif not change.detected and self._above:
            self._above = False
            if self._sound is not None:
                self._sound.below_since_ms = change.time_ms
                self._sound.max_level_dba = _highest(
                    self._sound.max_level_dba, change.max_level_dba
                )
        return finished

    def poll(self, local_ms: int) -> list[SoundLevel]:
        """The sounds finished by now."""
        if self._offset_ms is None:
            return []
        return self._finish_due(local_ms + self._offset_ms)

    def reset(self) -> list[SoundLevel]:
        """Forget the camera's state, as when the stream breaks. A sound
        whose level had already fallen below the threshold is finished;
        one still above it is dropped, since its end is unknown."""
        sound = self._sound
        self._started = False
        self._above = False
        self._offset_ms = None
        self._sound = None
        if sound is not None and sound.below_since_ms is not None:
            return [self._finished(sound, sound.below_since_ms, False)]
        return []

    def _finish_due(self, now_ms: int) -> list[SoundLevel]:
        finished = []
        while self._sound is not None:
            sound = self._sound
            max_end = sound.start_ms + self._max_ms
            if sound.below_since_ms is not None and (
                now_ms >= sound.below_since_ms + self._merge_ms
                or now_ms >= max_end
            ):
                # Ended: below for the merge time, or the maximum length
                # came first, which ends it at the last fall below.
                finished.append(
                    self._finished(sound, sound.below_since_ms, False)
                )
                self._sound = None
            elif sound.below_since_ms is None and now_ms >= max_end:
                # Still above at the maximum length: report it, and go
                # on with a new sound from here.
                finished.append(self._finished(sound, max_end, True))
                self._sound = _Sound(max_end, sound.audio_source)
            else:
                break
        return finished

    def _finished(
        self, sound: _Sound, end_ms: int, reached_max_length: bool
    ) -> SoundLevel:
        return SoundLevel(
            camera_id=self.camera_id,
            audio_source=sound.audio_source,
            started_at=camera_time(sound.start_ms),
            # At least 0, in case the camera's clock was set back
            # during the sound.
            duration_seconds=max(end_ms - sound.start_ms, 0) / 1000,
            max_level_dba=sound.max_level_dba,
            reached_max_length=reached_max_length,
        )


def _highest(a: Optional[float], b: Optional[float]) -> Optional[float]:
    if a is None:
        return b
    if b is None:
        return a
    return max(a, b)


# Sends a sound to Part 1.
SendSound = Callable[[SoundLevel], Awaitable[SendResult]]


def _now_ms() -> int:
    return int(time.time() * 1000)


async def _send_unsent(unsent: deque, send: SendSound) -> bool:
    """Send the oldest sounds first. A sound Part 1 rejects is dropped,
    since it would block the ones after it. Stops at the first other
    failure; returns False then, and True when all were sent."""
    while unsent:
        try:
            result = await send(unsent[0])
        except Exception as exc:
            logger.warning("Could not send sound level: %s", exc)
            return False
        if result not in (SendResult.SENT, SendResult.REJECTED):
            return False
        # The sender has logged a rejected sound; it is dropped here.
        unsent.popleft()
    return True


def _keep(unsent: deque, sounds: list[SoundLevel]) -> None:
    for sound in sounds:
        if len(unsent) == MAX_UNSENT:
            dropped = unsent.popleft()
            logger.warning("Dropping unsent sound level %s", dropped)
        unsent.append(sound)


async def follow_sound_events(
    websocket: aiohttp.ClientWebSocketResponse,
    tracker: SoundTracker,
    send: SendSound,
    unsent: deque,
    poll: float = POLL_SECONDS,
    clock: Callable[[], int] = _now_ms,
) -> None:
    """Subscribe on an open event stream and send each finished sound.

    Returns when the stream closes, and raises when the camera rejects
    the subscription.
    """
    await websocket.send_json(
        {
            "apiVersion": "1.0",
            "context": f"sound-level-{tracker.camera_id}",
            "method": "events:configure",
            "params": {"eventFilterList": [{"topicFilter": TOPIC}]},
        }
    )
    # Local time of the next send, later after a failed one.
    send_at = 0
    while True:
        try:
            message = await websocket.receive(timeout=poll)
        except asyncio.TimeoutError:
            message = None
        now = clock()
        if message is not None:
            if message.type != WSMsgType.TEXT:
                logger.warning(
                    "Sound event stream of %s ended: %s",
                    tracker.camera_id,
                    message.type,
                )
                return
            data = json.loads(message.data)
            if data.get("error"):
                raise RuntimeError(f"Camera rejected the subscription: {data}")
            change = parse_sound_notification(data)
            if change is not None:
                _keep(unsent, tracker.apply(change, now))
        _keep(unsent, tracker.poll(now))
        if unsent and now >= send_at:
            if not await _send_unsent(unsent, send):
                send_at = now + int(RETRY_SECONDS * 1000)


async def stream_sound_level(
    camera: CameraConfig,
    session: aiohttp.ClientSession,
    send: SendSound,
    merge_seconds: float,
    max_length_seconds: float,
    reconnect: float = RECONNECT_SECONDS,
) -> None:
    """Follow one camera's sound pressure level until cancelled."""
    if not camera.camera_id:
        logger.warning(
            "Camera %s has no camera_id; its sound level is not sent",
            camera.host,
        )
        return
    tracker = SoundTracker(camera.camera_id, merge_seconds, max_length_seconds)
    unsent: deque = deque()
    while True:
        try:
            token = await camera_session_token(camera, session)
            query = urlencode({"wssession": token, "sources": "events"})
            url = f"wss://{camera.host}/vapix/ws-data-stream?{query}"
            # Silence is normal, so a ping every PING_SECONDS is what
            # notices a camera that stopped answering.
            async with session.ws_connect(
                url, ssl=camera_tls(camera), heartbeat=PING_SECONDS
            ) as websocket:
                logger.info("Following sound level of %s", camera.host)
                await follow_sound_events(websocket, tracker, send, unsent)
        except asyncio.CancelledError:
            raise
        except Exception as exc:
            logger.warning(
                "Sound level of %s unavailable: %s", camera.host, exc
            )
        _keep(unsent, tracker.reset())
        await _send_unsent(unsent, send)
        await asyncio.sleep(reconnect)
