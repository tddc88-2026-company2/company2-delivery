"""The Claude API (Anthropic) as Part 3's AI provider.

Used with AI_PROVIDER=anthropic, the default.

Everything that is specific to Claude is here: the SDK client, the
Messages API request with structured output, effort and server-side
fallbacks, and how Claude's errors and stop reasons map to AiError.
"""

import base64
import logging
from typing import Any, List, Type

import anthropic
from pydantic import ValidationError

from config import AiSettings
from services.ai.base import AiError, AiErrorKind, AiReply, Reply

logger = logging.getLogger(__name__)

# The model used when no model is configured: precise boundaries in
# images.
DEFAULT_MODEL = "claude-opus-5-5"

# The model for light text tasks, such as day summaries, when none is
# configured: fast and cheap.
DEFAULT_LIGHT_MODEL = "claude-haiku-5-5"

# The model for text that must be understood exactly, such as threshold
# changes written in plain language, when none is configured.
DEFAULT_BALANCED_MODEL = "claude-sonnet-5-5"

# Enough room for the model's reasoning and the answer, which is small.
MAX_TOKENS = 16000

FALLBACK_BETA = "server-side-fallback-2026-07-01"

# Models without server-side fallbacks: the Claude API returns 400 for
# a list of fallback models, so the request goes without them.
NO_FALLBACK_PREFIXES = ("claude-haiku-",)


class AnthropicClient:
    """Asks the Claude API, with the settings from AiSettings."""

    def __init__(
        self,
        settings: AiSettings,
        client: Any = None,
        *,
        model: str = "",
        light: bool = False,
        balanced: bool = False,
    ) -> None:
        """model overrides settings.model. When neither is set, light
        picks the default model for light text tasks and balanced the
        one for text that must be understood exactly."""
        self.settings = settings
        self.model = (
            model
            or settings.model
            or (
                DEFAULT_LIGHT_MODEL
                if light
                else DEFAULT_BALANCED_MODEL
                if balanced
                else DEFAULT_MODEL
            )
        )
        self._client = client

    def _get_client(self) -> Any:
        if self._client is None:
            options = {
                "api_key": self.settings.api_key,
                "timeout": self.settings.timeout_seconds,
                # No retries: a retry would double the wait past nginx's
                # 150 seconds and bill a second call. The operator can
                # try again.
                "max_retries": 0,
            }
            # Without AI_BASE_URL the SDK uses ANTHROPIC_BASE_URL, or
            # Anthropic's own API.
            if self.settings.base_url:
                options["base_url"] = self.settings.base_url
            self._client = anthropic.AsyncAnthropic(**options)
        return self._client

    def _request(
        self, system: str, content: List[dict], reply_format: Type
    ) -> dict:
        """The keyword arguments of the Messages API call."""
        request = {
            "model": self.model,
            "max_tokens": MAX_TOKENS,
            "system": system,
            "messages": [{"role": "user", "content": content}],
            "output_format": reply_format,
            "output_config": {"effort": self.settings.claude_effort},
        }
        if self.settings.claude_fallback and not self.model.startswith(
            NO_FALLBACK_PREFIXES
        ):
            request["betas"] = [FALLBACK_BETA]
            request["fallbacks"] = self.settings.claude_fallback
        return request

    async def ask(
        self,
        *,
        system: str,
        text: str,
        reply_format: Type[Reply],
    ) -> AiReply[Reply]:
        return await self._send(
            system, [{"type": "text", "text": text}], reply_format
        )

    async def ask_with_image(
        self,
        *,
        system: str,
        image_jpeg: bytes,
        text: str,
        reply_format: Type[Reply],
    ) -> AiReply[Reply]:
        image = {
            "type": "image",
            "source": {
                "type": "base64",
                "media_type": "image/jpeg",
                "data": base64.standard_b64encode(image_jpeg).decode("ascii"),
            },
        }
        return await self._send(
            system, [image, {"type": "text", "text": text}], reply_format
        )

    async def _send(
        self, system: str, content: List[dict], reply_format: Type[Reply]
    ) -> AiReply[Reply]:
        try:
            response = await self._get_client().beta.messages.parse(
                **self._request(system, content, reply_format)
            )
        except anthropic.APITimeoutError:
            raise AiError(AiErrorKind.TIMEOUT) from None
        except (
            anthropic.AuthenticationError,
            anthropic.PermissionDeniedError,
        ) as error:
            logger.exception("The Claude API rejected the API key")
            raise AiError(
                AiErrorKind.REJECTED_KEY, error.message, error.status_code
            ) from None
        except anthropic.NotFoundError as error:
            logger.exception(
                "The Claude API does not know model %s", self.model
            )
            raise AiError(
                AiErrorKind.UNKNOWN_MODEL, error.message, error.status_code
            ) from None
        except anthropic.RateLimitError as error:
            logger.exception("The Claude API rate-limited the request")
            raise AiError(
                AiErrorKind.BUSY, error.message, error.status_code
            ) from None
        except anthropic.BadRequestError as error:
            logger.exception("The Claude API refused the request")
            raise AiError(
                AiErrorKind.BAD_REQUEST, error.message, error.status_code
            ) from None
        except anthropic.APIStatusError as error:
            logger.exception("The Claude API failed")
            raise AiError(
                AiErrorKind.FAILED, error.message, error.status_code
            ) from None
        except anthropic.APIConnectionError:
            logger.exception("Could not reach the Claude API")
            raise AiError(AiErrorKind.UNREACHABLE) from None
        except ValidationError:
            logger.exception("The Claude API reply did not match the format")
            raise AiError(AiErrorKind.BAD_FORMAT) from None

        logger.info(
            "Claude answer from %s: stop_reason=%s request_id=%s",
            response.model,
            response.stop_reason,
            getattr(response, "_request_id", None),
        )
        if response.stop_reason == "refusal":
            raise AiError(AiErrorKind.REFUSED)
        if response.stop_reason == "max_tokens":
            raise AiError(AiErrorKind.CUT_OFF)
        if response.parsed_output is None:
            raise AiError(AiErrorKind.BAD_FORMAT)
        return AiReply(
            parsed=response.parsed_output, model=response.model or self.model
        )
