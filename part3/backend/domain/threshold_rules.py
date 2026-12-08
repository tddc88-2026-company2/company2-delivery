"""A user's change to the anomaly threshold of baselines (T3-24).

A ThresholdChange says which baselines (a BaselineSelector with one
event type) get which threshold. Part 3 stores it as one rule in
threshold_overrides (design decision AD-16); Part 2 applies the rule on
top of the calculated baselines, which are never changed. A later AI
feature makes the same ThresholdChange from a sentence, with source
"ai".

rule_within_conditions finds the rules a change replaces: the active
rules whose baselines all lie inside the change's selector.
"""

import math
from datetime import datetime
from typing import Literal, Optional
from uuid import UUID

from pydantic import BaseModel, field_validator, model_validator

from domain.baseline_selector import BaselineSelector

# The modes for a baseline with a threshold, and for a boolean event,
# which is flagged or not.
THRESHOLD_MODES = ("default", "p95", "p99", "value")
BOOLEAN_MODES = ("default", "flag", "ignore")

# The largest deviation a direction can have.
MAX_DEGREES = 180.0

# Event types that belong to the whole camera, not to a place in its
# image: a sound is heard by the camera's microphone (T2-24). Their
# events have no zone, so a rule for a zone would never apply, and one
# for outside every zone would cover the whole camera while it says
# otherwise. Their rules are for the whole camera only.
CAMERA_WIDE_EVENT_TYPES = frozenset({"unusual_sound_level"})

Mode = Literal["default", "p95", "p99", "value", "flag", "ignore"]

# The severity a Flag rule gives the boolean events it flags.
Severity = Literal["low", "medium", "high"]


class ThresholdChangeError(ValueError):
    """The change cannot be applied to these baselines."""


class ThresholdChange(BaseModel):
    """Give the baselines the selector matches a new threshold."""

    selector: BaselineSelector
    mode: Mode
    # Only for mode "value": the threshold in the baselines' unit.
    value: Optional[float] = None
    # Only for mode "flag": the severity of the events it flags.
    # None keeps the event type's default severity.
    severity: Optional[Severity] = None
    source: Literal["manual", "ai"] = "manual"

    @field_validator("selector")
    @classmethod
    def _one_event_type(cls, selector):
        # Units and modes differ between event types (U3-24-04).
        if selector.event_type_id is None:
            raise ValueError("choose one event type")
        return selector

    @model_validator(mode="after")
    def _check_severity(self):
        if self.severity is not None and self.mode != "flag":
            raise ValueError("a severity is only given with mode flag")
        return self

    @model_validator(mode="after")
    def _check_value(self):
        if self.mode != "value":
            if self.value is not None:
                raise ValueError("a value is only given with mode value")
            return self
        if self.value is None:
            raise ValueError("enter a threshold value")
        if not math.isfinite(self.value) or self.value < 0:
            raise ValueError("the threshold must be a number of 0 or more")
        return self


def check_change(
    change: ThresholdChange,
    is_boolean: bool,
    units: set,
    evaluated: Optional[int] = None,
    baselines: Optional[int] = None,
    settable_without_baselines: Optional[bool] = None,
    camera_wide: bool = False,
) -> None:
    """Refuse a change that does not fit its baselines (U3-24-04).

    is_boolean is whether the event type is flagged when it happens;
    units are the units of the baselines the selector matches, or of
    the event type's metrics when none match, and evaluated how many of
    the baselines Part 2 evaluates with a threshold. With no matching
    baselines, settable_without_baselines says whether the event type
    has a metric a limit can be set for (T3-31). camera_wide is whether
    the event type belongs to the whole camera, so its rule has no zone.
    """
    selector = change.selector
    if camera_wide and (
        selector.zone_id is not None or selector.outside_zones
    ):
        raise ThresholdChangeError(
            "this event type has no zone, so its rule covers the whole"
            " camera; choose all zones"
        )
    allowed = BOOLEAN_MODES if is_boolean else THRESHOLD_MODES
    if change.mode not in allowed:
        kind = "a boolean event" if is_boolean else "this event type"
        raise ThresholdChangeError(
            f"{change.mode} does not apply to {kind}; choose one of "
            + ", ".join(allowed)
        )
    if (
        not is_boolean
        and change.mode != "default"
        and baselines
        and not evaluated
    ):
        raise ThresholdChangeError(
            "the system does not use an adjustable threshold for these"
            " baselines, so a change would not apply"
        )
    if not is_boolean and baselines == 0 and change.mode != "default":
        # U3-31-02: before a baseline exists, only an own limit applies.
        if settable_without_baselines is False:
            raise ThresholdChangeError(
                "this event type has no limit that can be set"
            )
        if change.mode in ("p95", "p99"):
            raise ThresholdChangeError(
                "P95 and P99 need a learned baseline; set your own"
                " limit instead"
            )
    if change.mode != "value":
        return
    if len(units) > 1:
        raise ThresholdChangeError(
            "these baselines have different units; choose one metric"
        )
    if units == {"degrees"} and change.value > MAX_DEGREES:
        raise ThresholdChangeError(
            "a direction deviates at most 180°; enter 180 or less"
        )


def rule_within_conditions(selector: BaselineSelector, args: list) -> str:
    """SQL for the active rules (alias r) inside the selector.

    A rule is inside when every baseline it covers is one the selector
    matches, so a change to the selector replaces it. Values go to args
    as numbered asyncpg parameters.
    """

    def param(value) -> str:
        args.append(value)
        return f"${len(args)}"

    conditions = [
        "r.valid_to IS NULL",
        f"r.event_type_id = {param(selector.event_type_id)}",
    ]
    if selector.camera_id is not None:
        conditions.append(f"r.camera_id = {param(selector.camera_id)}")
    if selector.channel_id is not None:
        conditions.append(f"r.channel_id = {param(selector.channel_id)}")
    if selector.zone_id is not None:
        conditions.append(f"r.zone_id = {param(selector.zone_id)}")
    elif selector.outside_zones:
        conditions.append("r.outside_zones")
    if selector.object_type is not None:
        conditions.append(f"r.object_type = {param(selector.object_type)}")
    if selector.metric_name is not None:
        conditions.append(f"r.metric_name = {param(selector.metric_name)}")
    if selector.weekdays is not None:
        conditions.append(
            "r.weekdays IS NOT NULL AND r.weekdays <@"
            f" {param(selector.weekdays)}::smallint[]"
        )
    if selector.slot_from is not None:
        conditions.append(
            "r.slot_from IS NOT NULL"
            f" AND r.slot_from >= {param(selector.slot_from)}"
            f" AND r.slot_to <= {param(selector.slot_to)}"
        )
    return "\n      AND ".join(conditions)


def rule_overlap_conditions(selector: BaselineSelector, args: list) -> str:
    """SQL for the active rules (alias r) that apply to some of what the
    selector covers (U3-31-06): the rules the Rules list shows for the
    Baselines filters.

    A rule applies there when, for each field, it names nothing (all)
    or the same value, its weekdays share a day with the selector's and
    its slots share a half hour. A rule for every zone and outside
    applies to a zone filter; one for outside zones only does not.
    Values go to args as numbered asyncpg parameters.
    """

    def param(value) -> str:
        args.append(value)
        return f"${len(args)}"

    conditions = ["r.valid_to IS NULL"]
    for column, value in (
        ("event_type_id", selector.event_type_id),
        ("camera_id", selector.camera_id),
        ("channel_id", selector.channel_id),
        ("object_type", selector.object_type),
        ("metric_name", selector.metric_name),
    ):
        if value is not None:
            conditions.append(
                f"(r.{column} IS NULL OR r.{column} = {param(value)})"
            )
    if selector.zone_id is not None:
        conditions.append(
            "((r.zone_id IS NULL AND NOT r.outside_zones)"
            f" OR r.zone_id = {param(selector.zone_id)})"
        )
    elif selector.outside_zones:
        conditions.append("r.zone_id IS NULL")
    if selector.weekdays is not None:
        conditions.append(
            "(r.weekdays IS NULL OR r.weekdays &&"
            f" {param(selector.weekdays)}::smallint[])"
        )
    if selector.slot_from is not None:
        conditions.append(
            "(r.slot_from IS NULL"
            f" OR (r.slot_from <= {param(selector.slot_to)}"
            f" AND r.slot_to >= {param(selector.slot_from)}))"
        )
    return "\n      AND ".join(conditions)


def rule_inside_conditions(selector: BaselineSelector, args: list) -> str:
    """SQL for the active rules (alias r) that lie wholly inside the
    selector: every field the selector names, the rule names too, with
    the same value, and its days and times are within the selector's.
    Removing these (T3-29) never touches a rule for more than the
    selector, such as one for all cameras."""

    def param(value) -> str:
        args.append(value)
        return f"${len(args)}"

    conditions = ["r.valid_to IS NULL"]
    for column, value in (
        ("event_type_id", selector.event_type_id),
        ("camera_id", selector.camera_id),
        ("channel_id", selector.channel_id),
        ("zone_id", selector.zone_id),
        ("object_type", selector.object_type),
        ("metric_name", selector.metric_name),
    ):
        if value is not None:
            conditions.append(f"r.{column} = {param(value)}")
    if selector.outside_zones:
        conditions.append("r.outside_zones")
    if selector.weekdays is not None:
        conditions.append(
            "r.weekdays IS NOT NULL AND r.weekdays <@"
            f" {param(selector.weekdays)}::smallint[]"
        )
    if selector.slot_from is not None:
        conditions.append(
            "r.slot_from IS NOT NULL"
            f" AND r.slot_from >= {param(selector.slot_from)}"
            f" AND r.slot_to <= {param(selector.slot_to)}"
        )
    return "\n      AND ".join(conditions)


def rule_source_condition(args: list, source: Optional[str] = None) -> str:
    """Extra SQL for rules made with AI ("ai") or by a user ("manual"),
    or "" for both."""
    if source is None:
        return ""
    args.append(source)
    return f"\n      AND r.source = ${len(args)}"


class RuleCount(BaseModel):
    """How many active rules apply to the filters, of all of them."""

    total: int
    all: int


def rule_values(change: ThresholdChange) -> tuple:
    """The new rule's columns, in the order of INSERT_RULE."""
    s = change.selector
    return (
        s.event_type_id,
        s.camera_id,
        s.channel_id,
        s.zone_id,
        s.outside_zones,
        s.object_type,
        s.metric_name,
        s.weekdays,
        s.slot_from,
        s.slot_to,
        change.mode,
        change.value,
        change.source,
        change.severity,
    )


INSERT_RULE = """
    INSERT INTO threshold_overrides (
        event_type_id, camera_id, channel_id, zone_id, outside_zones,
        object_type, metric_name, weekdays, slot_from, slot_to,
        mode, value, source, severity
    ) VALUES (
        $1, $2, $3, $4, $5, $6, $7, $8::smallint[], $9, $10, $11, $12, $13,
        $14
    )
    RETURNING override_id"""


class ThresholdRule(BaseModel):
    """The user's rule that applies to a baseline now."""

    override_id: UUID
    mode: str
    value: Optional[float] = None
    # The severity of a Flag rule; None keeps the event type's default.
    severity: Optional[str] = None
    source: str = "manual"


class ActiveRule(BaseModel):
    """A user's rule that applies now, as the Rules list shows it
    (U3-31-06): what it applies to, what it does, and how many active
    baselines it covers now, which can be 0."""

    override_id: UUID
    selector: BaselineSelector
    mode: str
    value: Optional[float] = None
    # The severity of the events a Flag rule flags: its own, else its
    # event type's default. None for any other rule.
    severity: Optional[str] = None
    # The unit of value, for a measured event type.
    unit: Optional[str] = None
    source: str = "manual"
    created_at: datetime
    event_type: Optional[str] = None
    is_boolean: bool = False
    camera_name: Optional[str] = None
    location: Optional[str] = None
    zone_name: Optional[str] = None
    baselines: int = 0
    # The rule in words (U3-29-06), such as "Flag Loitering above 3 min
    # for people in Parking on Camera 1, weekdays 10:00–13:00."
    description: str = ""


def rule_selector(row) -> BaselineSelector:
    """The selector a stored rule (a threshold_overrides row) covers."""
    return BaselineSelector(
        camera_id=row["camera_id"],
        channel_id=row["channel_id"],
        zone_id=row["zone_id"],
        outside_zones=row["outside_zones"],
        weekdays=list(row["weekdays"]) if row["weekdays"] else None,
        slot_from=row["slot_from"],
        slot_to=row["slot_to"],
        event_type_id=row["event_type_id"],
        metric_name=row["metric_name"],
        object_type=row["object_type"],
    )


class ThresholdPreview(BaseModel):
    """What a change would do, before it is saved."""

    # The active baselines it changes now; later ones follow it too.
    baselines: int
    # Earlier changes inside the selector that it replaces.
    replaced_rules: int
    is_boolean: bool


class ThresholdChangeResult(ThresholdPreview):
    """A saved change. override_id is None when no rule was needed, for
    example when a reset leaves the baselines at their default."""

    override_id: Optional[UUID] = None
