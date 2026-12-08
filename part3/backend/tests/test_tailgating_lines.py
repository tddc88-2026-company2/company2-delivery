"""Tests for choosing the lines that detect tailgating (T3-32): the
setting in GET and PUT /cameras/{camera_id}/lines, chosen when a line
is drawn or edited."""

import json
from typing import List
from unittest.mock import AsyncMock, Mock
from uuid import UUID, uuid4

import pytest
from fastapi.testclient import TestClient
from pydantic import TypeAdapter

import main
from domain.models import ImagePoint, SavedLine, SavedZone
from domain.zone_input import LineSave, ZoneSave
from domain.zone_save import plan_line_save, plan_zone_save
from repositories.postgres_repo import PostgresRepo

CAMERA_ID = UUID("00000000-0000-0000-0000-0000000000c1")
GATE_ID = UUID("00000000-0000-0000-0000-00000000b001")
ACROSS = [{"x": 0.1, "y": 0.5}, {"x": 0.9, "y": 0.5}]


def line(**overrides):
    body = {"name": "Gate", "channel_id": "1", "points": ACROSS}
    body.update(overrides)
    return body


def request(*lines) -> List[LineSave]:
    return TypeAdapter(List[LineSave]).validate_python(list(lines))


def saved(tailgating_enabled=False, name="Gate"):
    return SavedLine(
        line_id=GATE_ID,
        name=name,
        channel_id="1",
        points=[ImagePoint(**point) for point in ACROSS],
        tailgating_enabled=tailgating_enabled,
    )


# --------------------------------------------------------------------
# The save plan
# --------------------------------------------------------------------


def test_u3_32_03_a_line_is_saved_with_tailgating_off_unless_turned_on():
    assert LineSave.model_validate(line()).tailgating_enabled is False
    plan = plan_line_save([], request(line(tailgating_enabled=True)))
    assert [item.tailgating_enabled for item in plan.created] == [True]


def test_u3_32_02_turning_tailgating_on_for_a_saved_line_changes_only_it():
    plan = plan_line_save(
        [saved()], request(line(line_id=str(GATE_ID), tailgating_enabled=True))
    )
    assert plan.settings == [(GATE_ID, True)]
    assert (plan.created, plan.redrawn, plan.renamed, plan.removed) == (
        [],
        [],
        [],
        [],
    )
    assert plan.changed


def test_u3_32_02_turning_tailgating_off_is_a_change_and_keeping_it_is_not():
    on = [saved(tailgating_enabled=True)]
    off = plan_line_save(on, request(line(line_id=str(GATE_ID))))
    assert off.settings == [(GATE_ID, False)]
    same = plan_line_save(
        on, request(line(line_id=str(GATE_ID), tailgating_enabled=True))
    )
    assert not same.changed


def test_u3_32_04_renaming_or_redrawing_keeps_the_setting_on_the_line():
    # The setting is on the line, not its version: a new name or new
    # points with the same setting change nothing about it.
    plan = plan_line_save(
        [saved(tailgating_enabled=True)],
        request(
            line(
                line_id=str(GATE_ID),
                name="Main gate",
                points=ACROSS[::-1],
                tailgating_enabled=True,
            )
        ),
    )
    assert plan.renamed == [(GATE_ID, "Main gate")]
    assert [item.line_id for item in plan.redrawn] == [GATE_ID]
    assert plan.settings == []


def test_zones_have_no_tailgating_setting():
    zone = {
        "name": "Dock",
        "channel_id": "1",
        "polygon": [
            {"x": 0.1, "y": 0.1},
            {"x": 0.5, "y": 0.1},
            {"x": 0.5, "y": 0.5},
        ],
    }
    active = [
        SavedZone(
            zone_id=GATE_ID,
            name="Dock",
            channel_id="1",
            polygon=[ImagePoint(**point) for point in zone["polygon"]],
        )
    ]
    plan = plan_zone_save(
        active,
        TypeAdapter(List[ZoneSave]).validate_python(
            [{**zone, "zone_id": str(GATE_ID)}]
        ),
    )
    assert plan.settings == [] and not plan.changed


# --------------------------------------------------------------------
# PostgresRepo.save_camera_lines writes the setting
# --------------------------------------------------------------------


class _Context:
    async def __aenter__(self):
        return None

    async def __aexit__(self, *exc):
        return False


class LineConnection:
    """A connection with the camera's active lines; records writes."""

    def __init__(self, rows):
        self.rows = rows
        self.statements = []

    def transaction(self):
        return _Context()

    async def execute(self, query, *args):
        self.statements.append((" ".join(query.split()), args))

    async def fetch(self, query, *args):
        return self.rows

    async def fetchval(self, query, *args):
        if "FROM cameras" in query:
            return True
        return uuid4()  # the new line's ID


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


def row(tailgating_enabled):
    return {
        "line_id": GATE_ID,
        "name": "Gate",
        "channel_id": "1",
        "points": json.dumps(ACROSS),
        "tailgating_enabled": tailgating_enabled,
    }


def settings_written(connection):
    return [
        args
        for query, args in connection.statements
        if query.startswith("UPDATE lines SET tailgating_enabled")
    ]


@pytest.mark.anyio
async def test_u3_32_02_saving_a_changed_setting_writes_it_for_the_line():
    connection = LineConnection([row(False)])
    _, changed = await PostgresRepo(Pool(connection)).save_camera_lines(
        CAMERA_ID, request(line(line_id=str(GATE_ID), tailgating_enabled=True))
    )
    assert changed
    assert settings_written(connection) == [(GATE_ID, True)]
    # Only the setting: no new version, no rename.
    assert not any("line_versions" in q for q, _ in connection.statements[1:])


@pytest.mark.anyio
async def test_u3_32_03_a_new_line_with_tailgating_on_is_stored_on():
    connection = LineConnection([])
    await PostgresRepo(Pool(connection)).save_camera_lines(
        CAMERA_ID,
        request(line(tailgating_enabled=True), line(name="Exit")),
    )
    # Only the line turned on is written; the other keeps the default.
    [(line_id, value)] = settings_written(connection)
    assert isinstance(line_id, UUID) and value is True


# --------------------------------------------------------------------
# The endpoints
# --------------------------------------------------------------------


@pytest.fixture
def api(monkeypatch):
    repo = AsyncMock()
    monkeypatch.setattr(main, "pg_repo", repo)
    monkeypatch.setattr(main, "zone_config_pusher", Mock())
    return TestClient(main.app), repo


def test_u3_32_05_get_and_put_lines_carry_the_setting(api):
    client, repo = api
    repo.get_camera_lines.return_value = [saved(tailgating_enabled=True)]
    repo.save_camera_lines.return_value = (
        [saved(tailgating_enabled=True)],
        True,
    )

    got = client.get(f"/cameras/{CAMERA_ID}/lines")
    put = client.put(
        f"/cameras/{CAMERA_ID}/lines",
        json=[line(line_id=str(GATE_ID), tailgating_enabled=True)],
    )

    assert got.json()[0]["tailgating_enabled"] is True
    assert put.status_code == 200 and put.json()[0]["tailgating_enabled"]
    [(_, lines)] = [
        call.args for call in repo.save_camera_lines.await_args_list
    ]
    assert lines[0].tailgating_enabled is True


@pytest.fixture
def anyio_backend():
    return "asyncio"
