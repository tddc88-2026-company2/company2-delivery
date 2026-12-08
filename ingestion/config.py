"""Configuration for the ingestion service.

All values come from environment variables; no secrets are hardcoded.
Copy .env.example to .env and fill in values before running locally.
"""

import json
import logging
import os
from collections import Counter
from dataclasses import dataclass

logger = logging.getLogger(__name__)


@dataclass
class CameraConfig:
    host: str
    username: str
    password: str
    verify_tls: bool
    channel_id: int
    topic: str
    camera_id: str = ""
    rtsp_url: str = ""


@dataclass
class Config:
    cameras: list[CameraConfig]

    # Part 1 gRPC target
    part1_grpc_host: str
    part1_grpc_port: int
    enable_video_stream: bool = False
    # Port for the developer stream receiver. None runs the
    # usual camera or replay ingestion instead.
    developer_stream_port: int | None = None
    # Staging only. When false, the receiver rejects every session.
    developer_streaming_enabled: bool = False
    # Follow AXIS Image Health Analytics on every camera (story T1-19).
    camera_health_enabled: bool = True
    # Follow the Sound Pressure Level of every camera (story T1-20).
    # Periods less than sound_merge_seconds apart are one sound, and a
    # sound is sent after sound_max_length_seconds at the latest.
    sound_level_enabled: bool = True
    sound_merge_seconds: float = 5.0
    sound_max_length_seconds: float = 30.0
    # Apply the zoom and focus set from the dashboard to each camera and
    # report each camera's optics (story T1-21). Off by default: it uses
    # the camera account's administrator rights to move the lens.
    camera_optics_enabled: bool = False

    @property
    def grpc_target(self) -> str:
        return f"{self.part1_grpc_host}:{self.part1_grpc_port}"

    @classmethod
    def from_env(cls, *, require_cameras: bool = True) -> "Config":
        cameras = []
        if require_cameras:
            cameras_json = os.environ.get("CAMERAS_JSON")
            if cameras_json:
                try:
                    entries = json.loads(cameras_json)
                except json.JSONDecodeError:
                    raise ValueError(
                        "CAMERAS_JSON must be a valid JSON array"
                    ) from None
                if not isinstance(entries, list) or not entries:
                    raise ValueError(
                        "CAMERAS_JSON must be a nonempty camera array"
                    )
            else:
                entries = [
                    {
                        "host": os.getenv("CAMERA_HOST"),
                        "username": os.getenv("CAMERA_USERNAME"),
                        "password": os.getenv("CAMERA_PASSWORD"),
                        "camera_id": os.getenv("CAMERA_ID", ""),
                        "verify_tls": os.getenv("CAMERA_VERIFY_TLS", "true"),
                        "channel_id": os.getenv("CAMERA_CHANNEL_ID", "1"),
                        "rtsp_url": os.getenv("CAMERA_RTSP_URL", ""),
                        "topic": os.getenv(
                            "CAMERA_TOPIC", "com.axis.scene.frame.v1"
                        ),
                    }
                ]
            missing_ids = sum(
                1
                for entry in entries
                if isinstance(entry, dict) and not entry.get("camera_id")
            )
            if missing_ids > 1:
                raise ValueError(
                    "Multiple cameras in CAMERAS_JSON are missing camera_id; "
                    "each camera must specify a unique camera_id"
                )
            cameras = [parse_camera(entry) for entry in entries]
            _check_camera_ids(cameras)
        return cls(
            cameras=cameras,
            part1_grpc_host=os.getenv("PART1_GRPC_HOST", "part1"),
            part1_grpc_port=int(os.getenv("PART1_GRPC_PORT", "50051")),
            enable_video_stream=os.getenv(
                "ENABLE_VIDEO_STREAM", "false"
            ).lower()
            == "true",
            developer_stream_port=(
                int(os.environ["DEVELOPER_STREAM_PORT"])
                if os.getenv("DEVELOPER_STREAM_PORT")
                else None
            ),
            developer_streaming_enabled=os.getenv(
                "DEVELOPER_CAMERA_STREAMING_ENABLED", "false"
            ).lower()
            == "true",
            camera_health_enabled=os.getenv(
                "CAMERA_HEALTH_ENABLED", "true"
            ).lower()
            == "true",
            sound_level_enabled=os.getenv(
                "SOUND_LEVEL_ENABLED", "true"
            ).lower()
            == "true",
            sound_merge_seconds=_seconds(
                "SOUND_MERGE_SECONDS", 5.0, zero=True
            ),
            sound_max_length_seconds=_seconds(
                "SOUND_MAX_LENGTH_SECONDS", 30.0
            ),
            camera_optics_enabled=os.getenv(
                "CAMERA_OPTICS_ENABLED", "false"
            ).lower()
            == "true",
        )


def _seconds(name: str, default: float, zero: bool = False) -> float:
    """A duration in seconds from the environment variable name. It must
    be positive, or also 0 when zero is True."""
    raw = os.getenv(name)
    if raw is None or not raw.strip():
        return default
    try:
        value = float(raw)
    except ValueError:
        raise ValueError(f"{name} must be a number of seconds") from None
    if value != value or value in (float("inf"), float("-inf")):
        raise ValueError(f"{name} must be a number of seconds")
    if value < 0 or (value == 0 and not zero):
        limit = "0 or more" if zero else "more than 0"
        raise ValueError(f"{name} must be {limit} seconds")
    return value


def parse_camera(entry):
    if not isinstance(entry, dict):
        raise ValueError("Each camera must be a configuration object")
    for field in ("host", "username", "password"):
        value = entry.get(field)
        if not isinstance(value, str) or not value.strip():
            raise ValueError(f"Camera configuration requires nonempty {field}")
    tls = entry.get("verify_tls", True)
    if not isinstance(tls, (bool, str)) or str(tls).lower() not in (
        "true",
        "false",
    ):
        raise ValueError("Camera verify_tls must be true or false")
    channel = entry.get("channel_id", 1)
    try:
        if (
            isinstance(channel, bool)
            or int(channel) < 1
            or str(int(channel)) != str(channel)
        ):
            raise ValueError
        channel = int(channel)
    except (ValueError, TypeError, OverflowError):
        raise ValueError(
            "Camera channel_id must be a positive integer"
        ) from None
    topic = entry.get("topic", "com.axis.scene.frame.v1")
    if not isinstance(topic, str) or not topic.strip():
        raise ValueError("Camera topic must be nonempty")
    return CameraConfig(
        host=entry["host"],
        username=entry["username"],
        password=entry["password"],
        verify_tls=str(tls).lower() == "true",
        channel_id=channel,
        topic=topic,
        camera_id=str(entry.get("camera_id") or os.getenv("CAMERA_ID", "")),
        # Only the camera's own URL: CAMERA<n>_RTSP_URL names MediaMTX's
        # camera n, not channel n, so it could be another camera.
        rtsp_url=entry.get("rtsp_url") or "",
    )


def _check_camera_ids(cameras: list[CameraConfig]) -> None:
    """Stop cameras from silently sharing one camera ID.

    Cameras share channel IDs, so two cameras with the same ID, or
    without one, get their tracks and anomalies mixed downstream.
    """
    counts = Counter(c.camera_id for c in cameras if c.camera_id)
    shared = sorted(cid for cid, n in counts.items() if n > 1)
    if shared:
        raise ValueError(
            f"Duplicate camera_id in CAMERAS_JSON: {', '.join(shared)}"
        )

    missing = [c.host for c in cameras if not c.camera_id]
    if len(cameras) > 1 and missing:
        logger.warning(
            "Cameras without camera_id: %s. Their observations "
            "cannot be told apart from other cameras on the same "
            "channel.",
            ", ".join(missing),
        )
