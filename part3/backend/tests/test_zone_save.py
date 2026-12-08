"""Tests for PUT /cameras/{camera_id}/zones: checks, plan, endpoint."""

from typing import List
from unittest.mock import AsyncMock, Mock
from uuid import UUID

import asyncpg
import pytest
from fastapi.testclient import TestClient
from pydantic import TypeAdapter, ValidationError

import main
from domain.models import ImagePoint, SavedZone
from domain.zone_input import ZoneSave
from domain.zone_save import (
    ZONE,
    ChannelChangedError,
    DuplicateIdError,
    UnknownCameraChannelError,
    UnknownCameraError,
    UnknownIdError,
    plan_zone_save,
)
from repositories.postgres_repo import PostgresRepo

CAMERA_ID = UUID("00000000-0000-0000-0000-0000000000c1")
DOCK_ID = UUID("00000000-0000-0000-0000-00000000a001")
GATE_ID = UUID("00000000-0000-0000-0000-00000000a002")
TRIANGLE = [{"x": 0.1, "y": 0.1}, {"x": 0.9, "y": 0.1}, {"x": 0.5, "y": 0.9}]
SQUARE = [
    {"x": 0.2, "y": 0.2},
    {"x": 0.6, "y": 0.2},
    {"x": 0.6, "y": 0.6},
    {"x": 0.2, "y": 0.6},
]


def zone(**overrides):
    body = {"name": "Dock", "channel_id": "1", "polygon": TRIANGLE}
    body.update(overrides)
    return body


def saved(zone_id, name, polygon, channel_id="1"):
    return SavedZone(
        zone_id=zone_id,
        name=name,
        channel_id=channel_id,
        polygon=[ImagePoint(**point) for point in polygon],
    )


def error_message(body):
    with pytest.raises(ValidationError) as raised:
        ZoneSave.model_validate(body)
    return " ".join(error["msg"] for error in raised.value.errors())


# --------------------------------------------------------------------
# ZoneSave: the checks the drawing tool makes, again on save
# --------------------------------------------------------------------


def test_u3_14_04_valid_zone_is_accepted_and_its_name_trimmed():
    new = ZoneSave.model_validate(zone(name="  Dock  "))
    assert (new.zone_id, new.name, len(new.polygon)) == (None, "Dock", 3)
    kept = ZoneSave.model_validate(zone(zone_id=str(DOCK_ID), polygon=SQUARE))
    assert kept.zone_id == DOCK_ID


@pytest.mark.parametrize("name", ["", "   "])
def test_u3_14_04_zone_without_a_name_is_rejected(name):
    assert "Give the zone a name" in error_message(zone(name=name))


def test_u3_14_04_zone_name_longer_than_60_is_rejected():
    message = error_message(zone(name="x" * 61))
    assert "at most 60 characters, got 61" in message


def test_u3_14_04_zone_with_more_than_24_corners_is_rejected():
    # 25 corners on a circle, so nothing else is wrong with it.
    import math

    circle = [
        {
            "x": 0.5 + 0.4 * math.cos(2 * math.pi * i / 25),
            "y": 0.5 + 0.4 * math.sin(2 * math.pi * i / 25),
        }
        for i in range(25)
    ]
    message = error_message(zone(polygon=circle))
    assert 'Zone "Dock": A zone can have at most 24 corners, got 25' in message


def test_u3_14_04_corners_closer_than_0_001_are_rejected():
    close = [
        {"x": 0.1, "y": 0.1},
        {"x": 0.1005, "y": 0.1},
        {"x": 0.5, "y": 0.9},
    ]
    message = error_message(zone(polygon=close))
    assert "Corners 1 and 2 are too close together" in message


def test_u3_14_04_crossing_edges_are_rejected():
    bowtie = [
        {"x": 0.1, "y": 0.1},
        {"x": 0.9, "y": 0.9},
        {"x": 0.9, "y": 0.1},
        {"x": 0.1, "y": 0.9},
    ]
    message = error_message(zone(polygon=bowtie))
    assert "edges must not cross or touch each other" in message


def test_u3_14_04_a_corner_touching_another_edge_is_rejected():
    # Corner 4 lies on the edge from corner 1 to corner 2.
    touching = [
        {"x": 0.1, "y": 0.1},
        {"x": 0.9, "y": 0.1},
        {"x": 0.9, "y": 0.9},
        {"x": 0.5, "y": 0.1},
        {"x": 0.1, "y": 0.9},
    ]
    message = error_message(zone(polygon=touching))
    assert "edges must not cross or touch each other" in message


def test_u3_14_04_an_edge_turning_straight_back_is_rejected():
    spike = [{"x": 0.1, "y": 0.1}, {"x": 0.9, "y": 0.1}, {"x": 0.5, "y": 0.1}]
    message = error_message(zone(polygon=spike))
    assert "turn back on themselves at corner" in message


def test_u3_14_04_zone_too_small_to_see_is_rejected():
    flat = [
        {"x": 0.1, "y": 0.1},
        {"x": 0.9, "y": 0.1},
        {"x": 0.5, "y": 0.1001},
    ]
    message = error_message(zone(polygon=flat))
    assert "area must be at least 0.0001" in message


def test_u3_14_04_checks_from_292_still_apply():
    assert "at least 3 points, got 2" in error_message(
        zone(polygon=TRIANGLE[:2])
    )
    assert "channel_id must not be empty" in error_message(
        zone(channel_id=" ")
    )
    out = TRIANGLE[:2] + [{"x": 1.5, "y": 0.5}]
    assert "less than or equal to 1" in error_message(zone(polygon=out))


def test_overlapping_zones_are_allowed():
    zones = TypeAdapter(List[ZoneSave]).validate_python(
        [
            zone(name="Dock", polygon=SQUARE),
            zone(name="Gate", polygon=TRIANGLE),
        ]
    )
    assert [z.name for z in zones] == ["Dock", "Gate"]


# --------------------------------------------------------------------
# plan_zone_save: what a save changes
# --------------------------------------------------------------------


def request(*zones):
    return TypeAdapter(List[ZoneSave]).validate_python(list(zones))


def test_u3_14_06_a_zone_without_id_is_created_and_others_are_untouched():
    active = [saved(DOCK_ID, "Dock", TRIANGLE)]
    plan = plan_zone_save(
        active,
        request(zone(zone_id=str(DOCK_ID)), zone(name="Gate", polygon=SQUARE)),
    )
    assert [z.name for z in plan.created] == ["Gate"]
    assert (plan.redrawn, plan.renamed, plan.removed) == ([], [], [])
    assert plan.changed


def test_saving_the_same_zones_changes_nothing():
    active = [saved(DOCK_ID, "Dock", TRIANGLE)]
    plan = plan_zone_save(active, request(zone(zone_id=str(DOCK_ID))))
    assert not plan.changed


def test_a_new_polygon_gives_a_new_version():
    active = [saved(DOCK_ID, "Dock", TRIANGLE)]
    plan = plan_zone_save(
        active, request(zone(zone_id=str(DOCK_ID), polygon=SQUARE))
    )
    assert [z.zone_id for z in plan.redrawn] == [DOCK_ID]
    assert plan.renamed == []


def test_a_new_name_alone_renames_without_a_new_version():
    active = [saved(DOCK_ID, "Dock", TRIANGLE)]
    plan = plan_zone_save(
        active, request(zone(zone_id=str(DOCK_ID), name="Loading dock"))
    )
    assert plan.renamed == [(DOCK_ID, "Loading dock")]
    assert plan.redrawn == []


def test_an_active_zone_missing_from_the_list_is_removed():
    active = [saved(DOCK_ID, "Dock", TRIANGLE), saved(GATE_ID, "Gate", SQUARE)]
    plan = plan_zone_save(active, request(zone(zone_id=str(DOCK_ID))))
    assert plan.removed == [GATE_ID]
    assert plan_zone_save(active, []).removed == [DOCK_ID, GATE_ID]


def test_a_zone_twice_in_the_list_is_refused():
    active = [saved(DOCK_ID, "Dock", TRIANGLE)]
    with pytest.raises(DuplicateIdError):
        plan_zone_save(
            active,
            request(zone(zone_id=str(DOCK_ID)), zone(zone_id=str(DOCK_ID))),
        )


def test_an_unknown_zone_id_is_refused():
    with pytest.raises(UnknownIdError):
        plan_zone_save([], request(zone(zone_id=str(DOCK_ID))))


def test_moving_a_zone_to_another_channel_is_refused():
    active = [saved(DOCK_ID, "Dock", TRIANGLE)]
    with pytest.raises(ChannelChangedError):
        plan_zone_save(
            active, request(zone(zone_id=str(DOCK_ID), channel_id="2"))
        )


# --------------------------------------------------------------------
# The endpoint
# --------------------------------------------------------------------


@pytest.fixture
def api(monkeypatch):
    repo = AsyncMock()
    repo.save_camera_zones.return_value = (
        [saved(DOCK_ID, "Dock", TRIANGLE)],
        True,
    )
    pusher = Mock()
    monkeypatch.setattr(main, "pg_repo", repo)
    monkeypatch.setattr(main, "zone_config_pusher", pusher)
    return TestClient(main.app), repo, pusher


def url(camera_id=CAMERA_ID):
    return f"/cameras/{camera_id}/zones"


def test_u3_14_06_saves_zones_returns_them_and_tells_part_1(api):
    client, repo, pusher = api

    response = client.put(url(), json=[zone()])

    assert response.status_code == 200
    assert response.json() == [
        {
            "zone_id": str(DOCK_ID),
            "name": "Dock",
            "channel_id": "1",
            "polygon": TRIANGLE,
        }
    ]
    [(camera_id, zones)] = [
        call.args for call in repo.save_camera_zones.await_args_list
    ]
    assert camera_id == CAMERA_ID
    assert [(z.zone_id, z.name) for z in zones] == [(None, "Dock")]
    pusher.notify_changed.assert_called_once_with()


def test_part_1_is_not_told_when_nothing_changed(api):
    client, repo, pusher = api
    repo.save_camera_zones.return_value = ([], False)

    assert client.put(url(), json=[]).status_code == 200
    pusher.notify_changed.assert_not_called()


def test_u3_14_05_an_invalid_zone_is_refused_and_nothing_is_saved(api):
    client, repo, pusher = api

    response = client.put(
        url(), json=[zone(), zone(name="Gate", polygon=TRIANGLE[:2])]
    )

    assert response.status_code == 422
    [error] = response.json()["detail"]
    assert error["loc"] == ["body", 1, "polygon"]
    assert "A zone needs at least 3 points, got 2" in error["msg"]
    repo.save_camera_zones.assert_not_awaited()
    pusher.notify_changed.assert_not_called()


def test_u3_14_05_the_message_names_the_invalid_zone(api):
    client, _, _ = api
    bowtie = [
        {"x": 0.1, "y": 0.1},
        {"x": 0.9, "y": 0.9},
        {"x": 0.9, "y": 0.1},
        {"x": 0.1, "y": 0.9},
    ]

    response = client.put(url(), json=[zone(name="Gate", polygon=bowtie)])

    assert response.status_code == 422
    assert 'Zone "Gate": ' in response.json()["detail"][0]["msg"]


@pytest.mark.parametrize("second", ["Dock", " dock ", "DOCK"])
def test_two_zones_with_the_same_name_are_refused(api, second):
    client, repo, pusher = api

    response = client.put(
        url(), json=[zone(), zone(name=second, polygon=SQUARE)]
    )

    assert response.status_code == 422
    [error] = response.json()["detail"]
    assert error["loc"] == ["body"]
    assert 'Two zones have the same name "Dock"' in error["msg"]
    repo.save_camera_zones.assert_not_awaited()
    pusher.notify_changed.assert_not_called()


def test_saved_zones_with_the_same_name_can_be_renamed_apart(api):
    client, repo, _ = api

    response = client.put(
        url(),
        json=[
            zone(zone_id=str(DOCK_ID)),
            zone(zone_id=str(GATE_ID), name="Dock 2", polygon=SQUARE),
        ],
    )

    assert response.status_code == 200
    repo.save_camera_zones.assert_awaited_once()


@pytest.mark.parametrize(
    "error, status",
    [
        (DuplicateIdError(ZONE, DOCK_ID), 422),
        (ChannelChangedError(ZONE, DOCK_ID), 422),
        (UnknownIdError(ZONE, DOCK_ID), 404),
        (UnknownCameraError(CAMERA_ID), 404),
        (UnknownCameraChannelError(CAMERA_ID, ["1"]), 404),
    ],
)
def test_a_request_that_cannot_be_saved_gets_a_clear_answer(
    api, error, status
):
    client, repo, pusher = api
    repo.save_camera_zones.side_effect = error

    response = client.put(url(), json=[zone()])

    assert response.status_code == status
    assert response.json() == {"detail": str(error)}
    pusher.notify_changed.assert_not_called()


def test_database_error_gives_503(api):
    client, repo, pusher = api
    repo.save_camera_zones.side_effect = RuntimeError("connection lost")

    response = client.put(url(), json=[zone()])

    assert response.status_code == 503
    assert response.json() == {"detail": "Could not save zones"}
    pusher.notify_changed.assert_not_called()


def test_503_without_postgres(monkeypatch):
    monkeypatch.setattr(main, "pg_repo", None)
    assert TestClient(main.app).put(url(), json=[]).status_code == 503


def test_camera_id_must_be_a_uuid(api):
    client, repo, _ = api
    assert client.put(url("camera1"), json=[]).status_code == 422
    repo.save_camera_zones.assert_not_awaited()


# --------------------------------------------------------------------
# PostgresRepo.save_camera_zones without a database
# --------------------------------------------------------------------


class _Context:
    async def __aenter__(self):
        return None

    async def __aexit__(self, *exc):
        return False


class NoChannelConnection:
    """A connection whose camera has no channels in camera_channels."""

    camera_exists = True

    def __init__(self):
        self.statements = []

    def transaction(self):
        return _Context()

    async def execute(self, query, *args):
        self.statements.append(query)

    async def fetch(self, query, *args):
        return []

    async def fetchval(self, query, *args):
        if "FROM cameras" in query:
            return self.camera_exists
        raise asyncpg.ForeignKeyViolationError("violates foreign key")


class NoCameraConnection(NoChannelConnection):
    """A connection without the camera in cameras."""

    camera_exists = False


class Pool:
    def __init__(self, connection):
        self.connection = connection

    def acquire(self):
        connection = self.connection

        class Acquired:
            async def __aenter__(self):
                return connection

            async def __aexit__(self, *exc):
                return False

        return Acquired()


@pytest.mark.anyio
async def test_unknown_camera_or_channel_is_reported_as_such():
    repo = PostgresRepo(Pool(NoChannelConnection()))

    with pytest.raises(UnknownCameraChannelError, match="channel 7"):
        await repo.save_camera_zones(CAMERA_ID, request(zone(channel_id="7")))


@pytest.mark.anyio
async def test_an_empty_list_for_an_unknown_camera_is_refused():
    connection = NoCameraConnection()
    repo = PostgresRepo(Pool(connection))

    with pytest.raises(UnknownCameraError):
        await repo.save_camera_zones(CAMERA_ID, [])
    # Only the lock ran; nothing was written.
    assert len(connection.statements) == 1


@pytest.fixture
def anyio_backend():
    return "asyncio"
