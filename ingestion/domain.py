"""Domain models for the ingestion service.

These are pure Python dataclasses that represent the business domain,
decoupled from both the Axis JSON format and the gRPC wire format.
"""

from dataclasses import dataclass, field
from enum import Enum, IntEnum
from typing import List, Optional


@dataclass
class Detection:
    """Represents a single detected object in a camera frame."""

    object_track_id: str
    class_type: str
    class_score: float
    bounding_box_top: float = 0.0
    bounding_box_bottom: float = 0.0
    bounding_box_left: float = 0.0
    bounding_box_right: float = 0.0
    carries_bag: bool = False


@dataclass
class TrackEvent:
    object_track_id: str
    event_type: str


@dataclass
class TrackObservation:
    """Detections from one camera channel at one timestamp."""

    channel_id: str
    timestamp: str
    detections: List[Detection] = field(default_factory=list)
    track_events: List[TrackEvent] = field(default_factory=list)
    # Channel IDs repeat across cameras, so this says which camera
    # it was.
    camera_id: str = ""


@dataclass
class HealthCondition:
    """One AXIS Image Health Analytics type of a camera.

    type is block, redirect, blur, underexposure or unsuitability, and
    changed_at the camera time of its last change, RFC 3339 in UTC.
    """

    type: str
    active: bool
    changed_at: str


@dataclass
class CameraHealth:
    """The full image health state of one camera.

    conditions is empty while available is False.
    """

    camera_id: str
    available: bool
    conditions: List[HealthCondition] = field(default_factory=list)


@dataclass
class SoundLevel:
    """One sound above the upper threshold of a camera's Sound Pressure
    Level detection (T1-20).

    started_at is the camera time it first went above the threshold,
    RFC 3339 in UTC. max_level_dba is None when the sound reached the
    maximum length before the camera reported its highest level.
    """

    camera_id: str
    audio_source: str
    started_at: str
    duration_seconds: float
    max_level_dba: Optional[float]
    reached_max_length: bool


class SendResult(Enum):
    """How sending a sound to Part 1 went."""

    SENT = "sent"
    # Part 1 could not take it now, e.g. it is down: send it later.
    RETRY = "retry"
    # Part 1 found it invalid, so sending it again cannot help.
    REJECTED = "rejected"


class FocusRequest(IntEnum):
    """A one-off focus action asked for from the dashboard (T1-21), with
    the numbers of the FocusRequest enum in the ingestion contract."""

    NONE = 0
    AUTOFOCUS = 1
    RESET = 2


@dataclass
class DesiredOptics:
    """The zoom and focus Part 3 wants for one camera (T1-21).

    magnification is None when the zoom has not been set from the
    dashboard, and focus_position (0 near to 1 far) when the focus is
    left to the camera's autofocus. focus_request_id grows with every
    focus action, so the same state received again does not repeat it.
    """

    camera_id: str
    magnification: Optional[float] = None
    focus_position: Optional[float] = None
    focus_request_id: int = 0
    focus_request: FocusRequest = FocusRequest.NONE
    version: int = 0


@dataclass
class CameraOptics:
    """The actual zoom and focus of one camera, as it reports them.

    The optional values are None while the camera cannot be read.
    """

    camera_id: str
    available: bool
    zoom_supported: bool = False
    magnification: Optional[float] = None
    max_magnification: Optional[float] = None
    focus_position: Optional[float] = None
    zoom_moving: bool = False
    focus_moving: bool = False
    applied_version: int = 0
    done_focus_request_id: int = 0
    error: str = ""
    observed_at: str = ""


@dataclass
class VideoChunk:
    """A chunk of encoded video data for a camera channel."""

    camera_id: str
    timestamp_ms: int
    payload: bytes
    sequence_number: int = 0
    codec: str = "h264"
