"""Tests for AI zone suggestions (T3-12).

The AI service is replaced by a fake client, so no test calls the
network or needs an API key. The Claude client itself is tested in
test_ai_anthropic.py.
"""

from types import SimpleNamespace
from unittest.mock import AsyncMock
from uuid import UUID

import pytest
from fastapi.testclient import TestClient

import main
from config import AiSettings
from domain.models import ImagePoint, SavedZone
from services.ai import AiError, AiErrorKind, AiReply
from services.zone_suggestions import (
    MAX_SUGGESTED_ZONES,
    SuggestedPoint,
    SuggestedZone,
    ZoneSuggester,
    ZoneSuggestionError,
    ZoneSuggestionReply,
    ZoneSuggestions,
    check_suggestions,
)

CAMERA_ID = UUID("00000000-0000-0000-0000-0000000000c2")
JPEG = b"\xff\xd8camera image"
SETTINGS = AiSettings(api_key="test-key")
SAVED_PARKING = SavedZone(
    zone_id=UUID("00000000-0000-0000-0000-00000000a001"),
    name="Parking",
    channel_id="1",
    polygon=[
        ImagePoint(x=0.0, y=0.6),
        ImagePoint(x=0.4, y=0.6),
        ImagePoint(x=0.4, y=1.0),
        ImagePoint(x=0.0, y=1.0),
    ],
)


def zone(name, *corners):
    return SuggestedZone(
        name=name,
        polygon=[SuggestedPoint(x=x, y=y) for x, y in corners],
    )


LANE_A = zone("Traffic lane A", (0.5, 0.5), (0.7, 0.5), (0.7, 1), (0.5, 1))
LANE_B = zone("Traffic lane B", (0.7, 0.5), (0.9, 0.5), (0.9, 1), (0.7, 1))
# Edges 1–2 and 3–4 cross: a bow tie.
BOW_TIE = zone("Grass", (0.1, 0.1), (0.3, 0.3), (0.3, 0.1), (0.1, 0.3))


def reply(*zones):
    return ZoneSuggestionReply(zones=list(zones))


class FakeAiClient:
    """An AI provider that answers with result or raises error."""

    def __init__(self, result=None, error=None, model="fake-model"):
        self.model = model
        self.ask_with_image = AsyncMock(
            return_value=AiReply(parsed=result, model=model)
            if result is not None
            else None,
            side_effect=error,
        )


# --------------------------------------------------------------- checks


def test_u3_12_01_each_suggestion_has_a_name_and_polygon():
    result = check_suggestions(reply(LANE_A, LANE_B), [])

    assert result.discarded == 0
    assert result.zones == [
        {
            "name": "Traffic lane A",
            "polygon": [
                {"x": 0.5, "y": 0.5},
                {"x": 0.7, "y": 0.5},
                {"x": 0.7, "y": 1.0},
                {"x": 0.5, "y": 1.0},
            ],
        },
        {
            "name": "Traffic lane B",
            "polygon": [
                {"x": 0.7, "y": 0.5},
                {"x": 0.9, "y": 0.5},
                {"x": 0.9, "y": 1.0},
                {"x": 0.7, "y": 1.0},
            ],
        },
    ]


def test_u3_12_01_invalid_polygons_are_left_out_and_counted():
    too_few = zone("Path", (0.1, 0.1), (0.2, 0.2))
    outside = zone("Sky", (0.1, -0.5), (0.5, -0.5), (0.3, 0.2))

    result = check_suggestions(reply(LANE_A, BOW_TIE, too_few, outside), [])

    assert [z["name"] for z in result.zones] == ["Traffic lane A"]
    assert result.discarded == 3


def test_corners_just_outside_the_image_move_onto_its_edge():
    near_edge = zone("Road", (-0.01, 0.5), (1.01, 0.5), (1.0, 1.02))

    result = check_suggestions(reply(near_edge), [])

    assert result.zones[0]["polygon"] == [
        {"x": 0.0, "y": 0.5},
        {"x": 1.0, "y": 0.5},
        {"x": 1.0, "y": 1.0},
    ]


def test_a_repeated_first_corner_is_dropped():
    closed = zone("Lawn", (0.1, 0.1), (0.4, 0.1), (0.4, 0.4), (0.1, 0.1))

    result = check_suggestions(reply(closed), [])

    assert len(result.zones[0]["polygon"]) == 3
    assert result.discarded == 0


def test_corners_are_rounded_to_four_decimals():
    precise = zone("Yard", (0.123456, 0.1), (0.5, 0.1), (0.5, 0.654321))

    result = check_suggestions(reply(precise), [])

    assert result.zones[0]["polygon"][0] == {"x": 0.1235, "y": 0.1}
    assert result.zones[0]["polygon"][2] == {"x": 0.5, "y": 0.6543}


def test_u3_12_08_names_differ_from_saved_and_other_suggestions():
    parking = zone("parking", (0.5, 0.1), (0.9, 0.1), (0.9, 0.4))
    second = zone("Parking", (0.1, 0.1), (0.4, 0.1), (0.4, 0.4))

    result = check_suggestions(reply(parking, second), [SAVED_PARKING])

    assert [z["name"] for z in result.zones] == ["parking 2", "Parking 3"]


def test_long_names_are_shortened_to_sixty_characters():
    long_name = zone("A" * 80, (0.1, 0.1), (0.4, 0.1), (0.4, 0.4))

    result = check_suggestions(reply(long_name), [])

    assert result.zones[0]["name"] == "A" * 60


def test_an_unnamed_suggestion_gets_a_name():
    unnamed = zone("  ", (0.1, 0.1), (0.4, 0.1), (0.4, 0.4))

    result = check_suggestions(reply(unnamed), [])

    assert result.zones[0]["name"] == "Suggested zone"


def test_at_most_twelve_suggestions_are_kept():
    many = [
        zone(f"Area {i}", (i / 20, 0.1), (i / 20 + 0.04, 0.1), (i / 20, 0.3))
        for i in range(MAX_SUGGESTED_ZONES + 2)
    ]

    result = check_suggestions(reply(*many), [])

    assert len(result.zones) == MAX_SUGGESTED_ZONES
    assert result.discarded == 2


def test_u3_12_07_an_empty_reply_gives_no_zones():
    result = check_suggestions(reply(), [SAVED_PARKING])

    assert result.zones == []
    assert result.discarded == 0


# -------------------------------------------------------------- request


@pytest.mark.anyio
async def test_u3_12_01_sends_the_image_and_instructions_to_the_ai():
    client = FakeAiClient(reply(LANE_A))
    suggester = ZoneSuggester(SETTINGS, client)

    result = await suggester.suggest(JPEG, [])

    request = client.ask_with_image.await_args.kwargs
    assert request["image_jpeg"] == JPEG
    assert "baselines" in request["system"]
    assert request["reply_format"] is ZoneSuggestionReply
    assert "no saved zones" in request["text"]
    assert result.zones[0]["name"] == "Traffic lane A"
    assert result.model == "fake-model"


@pytest.mark.anyio
async def test_u3_12_08_the_saved_zones_are_sent_with_the_image():
    client = FakeAiClient(reply(LANE_A))

    await ZoneSuggester(SETTINGS, client).suggest(JPEG, [SAVED_PARKING])

    text = client.ask_with_image.await_args.kwargs["text"]
    assert "- Parking: (0.000, 0.600), (0.400, 0.600)" in text


@pytest.mark.anyio
async def test_without_an_api_key_nothing_is_sent():
    client = FakeAiClient(reply(LANE_A))

    with pytest.raises(ZoneSuggestionError) as raised:
        await ZoneSuggester(AiSettings(), client).suggest(JPEG, [])

    assert raised.value.status == 503
    client.ask_with_image.assert_not_awaited()


def test_an_unknown_provider_turns_the_suggestions_off():
    settings = AiSettings(provider="nobody", api_key="test-key")

    assert ZoneSuggester(settings).enabled is False
    assert ZoneSuggester(SETTINGS).enabled is True


@pytest.mark.anyio
@pytest.mark.parametrize(
    "error, status, message",
    [
        (AiError(AiErrorKind.TIMEOUT), 504, "within 100 seconds"),
        (AiError(AiErrorKind.REJECTED_KEY, "bad key", 401), 502, "AI_API_KEY"),
        (
            AiError(AiErrorKind.UNKNOWN_MODEL, "no such model", 404),
            502,
            "'fake-model' was not found",
        ),
        (AiError(AiErrorKind.BUSY, "slow down", 429), 503, "busy"),
        (
            AiError(AiErrorKind.BAD_REQUEST, "image too large", 400),
            502,
            "refused the request: image too large",
        ),
        (AiError(AiErrorKind.FAILED, "oops", 500), 502, "(500)"),
        (AiError(AiErrorKind.UNREACHABLE), 502, "reach"),
        (AiError(AiErrorKind.REFUSED), 502, "declined"),
        (AiError(AiErrorKind.CUT_OFF), 502, "cut off"),
        (AiError(AiErrorKind.BAD_FORMAT), 502, "expected format"),
    ],
)
async def test_ai_errors_give_a_message_for_the_operator(
    error, status, message
):
    client = FakeAiClient(error=error)

    with pytest.raises(ZoneSuggestionError) as raised:
        await ZoneSuggester(SETTINGS, client).suggest(JPEG, [])

    assert raised.value.status == status
    assert message in raised.value.message


def test_every_ai_error_kind_has_a_message():
    from services.zone_suggestions import AI_ERROR_MESSAGES

    assert set(AI_ERROR_MESSAGES) == set(AiErrorKind)


# ------------------------------------------------------------- endpoint


@pytest.fixture
def anyio_backend():
    return "asyncio"


@pytest.fixture
def api(monkeypatch):
    monkeypatch.setenv("CAMERA_SNAPSHOTS_ENABLED", "true")
    monkeypatch.setenv(
        "DASHBOARD_CAMERAS_JSON",
        '[{"id":"camera1","name":"Entrance","host":"192.168.0.91",'
        '"stream_path":"camera1",'
        f'"camera_id":"{CAMERA_ID}"}}]',
    )
    repo = AsyncMock()
    repo.get_camera_zones.return_value = [SAVED_PARKING]
    monkeypatch.setattr(main, "pg_repo", repo)
    snapshot = AsyncMock(return_value=JPEG)
    monkeypatch.setattr(main, "get_snapshot", snapshot)
    suggester = SimpleNamespace(
        enabled=True,
        suggest=AsyncMock(
            return_value=ZoneSuggestions(
                zones=[
                    {
                        "name": "Traffic lane A",
                        "polygon": [
                            {"x": 0.5, "y": 0.5},
                            {"x": 0.7, "y": 0.5},
                            {"x": 0.7, "y": 1.0},
                        ],
                    }
                ],
                discarded=1,
                model="claude-opus-5-5",
            )
        ),
    )
    monkeypatch.setattr(main, "zone_suggester", suggester)
    return SimpleNamespace(
        client=TestClient(main.app),
        repo=repo,
        snapshot=snapshot,
        suggester=suggester,
    )


def url(camera_id=CAMERA_ID):
    return f"/cameras/{camera_id}/zones/suggestions"


def test_u3_12_01_returns_suggested_zones_for_the_camera_image(api):
    response = api.client.post(url())

    assert response.status_code == 200
    assert response.json() == {
        "zones": [
            {
                "name": "Traffic lane A",
                "polygon": [
                    {"x": 0.5, "y": 0.5},
                    {"x": 0.7, "y": 0.5},
                    {"x": 0.7, "y": 1.0},
                ],
            }
        ],
        "discarded": 1,
        "model": "claude-opus-5-5",
    }
    api.snapshot.assert_awaited_once_with("camera1")
    api.suggester.suggest.assert_awaited_once_with(JPEG, [SAVED_PARKING])


def test_u3_12_08_suggesting_does_not_change_saved_zones(api):
    api.client.post(url())

    api.repo.get_camera_zones.assert_awaited_once_with(CAMERA_ID)
    api.repo.save_camera_zones.assert_not_called()


def test_u3_12_07_no_suggestions_returns_an_empty_list(api):
    api.suggester.suggest.return_value = ZoneSuggestions(model="m")

    response = api.client.post(url())

    assert response.status_code == 200
    assert response.json() == {"zones": [], "discarded": 0, "model": "m"}


def test_returns_503_when_ai_is_not_set_up(api, monkeypatch):
    monkeypatch.setattr(main.zone_suggester, "enabled", False)

    response = api.client.post(url())

    assert response.status_code == 503
    assert "AI_API_KEY" in response.json()["detail"]
    api.snapshot.assert_not_awaited()


def test_returns_404_for_a_camera_that_is_not_configured(api):
    response = api.client.post(url(UUID(int=7)))

    assert response.status_code == 404


def test_returns_409_without_camera_snapshots(api, monkeypatch):
    monkeypatch.setenv("CAMERA_SNAPSHOTS_ENABLED", "false")

    response = api.client.post(url())

    assert response.status_code == 409
    api.suggester.suggest.assert_not_awaited()


def test_expired_snapshot_is_not_sent_to_the_ai_provider(api):
    api.snapshot.return_value = None

    response = api.client.post(url())

    assert response.status_code == 409
    api.suggester.suggest.assert_not_awaited()


def test_returns_502_when_the_camera_image_cannot_be_fetched(api):
    api.snapshot.side_effect = OSError("camera offline")

    response = api.client.post(url())

    assert response.status_code == 502
    assert response.json() == {
        "detail": "Could not retrieve the camera image."
    }
    api.suggester.suggest.assert_not_awaited()


def test_returns_503_when_saved_zones_cannot_be_loaded(api):
    api.repo.get_camera_zones.side_effect = RuntimeError("connection lost")

    response = api.client.post(url())

    assert response.status_code == 503
    api.suggester.suggest.assert_not_awaited()


def test_ai_errors_keep_their_status_and_message(api):
    api.suggester.suggest.side_effect = ZoneSuggestionError(
        "The AI did not answer within 100 seconds. Try again.", status=504
    )

    response = api.client.post(url())

    assert response.status_code == 504
    assert response.json() == {
        "detail": "The AI did not answer within 100 seconds. Try again."
    }


@pytest.mark.parametrize(
    "enabled, snapshots, expected",
    [(True, "true", True), (False, "true", False), (True, "false", False)],
)
def test_cameras_say_when_zone_suggestions_can_be_offered(
    api, monkeypatch, enabled, snapshots, expected
):
    monkeypatch.setattr(main.zone_suggester, "enabled", enabled)
    monkeypatch.setenv("CAMERA_SNAPSHOTS_ENABLED", snapshots)

    cameras = main.camera_overview(main.configured_cameras(), [], True)

    assert cameras[0]["zone_suggestions"] is expected
