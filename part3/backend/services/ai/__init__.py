"""The AI service Part 3 uses, chosen with AI_PROVIDER (AD-15).

This is the one place that lists the providers. Features such as zone
suggestions call create_ai_client() and only use the AiClient interface
in base.py, so switching provider is configuration, not code.

To switch to another model of the same provider, set AI_MODEL. A
feature can have its own model setting, such as AI_SUMMARY_MODEL for
day summaries; it falls back to AI_MODEL and then to the provider's
default.

To add another provider or API:
1. Write services/ai/<name>_client.py with a class that has a `model`
   attribute and `async ask_with_image(...)` and `async ask(...)` as
   described in base.AiClient, and that takes `model`, `light` and
   `balanced` as
   AnthropicClient does. It must turn the provider's errors into
   AiError.
   anthropic_client.py is the example to follow.
2. Add it to PROVIDERS below.
3. Set AI_PROVIDER=<name>, AI_API_KEY, AI_MODEL and, if needed,
   AI_BASE_URL in the environment, and restart Part 3.

Another provider receives the same data (for zone suggestions, the
camera image; for day summaries, counts and names), so it needs the
same approval as AD-15.
"""

from typing import Callable, Dict

from config import AiSettings
from services.ai.anthropic_client import AnthropicClient
from services.ai.base import AiClient, AiError, AiErrorKind, AiReply

# AI_PROVIDER value -> the client class for that provider.
PROVIDERS: Dict[str, Callable[..., AiClient]] = {
    "anthropic": AnthropicClient,
}


def provider_known(settings: AiSettings) -> bool:
    return settings.provider in PROVIDERS


def create_ai_client(
    settings: AiSettings,
    *,
    model: str = "",
    light: bool = False,
    balanced: bool = False,
) -> AiClient:
    """The client for settings.provider.

    model overrides settings.model. When both are empty the provider
    picks its default: its light one when light is true (short text
    tasks such as day summaries), its balanced one when balanced is
    true (text that must be understood exactly, such as threshold
    changes in plain language).

    Raises ValueError for a provider that is not in PROVIDERS.
    """
    try:
        provider = PROVIDERS[settings.provider]
    except KeyError:
        raise ValueError(
            f"Unknown AI_PROVIDER {settings.provider!r}; "
            f"known: {', '.join(sorted(PROVIDERS))}"
        ) from None
    return provider(settings, model=model, light=light, balanced=balanced)


__all__ = [
    "PROVIDERS",
    "AiClient",
    "AiError",
    "AiErrorKind",
    "AiReply",
    "create_ai_client",
    "provider_known",
]
