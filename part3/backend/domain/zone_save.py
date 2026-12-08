"""What PUT /cameras/{camera_id}/zones and .../lines change.

The request is the camera's full list of zones, or lines, after an edit.
Comparing it with the ones that are active now gives the changes to
store, the same way for both:

- one without an id (zone_id or line_id) is new
- a saved one with a new shape (polygon, or points) is redrawn: it
  keeps its id and gets a new version, so events and baselines that
  refer to the old version keep it. A line whose start and end swap is
  redrawn, since its direction flips.
- a saved one with a new name is renamed; the name is not part of the
  version, so a rename alone does not start a new one
- a saved line whose tailgating setting changed gets the new setting
  (T3-32); like the name, it is not part of the version
- an active one that is not in the list is removed: its version ends,
  and its rows stay for the events and baselines that refer to them
- anything else is unchanged and not touched
"""

from dataclasses import dataclass, field
from typing import List, Optional, Tuple
from uuid import UUID

from domain.models import SavedLine, SavedZone
from domain.zone_input import LineSave, ZoneSave


@dataclass(frozen=True)
class Kind:
    """Zones or lines: what messages call them, and their fields."""

    label: str  # "Zone"
    id_field: str  # "zone_id"
    shape_field: str  # "polygon"
    # A setting of the item itself, kept across versions: lines have
    # tailgating_enabled (T3-32), zones none.
    setting_field: Optional[str] = None

    @property
    def noun(self) -> str:
        return self.label.lower()


ZONE = Kind("Zone", "zone_id", "polygon")
LINE = Kind("Line", "line_id", "points", "tailgating_enabled")


class ZoneSaveError(Exception):
    """A request that cannot be saved; the message says why."""


class DuplicateIdError(ZoneSaveError):
    def __init__(self, kind: Kind, item_id: UUID) -> None:
        super().__init__(
            f"{kind.label} {item_id} is in the list more than once"
        )


class UnknownIdError(ZoneSaveError):
    def __init__(self, kind: Kind, item_id: UUID) -> None:
        super().__init__(
            f"{kind.label} {item_id} is not one of the camera's {kind.noun}s"
        )


class ChannelChangedError(ZoneSaveError):
    def __init__(self, kind: Kind, item_id: UUID) -> None:
        super().__init__(
            f"{kind.label} {item_id} cannot move to another channel; "
            f"remove it and draw a new {kind.noun} instead"
        )


class UnknownCameraError(ZoneSaveError):
    def __init__(self, camera_id: UUID) -> None:
        super().__init__(f"Camera {camera_id} is not in the database")


class UnknownCameraChannelError(ZoneSaveError):
    def __init__(self, camera_id: UUID, channel_ids: List[str]) -> None:
        channels = ", ".join(channel_ids)
        super().__init__(
            f"Camera {camera_id} with channel {channels} is not in the "
            "database"
        )


@dataclass
class SavePlan:
    created: list = field(default_factory=list)
    redrawn: list = field(default_factory=list)
    renamed: List[Tuple[UUID, str]] = field(default_factory=list)
    # Saved items whose setting (Kind.setting_field) changed.
    settings: List[Tuple[UUID, bool]] = field(default_factory=list)
    removed: List[UUID] = field(default_factory=list)

    @property
    def changed(self) -> bool:
        return bool(
            self.created
            or self.redrawn
            or self.renamed
            or self.settings
            or self.removed
        )


def _corners(points) -> List[Tuple[float, float]]:
    return [(point.x, point.y) for point in points]


def plan_save(kind: Kind, active: list, requested: list) -> SavePlan:
    """The changes that turn the active zones or lines into the
    requested ones.

    Raises DuplicateIdError, UnknownIdError or ChannelChangedError for a
    request that cannot be saved.
    """
    by_id = {getattr(item, kind.id_field): item for item in active}
    plan = SavePlan()
    kept = set()
    for item in requested:
        item_id = getattr(item, kind.id_field)
        if item_id is None:
            plan.created.append(item)
            continue
        if item_id in kept:
            raise DuplicateIdError(kind, item_id)
        kept.add(item_id)
        saved = by_id.get(item_id)
        if saved is None:
            raise UnknownIdError(kind, item_id)
        if item.channel_id != saved.channel_id:
            raise ChannelChangedError(kind, item_id)
        if _corners(getattr(item, kind.shape_field)) != _corners(
            getattr(saved, kind.shape_field)
        ):
            plan.redrawn.append(item)
        if item.name != saved.name:
            plan.renamed.append((item_id, item.name))
        if kind.setting_field and getattr(item, kind.setting_field) != getattr(
            saved, kind.setting_field
        ):
            plan.settings.append((item_id, getattr(item, kind.setting_field)))
    plan.removed = [
        getattr(item, kind.id_field)
        for item in active
        if getattr(item, kind.id_field) not in kept
    ]
    return plan


def plan_zone_save(
    active: List[SavedZone], requested: List[ZoneSave]
) -> SavePlan:
    """The changes that turn the active zones into the requested."""
    return plan_save(ZONE, active, requested)


def plan_line_save(
    active: List[SavedLine], requested: List[LineSave]
) -> SavePlan:
    """The changes that turn the active lines into the requested."""
    return plan_save(LINE, active, requested)
