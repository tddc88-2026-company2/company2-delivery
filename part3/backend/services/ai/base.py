"""What Part 3 needs from an AI service, whichever provider answers.

A provider client (for example services/ai/anthropic_client.py) sends
one request, with or without an image, and returns the reply parsed
into a given Pydantic model, or raises AiError with one of the kinds
below. Features such as zone suggestions and day summaries only use
this interface, so they work the same with every provider.
"""

from dataclasses import dataclass
from enum import Enum
from typing import Generic, Optional, Protocol, Type, TypeVar

from pydantic import BaseModel

Reply = TypeVar("Reply", bound=BaseModel)


class AiErrorKind(Enum):
    """Why the AI gave no usable answer."""

    TIMEOUT = "timeout"  # no answer within the timeout
    REJECTED_KEY = "rejected_key"  # the API key was rejected
    UNKNOWN_MODEL = "unknown_model"  # the provider does not know the model
    BUSY = "busy"  # rate-limited or overloaded
    BAD_REQUEST = "bad_request"  # the provider refused the request
    FAILED = "failed"  # any other error from the provider
    UNREACHABLE = "unreachable"  # no connection to the provider
    REFUSED = "refused"  # the model declined to answer
    CUT_OFF = "cut_off"  # the answer stopped before it was complete
    BAD_FORMAT = "bad_format"  # the answer did not match the reply format


class AiError(Exception):
    """The AI service gave no usable answer.

    detail is the provider's own message, for the log and for
    BAD_REQUEST; status_code is the provider's HTTP status, if any.
    """

    def __init__(
        self,
        kind: AiErrorKind,
        detail: str = "",
        status_code: Optional[int] = None,
    ) -> None:
        super().__init__(detail or kind.value)
        self.kind = kind
        self.detail = detail
        self.status_code = status_code


@dataclass
class AiReply(Generic[Reply]):
    """The parsed answer and the model that gave it."""

    parsed: Reply
    model: str


class AiClient(Protocol):
    """One AI provider. Every provider client has these members."""

    # The model the client asks, with the provider's default applied.
    model: str

    async def ask_with_image(
        self,
        *,
        system: str,
        image_jpeg: bytes,
        text: str,
        reply_format: Type[Reply],
    ) -> AiReply[Reply]:
        """Send instructions, one JPEG image and a text, and return the
        reply parsed into reply_format.

        Raises AiError when there is no usable answer.
        """
        ...

    async def ask(
        self,
        *,
        system: str,
        text: str,
        reply_format: Type[Reply],
    ) -> AiReply[Reply]:
        """Send instructions and a text, and return the reply parsed
        into reply_format.

        Raises AiError when there is no usable answer.
        """
        ...
