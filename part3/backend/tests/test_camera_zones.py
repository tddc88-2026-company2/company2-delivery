"""Tests for GET /cameras/{camera_id}/zones."""

from unittest.mock import AsyncMock
from uuid import UUID

import pytest
from fastapi.testclient import TestClient

import main
from domain.models import ImagePoint, SavedZone

CAMERA_ID = UUID("00000000-0000-0000-0000-0000000000c1")
ENTRANCE = SavedZone(
    zone_id=UUID("00000000-0000-0000-0000-00000000a001"),
    name="Entrance",
    channel_id="1",
    polygon=[
        ImagePoint(x=0.1, y=0.2),
        ImagePoint(x=0.9, y=0.2),
        ImagePoint(x=0.5, y=1),
    ],
)


@pytest.fixture
def api(monkeypatch):
    repo = AsyncMock()
    repo.get_camera_zones.return_value = [ENTRANCE]
    monkeypatch.setattr(main, "pg_repo", repo)
    return TestClient(main.app), repo


def test_u3_14_07_returns_saved_zones_with_name_and_polygon(api):
    client, repo = api

    response = client.get(f"/cameras/{CAMERA_ID}/zones")

    assert response.status_code == 200
    assert response.json() == [
        {
            "zone_id": "00000000-0000-0000-0000-00000000a001",
            "name": "Entrance",
            "channel_id": "1",
            "polygon": [
                {"x": 0.1, "y": 0.2},
                {"x": 0.9, "y": 0.2},
                {"x": 0.5, "y": 1.0},
            ],
        }
    ]
    repo.get_camera_zones.assert_awaited_once_with(CAMERA_ID)


def test_camera_without_zones_returns_empty_list(api):
    client, repo = api
    repo.get_camera_zones.return_value = []

    response = client.get(f"/cameras/{CAMERA_ID}/zones")

    assert response.status_code == 200
    assert response.json() == []


def test_database_error_returns_503(api):
    client, repo = api
    repo.get_camera_zones.side_effect = RuntimeError("connection lost")

    response = client.get(f"/cameras/{CAMERA_ID}/zones")

    assert response.status_code == 503
    assert response.json() == {"detail": "Could not load zones"}


def test_returns_503_without_postgres(monkeypatch):
    monkeypatch.setattr(main, "pg_repo", None)

    response = TestClient(main.app).get(f"/cameras/{CAMERA_ID}/zones")

    assert response.status_code == 503


def test_camera_id_must_be_a_uuid(api):
    client, repo = api

    response = client.get("/cameras/camera1/zones")

    assert response.status_code == 422
    repo.get_camera_zones.assert_not_awaited()
