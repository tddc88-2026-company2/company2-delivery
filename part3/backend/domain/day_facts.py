"""The facts of one start page day, for its AI summary (T3-30).

Part 3 works out every number, time and name itself, here, from the
database. The AI only puts the facts into words, and the summary is
checked against them (services/day_summary.py), so it cannot say
anything that the data does not.

Each fact has an id, the text the AI reads, and the Event log (or
Saved page) filters that show its anomalies. Only counts, times and
the names of cameras, zones and types are in the facts: never images,
video, notes or comments (U3-30-07).
"""

from collections import Counter
from dataclasses import dataclass, field
from datetime import date, datetime, time, timedelta
from typing import Dict, List, Optional, Tuple
from uuid import UUID
from zoneinfo import ZoneInfo

from domain.rule_text import camera_text

TIME_ZONE = ZoneInfo("Europe/Stockholm")

# The usual day is the average of this many earlier same weekdays.
USUAL_WEEKS = 4

# At most this many facts of each kind, the largest first.
TOP_TYPES = 5
TOP_CAMERAS = 5
TOP_ZONES = 5
TOP_HOURS = 3
TOP_HIGH = 3
TOP_HEALTH = 5

SEVERITIES = ("high", "medium", "low")

# As the dashboard names them (js/camera-health.js).
HEALTH_LABELS = {
    "block": "Blocked image",
    "redirect": "Redirected image",
    "blur": "Blurred image",
    "underexposure": "Underexposed image",
    "unsuitability": "Scene unsuitable",
}


@dataclass(frozen=True)
class DayGroup:
    """Anomalies of the day that share all of these, and how many."""

    hour: int
    anomaly_type: str
    event_type_id: Optional[int]
    event_type: Optional[str]
    camera_id: Optional[UUID]
    camera_name: Optional[str]
    zone_id: Optional[UUID]
    zone_name: Optional[str]
    severity: str
    saved: bool
    has_notes: bool
    count: int
    # The event type title of anomaly_type, if it is an event type code.
    anomaly_type_name: Optional[str] = None


@dataclass(frozen=True)
class HighAnomaly:
    detected_at: datetime
    anomaly_type: str
    event_type_id: Optional[int]
    event_type: Optional[str]
    camera_id: Optional[UUID]
    camera_name: Optional[str]
    zone_id: Optional[UUID]
    zone_name: Optional[str]
    object_type: Optional[str]
    anomaly_type_name: Optional[str] = None


@dataclass(frozen=True)
class HealthPeriod:
    camera_id: UUID
    camera_name: Optional[str]
    health_type: str
    started_at: datetime
    ended_at: Optional[datetime]


@dataclass(frozen=True)
class EarlierDay:
    """The anomalies of an earlier same weekday, over the same hours.

    ran is false when no event at all was stored that day, so the
    system was most likely not running; such a day is not usual.
    """

    count: int
    ran: bool


@dataclass
class DayData:
    """What the database holds about one day."""

    groups: List[DayGroup] = field(default_factory=list)
    high: List[HighAnomaly] = field(default_factory=list)
    health: List[HealthPeriod] = field(default_factory=list)
    earlier: List[EarlierDay] = field(default_factory=list)
    # Saved normal events, those without an anomaly, that happened in
    # the day. The Saved page lists them with saved anomalies.
    saved_events: int = 0


@dataclass(frozen=True)
class DayWindow:
    """The moments a summary covers: the whole day, or today so far."""

    day: date
    start: datetime
    end: datetime
    so_far: bool


@dataclass
class Fact:
    id: str
    text: str
    # The Event log filters that list its anomalies; see links().
    filters: Dict[str, str]


@dataclass
class DayFacts:
    window: DayWindow
    total: int
    facts: List[Fact]

    @property
    def quiet(self) -> bool:
        return self.total == 0

    def by_id(self) -> Dict[str, Fact]:
        return {fact.id: fact for fact in self.facts}

    def text(self) -> str:
        """The facts as the AI reads them, one per line."""
        lines = [f"Day: {day_title(self.window.day)}."]
        if self.window.so_far:
            lines.append(
                "The day is not over: the facts cover it so far, until "
                f"{clock(self.window.end)}."
            )
        else:
            lines.append("The facts cover the whole day.")
        lines.append("")
        lines.extend(f"{fact.id}: {fact.text}" for fact in self.facts)
        return "\n".join(lines)


def local_midnight(day: date) -> datetime:
    return datetime.combine(day, time(0), TIME_ZONE)


def clock(moment: datetime) -> str:
    """HH:MM in Stockholm."""
    return moment.astimezone(TIME_ZONE).strftime("%H:%M")


def day_title(day: date) -> str:
    """For example "Tuesday 21 November 2026"."""
    return f"{day:%A} {day.day} {day:%B %Y}"


def stockholm_today(now: datetime) -> date:
    return now.astimezone(TIME_ZONE).date()


def day_window(day: date, now: datetime) -> DayWindow:
    """The whole day, or for today the day until now.

    Raises ValueError for a day after today.
    """
    today = stockholm_today(now)
    if day > today:
        raise ValueError("The day has not started yet.")
    start = local_midnight(day)
    if day == today:
        return DayWindow(day, start, now, so_far=True)
    return DayWindow(
        day, start, local_midnight(day + timedelta(days=1)), so_far=False
    )


def earlier_windows(window: DayWindow) -> List[Tuple[datetime, datetime]]:
    """The same hours of the USUAL_WEEKS earlier same weekdays.

    For today that is each day until the same clock time, so the
    comparison is fair. combine() with the Stockholm time zone gives
    each earlier day its own UTC offset, so the clock time is the same
    also when daylight saving time changed in between.
    """
    windows = []
    for weeks in range(1, USUAL_WEEKS + 1):
        day = window.day - timedelta(weeks=weeks)
        start = local_midnight(day)
        if window.so_far:
            local_end = window.end.astimezone(TIME_ZONE)
            end = datetime.combine(day, local_end.timetz())
        else:
            end = local_midnight(day + timedelta(days=1))
        windows.append((start, end))
    return windows


def type_label(anomaly_type: str, title: Optional[str] = None) -> str:
    """The event type title of the anomaly type, or "rare_occurrence" ->
    "Rare occurrence", as format.js has it."""
    if title:
        return title
    words = (anomaly_type or "anomaly").replace("_", " ")
    return words[:1].upper() + words[1:]


def _type_name(
    anomaly_type: str, title: Optional[str], event_type: Optional[str]
) -> str:
    """ "Unusually long duration (Loitering events)", or only the type
    when the event type has the same name or none."""
    name = type_label(anomaly_type, title)
    if event_type and event_type.casefold() != name.casefold():
        name += f" ({event_type} events)"
    return name


def _camera_title(name: Optional[str], camera_id: Optional[UUID]) -> str:
    """ "Camera Entrance camera", or for a camera without a name
    "Camera …00c1", so two unnamed cameras differ; a name that
    already starts with "Camera " does not get it twice."""
    shown = camera_text(name, camera_id)
    if shown.casefold().startswith("camera "):
        return shown
    return f"Camera {shown}"


def _plural(count: int, word: str, words: str = "") -> str:
    return f"{count} {word if count == 1 else words or word + 's'}"


def _anomalies(count: int) -> str:
    return _plural(count, "anomaly", "anomalies")


def _ids(**values) -> Dict[str, str]:
    """Filters, without the empty ones."""
    return {key: str(value) for key, value in values.items() if value}


def _hour_text(hour: int) -> str:
    return f"{hour:02d}:00–{(hour + 1) % 24:02d}:00"


def _usual_text(window: DayWindow, total: int, earlier: List[EarlierDay]):
    weekday = f"{window.day:%A}"
    ran = [day.count for day in earlier if day.ran]
    if not ran:
        return f"There is no earlier {weekday} to compare with."
    usual = round(sum(ran) / len(ran))
    hours = ", until the same time" if window.so_far else ""
    source = (
        f"the one earlier {weekday} with data{hours}"
        if len(ran) == 1
        else f"the average of the {len(ran)} earlier {weekday}s with "
        f"data{hours}"
    )
    text = f"A usual {weekday} has {_anomalies(usual)} ({source})"
    difference = total - usual
    if difference == 0:
        return text + ", the same as this day."
    more = "more" if difference > 0 else "fewer"
    text += f", so this day has {abs(difference)} {more}"
    if usual:
        text += f" ({round(abs(difference) * 100 / usual)}% {more})"
    return text + "."


def build_facts(window: DayWindow, data: DayData) -> DayFacts:
    """The day's facts, numbered F1, F2, … in the order the AI reads
    them."""
    facts: List[Fact] = []

    def add(text: str, **filters) -> None:
        facts.append(Fact(f"F{len(facts) + 1}", text, _ids(**filters)))

    severities = Counter()
    types = Counter()
    type_names = {}
    cameras = Counter()
    camera_names = {}
    zones = Counter()
    zone_names = {}
    hours = Counter()
    saved = notes = 0
    for group in data.groups:
        severities[group.severity] += group.count
        type_key = (group.anomaly_type, group.event_type_id)
        types[type_key] += group.count
        type_names[type_key] = (group.anomaly_type_name, group.event_type)
        if group.camera_id:
            cameras[group.camera_id] += group.count
            camera_names[group.camera_id] = group.camera_name
        if group.zone_id:
            zones[group.zone_id] += group.count
            zone_names[group.zone_id] = (group.zone_name, group.camera_name)
        hours[group.hour] += group.count
        if group.saved:
            saved += group.count
            if group.has_notes:
                notes += group.count
    total = sum(severities.values())

    split = ", ".join(
        f"{severity.capitalize()} {severities[severity]}"
        for severity in SEVERITIES
    )
    add(
        _anomalies(total)
        + (f" ({split})." if total else ".")
        + " "
        + _usual_text(window, total, data.earlier)
    )

    for (anomaly_type, event_type_id), count in types.most_common(TOP_TYPES):
        name = _type_name(
            anomaly_type, *type_names[(anomaly_type, event_type_id)]
        )
        add(
            f"Type {name}: {count} of the day's anomalies.",
            anomaly_type=anomaly_type,
            event_type_id=event_type_id,
        )

    if len(cameras) > 1:
        for camera_id, count in cameras.most_common(TOP_CAMERAS):
            add(
                f"{_camera_title(camera_names[camera_id], camera_id)}: "
                f"{count} of the day's anomalies.",
                camera_id=camera_id,
            )

    for zone_id, count in zones.most_common(TOP_ZONES):
        zone, camera = zone_names[zone_id]
        where = f" on {camera}" if camera else ""
        add(
            f"Zone {zone or 'Unnamed zone'}{where}: "
            f"{count} of the day's anomalies.",
            zone_id=zone_id,
        )

    busiest = [
        (hour, count)
        for hour, count in sorted(
            hours.items(), key=lambda item: (-item[1], item[0])
        )[:TOP_HOURS]
    ]
    for hour, count in sorted(busiest):
        add(
            f"Hour {_hour_text(hour)}: {_anomalies(count)}, one of the "
            "busiest hours.",
            start_time=f"{hour:02d}:00",
            end_time=f"{hour:02d}:59",
        )

    # Only the most severe High anomalies are listed (the highest score
    # first, see _DAY_HIGH), so the model would count the list; the true
    # number of each type is given per camera. A type is an anomaly type
    # with its event type, as in the type facts, so two event types of
    # one anomaly type are not added together.
    high_counts = Counter()
    for group in data.groups:
        if group.severity == "high":
            key = (group.anomaly_type, group.event_type_id, group.camera_id)
            high_counts[key] += group.count
    listed = {}
    for anomaly in data.high[:TOP_HIGH]:
        key = (anomaly.anomaly_type, anomaly.event_type_id, anomaly.camera_id)
        listed.setdefault(
            key,
            (
                anomaly.anomaly_type_name,
                anomaly.event_type,
                anomaly.camera_name,
            ),
        )
    for key, (title, event_type, camera_name) in listed.items():
        count = high_counts[key]
        if not count:
            continue
        anomaly_type, event_type_id, camera_id = key
        where = f" on camera {camera_name}" if camera_name else ""
        add(
            f"{_plural(count, 'High anomaly', 'High anomalies')} of type "
            f"{_type_name(anomaly_type, title, event_type)}{where} in all.",
            anomaly_type=anomaly_type,
            event_type_id=event_type_id,
            camera_id=camera_id,
        )

    # In time order, and each says it is among the most severe, so the
    # model does not take the listed ones for the day's first ones.
    for anomaly in sorted(data.high[:TOP_HIGH], key=lambda a: a.detected_at):
        what = type_label(anomaly.anomaly_type, anomaly.anomaly_type_name)
        event_type = anomaly.event_type
        if event_type and event_type.casefold() == what.casefold():
            event_type = None
        thing = anomaly.object_type or ""
        parts = [
            part
            for part in (
                event_type and f"{event_type} event",
                thing.capitalize() if thing != "unknown" else None,
                anomaly.zone_name and f"zone {anomaly.zone_name}",
                anomaly.camera_name and f"camera {anomaly.camera_name}",
            )
            if part
        ]
        at = clock(anomaly.detected_at)
        details = f" ({', '.join(parts)})" if parts else ""
        add(
            f"High anomaly at {at}, among the most severe of the day: "
            f"{what}{details}.",
            anomaly_type=anomaly.anomaly_type,
            camera_id=anomaly.camera_id,
            zone_id=anomaly.zone_id,
            start_time=at,
            end_time=at,
        )

    for period in data.health[:TOP_HEALTH]:
        label = HEALTH_LABELS.get(period.health_type, period.health_type)
        starts = (
            f"from {clock(period.started_at)}"
            if period.started_at > window.start
            else "from the start of the day"
        )
        if period.ended_at is not None and period.ended_at < window.end:
            ends = f"to {clock(period.ended_at)}"
        elif window.so_far:
            ends = "and is still going on"
        else:
            ends = "to the end of the day"
        start = max(period.started_at, window.start)
        end = (
            min(period.ended_at, window.end)
            if period.ended_at is not None
            else window.end
        )
        add(
            "Camera health of "
            f"{camera_text(period.camera_name, period.camera_id)}: "
            f"{label} {starts} {ends}.",
            camera_id=period.camera_id,
            start_time=clock(start),
            # The Event log's end time includes its whole minute. A
            # period that ends where it starts, such as at 00:00 or on a
            # whole minute, keeps its start time as the end time.
            end_time=clock(max(start, end - timedelta(microseconds=1))),
        )

    # One fact for what the Saved page lists: the saved anomalies, and
    # apart from them the saved normal events, so its link shows
    # what it counts.
    saved_texts = []
    if saved:
        saved_texts.append(
            f"{_anomalies(saved)} of the day "
            f"{'is' if saved == 1 else 'are'} saved; {notes} of them "
            f"{'has' if notes == 1 else 'have'} notes."
        )
    if data.saved_events:
        saved_texts.append(
            f"{_plural(data.saved_events, 'normal event')} of the day "
            f"{'is' if data.saved_events == 1 else 'are'} saved."
        )
    if saved_texts:
        add(" ".join(saved_texts), view="saved")

    return DayFacts(window=window, total=total, facts=facts)
