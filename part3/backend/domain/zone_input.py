"""Validation of zones and lines when they are saved.

Request bodies that save a zone or line use these types, so an invalid
one is rejected with HTTP 422 and a clear message before it is stored,
and never reaches Part 1. Part 1 runs the same checks
(internal/zoneconfig in part1) only as a safety net, and rejects the
whole ZoneConfig if one zone or line is invalid.

Invalid means:
- a zone with fewer than 3 points (the first point is not repeated at
  the end)
- a line without both a start and an end, or whose start and end are
  the same point
- a coordinate outside 0 to 1, or NaN or infinite
- an empty camera_id or channel_id

The checks are reusable field types, so a body that gets the camera
from the path, such as PUT /cameras/{camera_id}/zones, uses them
without camera_id. ZoneSave is that body's zone, and also checks what
the drawing tool checks: a name, at most 24 corners, corners that are
apart, edges that do not cross or touch, and a visible area. Zones may
overlap each other. LineSave is a line in
PUT /cameras/{camera_id}/lines, with a name and a start and end that
are apart. Lines may cross each other and zones.

ZoneSaveList and LineSaveList are those bodies: a camera's zones have
different names, and so do its lines, compared trimmed and ignoring
case, so they can be told apart wherever they are listed. A
zone and a line may share a name.
"""

import math
from typing import Annotated, List, Optional
from uuid import UUID

from pydantic import (
    AfterValidator,
    BaseModel,
    ConfigDict,
    Field,
    ValidationInfo,
    field_validator,
)


class DrawnPoint(BaseModel):
    """A drawn point in normalised image coordinates.

    (0, 0) is the top-left corner of the image and (1, 1) the
    bottom-right one, as in Point in proto/part1-part3.
    """

    model_config = ConfigDict(frozen=True)

    x: float = Field(ge=0, le=1, allow_inf_nan=False)
    y: float = Field(ge=0, le=1, allow_inf_nan=False)


def _require_channel_id(value: str) -> str:
    if not value.strip():
        raise ValueError("channel_id must not be empty")
    return value


def _require_polygon(polygon: List[DrawnPoint]) -> List[DrawnPoint]:
    if len(polygon) >= 2 and polygon[0] == polygon[-1]:
        raise ValueError(
            "The first point of a zone must not be repeated at the end; "
            "the polygon is closed automatically"
        )
    if len(polygon) < 3:
        raise ValueError(f"A zone needs at least 3 points, got {len(polygon)}")
    return polygon


def _require_start_and_end(points: List[DrawnPoint]) -> List[DrawnPoint]:
    if len(points) != 2:
        raise ValueError(
            "A line needs exactly 2 points, a start and an end, "
            f"got {len(points)}"
        )
    if points[0] == points[1]:
        raise ValueError("A line's start and end must be different")
    return points


# A camera channel ID that is not empty or only spaces.
ChannelId = Annotated[str, AfterValidator(_require_channel_id)]

# A zone's corners in order, at least 3, without repeating the first at
# the end.
Polygon = Annotated[List[DrawnPoint], AfterValidator(_require_polygon)]

# A line as [start, end], two different points. The direction is from
# start to end: side A is to the left of it as seen in the image and
# side B to the right.
LinePoints = Annotated[
    List[DrawnPoint], AfterValidator(_require_start_and_end)
]


class ZoneShape(BaseModel):
    """A zone as it is saved: a polygon on one camera channel."""

    camera_id: UUID
    channel_id: ChannelId
    polygon: Polygon


class LineShape(BaseModel):
    """A line as it is saved: start and end on one camera channel."""

    camera_id: UUID
    channel_id: ChannelId
    points: LinePoints


# What the drawing tool allows; Part 3 checks it again on save.
MAX_ZONE_CORNERS = 24
MIN_CORNER_DISTANCE = 0.001
MIN_ZONE_AREA = 0.0001
MAX_ZONE_NAME_LENGTH = 60
MIN_LINE_LENGTH = 0.001
MAX_LINE_NAME_LENGTH = 60

# How close to zero a cross product may be and still count as zero, to
# allow for rounding.
_TOLERANCE = 1e-12


def _cross(a: DrawnPoint, b: DrawnPoint, point: DrawnPoint) -> float:
    """The cross product of a → b and a → point; 0 when in line."""
    return (b.x - a.x) * (point.y - a.y) - (b.y - a.y) * (point.x - a.x)


def _on_segment(a: DrawnPoint, b: DrawnPoint, point: DrawnPoint) -> bool:
    return (
        abs(_cross(a, b, point)) <= _TOLERANCE
        and min(a.x, b.x) - _TOLERANCE <= point.x <= max(a.x, b.x) + _TOLERANCE
        and min(a.y, b.y) - _TOLERANCE <= point.y <= max(a.y, b.y) + _TOLERANCE
    )


def _segments_meet(
    a: DrawnPoint, b: DrawnPoint, c: DrawnPoint, d: DrawnPoint
) -> bool:
    """Whether the segments a–b and c–d cross or touch."""
    ab_c, ab_d = _cross(a, b, c), _cross(a, b, d)
    cd_a, cd_b = _cross(c, d, a), _cross(c, d, b)
    if min(ab_c, ab_d) < -_TOLERANCE < _TOLERANCE < max(ab_c, ab_d) and min(
        cd_a, cd_b
    ) < -_TOLERANCE < _TOLERANCE < max(cd_a, cd_b):
        return True
    return (
        _on_segment(a, b, c)
        or _on_segment(a, b, d)
        or _on_segment(c, d, a)
        or _on_segment(c, d, b)
    )


def _drawing_problem(polygon: List[DrawnPoint]) -> Optional[str]:
    """What is wrong with how a valid polygon is drawn, if anything."""
    n = len(polygon)
    if n > MAX_ZONE_CORNERS:
        return f"A zone can have at most {MAX_ZONE_CORNERS} corners, got {n}"
    for i in range(n):
        for j in range(i + 1, n):
            a, b = polygon[i], polygon[j]
            if math.hypot(a.x - b.x, a.y - b.y) < MIN_CORNER_DISTANCE:
                return (
                    f"Corners {i + 1} and {j + 1} are too close together; "
                    f"keep them at least {MIN_CORNER_DISTANCE} apart"
                )
    edges = [(polygon[i], polygon[(i + 1) % n]) for i in range(n)]
    for i in range(n):
        # An edge that turns straight back along the previous one.
        before, corner, after = (
            polygon[i - 1],
            polygon[i],
            polygon[(i + 1) % n],
        )
        backwards = (before.x - corner.x) * (after.x - corner.x) + (
            before.y - corner.y
        ) * (after.y - corner.y)
        if abs(_cross(before, corner, after)) <= _TOLERANCE and backwards > 0:
            return (
                f"The zone's edges turn back on themselves at corner {i + 1}"
            )
        for j in range(i + 2, n):
            if i == 0 and j == n - 1:
                continue  # The first and last edges share corner 1.
            if _segments_meet(*edges[i], *edges[j]):
                return "The zone's edges must not cross or touch each other"
    area = (
        abs(
            sum(
                p.x * q.y - q.x * p.y
                for p, q in zip(polygon, polygon[1:] + polygon[:1])
            )
        )
        / 2
    )
    if area < MIN_ZONE_AREA:
        return (
            f"The zone is too small to see; its area must be at least "
            f"{MIN_ZONE_AREA} of the image"
        )
    return None


def _require_drawable(
    polygon: List[DrawnPoint], info: ValidationInfo
) -> List[DrawnPoint]:
    problem = _drawing_problem(polygon)
    if problem is None:
        return polygon
    name = info.data.get("name")
    raise ValueError(f'Zone "{name}": {problem}' if name else problem)


class ZoneSave(BaseModel):
    """One zone in PUT /cameras/{camera_id}/zones.

    A zone without zone_id is new. A zone with zone_id is one of the
    camera's saved zones, as GET /cameras/{camera_id}/zones returns it.
    """

    zone_id: Optional[UUID] = None
    name: str
    channel_id: ChannelId
    polygon: Annotated[Polygon, AfterValidator(_require_drawable)]

    @field_validator("name")
    @classmethod
    def require_name(cls, value: str) -> str:
        value = value.strip()
        if not value:
            raise ValueError("Give the zone a name")
        if len(value) > MAX_ZONE_NAME_LENGTH:
            raise ValueError(
                f"A zone name can be at most {MAX_ZONE_NAME_LENGTH} "
                f"characters, got {len(value)}"
            )
        return value


def _line_problem(points: List[DrawnPoint]) -> Optional[str]:
    """What is wrong with a line's [start, end], if anything."""
    try:
        start, end = _require_start_and_end(points)
    except ValueError as error:
        return str(error)
    if math.hypot(start.x - end.x, start.y - end.y) < MIN_LINE_LENGTH:
        return (
            "The start and end are too close together; keep them at "
            f"least {MIN_LINE_LENGTH} apart"
        )
    return None


def _require_drawable_line(
    points: List[DrawnPoint], info: ValidationInfo
) -> List[DrawnPoint]:
    problem = _line_problem(points)
    if problem is None:
        return points
    name = info.data.get("name")
    raise ValueError(f'Line "{name}": {problem}' if name else problem)


class LineSave(BaseModel):
    """One line in PUT /cameras/{camera_id}/lines.

    A line without line_id is new. A line with line_id is one of the
    camera's saved lines, as GET /cameras/{camera_id}/lines returns it.
    points is [start, end]; the direction is from start to end.
    """

    line_id: Optional[UUID] = None
    name: str
    channel_id: ChannelId
    # The checks of LinePoints and the length, with the line's name.
    points: Annotated[List[DrawnPoint], AfterValidator(_require_drawable_line)]
    # Whether Part 2 detects tailgating on the line (T3-32). The list
    # replaces the camera's lines, so a line sent without it is off.
    tailgating_enabled: bool = False

    @field_validator("name")
    @classmethod
    def require_name(cls, value: str) -> str:
        value = value.strip()
        if not value:
            raise ValueError("Give the line a name")
        if len(value) > MAX_LINE_NAME_LENGTH:
            raise ValueError(
                f"A line name can be at most {MAX_LINE_NAME_LENGTH} "
                f"characters, got {len(value)}"
            )
        return value


def _require_unique_names(noun: str):
    """A check that no two zones, or lines, have the same name.

    The names are already trimmed; case is ignored, so "Dock" and
    "dock" count as the same name.
    """

    def check(items: list) -> list:
        seen = {}
        for item in items:
            key = item.name.lower()
            if key in seen:
                raise ValueError(
                    f'Two {noun}s have the same name "{seen[key]}"; give '
                    f"each {noun} on the camera a different name"
                )
            seen[key] = item.name
        return items

    return check


# The camera's full list of zones in PUT /cameras/{camera_id}/zones.
ZoneSaveList = Annotated[
    List[ZoneSave], AfterValidator(_require_unique_names("zone"))
]

# The camera's full list of lines in PUT /cameras/{camera_id}/lines.
LineSaveList = Annotated[
    List[LineSave], AfterValidator(_require_unique_names("line"))
]
