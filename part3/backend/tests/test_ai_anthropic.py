"""Tests for the Claude API as Part 3's AI provider (AD-15).

The Anthropic SDK client is replaced by a fake, so no test calls the
network or needs an API key.
"""

from types import SimpleNamespace
from unittest.mock import AsyncMock

import anthropic
import httpx2
import pytest
from pydantic import BaseModel

from config import AiSettings
from services.ai import AiError, AiErrorKind
from services.ai.anthropic_client import (
    DEFAULT_MODEL,
    FALLBACK_BETA,
    AnthropicClient,
)

JPEG = b"\xff\xd8camera image"
SETTINGS = AiSettings(api_key="test-key")


class Answer(BaseModel):
    words: list[str]


def response(parsed, stop_reason="end_turn", model="claude-opus-5-5"):
    return SimpleNamespace(
        model=model,
        stop_reason=stop_reason,
        parsed_output=parsed,
        _request_id="req_test",
    )


def fake_sdk(result=None, error=None):
    parse = AsyncMock(return_value=result, side_effect=error)
    return SimpleNamespace(
        beta=SimpleNamespace(messages=SimpleNamespace(parse=parse))
    ), parse


async def ask(client):
    return await client.ask_with_image(
        system="Instructions",
        image_jpeg=JPEG,
        text="Describe the image.",
        reply_format=Answer,
    )


REQUEST = httpx2.Request("POST", "https://api.anthropic.com/v1/messages")


def status_error(cls, status):
    return cls(
        "error from the API",
        response=httpx2.Response(status, request=REQUEST),
        body=None,
    )


@pytest.fixture
def anyio_backend():
    return "asyncio"


@pytest.mark.anyio
async def test_sends_the_instructions_image_and_text_to_claude():
    sdk, parse = fake_sdk(response(Answer(words=["car"])))

    result = await ask(AnthropicClient(SETTINGS, sdk))

    request = parse.await_args.kwargs
    image, text = request["messages"][0]["content"]
    assert request["system"] == "Instructions"
    assert image["type"] == "image"
    assert image["source"]["media_type"] == "image/jpeg"
    assert image["source"]["data"] == "/9hjYW1lcmEgaW1hZ2U="
    assert text == {"type": "text", "text": "Describe the image."}
    assert request["output_format"] is Answer
    assert result.parsed == Answer(words=["car"])
    assert result.model == "claude-opus-5-5"


@pytest.mark.anyio
async def test_the_model_effort_and_fallback_come_from_the_settings():
    sdk, parse = fake_sdk(response(Answer(words=[])))
    settings = AiSettings(
        api_key="test-key", model="claude-sonnet-5-5", claude_effort="medium"
    )

    await ask(AnthropicClient(settings, sdk))

    request = parse.await_args.kwargs
    assert request["model"] == "claude-sonnet-5-5"
    assert request["output_config"] == {"effort": "medium"}
    assert request["fallbacks"] == "default"
    assert request["betas"] == [FALLBACK_BETA]


def test_without_ai_model_the_default_claude_model_is_used():
    assert (
        AnthropicClient(SETTINGS).model == DEFAULT_MODEL == "claude-opus-5-5"
    )


@pytest.mark.anyio
async def test_an_empty_fallback_sends_no_fallback():
    sdk, parse = fake_sdk(response(Answer(words=[])))
    settings = AiSettings(
        api_key="test-key", model="claude-haiku-5-5", claude_fallback=""
    )

    await ask(AnthropicClient(settings, sdk))

    request = parse.await_args.kwargs
    assert "fallbacks" not in request
    assert "betas" not in request


@pytest.mark.anyio
async def test_a_text_request_sends_only_the_instructions_and_text():
    """T3-30: day summaries send text, no image."""
    sdk, parse = fake_sdk(response(Answer(words=["day"])))

    result = await AnthropicClient(SETTINGS, sdk).ask(
        system="Instructions", text="The facts.", reply_format=Answer
    )

    request = parse.await_args.kwargs
    assert request["system"] == "Instructions"
    assert request["messages"] == [
        {"role": "user", "content": [{"type": "text", "text": "The facts."}]}
    ]
    assert request["output_format"] is Answer
    assert result.parsed == Answer(words=["day"])


@pytest.mark.anyio
async def test_a_haiku_model_is_asked_without_fallbacks():
    """Haiku models have no server-side fallback; a list would be a
    400, so the default fallback setting is left out for them."""
    sdk, parse = fake_sdk(response(Answer(words=[])))

    await AnthropicClient(SETTINGS, sdk, light=True).ask(
        system="Instructions", text="The facts.", reply_format=Answer
    )

    request = parse.await_args.kwargs
    assert request["model"] == "claude-haiku-5-5"
    assert "fallbacks" not in request
    assert "betas" not in request


@pytest.mark.anyio
@pytest.mark.parametrize(
    "stop_reason, parsed, kind",
    [
        ("refusal", None, AiErrorKind.REFUSED),
        ("max_tokens", None, AiErrorKind.CUT_OFF),
        ("end_turn", None, AiErrorKind.BAD_FORMAT),
    ],
)
async def test_unusable_replies_raise_ai_errors(stop_reason, parsed, kind):
    sdk, _ = fake_sdk(response(parsed, stop_reason=stop_reason))

    with pytest.raises(AiError) as raised:
        await ask(AnthropicClient(SETTINGS, sdk))

    assert raised.value.kind is kind


@pytest.mark.anyio
@pytest.mark.parametrize(
    "error, kind, status",
    [
        (
            anthropic.APITimeoutError(request=REQUEST),
            AiErrorKind.TIMEOUT,
            None,
        ),
        (
            status_error(anthropic.AuthenticationError, 401),
            AiErrorKind.REJECTED_KEY,
            401,
        ),
        (
            status_error(anthropic.PermissionDeniedError, 403),
            AiErrorKind.REJECTED_KEY,
            403,
        ),
        (
            status_error(anthropic.NotFoundError, 404),
            AiErrorKind.UNKNOWN_MODEL,
            404,
        ),
        (status_error(anthropic.RateLimitError, 429), AiErrorKind.BUSY, 429),
        (
            status_error(anthropic.BadRequestError, 400),
            AiErrorKind.BAD_REQUEST,
            400,
        ),
        (
            status_error(anthropic.InternalServerError, 500),
            AiErrorKind.FAILED,
            500,
        ),
        (
            anthropic.APIConnectionError(request=REQUEST),
            AiErrorKind.UNREACHABLE,
            None,
        ),
    ],
)
async def test_claude_errors_become_ai_errors(error, kind, status):
    sdk, _ = fake_sdk(error=error)

    with pytest.raises(AiError) as raised:
        await ask(AnthropicClient(SETTINGS, sdk))

    assert raised.value.kind is kind
    assert raised.value.status_code == status


@pytest.mark.anyio
async def test_a_bad_request_keeps_claudes_message():
    sdk, _ = fake_sdk(error=status_error(anthropic.BadRequestError, 400))

    with pytest.raises(AiError) as raised:
        await ask(AnthropicClient(SETTINGS, sdk))

    assert raised.value.detail == "error from the API"


def test_the_client_waits_once_and_does_not_retry():
    # A retry would make Part 3 wait twice the timeout, past nginx's 150
    # seconds, and bill a second call.
    client = AnthropicClient(SETTINGS)._get_client()

    assert client.max_retries == 0
    assert client.timeout == SETTINGS.timeout_seconds
    assert AiSettings().timeout_seconds < 150


def test_ai_base_url_points_the_client_elsewhere(monkeypatch):
    monkeypatch.delenv("ANTHROPIC_BASE_URL", raising=False)
    settings = AiSettings(api_key="test-key", base_url="http://ai-proxy:8080")

    client = AnthropicClient(settings)._get_client()

    assert str(client.base_url).startswith("http://ai-proxy:8080")
