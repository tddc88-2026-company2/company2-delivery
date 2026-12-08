"""The numbers of the Statistics view (T3-35), without database access.

The repository counts events in SQL, grouped by day, hour, camera, zone,
object type and event type. The functions here turn those rows into the
answer of GET /statistics: every bucket and cell is present, also the
empty ones, and each list is sorted.

An event is a row of events, and an anomaly is an event with is_anomaly.
Dates, weekdays and hours are Europe/Stockholm.
"""

from datetime import date, datetime, timedelta
from typing import Dict, Iterable, List, Literal, Mapping, Optional, Tuple
from uuid import UUID
from zoneinfo import ZoneInfo

from pydantic import BaseModel, ConfigDict, Field

# The longest period, the same span as the Event log's date control.
MAX_PERIOD_DAYS = 90
# The number of bars in the histogram of measured values.
DISTRIBUTION_BINS = 40

ATTRIBUTE = "attribute"
METRIC = "metric"

# Where Part 2 stores the measured value of a normal event, the value it
# compared with the threshold, by event_types.code. An anomaly has it in
# anomalies.observed_value. This is the only place that knows Part 2's
# names: an attribute is a key of events.attributes (EventAttributes in
# part2/internal/processor/dwell_rule.go, zone_dwell.go and
# after_hours_loitering_rule.go), a metric is a metric_name of
# event_metrics (the rule's MetricName in fast_movement_rule.go,
# collision_braking.go, sudden_movement_rule.go and
# direction_change_rule.go). A loitering event has one of its two
# attributes. Event types that are not listed have no single threshold
# to try: they are flagged when they happen, or their measure depends
# on the baseline itself.
MEASURED_VALUES: Dict[str, Tuple[Tuple[str, str], ...]] = {
    "loitering": (
        (ATTRIBUTE, "observed_duration"),
        (ATTRIBUTE, "zone_dwell_seconds"),
    ),
    "after_hours_loitering": ((ATTRIBUTE, "after_hours_dwell_seconds"),),
    "fast_movement": ((METRIC, "top_speed"),),
    "suspected_collision": ((METRIC, "braking_magnitude"),),
    "sudden_movement": ((METRIC, "positive_acceleration"),),
    "sudden_direction_change": ((METRIC, "lateral_jerk"),),
}

# What the reader must know about an event type's measured values.
MEASURED_NOTES: Dict[str, str] = {
    "loitering": (
        "Loitering has two measures with baselines of their own: time "
        "standing still and time in a zone. The values, the typical "
        "threshold and the estimate here mix both."
    ),
}

# The unit of each measurable event type, used when event_type_metrics
# has no row for it.
MEASURED_UNITS: Dict[str, str] = {
    "loitering": "seconds",
    "after_hours_loitering": "seconds",
    "fast_movement": "normalised_image_units_per_s",
    "suspected_collision": "normalised_image_units_per_s2",
    "sudden_movement": "normalised_image_units_per_s2",
    "sudden_direction_change": "normalised_image_units_per_s3",
}


def is_measurable(code: Optional[str]) -> bool:
    """Whether the type's events carry a value with a threshold."""
    return code in MEASURED_VALUES


class StatisticsPeriod(BaseModel):
    """The period, the one before it and the size of a trend bucket."""

    model_config = ConfigDict(populate_by_name=True)

    from_date: date = Field(alias="from")
    to_date: date = Field(alias="to")
    previous_from: date
    previous_to: date
    bucket: Literal["hour", "day"]
    # The period is not over: previous_totals then counts the previous
    # period up to the same time of day only.
    in_progress: bool = False


class StatisticsTotals(BaseModel):
    """Events and anomalies; high + medium + low is anomalies."""

    events: int = 0
    anomalies: int = 0
    high: int = 0
    medium: int = 0
    low: int = 0
    followed_up: int = 0


class TrendBucket(BaseModel):
    """One hour ("00" to "23") or one day ("YYYY-MM-DD") of the period.

    previous_events and previous_anomalies are those of the bucket at
    the same position in the previous period.
    """

    bucket: str
    events: int = 0
    anomalies: int = 0
    high: int = 0
    medium: int = 0
    low: int = 0
    previous_events: int = 0
    previous_anomalies: int = 0


class HeatmapCell(BaseModel):
    """One weekday (1 Monday to 7 Sunday) and hour (0 to 23)."""

    weekday: int
    hour: int
    events: int = 0
    anomalies: int = 0


class CameraStat(BaseModel):
    camera_id: UUID
    # The dashboard's name of the camera; None when it has none.
    name: Optional[str] = None
    events: int
    anomalies: int


class ZoneStat(BaseModel):
    """A zone's events. zone_id None holds the events without a zone."""

    zone_id: Optional[UUID] = None
    name: Optional[str] = None
    camera_id: Optional[UUID] = None
    camera_name: Optional[str] = None
    events: int
    anomalies: int


class ObjectTypeStat(BaseModel):
    """An object type's events.

    "unknown" holds the events whose object was not identified, and
    "sound" the sound alarms, which have no object.
    """

    object_type: str
    events: int
    anomalies: int


class EventTypeStat(BaseModel):
    event_type_id: int
    name: Optional[str] = None
    events: int
    anomalies: int
    high: int
    medium: int
    low: int
    followed_up: int
    # Whether another threshold can be tried for it (what_if).
    measurable: bool = False


class WhatIfBin(BaseModel):
    """The events with a measured value from "from" up to "to"."""

    model_config = ConfigDict(populate_by_name=True)

    lower: float = Field(alias="from")
    upper: float = Field(alias="to")
    events: int


class WhatIf(BaseModel):
    """The measured values of the events of one measurable event type.

    measured events have a value and unmeasured ones have none; flagged
    are the anomalies among the measured. typical_threshold is the
    median threshold of the flagged events.
    """

    unit: str
    measured: int
    unmeasured: int
    flagged: int
    min: Optional[float] = None
    max: Optional[float] = None
    typical_threshold: Optional[float] = None
    distribution: List[WhatIfBin] = []
    # A caution about this event type's values, shown with them.
    note: Optional[str] = None


class WhatIfResult(BaseModel):
    """How many measured events a tried threshold would have flagged."""

    threshold: float
    unit: str
    measured: int
    unmeasured: int
    flagged: int
    would_flag: int


class Statistics(BaseModel):
    """The answer of GET /statistics."""

    period: StatisticsPeriod
    totals: StatisticsTotals
    previous_totals: StatisticsTotals
    trend: List[TrendBucket]
    heatmap: List[HeatmapCell]
    cameras: List[CameraStat]
    zones: List[ZoneStat]
    object_types: List[ObjectTypeStat]
    event_types: List[EventTypeStat]
    what_if: Optional[WhatIf] = None


def check_period(from_date: date, to_date: date) -> None:
    """Raise ValueError unless the dates are a period of 1-90 days."""
    if from_date > to_date:
        raise ValueError("from must be before or equal to to")
    if (to_date - from_date).days + 1 > MAX_PERIOD_DAYS:
        raise ValueError(
            f"the period can be at most {MAX_PERIOD_DAYS} days long"
        )


def previous_period(from_date: date, to_date: date) -> Tuple[date, date]:
    """The same number of days directly before the period."""
    days = (to_date - from_date).days + 1
    return from_date - timedelta(days=days), from_date - timedelta(days=1)


def bucket_kind(from_date: date, to_date: date) -> Literal["hour", "day"]:
    """A single day is shown by hour, a longer period by day."""
    return "hour" if from_date == to_date else "day"


_COUNTS = ("events", "anomalies", "high", "medium", "low", "followed_up")


def _add(totals: Dict[str, int], row: Mapping) -> None:
    for name in _COUNTS:
        totals[name] = totals.get(name, 0) + int(row[name] or 0)


def _trend_bucket(label: str, now: Mapping, before: Mapping) -> TrendBucket:
    return TrendBucket(
        bucket=label,
        events=now.get("events", 0),
        anomalies=now.get("anomalies", 0),
        high=now.get("high", 0),
        medium=now.get("medium", 0),
        low=now.get("low", 0),
        previous_events=before.get("events", 0),
        previous_anomalies=before.get("anomalies", 0),
    )


def fill_trend(
    rows: Iterable[Mapping], from_date: date, to_date: date
) -> Tuple[List[TrendBucket], StatisticsTotals]:
    """The trend with every bucket, and the period's totals.

    Each row counts the events of one Stockholm day and hour and says
    with current whether they are in the period or in the previous one.
    A bucket of the previous period is paired with the bucket at the
    same position in the period: first day with first day, hour 0 with
    hour 0.
    """
    by_hour = bucket_kind(from_date, to_date) == "hour"
    size = 24 if by_hour else (to_date - from_date).days + 1
    # Per period (True the period itself, False the previous one): where
    # it starts, its buckets and its totals.
    starts = {True: from_date, False: previous_period(from_date, to_date)[0]}
    buckets = {key: [dict() for _ in range(size)] for key in starts}
    totals: Dict[str, int] = {}
    for row in rows:
        period = bool(row["current"])
        if period:
            _add(totals, row)
        position = (
            row["hour"] if by_hour else (row["day"] - starts[period]).days
        )
        if 0 <= position < size:
            _add(buckets[period][position], row)
    trend = [
        _trend_bucket(
            f"{position:02d}"
            if by_hour
            else (from_date + timedelta(days=position)).isoformat(),
            buckets[True][position],
            buckets[False][position],
        )
        for position in range(size)
    ]
    return trend, StatisticsTotals(**totals)


def sum_totals(rows: Iterable[Mapping]) -> StatisticsTotals:
    """The counts of the rows added together."""
    totals: Dict[str, int] = {}
    for row in rows:
        _add(totals, row)
    return StatisticsTotals(**totals)


def stockholm_today() -> date:
    return datetime.now(ZoneInfo("Europe/Stockholm")).date()


def fill_heatmap(rows: Iterable[Mapping]) -> List[HeatmapCell]:
    """All 168 cells, weekday 1 to 7 and hour 0 to 23, empty ones 0."""
    counted = {(row["weekday"], row["hour"]): row for row in rows}
    cells = []
    for weekday in range(1, 8):
        for hour in range(24):
            row = counted.get((weekday, hour))
            cells.append(
                HeatmapCell(
                    weekday=weekday,
                    hour=hour,
                    events=int(row["events"]) if row else 0,
                    anomalies=int(row["anomalies"]) if row else 0,
                )
            )
    return cells


def _sorted(stats: list, name) -> list:
    """Most anomalies first, then most events, then by name."""
    return sorted(
        stats,
        key=lambda stat: (
            -stat.anomalies,
            -stat.events,
            (name(stat) or "").casefold(),
            name(stat) or "",
        ),
    )


def fill_distribution(
    lowest: Optional[float], highest: Optional[float], counts: Mapping
) -> List[WhatIfBin]:
    """The bins of equal width from the lowest to the highest value.

    counts gives the number of events per bin number, 0 to 39; a value
    on a border belongs to the higher bin and the highest value to the
    last one. Equal lowest and highest give one bin, no values none.
    """
    if lowest is None or highest is None:
        return []
    if highest <= lowest:
        return [
            WhatIfBin(lower=lowest, upper=highest, events=sum(counts.values()))
        ]
    width = (highest - lowest) / DISTRIBUTION_BINS
    return [
        WhatIfBin(
            lower=lowest + number * width,
            upper=(
                highest
                if number == DISTRIBUTION_BINS - 1
                else lowest + (number + 1) * width
            ),
            events=int(counts.get(number, 0)),
        )
        for number in range(DISTRIBUTION_BINS)
    ]


def build_what_if(
    rows: Iterable[Mapping], unit: str, note: Optional[str] = None
) -> WhatIf:
    """The what_if of GET /statistics from the measured-value rows.

    Every row repeats the summary; a row with a bin number adds that
    bin's number of events.
    """
    rows = list(rows)
    summary = rows[0]
    counts = {
        row["bin"]: row["bin_events"] for row in rows if row["bin"] is not None
    }
    return WhatIf(
        unit=unit,
        measured=summary["measured"],
        unmeasured=summary["unmeasured"],
        flagged=summary["flagged"],
        min=summary["lowest"],
        max=summary["highest"],
        typical_threshold=summary["typical_threshold"],
        distribution=fill_distribution(
            summary["lowest"], summary["highest"], counts
        ),
        note=note,
    )


def build_statistics(
    from_date: date,
    to_date: date,
    rows: Iterable[Mapping],
    what_if: Optional[WhatIf] = None,
    today: Optional[date] = None,
) -> Statistics:
    """The answer of GET /statistics from the grouped rows.

    Each row names its part (trend, previous_totals, heatmap, cameras,
    zones, object_types or event_types), the values it is grouped by,
    and the counts. The previous_totals rows are those of the previous
    period as far as the period itself has come. today is the Stockholm
    date, the current one when left out.
    """
    parts: Dict[str, list] = {}
    for row in rows:
        parts.setdefault(row["part"], []).append(row)
    previous_from, previous_to = previous_period(from_date, to_date)
    trend, totals = fill_trend(parts.get("trend", []), from_date, to_date)
    previous_totals = sum_totals(parts.get("previous_totals", []))
    cameras = [
        CameraStat(
            camera_id=row["camera_id"],
            name=row["camera_name"],
            events=row["events"],
            anomalies=row["anomalies"],
        )
        for row in parts.get("cameras", [])
    ]
    zones = [
        ZoneStat(
            zone_id=row["zone_id"],
            name=row["zone_name"],
            camera_id=row["zone_camera_id"],
            camera_name=row["camera_name"],
            events=row["events"],
            anomalies=row["anomalies"],
        )
        for row in parts.get("zones", [])
    ]
    object_types = [
        ObjectTypeStat(
            object_type=row["object_type"],
            events=row["events"],
            anomalies=row["anomalies"],
        )
        for row in parts.get("object_types", [])
    ]
    event_types = [
        EventTypeStat(
            event_type_id=row["event_type_id"],
            name=row["event_type_name"],
            events=row["events"],
            anomalies=row["anomalies"],
            high=row["high"],
            medium=row["medium"],
            low=row["low"],
            followed_up=row["followed_up"],
            measurable=is_measurable(row["event_type_code"]),
        )
        for row in parts.get("event_types", [])
    ]
    return Statistics(
        period=StatisticsPeriod(
            from_date=from_date,
            to_date=to_date,
            previous_from=previous_from,
            previous_to=previous_to,
            bucket=bucket_kind(from_date, to_date),
            in_progress=to_date >= (today or stockholm_today()),
        ),
        totals=totals,
        previous_totals=previous_totals,
        trend=trend,
        heatmap=fill_heatmap(parts.get("heatmap", [])),
        cameras=_sorted(cameras, lambda stat: stat.name),
        zones=_sorted(zones, lambda stat: stat.name),
        object_types=_sorted(object_types, lambda stat: stat.object_type),
        event_types=_sorted(event_types, lambda stat: stat.name),
        what_if=what_if,
    )
