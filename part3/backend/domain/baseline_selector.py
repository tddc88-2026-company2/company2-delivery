"""Which baselines a filter means (T3-25).

A BaselineSelector describes a set of baseline contexts: camera (and
channel), zone, weekdays, a range of half-hour slots, event type, metric
and object type. A field left empty means all. The Baselines view
filters with it, and the same selector describes which baselines a
threshold rule changes (T3-24), so a later AI feature only has to turn
a sentence into one.

baseline_conditions turns a selector into SQL on the baselines table
(alias b), with numbered asyncpg parameters. EFFECTIVE_RULE_JOIN adds
the user's threshold rule that applies to each baseline now, picked by
Part 2's own SQL function, so the view shows what Part 2 applies.
"""

from typing import List, Optional
from uuid import UUID

from pydantic import BaseModel, Field, field_validator, model_validator

# Half-hour slots of a day: 0 is 00:00–00:30, 47 is 23:30–24:00.
LAST_SLOT = 47


class BaselineSelector(BaseModel):
    """A set of baseline contexts. None, or no weekdays, means all."""

    camera_id: Optional[UUID] = None
    # A channel of the camera; most cameras have one, "1".
    channel_id: Optional[str] = Field(default=None, min_length=1)
    # A zone, or outside_zones for the baselines of the whole camera
    # image outside every zone. Neither means every zone and outside.
    zone_id: Optional[UUID] = None
    outside_zones: bool = False
    # ISO weekdays, 1 = Monday to 7 = Sunday.
    weekdays: Optional[List[int]] = None
    # The first and last half-hour slot, both included.
    slot_from: Optional[int] = Field(default=None, ge=0, le=LAST_SLOT)
    slot_to: Optional[int] = Field(default=None, ge=0, le=LAST_SLOT)
    # It must fit the database's smallint.
    event_type_id: Optional[int] = Field(default=None, ge=1, le=32767)
    # An event type can have several metrics, such as loitering's
    # stationary_duration and zone_dwell_duration.
    metric_name: Optional[str] = Field(default=None, min_length=1)
    object_type: Optional[str] = Field(default=None, min_length=1)

    @field_validator("weekdays")
    @classmethod
    def _check_weekdays(cls, weekdays):
        if weekdays is None:
            return None
        if any(day < 1 or day > 7 for day in weekdays):
            raise ValueError("weekdays must be 1 (Monday) to 7 (Sunday)")
        days = sorted(set(weekdays))
        # No days, or all seven, both mean every day.
        return days if 0 < len(days) < 7 else None

    @model_validator(mode="after")
    def _check_ranges(self):
        if self.channel_id is not None and self.camera_id is None:
            raise ValueError("a channel needs its camera")
        if self.zone_id is not None and self.outside_zones:
            raise ValueError("choose a zone or outside zones, not both")
        if (self.slot_from is None) != (self.slot_to is None):
            raise ValueError("slot_from and slot_to go together")
        if self.slot_from is not None and self.slot_from > self.slot_to:
            raise ValueError("slot_from must not be after slot_to")
        if self.slot_from == 0 and self.slot_to == LAST_SLOT:
            # The whole day is no time filter.
            self.slot_from = self.slot_to = None
        return self

    def is_empty(self) -> bool:
        """True when the selector matches every baseline."""
        return self == BaselineSelector()


def baseline_conditions(selector: BaselineSelector, args: list) -> str:
    """SQL conditions for the active baselines the selector matches.

    The conditions are on the baselines table as b, joined by AND. Each
    value is appended to args and referenced by its asyncpg number, so
    callers can put their own parameters before them. Only active
    baselines (valid_to IS NULL) are matched. With DEMO_BASELINE_STUBS,
    Part 2's demo baselines are active too, and they are the ones it
    uses, so they are listed like the others.
    """

    def param(value) -> str:
        args.append(value)
        return f"${len(args)}"

    conditions = ["b.valid_to IS NULL"]
    if selector.camera_id is not None:
        conditions.append(f"b.camera_id = {param(selector.camera_id)}")
    if selector.channel_id is not None:
        conditions.append(f"b.channel_id = {param(selector.channel_id)}")
    if selector.zone_id is not None:
        # A redrawn zone has several versions, each with baselines.
        conditions.append(
            "b.zone_version_id IN (SELECT zv.zone_version_id"
            " FROM zone_versions zv"
            f" WHERE zv.zone_id = {param(selector.zone_id)})"
        )
    elif selector.outside_zones:
        conditions.append("b.zone_version_id IS NULL")
    if selector.weekdays is not None:
        conditions.append(
            f"b.weekday = ANY({param(selector.weekdays)}::smallint[])"
        )
    if selector.slot_from is not None:
        conditions.append(
            f"b.time_slot BETWEEN {param(selector.slot_from)}"
            f" AND {param(selector.slot_to)}"
        )
    if selector.event_type_id is not None:
        conditions.append(f"b.event_type_id = {param(selector.event_type_id)}")
    if selector.metric_name is not None:
        conditions.append(f"b.metric_name = {param(selector.metric_name)}")
    if selector.object_type is not None:
        conditions.append(f"b.object_type = {param(selector.object_type)}")
    return "\n      AND ".join(conditions)


# The user's threshold rule that applies to the baseline b now, as o, or
# NULLs without one (T3-24). threshold_override_for is Part 2's function
# (migration 000023), so Part 2 and the dashboard pick the same rule.
EFFECTIVE_RULE_JOIN = """
    LEFT JOIN LATERAL threshold_override_for(
        b.event_type_id, b.camera_id, b.channel_id, b.zone_version_id,
        b.object_type, b.metric_name, b.weekday, b.time_slot, now()
    ) o ON true"""

# Modes that leave the threshold as Part 2's own rule sets it: a "Flag"
# rule flags a boolean event, which is also the default.
DEFAULT_MODES = ("default", "flag")

# The severity of a flagged boolean event when neither a rule nor its
# event type sets one.
DEFAULT_SEVERITY = "low"


def changes_default(
    mode: Optional[str],
    severity: Optional[str],
    default_severity: Optional[str] = None,
) -> bool:
    """Whether a rule does more than keep the default: another
    threshold, Don't flag, or Flag with a severity other than the event
    type's default severity (low without one)."""
    return mode not in (None, *DEFAULT_MODES) or (
        severity is not None
        and severity != (default_severity or DEFAULT_SEVERITY)
    )


def type_severity(alias: str) -> str:
    """SQL for the default severity of the event type of row alias, a
    baseline or a rule; low without one."""
    return f"""COALESCE((SELECT et.default_severity FROM event_types et
                  WHERE et.event_type_id = {alias}.event_type_id), 'low')"""


# The default severity of baseline b's event type.
TYPE_SEVERITY = type_severity("b")

# A baseline whose threshold a user has changed: a rule applies to it
# now and does more than keep the default (changes_default).
CHANGED_CONDITION = f"""EXISTS (
        SELECT 1 FROM threshold_override_for(
            b.event_type_id, b.camera_id, b.channel_id, b.zone_version_id,
            b.object_type, b.metric_name, b.weekday, b.time_slot, now()
        ) changed
        WHERE changed.mode NOT IN ('default', 'flag')
           OR changed.severity <> {TYPE_SEVERITY})"""
