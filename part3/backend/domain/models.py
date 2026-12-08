"""Pydantic domain models for Part 3 REST API responses."""

from datetime import datetime
from typing import Any, Dict, List, Optional

from uuid import UUID
from pydantic import BaseModel, ConfigDict, Field, field_validator

from domain.threshold_rules import ThresholdRule


class BaselineStatistics(BaseModel):
    """Baseline statistics written by Part 2.

    The declared keys are the duration statistics from
    part2/internal/domain/baseline.go. They are optional because other
    baseline kinds (e.g. frequency) store different keys. Those keys
    are kept as extra fields so the API returns them unchanged.
    """

    model_config = ConfigDict(extra="allow")

    avg: Optional[float] = None
    p50: Optional[float] = None
    p95: Optional[float] = None
    p99: Optional[float] = None
    min: Optional[float] = None
    max: Optional[float] = None


class BaselineRecord(BaseModel):
    baseline_id: UUID
    camera_id: UUID
    camera_name: Optional[str] = None
    location: Optional[str] = None
    channel_id: str
    # The zone the baseline was trained in; None for the camera image
    # outside every zone.
    zone_id: Optional[UUID] = None
    zone_name: Optional[str] = None
    object_type: str
    event_type_id: int
    event_type: Optional[str] = None
    metric_name: str
    unit: str
    weekday: int
    time_slot: int
    sample_count: int
    statistics: BaselineStatistics
    training_start: datetime
    training_end: datetime
    computed_at: datetime
    valid_from: datetime
    valid_to: Optional[datetime]
    # T3-24: whether the event type is flagged when it happens (a bag
    # left behind) instead of compared with a threshold.
    is_boolean: bool = False
    # The severity of a boolean event type's events without a rule
    # that sets one; None for an event type that is not boolean.
    default_severity: Optional[str] = None
    # The threshold Part 2's own rule uses, such as the P99; None when
    # the rule does not evaluate the baseline.
    default_threshold: Optional[float] = None
    # The user's rule that applies now, if any.
    rule: Optional[ThresholdRule] = None
    # The threshold that applies now, with the rule; None for a boolean
    # event or when nothing is flagged.
    threshold: Optional[float] = None
    # Whether Part 2 flags anomalies for this baseline now.
    flagged: bool = True
    # Whether a user's rule changes what the default would do.
    changed: bool = False


class AnomalyRecord(BaseModel):
    anomaly_id: UUID
    event_id: UUID
    baseline_id: Optional[UUID] = None
    anomaly_type: str
    # The title when anomaly_type is an event type code.
    anomaly_type_name: Optional[str] = None
    observed_value: float
    threshold_value: Optional[float]
    # Where threshold_value came from: "default" is the rule's
    # own threshold for the baseline, "p95", "p99" and "value" the mode
    # of the user's rule that replaced it. None for an anomaly without
    # a threshold, and for one flagged before Part 2 stored it.
    threshold_source: Optional[str] = None
    # The rule's own threshold when the event was flagged; None when no
    # baseline had been learned.
    default_threshold: Optional[float] = None
    score: float
    score_method: str
    # "low", "medium" or "high": the severity of the user's Flag
    # rule, else its event type's default for a boolean event, else from
    # the score.
    severity: Optional[str] = None
    rule_version: str
    explanation: str
    detected_at: datetime
    # from the joined event/track
    saved: bool
    saved_at: Optional[datetime]
    camera_id: UUID
    camera_name: Optional[str] = None
    location: Optional[str] = None
    channel_id: str
    event_type: Optional[str] = None  # event_types.display_name
    # The zone of the event, and the line a line crossing crossed.
    zone_name: Optional[str] = None
    line_name: Optional[str] = None
    object_type: Optional[str]
    track_id: Optional[str]  # Axis source_track_id


class EventMetric(BaseModel):
    """One measured value of the anomaly's event."""

    name: str
    value: float
    unit: str


class EventTrack(BaseModel):
    """A track that takes part in the anomaly's event, and its role.

    The role is subject, giver or receiver (a handover has all three).
    """

    role: Optional[str] = None
    object_type: Optional[str] = None
    track_id: str  # Axis source_track_id


class AnomalyDetail(AnomalyRecord):
    """An anomaly with the supporting data of its event.

    Only GET /anomalies/{id} returns this, so the list endpoint does not
    pay for the extra joins.
    """

    event_start: Optional[datetime] = None
    event_end: Optional[datetime] = None
    metrics: List[EventMetric] = []
    object_types: List[str] = []
    # events.attributes as Part 2 wrote it, e.g. a bag event's positions
    # (normalised 0.0-1.0) and times.
    attributes: Dict[str, Any] = {}
    tracks: List[EventTrack] = []


class EventRecord(BaseModel):
    """One evaluated event from PostgreSQL, anomalous or normal."""

    event_id: UUID
    is_anomaly: bool
    occurred_at: datetime
    anomaly_id: Optional[UUID] = None
    baseline_id: Optional[UUID] = None
    anomaly_type: Optional[str] = None
    anomaly_type_name: Optional[str] = None
    observed_value: Optional[float] = None
    threshold_value: Optional[float] = None
    # As in AnomalyRecord.
    threshold_source: Optional[str] = None
    default_threshold: Optional[float] = None
    score: Optional[float] = None
    score_method: Optional[str] = None
    # As in AnomalyRecord; None for a normal event.
    severity: Optional[str] = None
    rule_version: Optional[str] = None
    explanation: Optional[str] = None
    detected_at: Optional[datetime] = None
    saved: bool = False
    saved_at: Optional[datetime] = None
    camera_id: UUID
    camera_name: Optional[str] = None
    location: Optional[str] = None
    channel_id: str
    event_type: Optional[str] = None
    zone_name: Optional[str] = None
    line_name: Optional[str] = None
    object_type: Optional[str] = None
    track_id: Optional[str] = None


class EventDetail(EventRecord):
    """One event with the supporting data for the detail drawer.

    A normal event also has observed_value, threshold_value,
    threshold_source and default_threshold, as an anomaly does, when
    Part 2 compared it with a threshold.
    """

    # event_types.code, which tells how its measured value reads.
    event_type_code: Optional[str] = None
    # A user marked the event as normal: it had anomalies and is now
    # shown as a normal event, and can be marked as an anomaly again.
    marked_normal: bool = False
    event_start: Optional[datetime] = None
    event_end: Optional[datetime] = None
    metrics: List[EventMetric] = []
    object_types: List[str] = []
    attributes: Dict[str, Any] = {}
    tracks: List[EventTrack] = []


class CommentCreate(BaseModel):
    """Request body for adding a note to an anomaly or normal event."""

    text: str = Field(min_length=1, max_length=2000)

    @field_validator("text")
    @classmethod
    def require_non_whitespace(cls, value: str) -> str:
        if not value.strip():
            raise ValueError("Comment text must not be blank")
        if "\x00" in value:
            raise ValueError("Text must not contain NUL characters")
        return value


class AnomalyComment(BaseModel):
    """A stored note on an anomaly, or on a normal event, with
    its database timestamp."""

    comment_id: UUID
    text: str
    created_at: datetime


class HourlyCount(BaseModel):
    """Anomalies in one Europe/Stockholm hour (0–23) of a date."""

    hour: int
    count: int


class AnomalyHourlyCount(HourlyCount):
    """Anomalies in one hour, also counted per severity.

    Every anomaly of the hour has one severity, the one GET /anomalies
    gives it, so high, medium and low add up to count.
    """

    high: int
    medium: int
    low: int


class AnomalyCount(BaseModel):
    """The number of anomalies matching the filters, on all pages."""

    total: int


class HealthResponse(BaseModel):
    """Health check response."""

    status: str
    service: str
    timestamp: datetime


class ImagePoint(BaseModel):
    """A position in normalised image coordinates, (0, 0) top left."""

    x: float
    y: float


class ActiveZone(BaseModel):
    """A zone's current version, as Part 1 gets it in ZoneConfig."""

    zone_id: UUID
    camera_id: UUID
    channel_id: str
    polygon: List[ImagePoint]


class SavedZone(BaseModel):
    """A camera's zone with the polygon of its active version."""

    zone_id: UUID
    name: str
    channel_id: str
    polygon: List[ImagePoint]


class OverlayTrack(BaseModel):
    """The stored boxes of one track of an anomaly's event (T3-34)."""

    track_id: str  # Axis source_track_id
    role: Optional[str] = None
    object_type: Optional[str] = None
    # Each box is [ms into the clip, left, top, right, bottom], oldest
    # first, the edges in normalised image coordinates.
    boxes: List[List[float]]


class OverlayZone(BaseModel):
    """A zone as it was at an anomaly's event.

    involved is true for the zone the event itself is about.
    """

    name: str
    polygon: List[ImagePoint]
    involved: bool = False


class OverlayLine(BaseModel):
    """A line of the camera, as it was at the event.

    points is [start, end]; the direction is from start to end. involved
    is true for the line the event itself is about.
    """

    name: str
    points: List[ImagePoint]
    involved: bool = False


class VideoOverlay(BaseModel):
    """What to mark in an anomaly's video (T3-34).

    clip_start and clip_end are the times the clip was asked for. Tracks
    without stored boxes are left out, so an empty tracks list and no
    zone means there is nothing to mark.
    """

    clip_start: datetime
    clip_end: datetime
    tracks: List[OverlayTrack] = []
    zone: Optional[OverlayZone] = None
    # Every zone and line of the camera's channel as they were at the
    # event, shown only when the user asks for them.
    zones: List[OverlayZone] = []
    lines: List[OverlayLine] = []
    # A box is drawn only this close in time to a stored one: the
    # longest gap Part 1 leaves between the boxes of an object it sees.
    max_box_age_ms: int = 1000


class SuggestedZoneOut(BaseModel):
    """A zone the AI suggests (T3-12). It is not saved."""

    name: str
    polygon: List[ImagePoint]


class ZoneSuggestionsOut(BaseModel):
    """The AI's checked zone suggestions for one camera image.

    zones is empty when the AI found none. discarded counts the
    suggestions left out because they failed the zone checks.
    """

    zones: List[SuggestedZoneOut]
    discarded: int
    model: str


class DaySummaryPoint(BaseModel):
    """One point of a day's AI summary (T3-30).

    filters are the Event log filters that list the anomalies it is
    about (camera_id, zone_id, event_type_id, anomaly_type, and
    start_time and end_time as HH:MM of the day), or view "saved" for
    the Saved page. Empty: the whole day.
    """

    text: str
    filters: Dict[str, str] = {}


class DaySummaryOut(BaseModel):
    """A day's AI summary, checked against the day's data (T3-30).

    so_far is true for today, which the summary covers until until
    (HH:MM); it is not stored. quiet is true for a day without
    anomalies, whose summary is one sentence.
    """

    # YYYY-MM-DD in Europe/Stockholm.
    date: str
    title: str
    so_far: bool
    until: Optional[str] = None
    quiet: bool
    points: List[DaySummaryPoint]
    model: str
    created_at: Optional[datetime] = None


class DaySummaryState(BaseModel):
    """GET /day-summary: whether the start page offers AI summaries,
    and the stored summary of a finished day, if there is one."""

    available: bool
    summary: Optional[DaySummaryOut] = None


class SavedLine(BaseModel):
    """A camera's line with the points of its active version.

    points is [start, end]; the direction is from start to end.
    tailgating_enabled says whether Part 2 detects tailgating on the
    line (T3-32); it belongs to the line, not to a version.
    """

    line_id: UUID
    name: str
    channel_id: str
    points: List[ImagePoint]
    tailgating_enabled: bool = False


class ActiveLine(BaseModel):
    """A line's current version, as Part 1 gets it in ZoneConfig.

    The direction is from points[0] to points[1].
    """

    line_id: UUID
    camera_id: UUID
    channel_id: str
    points: List[ImagePoint]


class ZoneConfigSnapshot(BaseModel):
    """All active zones and lines, read in one transaction.

    version is the time of the newest change in Unix milliseconds, or 0
    when no zone or line has ever been drawn.
    """

    zones: List[ActiveZone]
    lines: List[ActiveLine]
    version: int


# The AXIS Image Health Analytics types, in the order the dashboard
# shows them (story T1-19).
HEALTH_TYPES = ("block", "redirect", "blur", "underexposure", "unsuitability")


class HealthCondition(BaseModel):
    """One image health type of a camera, as Part 1 last sent it."""

    type: str
    active: bool
    # Camera time of the type's last change.
    changed_at: datetime


class CameraHealth(BaseModel):
    """The current image health of one camera; not stored.

    conditions is empty while available is False, which the dashboard
    shows as unknown.
    """

    camera_id: UUID
    camera_name: Optional[str] = None
    available: bool
    conditions: List[HealthCondition]


class CameraHealthOverview(BaseModel):
    """Every camera Part 1 knows. connected is False while Part 3 has no
    stream from Part 1, and cameras is then empty."""

    connected: bool
    cameras: List[CameraHealth]


class CameraHealthPeriod(BaseModel):
    """A stored period in which an image health type was active.

    ended_at is None while it is still active. seen is shared by every
    user and set when an operator opens the period.
    """

    period_id: UUID
    camera_id: UUID
    camera_name: Optional[str] = None
    health_type: str
    started_at: datetime
    ended_at: Optional[datetime] = None
    seen: bool


class CameraHealthNotifications(BaseModel):
    """The newest periods of every camera and how many are unseen."""

    unseen_count: int
    periods: List[CameraHealthPeriod]
