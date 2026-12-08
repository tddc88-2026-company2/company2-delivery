"""JSON messages between the developer sender and receiver.

The developer sender follows a camera's image health (T1-19), sound
level (T1-20) and zoom and focus (T1-21) with ingestion's own modules,
and sends what they would send to Part 1 to the receiver on staging as
JSON text frames. The receiver turns them back into the same domain
objects and sends them to Part 1 with the same gRPC calls as direct
ingestion. For zoom and focus, the receiver also sends the desired
optics from Part 1 to the sender.

The receiver checks every field, since a frame comes from outside the
cluster. The camera is the session's camera_id, never a field of the
frame. A frame that does not fit raises MalformedMessage.
"""

import math
from dataclasses import asdict
from typing import Any, Optional

from domain import (
    CameraHealth,
    CameraOptics,
    DesiredOptics,
    FocusRequest,
    HealthCondition,
    SoundLevel,
)


class MalformedMessage(ValueError):
    """A frame that is not a valid message of its kind."""


# The int fields are int64 in the proto; a larger number would make the
# gRPC call fail instead of being answered as malformed.
_INT64 = range(-(2**63), 2**63)


def _require(body: dict, name: str, kind: type) -> Any:
    value = body.get(name)
    # bool is an int in Python, so a number must not be True or False.
    if isinstance(value, bool) and kind is not bool:
        raise MalformedMessage(f"{name} must not be a boolean")
    if kind is float:
        if not isinstance(value, (int, float)):
            raise MalformedMessage(f"{name} must be a number")
        try:
            number = float(value)
        except OverflowError:  # an int too large for a float
            raise MalformedMessage(f"{name} is out of range") from None
        if not math.isfinite(number):
            raise MalformedMessage(f"{name} must be a number")
        return number
    if not isinstance(value, kind):
        raise MalformedMessage(f"{name} must be a {kind.__name__}")
    if kind is int and value not in _INT64:
        raise MalformedMessage(f"{name} is out of range")
    return value


def _optional_number(body: dict, name: str) -> Optional[float]:
    if body.get(name) is None:
        return None
    return _require(body, name, float)


def _object(body: Any) -> dict:
    if not isinstance(body, dict):
        raise MalformedMessage("a message must be a JSON object")
    return body


# ------------------------------------------------------------ health


def health_to_json(health: CameraHealth) -> dict:
    """What the sender sends; the camera_id stays out of it."""
    body = asdict(health)
    del body["camera_id"]
    return body


def health_from_json(body: Any, camera_id: str) -> CameraHealth:
    body = _object(body)
    conditions = _require(body, "conditions", list)
    return CameraHealth(
        camera_id=camera_id,
        available=_require(body, "available", bool),
        conditions=[
            HealthCondition(
                type=_require(_object(c), "type", str),
                active=_require(c, "active", bool),
                changed_at=_require(c, "changed_at", str),
            )
            for c in conditions
        ],
    )


# ------------------------------------------------------------ sound


def sound_to_json(sound: SoundLevel) -> dict:
    body = asdict(sound)
    del body["camera_id"]
    return body


def sound_from_json(body: Any, camera_id: str) -> SoundLevel:
    body = _object(body)
    return SoundLevel(
        camera_id=camera_id,
        audio_source=_require(body, "audio_source", str),
        started_at=_require(body, "started_at", str),
        duration_seconds=_require(body, "duration_seconds", float),
        max_level_dba=_optional_number(body, "max_level_dba"),
        reached_max_length=_require(body, "reached_max_length", bool),
    )


# ------------------------------------------------------------ optics


def optics_to_json(optics: CameraOptics) -> dict:
    body = asdict(optics)
    del body["camera_id"]
    return body


def optics_from_json(body: Any, camera_id: str) -> CameraOptics:
    body = _object(body)
    return CameraOptics(
        camera_id=camera_id,
        available=_require(body, "available", bool),
        zoom_supported=_require(body, "zoom_supported", bool),
        magnification=_optional_number(body, "magnification"),
        max_magnification=_optional_number(body, "max_magnification"),
        focus_position=_optional_number(body, "focus_position"),
        zoom_moving=_require(body, "zoom_moving", bool),
        focus_moving=_require(body, "focus_moving", bool),
        applied_version=_require(body, "applied_version", int),
        done_focus_request_id=_require(body, "done_focus_request_id", int),
        error=_require(body, "error", str),
        observed_at=_require(body, "observed_at", str),
    )


def desired_to_json(desired: DesiredOptics) -> dict:
    """What the receiver sends the sender for each desired optics from
    Part 1."""
    return {
        "type": "desired",
        "magnification": desired.magnification,
        "focus_position": desired.focus_position,
        "focus_request_id": desired.focus_request_id,
        "focus_request": int(desired.focus_request),
        "version": desired.version,
    }


def desired_from_json(body: Any, camera_id: str) -> DesiredOptics:
    body = _object(body)
    number = _require(body, "focus_request", int)
    try:
        request = FocusRequest(number)
    except ValueError:
        # A newer receiver's action this sender does not know.
        request = FocusRequest.NONE
    return DesiredOptics(
        camera_id=camera_id,
        magnification=_optional_number(body, "magnification"),
        focus_position=_optional_number(body, "focus_position"),
        focus_request_id=_require(body, "focus_request_id", int),
        focus_request=request,
        version=_require(body, "version", int),
    )
