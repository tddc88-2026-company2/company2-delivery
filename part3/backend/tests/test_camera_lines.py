"""Tests for GET /cameras/{camera_id}/lines."""

from unittest.mock import AsyncMock
from uuid import UUID

import pytest
from fastapi.testclient import TestClient

import main
from domain.models import ImagePoint, SavedLine

CAMERA_ID = UUID("00000000-0000-0000-0000-0000000000c1")
DOORWAY = SavedLine(
    line_id=UUID("00000000-0000-0000-0000-00000000b001"),
    name="Doorway",
    channel_id="1",
    points=[ImagePoint(x=0.1, y=0.5), ImagePoint(x=0.9, y=0.4)],
)


@pytest.fixture
def api(monkeypatch):
    repo = AsyncMock()
    repo.get_camera_lines.return_value = [DOORWAY]
    monkeypatch.setattr(main, "pg_repo", repo)
    return TestClient(main.app), repo


def test_u3_23_02_returns_saved_lines_with_name_and_endpoints(api):
    client, repo = api

    response = client.get(f"/cameras/{CAMERA_ID}/lines")

    assert response.status_code == 200
    assert response.json() == [
        {
            "line_id": "00000000-0000-0000-0000-00000000b001",
            "name": "Doorway",
            "channel_id": "1",
            "points": [{"x": 0.1, "y": 0.5}, {"x": 0.9, "y": 0.4}],
            "tailgating_enabled": False,
        }
    ]
    repo.get_camera_lines.assert_awaited_once_with(CAMERA_ID)


def test_u3_23_03_camera_without_lines_returns_empty_list(api):
    client, repo = api
    repo.get_camera_lines.return_value = []

    response = client.get(f"/cameras/{CAMERA_ID}/lines")

    assert response.status_code == 200
    assert response.json() == []


def test_database_error_returns_503(api):
    client, repo = api
    repo.get_camera_lines.side_effect = RuntimeError("connection lost")

    response = client.get(f"/cameras/{CAMERA_ID}/lines")

    assert response.status_code == 503
    assert response.json() == {"detail": "Could not load lines"}


def test_returns_503_without_postgres(monkeypatch):
    monkeypatch.setattr(main, "pg_repo", None)

    response = TestClient(main.app).get(f"/cameras/{CAMERA_ID}/lines")

    assert response.status_code == 503


def test_camera_id_must_be_a_uuid(api):
    client, repo = api

    response = client.get("/cameras/camera1/lines")

    assert response.status_code == 422
    repo.get_camera_lines.assert_not_awaited()
