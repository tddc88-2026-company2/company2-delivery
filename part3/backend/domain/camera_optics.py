"""Camera zoom and focus set from the dashboard (story T1-21, AD-18).

Part 3 stores the zoom and focus the operator sets (camera_optics),
sends the desired optics of every camera to Part 1, and shows the
camera's actual optics as ingestion reports them through Part 1. A
confirmed zoom is recorded as a change of the camera's view
(camera_view_changes) once the camera reports that it zoomed.
Part 3 never connects to a camera.
"""

import math
from dataclasses import dataclass, field
from datetime import datetime
from typing import List, Literal, Optional
from uuid import UUID

from pydantic import BaseModel, Field, field_validator

FocusRequestKind = Literal["autofocus", "reset"]

# A zoom this close to the camera's is the same zoom; ingestion does not
# move the lens for it either (ZOOM_TOLERANCE in
# ingestion/camera_optics.py).
ZOOM_TOLERANCE = 0.01


@dataclass(frozen=True)
class DesiredOptics:
    """The zoom and focus last set from the dashboard for one camera."""

    camera_id: UUID
    magnification: Optional[float]
    focus_position: Optional[float]
    focus_request_id: int
    focus_request: Optional[str]
    updated_at: datetime

    @property
    def version(self) -> int:
        """Unix milliseconds of this camera's latest change."""
        return int(self.updated_at.timestamp() * 1000)


@dataclass(frozen=True)
class ActualOptics:
    """A camera's zoom and focus as ingestion reports them; not
    stored."""

    camera_id: UUID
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


def is_pending(
    desired: Optional[DesiredOptics], actual: Optional[ActualOptics]
) -> bool:
    """Whether the camera has not yet done the latest change set from
    the dashboard."""
    if desired is None or actual is None or not actual.available:
        return False
    return (
        actual.applied_version < desired.version
        or actual.done_focus_request_id < desired.focus_request_id
    )


def _same_zoom(a: float, b: float) -> bool:
    # The small margin keeps 1.29 against 1.28 within the tolerance
    # despite floating point.
    return abs(a - b) <= ZOOM_TOLERANCE + 1e-9


def view_change(
    desired: Optional[DesiredOptics],
    recorded: Optional[float],
    before: Optional[float],
    actual: Optional[ActualOptics],
) -> Optional[float]:
    """The camera's zoom to record as a new view of the camera, or None.

    A zoom set from the dashboard starts a new view (U1-21-08, U1-21-09)
    only once the camera has carried it out: the camera has
    handled the change, is not zooming, and its zoom differs from the
    view last recorded (recorded), or, with none recorded, from the zoom
    the change replaced (before). A zoom the camera failed is not
    recorded, and stays open: if ingestion sends it again after the
    camera comes back (U1-21-06) and the camera zooms, it is recorded
    then. With neither recorded nor before known (Part 3 restarted), a
    zoom is recorded once the camera reached it.
    """
    if desired is None or desired.magnification is None:
        return None
    if (
        actual is None
        or not actual.available
        or actual.zoom_moving
        or actual.magnification is None
        or actual.applied_version < desired.version
    ):
        return None
    if recorded is not None and _same_zoom(recorded, desired.magnification):
        return None
    reference = recorded if recorded is not None else before
    if reference is None:
        moved = _same_zoom(actual.magnification, desired.magnification)
    else:
        moved = not _same_zoom(actual.magnification, reference)
    return actual.magnification if moved else None


def zoom_unchanged(
    magnification: float,
    desired: Optional[DesiredOptics],
    actual: Optional[ActualOptics],
) -> bool:
    """Whether a zoom to magnification would change nothing: it equals
    the camera's zoom and the zoom last set from the dashboard, as far
    as they are known. Such a zoom is not a new view (U1-21-07)."""
    known = [
        value
        for value in (
            actual.magnification if actual is not None else None,
            desired.magnification if desired is not None else None,
        )
        if value is not None
    ]
    return bool(known) and all(_same_zoom(magnification, v) for v in known)


class ZoomIn(BaseModel):
    """A new zoom. A zoom starts a new view of the camera (option B),
    so it is changed only when the operator has confirmed that zones,
    lines and baselines are affected (U1-21-07)."""

    magnification: float = Field(ge=1.0, le=100.0)
    confirmed: bool = False

    @field_validator("magnification")
    @classmethod
    def _finite(cls, value: float) -> float:
        if not math.isfinite(value):
            raise ValueError("magnification must be a number")
        return value


class FocusIn(BaseModel):
    """A manual focus position, 0 (near) to 1 (far)."""

    position: float = Field(ge=0.0, le=1.0)


class ZoneToCheck(BaseModel):
    """A zone that needs a check after the latest zoom."""

    zone_id: UUID
    name: str


class LineToCheck(BaseModel):
    """A line that needs a check after the latest zoom."""

    line_id: UUID
    name: str


@dataclass(frozen=True)
class ViewChange:
    """The camera's latest zoom change and the zones and lines that
    still need a check after it; empty when there was no zoom."""

    changed_at: Optional[datetime] = None
    zones: List[ZoneToCheck] = field(default_factory=list)
    lines: List[LineToCheck] = field(default_factory=list)


class CameraOpticsOut(BaseModel):
    """What the Zoom and focus controls show for one camera.

    enabled is False when zoom and focus are turned off in Part 3, and
    connected False while Part 3 has no stream from Part 1; the
    camera's values are then unknown. available is False while the
    camera's optics cannot be read. pending is True until the camera
    has done the latest change set from the dashboard.
    """

    camera_id: UUID
    enabled: bool
    connected: bool
    available: bool = False
    zoom_supported: bool = False
    magnification: Optional[float] = None
    max_magnification: Optional[float] = None
    # 0 (near) to 1 (far).
    focus_position: Optional[float] = None
    zoom_moving: bool = False
    focus_moving: bool = False
    pending: bool = False
    error: str = ""
    # What was last set from the dashboard; None when it was not set.
    desired_magnification: Optional[float] = None
    desired_focus_position: Optional[float] = None
    # The latest zoom change, and the zones and lines that still need a
    # check after it, each until it is confirmed or redrawn.
    # zones_need_check is True while any of them does.
    view_changed_at: Optional[datetime] = None
    zones_need_check: bool = False
    zones_to_check: List[ZoneToCheck] = Field(default_factory=list)
    lines_to_check: List[LineToCheck] = Field(default_factory=list)
