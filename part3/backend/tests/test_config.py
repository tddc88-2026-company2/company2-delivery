"""Tests for the Part 3 configuration."""

import pytest

from config import Config


def test_config_reads_environment(monkeypatch):
    """DATABASE_URL and CLIP_PADDING_SECONDS read from env."""
    monkeypatch.setenv("DATABASE_URL", "postgresql://u:p@db/axis")
    monkeypatch.setenv("PART1_GRPC_HOST", "part1")
    monkeypatch.setenv("PART1_GRPC_PORT", "50051")
    monkeypatch.setenv("CLIP_PADDING_SECONDS", "8")

    config = Config.from_env()

    assert config.database_url == "postgresql://u:p@db/axis"
    assert config.part1_grpc_host == "part1"
    assert config.part1_grpc_port == 50051
    assert config.clip_padding_seconds == 8


def test_config_padding_defaults_to_5(monkeypatch):
    """CLIP_PADDING_SECONDS defaults to 5 when unset."""
    monkeypatch.setenv("DATABASE_URL", "postgresql://u:p@db/axis")
    monkeypatch.delenv("CLIP_PADDING_SECONDS", raising=False)

    cfg = Config.from_env()
    assert cfg.clip_padding_seconds == 5


def test_config_video_defaults(monkeypatch):
    """PART1_GRPC_HOST and PART1_GRPC_PORT have defaults."""
    monkeypatch.setenv("DATABASE_URL", "postgresql://u:p@db/axis")
    monkeypatch.delenv("PART1_GRPC_HOST", raising=False)
    monkeypatch.delenv("PART1_GRPC_PORT", raising=False)

    config = Config.from_env()

    assert config.part1_grpc_host == "part1"
    assert config.part1_grpc_port == 50051


def test_config_requires_database_url(monkeypatch):
    """A missing DATABASE_URL fails at startup."""
    monkeypatch.delenv("DATABASE_URL", raising=False)

    with pytest.raises(KeyError):
        Config.from_env()


def test_config_grpc_defaults(monkeypatch):
    """Part 3 serves gRPC on 50052 and finds Part 1 at part1:50051."""
    monkeypatch.setenv("DATABASE_URL", "postgresql://u:p@db/axis")
    for name in ("PART3_GRPC_PORT", "PART1_GRPC_HOST", "PART1_GRPC_PORT"):
        monkeypatch.delenv(name, raising=False)

    config = Config.from_env()

    assert config.grpc_port == 50052
    assert config.part1_grpc_host == "part1"
    assert config.part1_grpc_port == 50051


def test_config_reads_grpc_environment(monkeypatch):
    monkeypatch.setenv("DATABASE_URL", "postgresql://u:p@db/axis")
    monkeypatch.setenv("PART3_GRPC_PORT", "6000")
    monkeypatch.setenv("PART1_GRPC_HOST", "localhost")
    monkeypatch.setenv("PART1_GRPC_PORT", "6001")

    config = Config.from_env()

    assert config.grpc_port == 6000
    assert config.part1_grpc_host == "localhost"
    assert config.part1_grpc_port == 6001
