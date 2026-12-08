"""Tests for validating zones and lines when they are saved.

Each kind of invalid zone or line is rejected with a clear message.
The API tests use a small app with the same request models that the
save endpoints use, since those endpoints come with T3-14 and T3-13.
"""

import math
from typing import List, Optional
from uuid import UUID

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from pydantic import BaseModel, ValidationError

from domain.zone_input import (
    ChannelId,
    DrawnPoint,
    LinePoints,
    LineShape,
    Polygon,
    ZoneShape,
)

CAMERA_ID = "00000000-0000-0000-0000-0000000000c1"
TRIANGLE = [{"x": 0.1, "y": 0.1}, {"x": 0.9, "y": 0.1}, {"x": 0.5, "y": 0.9}]
ACROSS = [{"x": 0.0, "y": 0.5}, {"x": 1.0, "y": 0.5}]


def zone(**overrides):
    body = {"camera_id": CAMERA_ID, "channel_id": "1", "polygon": TRIANGLE}
    body.update(overrides)
    return body


def line(**overrides):
    body = {"camera_id": CAMERA_ID, "channel_id": "1", "points": ACROSS}
    body.update(overrides)
    return body


def error_messages(model, body):
    with pytest.raises(ValidationError) as raised:
        model.model_validate(body)
    return " | ".join(error["msg"] for error in raised.value.errors())


# --------------------------------------------------------------------
# Valid input
# --------------------------------------------------------------------


def test_valid_zone_is_accepted():
    saved = ZoneShape.model_validate(zone())

    assert str(saved.camera_id) == CAMERA_ID
    assert saved.channel_id == "1"
    assert [(p.x, p.y) for p in saved.polygon] == [
        (0.1, 0.1),
        (0.9, 0.1),
        (0.5, 0.9),
    ]


def test_valid_line_is_accepted():
    saved = LineShape.model_validate(line())

    assert [(p.x, p.y) for p in saved.points] == [(0.0, 0.5), (1.0, 0.5)]


@pytest.mark.parametrize("value", [0, 1, 0.0, 1.0, 0.5])
def test_coordinates_on_the_image_edge_are_accepted(value):
    point = DrawnPoint(x=value, y=value)

    assert (point.x, point.y) == (value, value)


# --------------------------------------------------------------------
# Zones with too few points
# --------------------------------------------------------------------


@pytest.mark.parametrize("count", [0, 1, 2])
def test_zone_with_fewer_than_3_points_is_rejected(count):
    message = error_messages(ZoneShape, zone(polygon=TRIANGLE[:count]))

    assert f"A zone needs at least 3 points, got {count}" in message


def test_zone_with_first_point_repeated_at_the_end_is_rejected():
    """A closed triangle sent as 4 points is not 4 corners."""
    closed = TRIANGLE + [TRIANGLE[0]]

    message = error_messages(ZoneShape, zone(polygon=closed))

    assert "must not be repeated at the end" in message


def test_zone_of_two_points_closed_is_rejected():
    message = error_messages(
        ZoneShape, zone(polygon=[TRIANGLE[0], TRIANGLE[1], TRIANGLE[0]])
    )

    assert "must not be repeated at the end" in message


def test_zone_without_polygon_is_rejected():
    body = zone()
    del body["polygon"]

    assert "Field required" in error_messages(ZoneShape, body)


# --------------------------------------------------------------------
# Lines without a start and end, or with the same start and end
# --------------------------------------------------------------------


def test_line_with_same_start_and_end_is_rejected():
    same = [{"x": 0.3, "y": 0.3}, {"x": 0.3, "y": 0.3}]

    message = error_messages(LineShape, line(points=same))

    assert "start and end must be different" in message


@pytest.mark.parametrize("count", [0, 1, 3])
def test_line_without_exactly_a_start_and_end_is_rejected(count):
    points = [{"x": 0.1 * i, "y": 0.5} for i in range(count)]

    message = error_messages(LineShape, line(points=points))

    assert f"exactly 2 points, a start and an end, got {count}" in message


def test_line_with_missing_end_point_is_rejected():
    with pytest.raises(ValidationError) as raised:
        LineShape.model_validate(line(points=[ACROSS[0], None]))

    [error] = raised.value.errors()
    assert error["loc"] == ("points", 1)
    assert "valid dictionary" in error["msg"]


def test_line_without_points_is_rejected():
    body = line()
    del body["points"]

    assert "Field required" in error_messages(LineShape, body)


# --------------------------------------------------------------------
# Coordinates outside 0 to 1, NaN or infinite
# --------------------------------------------------------------------


@pytest.mark.parametrize(
    "point, expected",
    [
        ({"x": -0.01, "y": 0.5}, "greater than or equal to 0"),
        ({"x": 1.01, "y": 0.5}, "less than or equal to 1"),
        ({"x": 0.5, "y": -1}, "greater than or equal to 0"),
        ({"x": 0.5, "y": 2}, "less than or equal to 1"),
        ({"x": math.nan, "y": 0.5}, "finite number"),
        ({"x": 0.5, "y": math.inf}, "finite number"),
        ({"x": 0.5}, "Field required"),
        ({"x": "left", "y": 0.5}, "valid number"),
    ],
)
def test_invalid_coordinate_is_rejected_in_zones_and_lines(point, expected):
    zone_message = error_messages(
        ZoneShape, zone(polygon=TRIANGLE[:2] + [point])
    )
    line_message = error_messages(LineShape, line(points=[ACROSS[0], point]))

    assert expected in zone_message
    assert expected in line_message


# --------------------------------------------------------------------
# Empty camera_id or channel_id
# --------------------------------------------------------------------


@pytest.mark.parametrize("model, body", [(ZoneShape, zone), (LineShape, line)])
@pytest.mark.parametrize("channel_id", ["", "   "])
def test_empty_channel_id_is_rejected(model, body, channel_id):
    message = error_messages(model, body(channel_id=channel_id))

    assert "channel_id must not be empty" in message


@pytest.mark.parametrize("model, body", [(ZoneShape, zone), (LineShape, line)])
@pytest.mark.parametrize("camera_id", ["", "camera1"])
def test_empty_or_invalid_camera_id_is_rejected(model, body, camera_id):
    message = error_messages(model, body(camera_id=camera_id))

    assert "valid UUID" in message


@pytest.mark.parametrize("model, body", [(ZoneShape, zone), (LineShape, line)])
@pytest.mark.parametrize("field", ["camera_id", "channel_id"])
def test_missing_camera_or_channel_is_rejected(model, body, field):
    data = body()
    del data[field]

    assert "Field required" in error_messages(model, data)


# --------------------------------------------------------------------
# In the API: HTTP 422 with the message
# --------------------------------------------------------------------

app = FastAPI()


@app.post("/zones")
async def save_zone(body: ZoneShape):
    return {"saved": True}


@app.post("/lines")
async def save_line(body: LineShape):
    return {"saved": True}


client = TestClient(app)


def test_api_accepts_valid_zone_and_line():
    assert client.post("/zones", json=zone()).status_code == 200
    assert client.post("/lines", json=line()).status_code == 200


def test_api_rejects_invalid_zone_with_422_and_message():
    response = client.post("/zones", json=zone(polygon=TRIANGLE[:2]))

    assert response.status_code == 422
    [error] = response.json()["detail"]
    assert error["loc"] == ["body", "polygon"]
    assert "A zone needs at least 3 points, got 2" in error["msg"]


def test_api_rejects_invalid_line_with_422_and_message():
    same = [{"x": 0.3, "y": 0.3}, {"x": 0.3, "y": 0.3}]

    response = client.post("/lines", json=line(points=same))

    assert response.status_code == 422
    [error] = response.json()["detail"]
    assert error["loc"] == ["body", "points"]
    assert "start and end must be different" in error["msg"]


def test_api_names_the_coordinate_that_is_out_of_range():
    response = client.post(
        "/zones", json=zone(polygon=TRIANGLE[:2] + [{"x": 1.5, "y": 0.5}])
    )

    assert response.status_code == 422
    [error] = response.json()["detail"]
    assert error["loc"] == ["body", "polygon", 2, "x"]
    assert "less than or equal to 1" in error["msg"]


# --------------------------------------------------------------------
# The types in a body that gets the camera from the path
# --------------------------------------------------------------------


class ZoneSave(BaseModel):
    """Shaped like a zone in PUT /cameras/{camera_id}/zones."""

    zone_id: Optional[UUID] = None
    name: str
    channel_id: ChannelId
    polygon: Polygon


class LineSave(BaseModel):
    line_id: Optional[UUID] = None
    name: str
    channel_id: ChannelId
    points: LinePoints


class CameraZones(BaseModel):
    zones: List[ZoneSave]
    lines: List[LineSave]


batch_app = FastAPI()


@batch_app.put("/cameras/{camera_id}/zones")
async def save_camera_zones(camera_id: UUID, body: CameraZones):
    return {"zones": len(body.zones), "lines": len(body.lines)}


batch_client = TestClient(batch_app)


def batch(zones=None, lines=None):
    return {
        "zones": zones
        if zones is not None
        else [{"name": "Entrance", "channel_id": "1", "polygon": TRIANGLE}],
        "lines": lines
        if lines is not None
        else [{"name": "Door", "channel_id": "1", "points": ACROSS}],
    }


def test_types_validate_a_body_without_camera_id():
    response = batch_client.put(f"/cameras/{CAMERA_ID}/zones", json=batch())

    assert response.status_code == 200
    assert response.json() == {"zones": 1, "lines": 1}


def test_types_reject_an_invalid_zone_in_a_batch_and_name_it():
    zones = [
        {"name": "Entrance", "channel_id": "1", "polygon": TRIANGLE},
        {"name": "Desk", "channel_id": "1", "polygon": TRIANGLE[:2]},
    ]

    response = batch_client.put(
        f"/cameras/{CAMERA_ID}/zones", json=batch(zones=zones)
    )

    assert response.status_code == 422
    [error] = response.json()["detail"]
    assert error["loc"] == ["body", "zones", 1, "polygon"]
    assert "A zone needs at least 3 points, got 2" in error["msg"]


def test_types_reject_an_invalid_line_and_empty_channel_in_a_batch():
    lines = [{"name": "Door", "channel_id": " ", "points": [ACROSS[0]] * 2}]

    response = batch_client.put(
        f"/cameras/{CAMERA_ID}/zones", json=batch(lines=lines)
    )

    assert response.status_code == 422
    errors = {
        tuple(error["loc"]): error["msg"]
        for error in response.json()["detail"]
    }
    assert (
        "channel_id must not be empty"
        in errors[("body", "lines", 0, "channel_id")]
    )
    assert (
        "start and end must be different"
        in errors[("body", "lines", 0, "points")]
    )
