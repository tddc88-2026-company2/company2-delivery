"""Tests for parsing Axis scene metadata into domain objects."""

import pytest

from main import parse_camera_message

_BOX = {"top": 0.1, "bottom": 0.9, "left": 0.2, "right": 0.4}


def _message(detection: dict) -> dict:
    return {
        "params": {
            "data": {
                "channel_id": 1,
                "timestamp": "2026-10-09T19:22:17.457416Z",
                "detections": [detection],
            }
        }
    }


def test_u1_02_01_class_type_and_score_from_camera():
    """Type and score come unchanged from the camera's class object."""
    observation = parse_camera_message(
        _message(
            {
                "object_track_id": "track-a",
                "bounding_box": {
                    "top": 0.1,
                    "bottom": 0.9,
                    "left": 0.2,
                    "right": 0.4,
                },
                "class": {
                    "type": "Human",
                    "score": 0.5,
                    "upper_clothing_colors": [
                        {"name": "white", "score": 0.34}
                    ],
                },
            }
        )
    )

    detection = observation.detections[0]
    assert detection.class_type == "Human"
    assert detection.class_score == 0.5
    assert detection.bounding_box_left == 0.2
    assert observation.timestamp == "2026-10-09T19:22:17.457416Z"


def test_u1_02_01_unclassified_detection_is_unknown():
    """A detection without a class is not given an inferred type."""
    observation = parse_camera_message(
        _message({"object_track_id": "track-a", "bounding_box": _BOX})
    )

    detection = observation.detections[0]
    assert detection.class_type == "unknown"
    assert detection.class_score == 0.0


def test_carries_bag_from_camera():
    """The camera's carries_bag value is kept."""
    observation = parse_camera_message(
        _message(
            {
                "object_track_id": "track-a",
                "bounding_box": _BOX,
                "class": {"type": "Human", "score": 0.5, "carries_bag": True},
            }
        )
    )

    assert observation.detections[0].carries_bag is True


def test_carries_bag_defaults_to_false_when_absent():
    """The camera omits carries_bag on most human detections."""
    observation = parse_camera_message(
        _message(
            {
                "object_track_id": "track-a",
                "bounding_box": _BOX,
                "class": {"type": "Human", "score": 0.5},
            }
        )
    )

    assert observation.detections[0].carries_bag is False


# ============== Empty detections ========================
def test_empty_detections_returns_empty_observation():

    message = {
        "params": {
            "data": {
                "channel_id": 1,
                "timestamp": "2026-10-09T19:22:17Z",
                "detections": [],
            }
        }
    }

    observation = parse_camera_message(message)

    assert observation is not None
    assert observation.channel_id == "1"
    assert observation.detections == []
    assert observation.track_events == []


# ============== Malformed detections ========================
def test_malformed_detection_is_skipped():

    message = {
        "params": {
            "data": {
                "channel_id": 1,
                "detections": [
                    {
                        "object_track_id": "invalid",
                        "bounding_box": {"top": "not-a-number"},
                    },
                    {
                        "object_track_id": "valid",
                        "bounding_box": _BOX,
                        "class": {"type": "Human", "score": 0.9},
                    },
                ],
            }
        }
    }

    observation = parse_camera_message(message)

    assert observation is not None
    assert len(observation.detections) == 1
    assert observation.detections[0].object_track_id == "valid"


# ============== Missing position =================
@pytest.mark.parametrize(
    "detection",
    [
        {"bounding_box": None},
        {},
        {"bounding_box": {}},
        {"bounding_box": {**_BOX, "top": None}},
        {"bounding_box": {"top": 0.1, "bottom": 0.9, "left": 0.2}},
        {"bounding_box": dict.fromkeys(_BOX, float("nan"))},
        {"bounding_box": {**_BOX, "left": float("nan")}},
        {"bounding_box": {**_BOX, "right": float("inf")}},
    ],
    ids=[
        "null_box",
        "missing_box",
        "empty_box",
        "null_side",
        "missing_side",
        "nan_box",
        "nan_side",
        "inf_side",
    ],
)
def test_detection_without_position_is_skipped(detection):
    """A detection without a full box is dropped instead of being placed
    at (0, 0), which made a person jump to the image corner and gave a
    false bag_left."""
    message = {
        "params": {
            "data": {
                "channel_id": 1,
                "timestamp": "2026-10-09T19:22:17Z",
                "detections": [
                    {
                        "object_track_id": "no-position",
                        "class": {"type": "Human", "score": 0.9},
                        **detection,
                    },
                    {
                        "object_track_id": "valid",
                        "bounding_box": _BOX,
                        "class": {"type": "Human", "score": 0.9},
                    },
                ],
            }
        }
    }

    observation = parse_camera_message(message)

    assert observation is not None
    assert [d.object_track_id for d in observation.detections] == ["valid"]


def test_box_at_zero_is_kept():
    """A real box at the image edge is a position, not a missing one."""
    observation = parse_camera_message(
        _message(
            {
                "object_track_id": "track-a",
                "bounding_box": {
                    "top": 0.0,
                    "bottom": 0.3,
                    "left": 0.0,
                    "right": 0.2,
                },
            }
        )
    )

    detection = observation.detections[0]
    assert detection.bounding_box_top == 0.0
    assert detection.bounding_box_left == 0.0
    assert detection.bounding_box_right == 0.2


# ============== Wrong data type ========================
def test_invalid_detections_schema_returns_none():
    message = {
        "params": {
            "data": {
                "channel_id": 1,
                "timestamp": "2026-10-14T10:00:00Z",
                "detections": 123,
            }
        }
    }

    observation = parse_camera_message(message)

    assert observation is None


# ============== Event track ========================
def test_track_events_are_parsed_correctly():

    message = {
        "params": {
            "data": {
                "channel_id": 2,
                "track_events": [
                    {"object_track_id": "track-1", "type": "start"},
                    {"object_track_id": "track-2", "type": "end"},
                ],
            }
        }
    }

    observation = parse_camera_message(message)

    assert observation is not None
    assert len(observation.track_events) == 2
    assert observation.track_events[0].object_track_id == "track-1"
    assert observation.track_events[0].event_type == "start"
    assert observation.track_events[1].event_type == "end"


# ============== Camera ID ========================
def test_observation_carries_the_camera_id():
    """Two cameras both report channel 1, so the observation must say
    which camera it came from."""
    observation = parse_camera_message(
        _message({"object_track_id": "track-a", "bounding_box": _BOX}),
        "00000000-0000-0000-0000-0000000000c2",
    )

    assert observation is not None
    assert observation.channel_id == "1"
    assert observation.camera_id == "00000000-0000-0000-0000-0000000000c2"


def test_observation_without_camera_id_leaves_it_empty():
    """Replay parses without a camera, which leaves the choice to
    Part 2."""
    observation = parse_camera_message(
        _message({"object_track_id": "track-a", "bounding_box": _BOX})
    )

    assert observation is not None
    assert observation.camera_id == ""
