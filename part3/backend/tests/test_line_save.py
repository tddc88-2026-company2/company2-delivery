"""Tests for PUT /cameras/{camera_id}/lines: checks, plan, endpoint."""

from typing import List
from unittest.mock import AsyncMock, Mock
from uuid import UUID

import asyncpg
import pytest
from fastapi.testclient import TestClient
from pydantic import TypeAdapter, ValidationError

import main
from domain.models import ImagePoint, SavedLine
from domain.zone_input import LineSave, ZoneSave
from domain.zone_save import (
    LINE,
    ChannelChangedError,
    DuplicateIdError,
    UnknownCameraChannelError,
    UnknownCameraError,
    UnknownIdError,
    plan_line_save,
)
from repositories.postgres_repo import PostgresRepo

CAMERA_ID = UUID("00000000-0000-0000-0000-0000000000c1")
GATE_ID = UUID("00000000-0000-0000-0000-00000000b001")
EXIT_ID = UUID("00000000-0000-0000-0000-00000000b002")
ACROSS = [{"x": 0.1, "y": 0.5}, {"x": 0.9, "y": 0.5}]
DOWN = [{"x": 0.5, "y": 0.1}, {"x": 0.5, "y": 0.9}]


def line(**overrides):
    body = {"name": "Gate", "channel_id": "1", "points": ACROSS}
    body.update(overrides)
    return body


def saved(line_id, name, points, channel_id="1"):
    return SavedLine(
        line_id=line_id,
        name=name,
        channel_id=channel_id,
        points=[ImagePoint(**point) for point in points],
    )


def error_message(body):
    with pytest.raises(ValidationError) as raised:
        LineSave.model_validate(body)
    return " ".join(error["msg"] for error in raised.value.errors())


# --------------------------------------------------------------------
# LineSave: the checks the drawing tool makes, again on save
# --------------------------------------------------------------------


def test_u3_27_04_valid_line_is_accepted_and_its_name_trimmed():
    new = LineSave.model_validate(line(name="  Gate  "))
    assert (new.line_id, new.name) == (None, "Gate")
    assert [(p.x, p.y) for p in new.points] == [(0.1, 0.5), (0.9, 0.5)]
    kept = LineSave.model_validate(line(line_id=str(GATE_ID), points=DOWN))
    assert kept.line_id == GATE_ID


@pytest.mark.parametrize("name", ["", "   "])
def test_u3_27_04_line_without_a_name_is_rejected(name):
    assert "Give the line a name" in error_message(line(name=name))


def test_u3_27_04_line_name_longer_than_60_is_rejected():
    message = error_message(line(name="x" * 61))
    assert "A line name can be at most 60 characters, got 61" in message


@pytest.mark.parametrize(
    "points, problem",
    [
        (
            ACROSS[:1],
            "A line needs exactly 2 points, a start and an end, got 1",
        ),
        (
            ACROSS + [{"x": 0.5, "y": 0.9}],
            "A line needs exactly 2 points, a start and an end, got 3",
        ),
        ([ACROSS[0], ACROSS[0]], "A line's start and end must be different"),
        (
            [{"x": 0.1, "y": 0.1}, {"x": 0.1005, "y": 0.1}],
            "The start and end are too close together; keep them at least "
            "0.001 apart",
        ),
    ],
    ids=["one-point", "three-points", "same-point", "too-short"],
)
def test_u3_27_05_the_message_names_the_line_and_what_to_correct(
    points, problem
):
    assert f'Line "Gate": {problem}' in error_message(line(points=points))


def test_u3_27_04_coordinates_outside_0_to_1_are_rejected():
    out = [ACROSS[0], {"x": 1.5, "y": 0.5}]
    assert "less than or equal to 1" in error_message(line(points=out))
    below = [{"x": -0.1, "y": 0.5}, ACROSS[1]]
    assert "greater than or equal to 0" in error_message(line(points=below))
    assert "channel_id must not be empty" in error_message(
        line(channel_id=" ")
    )


def test_u3_27_04_points_on_the_image_edges_are_allowed():
    corners = [{"x": 0, "y": 0}, {"x": 1, "y": 1}]
    assert len(LineSave.model_validate(line(points=corners)).points) == 2


def test_lines_may_cross_each_other_and_zones():
    lines = TypeAdapter(List[LineSave]).validate_python(
        [line(name="Gate", points=ACROSS), line(name="Exit", points=DOWN)]
    )
    assert [line.name for line in lines] == ["Gate", "Exit"]
    # A zone around the crossing is checked on its own.
    ZoneSave.model_validate(
        {
            "name": "Dock",
            "channel_id": "1",
            "polygon": [
                {"x": 0.4, "y": 0.4},
                {"x": 0.6, "y": 0.4},
                {"x": 0.6, "y": 0.6},
            ],
        }
    )


# --------------------------------------------------------------------
# plan_line_save: what a save changes
# --------------------------------------------------------------------


def request(*lines):
    return TypeAdapter(List[LineSave]).validate_python(list(lines))


def test_u3_27_06_a_line_without_id_is_created_and_others_are_untouched():
    active = [saved(GATE_ID, "Gate", ACROSS)]
    plan = plan_line_save(
        active,
        request(line(line_id=str(GATE_ID)), line(name="Exit", points=DOWN)),
    )
    assert [line.name for line in plan.created] == ["Exit"]
    assert (plan.redrawn, plan.renamed, plan.removed) == ([], [], [])
    assert plan.changed


def test_u3_27_06_saving_the_same_lines_changes_nothing():
    active = [saved(GATE_ID, "Gate", ACROSS)]
    plan = plan_line_save(active, request(line(line_id=str(GATE_ID))))
    assert not plan.changed


def test_moved_points_give_a_new_version():
    active = [saved(GATE_ID, "Gate", ACROSS)]
    plan = plan_line_save(
        active, request(line(line_id=str(GATE_ID), points=DOWN))
    )
    assert [line.line_id for line in plan.redrawn] == [GATE_ID]
    assert plan.renamed == []


def test_swapping_start_and_end_gives_a_new_version():
    # The direction flips, so side A and side B swap.
    active = [saved(GATE_ID, "Gate", ACROSS)]
    plan = plan_line_save(
        active, request(line(line_id=str(GATE_ID), points=ACROSS[::-1]))
    )
    assert [line.line_id for line in plan.redrawn] == [GATE_ID]


def test_a_new_name_alone_renames_without_a_new_version():
    active = [saved(GATE_ID, "Gate", ACROSS)]
    plan = plan_line_save(
        active, request(line(line_id=str(GATE_ID), name="Main gate"))
    )
    assert plan.renamed == [(GATE_ID, "Main gate")]
    assert plan.redrawn == []


def test_an_active_line_missing_from_the_list_is_removed():
    active = [saved(GATE_ID, "Gate", ACROSS), saved(EXIT_ID, "Exit", DOWN)]
    plan = plan_line_save(active, request(line(line_id=str(GATE_ID))))
    assert plan.removed == [EXIT_ID]
    assert plan_line_save(active, []).removed == [GATE_ID, EXIT_ID]


def test_a_line_twice_in_the_list_is_refused():
    active = [saved(GATE_ID, "Gate", ACROSS)]
    with pytest.raises(DuplicateIdError, match="Line .* more than once"):
        plan_line_save(
            active,
            request(line(line_id=str(GATE_ID)), line(line_id=str(GATE_ID))),
        )


def test_an_unknown_line_id_is_refused():
    with pytest.raises(UnknownIdError, match="not one of the camera's lines"):
        plan_line_save([], request(line(line_id=str(GATE_ID))))


def test_moving_a_line_to_another_channel_is_refused():
    active = [saved(GATE_ID, "Gate", ACROSS)]
    with pytest.raises(ChannelChangedError, match="draw a new line instead"):
        plan_line_save(
            active, request(line(line_id=str(GATE_ID), channel_id="2"))
        )


# --------------------------------------------------------------------
# The endpoint
# --------------------------------------------------------------------


@pytest.fixture
def api(monkeypatch):
    repo = AsyncMock()
    repo.save_camera_lines.return_value = (
        [saved(GATE_ID, "Gate", ACROSS)],
        True,
    )
    pusher = Mock()
    monkeypatch.setattr(main, "pg_repo", repo)
    monkeypatch.setattr(main, "zone_config_pusher", pusher)
    return TestClient(main.app), repo, pusher


def url(camera_id=CAMERA_ID):
    return f"/cameras/{camera_id}/lines"


def test_u3_27_06_saves_lines_returns_them_and_tells_part_1_once(api):
    client, repo, pusher = api

    response = client.put(url(), json=[line()])

    assert response.status_code == 200
    assert response.json() == [
        {
            "line_id": str(GATE_ID),
            "name": "Gate",
            "channel_id": "1",
            "points": ACROSS,
            "tailgating_enabled": False,
        }
    ]
    [(camera_id, lines)] = [
        call.args for call in repo.save_camera_lines.await_args_list
    ]
    assert camera_id == CAMERA_ID
    assert [(line.line_id, line.name) for line in lines] == [(None, "Gate")]
    pusher.notify_changed.assert_called_once_with()
    repo.save_camera_zones.assert_not_awaited()


def test_part_1_is_not_told_when_no_line_changed(api):
    client, repo, pusher = api
    repo.save_camera_lines.return_value = ([], False)

    assert client.put(url(), json=[]).status_code == 200
    pusher.notify_changed.assert_not_called()


def test_u3_27_05_an_invalid_line_is_refused_and_nothing_is_saved(api):
    client, repo, pusher = api

    response = client.put(
        url(), json=[line(), line(name="Exit", points=[DOWN[0], DOWN[0]])]
    )

    assert response.status_code == 422
    [error] = response.json()["detail"]
    assert error["loc"] == ["body", 1, "points"]
    assert 'Line "Exit": ' in error["msg"]
    assert "start and end must be different" in error["msg"]
    repo.save_camera_lines.assert_not_awaited()
    pusher.notify_changed.assert_not_called()


def test_two_lines_with_the_same_name_are_refused(api):
    client, repo, pusher = api

    response = client.put(
        url(), json=[line(), line(name="gate ", points=DOWN)]
    )

    assert response.status_code == 422
    [error] = response.json()["detail"]
    assert 'Two lines have the same name "Gate"' in error["msg"]
    repo.save_camera_lines.assert_not_awaited()
    pusher.notify_changed.assert_not_called()


@pytest.mark.parametrize(
    "error, status",
    [
        (DuplicateIdError(LINE, GATE_ID), 422),
        (ChannelChangedError(LINE, GATE_ID), 422),
        (UnknownIdError(LINE, GATE_ID), 404),
        (UnknownCameraError(CAMERA_ID), 404),
        (UnknownCameraChannelError(CAMERA_ID, ["1"]), 404),
    ],
)
def test_a_line_request_that_cannot_be_saved_gets_a_clear_answer(
    api, error, status
):
    client, repo, pusher = api
    repo.save_camera_lines.side_effect = error

    response = client.put(url(), json=[line()])

    assert response.status_code == status
    assert response.json() == {"detail": str(error)}
    pusher.notify_changed.assert_not_called()


def test_line_database_error_gives_503(api):
    client, repo, pusher = api
    repo.save_camera_lines.side_effect = RuntimeError("connection lost")

    response = client.put(url(), json=[line()])

    assert response.status_code == 503
    assert response.json() == {"detail": "Could not save lines"}
    pusher.notify_changed.assert_not_called()


def test_line_save_503_without_postgres(monkeypatch):
    monkeypatch.setattr(main, "pg_repo", None)
    assert TestClient(main.app).put(url(), json=[]).status_code == 503


def test_line_save_camera_id_must_be_a_uuid(api):
    client, repo, _ = api
    assert client.put(url("camera1"), json=[]).status_code == 422
    repo.save_camera_lines.assert_not_awaited()


# --------------------------------------------------------------------
# PostgresRepo.save_camera_lines without a database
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
async def test_unknown_camera_or_channel_of_a_line_is_reported_as_such():
    connection = NoChannelConnection()
    repo = PostgresRepo(Pool(connection))

    with pytest.raises(UnknownCameraChannelError, match="channel 7"):
        await repo.save_camera_lines(CAMERA_ID, request(line(channel_id="7")))
    # Lines lock and write the line tables, never the zone tables.
    assert "'lines:'" in connection.statements[0]
    assert not any("zone" in query for query in connection.statements)


@pytest.mark.anyio
async def test_an_empty_list_for_an_unknown_camera_is_refused():
    connection = NoCameraConnection()
    repo = PostgresRepo(Pool(connection))

    with pytest.raises(UnknownCameraError):
        await repo.save_camera_lines(CAMERA_ID, [])
    # Only the lock ran; nothing was written.
    assert len(connection.statements) == 1


@pytest.fixture
def anyio_backend():
    return "asyncio"
