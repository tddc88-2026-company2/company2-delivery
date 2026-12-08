"""Explicit live configuration and camera-free replay."""

import asyncio
import json
import logging
import os
from unittest.mock import AsyncMock, Mock

import pytest

from config import Config


@pytest.fixture(autouse=True)
def clean_environment(monkeypatch):
    for key in tuple(os.environ):
        if key.startswith(("CAMERA", "PART1_GRPC", "DEMO_METADATA")):
            monkeypatch.delenv(key)


def camera():
    return {
        "host": "camera.example.test",
        "username": "operator",
        "password": "fixture",
    }


def test_single_camera_requires_credentials_and_defaults_to_tls(monkeypatch):
    for key, value in camera().items():
        monkeypatch.setenv("CAMERA_" + key.upper(), value)
    config = Config.from_env()
    assert config.cameras[0].verify_tls is True
    assert config.grpc_target == "part1:50051"


@pytest.mark.parametrize("field", ["host", "username", "password"])
@pytest.mark.parametrize("value", [None, "", " "])
def test_missing_credentials_fail_without_printing_values(
    monkeypatch, field, value
):
    entry = camera()
    entry[field] = value
    monkeypatch.setenv("CAMERAS_JSON", json.dumps([entry]))
    with pytest.raises(ValueError, match=field) as error:
        Config.from_env()
    assert "fixture" not in str(error.value)
    assert "operator" not in str(error.value)


@pytest.mark.parametrize(
    "value", ["{invalid", "{}", "[]", "null", '["invalid"]']
)
def test_invalid_json_never_falls_back(monkeypatch, value):
    for key, setting in camera().items():
        monkeypatch.setenv("CAMERA_" + key.upper(), setting)
    monkeypatch.setenv("CAMERAS_JSON", value)
    with pytest.raises(ValueError):
        Config.from_env()


def test_no_live_configuration_fails():
    with pytest.raises(ValueError, match="host"):
        Config.from_env()


def test_multiple_cameras_and_explicit_tls_opt_out(monkeypatch):
    monkeypatch.setenv(
        "CAMERAS_JSON",
        json.dumps(
            [
                {**camera(), "camera_id": "camera-a"},
                {**camera(), "camera_id": "camera-b", "verify_tls": False},
            ]
        ),
    )
    assert [c.verify_tls for c in Config.from_env().cameras] == [True, False]


@pytest.mark.parametrize(
    "field,value",
    [
        ("verify_tls", "invalid"),
        ("channel_id", 0),
        ("channel_id", 1.5),
        ("topic", ""),
    ],
)
def test_invalid_options_fail(monkeypatch, field, value):
    monkeypatch.setenv(
        "CAMERAS_JSON", json.dumps([{**camera(), field: value}])
    )
    with pytest.raises(ValueError):
        Config.from_env()


def test_replay_uses_grpc_settings_without_camera_configuration(monkeypatch):
    monkeypatch.setenv("PART1_GRPC_HOST", "localhost")
    monkeypatch.setenv("PART1_GRPC_PORT", "50052")
    monkeypatch.setenv("CAMERAS_JSON", "invalid")
    config = Config.from_env(require_cameras=False)
    assert config.cameras == []
    assert config.grpc_target == "localhost:50052"


def test_replay_entrypoint_does_not_require_camera_secrets(monkeypatch):
    import main

    monkeypatch.setenv("DEMO_METADATA_FILE", "/demo/metadata.json")
    client = Mock()
    monkeypatch.setattr(main, "GrpcClient", Mock(return_value=client))
    replay = AsyncMock(
        return_value={"observations_sent": 1, "track_ids": ["track"]}
    )
    monkeypatch.setattr(main, "replay", replay)
    monkeypatch.setattr(main, "load_dotenv", lambda: None)
    asyncio.run(main.async_main())
    replay.assert_awaited_once()
    client.close.assert_called_once()


def test_cameras_json_reads_each_camera_id(monkeypatch):
    ids = [
        "00000000-0000-0000-0000-0000000000c1",
        "00000000-0000-0000-0000-0000000000c2",
    ]
    monkeypatch.setenv(
        "CAMERAS_JSON",
        json.dumps([{**camera(), "camera_id": cid} for cid in ids]),
    )
    assert [c.camera_id for c in Config.from_env().cameras] == ids


def test_single_camera_reads_camera_id_env(monkeypatch):
    for key, value in camera().items():
        monkeypatch.setenv("CAMERA_" + key.upper(), value)
    monkeypatch.setenv("CAMERA_ID", "00000000-0000-0000-0000-0000000000c2")
    assert (
        Config.from_env().cameras[0].camera_id
        == "00000000-0000-0000-0000-0000000000c2"
    )


def test_missing_camera_id_is_empty(monkeypatch):
    monkeypatch.setenv("CAMERAS_JSON", json.dumps([camera()]))
    assert Config.from_env().cameras[0].camera_id == ""


def test_cameras_sharing_a_camera_id_refuse_to_start(monkeypatch):
    entry = {**camera(), "camera_id": "00000000-0000-0000-0000-0000000000c1"}
    monkeypatch.setenv("CAMERAS_JSON", json.dumps([entry, entry]))
    with pytest.raises(ValueError, match="0000000000c1"):
        Config.from_env()


def test_cameras_without_camera_id_log_a_warning(monkeypatch, caplog):
    monkeypatch.setenv(
        "CAMERAS_JSON",
        json.dumps(
            [
                {
                    **camera(),
                    "camera_id": "00000000-0000-0000-0000-0000000000c1",
                },
                {**camera(), "host": "other.example.test"},
            ]
        ),
    )
    with caplog.at_level(logging.WARNING):
        config = Config.from_env()
    assert len(config.cameras) == 2
    assert "other.example.test" in caplog.text


def test_single_camera_rtsp_url_from_env(monkeypatch):
    for key, value in camera().items():
        monkeypatch.setenv("CAMERA_" + key.upper(), value)
    monkeypatch.setenv("CAMERA_RTSP_URL", "rtsp://localhost:8554/cam")
    assert Config.from_env().cameras[0].rtsp_url == "rtsp://localhost:8554/cam"


def test_single_camera_ignores_mediamtx_camera1_url(monkeypatch):
    # CAMERA1_RTSP_URL is MediaMTX's camera1, which may be another
    # camera than CAMERA_HOST on channel 1.
    for key, value in camera().items():
        monkeypatch.setenv("CAMERA_" + key.upper(), value)
    monkeypatch.setenv("CAMERA1_RTSP_URL", "rtsp://192.0.2.91/other")
    assert Config.from_env().cameras[0].rtsp_url == ""


def test_json_camera_uses_camera_id_fallback_and_own_rtsp_url(monkeypatch):
    monkeypatch.setenv("CAMERA_ID", "00000000-0000-0000-0000-0000000000c1")
    monkeypatch.setenv("CAMERA1_RTSP_URL", "rtsp://192.0.2.91/other")
    monkeypatch.setenv("CAMERA_RTSP_URL", "rtsp://192.0.2.92/single")
    monkeypatch.setenv("CAMERAS_JSON", json.dumps([camera()]))
    config = Config.from_env()
    assert (
        config.cameras[0].camera_id == "00000000-0000-0000-0000-0000000000c1"
    )
    # Channel 1 without rtsp_url: built from its own host later, never
    # CAMERA1_RTSP_URL or the single camera's CAMERA_RTSP_URL.
    assert config.cameras[0].channel_id == 1
    assert config.cameras[0].rtsp_url == ""
    monkeypatch.setenv(
        "CAMERAS_JSON",
        json.dumps(
            [{**camera(), "rtsp_url": "rtsp://localhost:8554/explicit"}]
        ),
    )
    assert (
        Config.from_env().cameras[0].rtsp_url
        == "rtsp://localhost:8554/explicit"
    )


def test_cameras_json_multiple_missing_camera_id_raises(monkeypatch):
    monkeypatch.setenv("CAMERAS_JSON", json.dumps([camera(), camera()]))
    with pytest.raises(
        ValueError, match="Multiple cameras in CAMERAS_JSON are missing"
    ):
        Config.from_env()


def test_cameras_json_default_and_explicit_camera_id_collision_raises(
    monkeypatch,
):
    shared_id = "00000000-0000-0000-0000-0000000000c1"
    monkeypatch.setenv("CAMERA_ID", shared_id)
    monkeypatch.setenv(
        "CAMERAS_JSON",
        json.dumps([camera(), {**camera(), "camera_id": shared_id}]),
    )
    with pytest.raises(ValueError, match="Duplicate camera_id"):
        Config.from_env()


# ============== Developer stream ========================
def test_developer_stream_is_off_by_default(monkeypatch):
    monkeypatch.delenv("DEVELOPER_STREAM_PORT", raising=False)
    monkeypatch.delenv("DEVELOPER_CAMERA_STREAMING_ENABLED", raising=False)

    config = Config.from_env(require_cameras=False)

    assert config.developer_stream_port is None
    assert config.developer_streaming_enabled is False


def test_developer_stream_settings_from_environment(monkeypatch):
    monkeypatch.setenv("DEVELOPER_STREAM_PORT", "8090")
    monkeypatch.setenv("DEVELOPER_CAMERA_STREAMING_ENABLED", "true")

    config = Config.from_env(require_cameras=False)

    assert config.developer_stream_port == 8090
    assert config.developer_streaming_enabled is True
