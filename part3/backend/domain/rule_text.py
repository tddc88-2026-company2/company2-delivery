"""Threshold rules and baseline values in words (T3-29).

A rule, or a change before it is saved, is described in one sentence,
such as "Flag Loitering above 3 min for people in Parking on Camera 1,
weekdays 10:00–13:00." The AI proposal, the answers to questions and
"Your rules" use the same words, so they always agree.
"""

from typing import Iterable, Optional, Union
from uuid import UUID

WEEKDAY_NAMES = (
    "Mondays",
    "Tuesdays",
    "Wednesdays",
    "Thursdays",
    "Fridays",
    "Saturdays",
    "Sundays",
)

# Object classes as people say them.
OBJECT_PLURALS = {
    "human": "people",
    "car": "cars",
    "bus": "buses",
    "truck": "trucks",
    "bike": "bikes",
    "vehicle": "vehicles",
    "vehicleother": "other vehicles",
    "head": "heads",
    "bag": "bags",
    "unknown": "unknown objects",
}

UNIT_SUFFIXES = {
    "degrees": "°",
    "normalised_image_units_per_s": " image units/s",
    "normalised_image_units_per_s2": " image units/s²",
    "normalised_image_units_per_s3": " image units/s³",
    "events_per_30min": " per half hour",
    # Zone counts: occupancy, and a drop within 20 seconds.
    "objects": " objects",
    "objects_per_20s_window": " objects within 20 s",
}


def _number(value: float) -> str:
    """Up to 3 significant digits, without trailing zeros."""
    return f"{value:.3g}"


def duration_text(seconds: float) -> str:
    """45 s, 3 min, 2 min 10 s, 1 h 5 min."""
    seconds = round(seconds)
    if seconds < 60:
        return f"{seconds} s"
    minutes, rest = divmod(seconds, 60)
    if minutes < 60:
        return f"{minutes} min" + (f" {rest} s" if rest else "")
    hours, minutes = divmod(minutes, 60)
    return f"{hours} h" + (f" {minutes} min" if minutes else "")


def measure_text(value: Optional[float], unit: Optional[str]) -> str:
    """A value in its unit, as the dashboard writes it."""
    if value is None:
        return "–"
    if unit == "seconds":
        return duration_text(value) if value >= 10 else f"{_number(value)} s"
    return f"{_number(value)}{UNIT_SUFFIXES.get(unit or '', '')}"


def slot_time(slot: int) -> str:
    """Half-hour slot 0-48 -> "10:30"; 48 is "24:00"."""
    return f"{slot // 2:02d}:{'30' if slot % 2 else '00'}"


def days_text(weekdays: Optional[Iterable[int]]) -> str:
    """ "" for every day, "weekdays", "weekends", or "Mondays and
    Fridays"."""
    days = sorted(set(weekdays or []))
    if not days or len(days) == 7:
        return ""
    if days == [1, 2, 3, 4, 5]:
        return "weekdays"
    if days == [6, 7]:
        return "weekends"
    names = [WEEKDAY_NAMES[day - 1] for day in days]
    return (
        names[0]
        if len(names) == 1
        else ", ".join(names[:-1]) + " and " + names[-1]
    )


def when_text(weekdays, slot_from, slot_to) -> str:
    """ "on weekdays between 10:00 and 13:00", "on Mondays", "between
    10:00 and 13:00", or "" for all the time."""
    days = days_text(weekdays)
    hours = (
        f"between {slot_time(slot_from)} and {slot_time(slot_to + 1)}"
        if slot_from is not None and (slot_from, slot_to) != (0, 47)
        else ""
    )
    return " ".join(
        part for part in (f"on {days}" if days else "", hours) if part
    )


def camera_text(
    camera_name: Optional[str],
    camera_id: Union[UUID, str, None] = None,
) -> str:
    """A camera as the dashboard names it: its name, or without one
    "Camera …00c1" from the end of its UUID, as cameraName() in
    frontend/js/format.js does, or "a camera" without either."""
    if camera_name:
        return camera_name
    if camera_id:
        return f"Camera …{str(camera_id)[-4:]}"
    return "a camera"


def where_text(
    camera_name: Optional[str],
    zone_name: Optional[str],
    outside_zones: bool,
    has_camera: bool,
    camera_id: Union[UUID, str, None] = None,
) -> str:
    """Where a rule applies, such as "in Parking on Camera 1",
    "outside zones on Camera 1", "on Camera 1", or "" for anywhere."""
    camera = f"on {camera_text(camera_name, camera_id)}" if has_camera else ""
    if zone_name:
        return " ".join(part for part in (f"in {zone_name}", camera) if part)
    if outside_zones:
        return " ".join(part for part in ("outside zones", camera) if part)
    return camera


def scope_text(
    *,
    object_type: Optional[str],
    camera_name: Optional[str],
    zone_name: Optional[str],
    outside_zones: bool,
    has_camera: bool,
    weekdays,
    slot_from,
    slot_to,
    camera_id: Union[UUID, str, None] = None,
) -> str:
    """Who, where and when: "for people in Parking on Camera 1 on
    weekdays between 10:00 and 13:00", or "" for everything."""
    who = (
        f"for {OBJECT_PLURALS.get(object_type, object_type + 's')}"
        if object_type
        else ""
    )
    where = where_text(
        camera_name, zone_name, outside_zones, has_camera, camera_id
    )
    when = when_text(weekdays, slot_from, slot_to)
    return " ".join(part for part in (who, where, when) if part)


def action_text(
    event_type: str,
    is_boolean: bool,
    mode: str,
    value: Optional[float],
    unit: Optional[str],
    severity: Optional[str] = None,
    default_severity: Optional[str] = None,
) -> str:
    """What a rule does: "Flag Loitering above 3 min", "Don't flag Zone
    entry", "Use P99 for Fast movement", "Flag Bag handover as medium
    severity" when a severity is given, "Flag Possible fall as
    high severity (the default)" when it is the event type's default."""
    if is_boolean:
        if mode == "ignore":
            return f"Don't flag {event_type}"
        default = mode == "default" or (
            severity is not None and severity == default_severity
        )
        return (
            f"Flag {event_type}"
            + (f" as {severity} severity" if severity else "")
            + (" (the default)" if default else "")
        )
    if mode == "value":
        return f"Flag {event_type} above {measure_text(value, unit)}"
    if mode in ("p95", "p99"):
        return f"Flag {event_type} above each baseline's {mode.upper()}"
    if mode == "ignore":
        return f"Don't flag {event_type}"
    return f"Use the default threshold for {event_type}"


def rule_sentence(
    *,
    event_type: str,
    is_boolean: bool,
    mode: str,
    value: Optional[float] = None,
    unit: Optional[str] = None,
    object_type: Optional[str] = None,
    camera_name: Optional[str] = None,
    camera_id: Union[UUID, str, None] = None,
    zone_name: Optional[str] = None,
    outside_zones: bool = False,
    has_camera: bool = False,
    weekdays=None,
    slot_from=None,
    slot_to=None,
    severity: Optional[str] = None,
    default_severity: Optional[str] = None,
) -> str:
    """One rule, or a proposed change, as a sentence."""
    action = action_text(
        event_type, is_boolean, mode, value, unit, severity, default_severity
    )
    scope = scope_text(
        object_type=object_type,
        camera_name=camera_name,
        zone_name=zone_name,
        outside_zones=outside_zones,
        has_camera=has_camera,
        weekdays=weekdays,
        slot_from=slot_from,
        slot_to=slot_to,
        camera_id=camera_id,
    )
    return f"{action} {scope}." if scope else f"{action} everywhere."
