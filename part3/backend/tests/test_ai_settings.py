"""Tests for the AI settings and the provider list (AD-15)."""

import pytest

from config import AiSettings
from services.ai import PROVIDERS, create_ai_client, provider_known
from services.ai.anthropic_client import AnthropicClient

AI_VARIABLES = (
    "AI_PROVIDER",
    "AI_API_KEY",
    "ANTHROPIC_API_KEY",
    "AI_MODEL",
    "AI_SUMMARY_MODEL",
    "AI_BASELINE_MODEL",
    "AI_BASE_URL",
    "AI_TIMEOUT_SECONDS",
    "CLAUDE_EFFORT",
    "CLAUDE_FALLBACK",
)


@pytest.fixture(autouse=True)
def clean_environment(monkeypatch):
    for name in AI_VARIABLES:
        monkeypatch.delenv(name, raising=False)


def test_ai_settings_defaults():
    settings = AiSettings.from_env()

    assert settings == AiSettings()
    assert settings.provider == "anthropic"
    assert settings.model == ""
    assert settings.enabled is False


def test_ai_settings_read_the_environment(monkeypatch):
    monkeypatch.setenv("AI_PROVIDER", " Anthropic ")
    monkeypatch.setenv("AI_API_KEY", " key ")
    monkeypatch.setenv("AI_MODEL", "claude-sonnet-5-5")
    monkeypatch.setenv("AI_SUMMARY_MODEL", " claude-haiku-5-5 ")
    monkeypatch.setenv("AI_BASELINE_MODEL", "claude-opus-5-5")
    monkeypatch.setenv("AI_BASE_URL", "http://ai-proxy:8080")
    monkeypatch.setenv("AI_TIMEOUT_SECONDS", "45")
    monkeypatch.setenv("CLAUDE_EFFORT", "Low")
    monkeypatch.setenv("CLAUDE_FALLBACK", "")

    settings = AiSettings.from_env()

    assert settings == AiSettings(
        provider="anthropic",
        api_key="key",
        model="claude-sonnet-5-5",
        summary_model="claude-haiku-5-5",
        baseline_model="claude-opus-5-5",
        base_url="http://ai-proxy:8080",
        timeout_seconds=45.0,
        claude_effort="low",
        claude_fallback="",
    )
    assert settings.enabled is True


def test_anthropic_api_key_also_works(monkeypatch):
    monkeypatch.setenv("ANTHROPIC_API_KEY", "claude-key")

    assert AiSettings.from_env().api_key == "claude-key"


def test_ai_api_key_wins_over_anthropic_api_key(monkeypatch):
    monkeypatch.setenv("ANTHROPIC_API_KEY", "claude-key")
    monkeypatch.setenv("AI_API_KEY", "ai-key")

    assert AiSettings.from_env().api_key == "ai-key"


@pytest.mark.parametrize(
    "name, value, field",
    [
        ("CLAUDE_EFFORT", "extreme", "claude_effort"),
        ("AI_TIMEOUT_SECONDS", "soon", "timeout_seconds"),
        ("AI_TIMEOUT_SECONDS", "0", "timeout_seconds"),
        ("AI_PROVIDER", "  ", "provider"),
    ],
)
def test_invalid_ai_settings_fall_back_to_the_defaults(
    monkeypatch, name, value, field
):
    monkeypatch.setenv(name, value)

    settings = AiSettings.from_env()

    assert getattr(settings, field) == getattr(AiSettings(), field)


def test_the_provider_list_picks_the_client():
    settings = AiSettings(api_key="test-key")

    assert set(PROVIDERS) == {"anthropic"}
    assert provider_known(settings)
    assert isinstance(create_ai_client(settings), AnthropicClient)


def test_an_unknown_provider_is_named_in_the_error():
    settings = AiSettings(provider="nobody", api_key="test-key")

    assert not provider_known(settings)
    with pytest.raises(ValueError, match="'nobody'.*anthropic"):
        create_ai_client(settings)


def test_a_feature_model_falls_back_to_ai_model_and_the_light_default():
    """T3-30: AI_SUMMARY_MODEL, else AI_MODEL, else the provider's
    default for light text tasks."""
    plain = AiSettings(api_key="test-key")
    with_model = AiSettings(api_key="test-key", model="claude-sonnet-5-5")

    assert create_ai_client(plain, light=True).model == "claude-haiku-5-5"
    assert create_ai_client(plain).model == "claude-opus-5-5"
    assert (
        create_ai_client(with_model, light=True).model == "claude-sonnet-5-5"
    )
    assert (
        create_ai_client(with_model, model="claude-opus-5-5", light=True).model
        == "claude-opus-5-5"
    )


def test_the_balanced_default_is_sonnet():
    """T3-29: changes in plain language must be understood exactly."""
    plain = AiSettings(api_key="test-key")
    assert create_ai_client(plain, balanced=True).model == "claude-sonnet-5-5"
