"""Configuration for Part 3 FastAPI service."""

import logging
import os
from dataclasses import dataclass

logger = logging.getLogger(__name__)

# The Claude API's effort levels. CLAUDE_EFFORT must be one of them.
CLAUDE_EFFORTS = ("low", "medium", "high", "xhigh", "max")


def _first_env(*names: str) -> str:
    """The first of names that is set and not blank, stripped."""
    for name in names:
        value = os.getenv(name, "").strip()
        if value:
            return value
    return ""


# How often Part 1 stores the box of a still object anyway, from the
# track_positions contract in docs/system/influxdb-schema.md.
POSITION_HEARTBEAT_MS = 1000


def max_box_gap_ms(position_sample_hz: float) -> int:
    """The longest gap between two stored boxes of an object still seen.

    Part 1 stores at most position_sample_hz boxes per second per track,
    and a still object's box every POSITION_HEARTBEAT_MS, so for an
    object that is seen the gap is at most the longer of the two. A
    longer gap means the object was not seen, and the browser draws no
    box there (U3-34-09).
    """
    if position_sample_hz <= 0:
        return POSITION_HEARTBEAT_MS
    return max(POSITION_HEARTBEAT_MS, round(1000 / position_sample_hz))


@dataclass(frozen=True)
class AiSettings:
    """Which AI service Part 3 asks, and how (AD-15, T3-12).

    The AI features are off when api_key is empty. provider picks the
    client in services/ai (the one place that lists the providers);
    everything else is configuration, so switching model or provider
    needs no code change. The claude_* settings are read only by the
    Claude client.
    """

    provider: str = "anthropic"
    api_key: str = ""
    # Empty: the provider's default model.
    model: str = ""
    # The model for day summaries (T3-30). Empty: model, or the
    # provider's default for light text tasks.
    summary_model: str = ""
    # The model for threshold changes and questions in plain language
    # (T3-29). Empty: model, or the provider's balanced default.
    baseline_model: str = ""
    # Empty: the provider's own API.
    base_url: str = ""
    timeout_seconds: float = 100.0
    claude_effort: str = "high"
    # "default" lets the Claude API retry a declined request on a
    # fallback model. Empty turns it off, for models without
    # server-side fallbacks.
    claude_fallback: str = "default"

    @property
    def enabled(self) -> bool:
        return bool(self.api_key)

    @classmethod
    def from_env(cls) -> "AiSettings":
        defaults = cls()
        effort = os.getenv("CLAUDE_EFFORT", defaults.claude_effort)
        effort = effort.strip().lower()
        if effort not in CLAUDE_EFFORTS:
            logger.warning(
                "CLAUDE_EFFORT=%r is not one of %s; using %r",
                effort,
                ", ".join(CLAUDE_EFFORTS),
                defaults.claude_effort,
            )
            effort = defaults.claude_effort
        raw_timeout = os.getenv(
            "AI_TIMEOUT_SECONDS", str(defaults.timeout_seconds)
        )
        try:
            timeout = float(raw_timeout)
            if timeout <= 0:
                raise ValueError
        except ValueError:
            logger.warning(
                "AI_TIMEOUT_SECONDS=%r is not a positive number; using %s",
                raw_timeout,
                defaults.timeout_seconds,
            )
            timeout = defaults.timeout_seconds
        return cls(
            provider=_first_env("AI_PROVIDER").lower() or defaults.provider,
            # ANTHROPIC_API_KEY also works: the Claude SDK's own name.
            api_key=_first_env("AI_API_KEY", "ANTHROPIC_API_KEY"),
            model=_first_env("AI_MODEL"),
            summary_model=_first_env("AI_SUMMARY_MODEL"),
            baseline_model=_first_env("AI_BASELINE_MODEL"),
            base_url=_first_env("AI_BASE_URL"),
            timeout_seconds=timeout,
            claude_effort=effort,
            claude_fallback=os.getenv(
                "CLAUDE_FALLBACK", defaults.claude_fallback
            ).strip(),
        )


@dataclass(frozen=True)
class InfluxSettings:
    """Where Part 3 reads stored bounding boxes (T3-34, AD-17).

    Part 3 only queries InfluxDB, so the token should be a read-only one
    for the bucket. Without all four values the markings in an anomaly's
    video are off and the video plays as before.
    """

    url: str = ""
    token: str = ""
    org: str = ""
    bucket: str = ""

    @property
    def enabled(self) -> bool:
        return bool(self.url and self.token and self.org and self.bucket)

    @classmethod
    def from_env(cls) -> "InfluxSettings":
        return cls(
            url=_first_env("INFLUXDB_URL"),
            # PART3_INFLUXDB_TOKEN is the read-only token. Without one
            # the shared INFLUXDB_TOKEN is used, as in development.
            token=_first_env("PART3_INFLUXDB_TOKEN", "INFLUXDB_TOKEN"),
            org=_first_env("INFLUXDB_ORG"),
            bucket=_first_env("INFLUXDB_BUCKET"),
        )


@dataclass
class Config:
    database_url: str
    # Port of Part 3's gRPC server, which serves ZoneConfigProvider.
    grpc_port: int
    # Part 1's gRPC server, which serves ZoneConfigService.
    part1_grpc_host: str
    part1_grpc_port: int
    clip_padding_seconds: int = 5
    # The AI service, for AI zone suggestions (T3-12).
    ai: AiSettings = AiSettings()
    # InfluxDB, for the markings in an anomaly's video (T3-34).
    influx: InfluxSettings = InfluxSettings()
    # Added to the time of each stored box before it is placed in the
    # clip, in milliseconds. Positive draws the boxes later in the
    # video. For a camera whose metadata and video clocks differ.
    overlay_time_offset_ms: int = 0
    # The longest gap between two stored boxes of an object still seen,
    # from Part 1's POSITION_SAMPLE_HZ. The browser uses it to tell a
    # still object from one that is gone (U3-34-09).
    overlay_max_box_gap_ms: int = max_box_gap_ms(5)
    # Zoom and focus of the cameras from the dashboard (T1-21). Off by
    # default: ingestion must have it turned on too.
    camera_optics_enabled: bool = False

    @classmethod
    def from_env(cls) -> "Config":
        raw_padding = os.getenv("CLIP_PADDING_SECONDS", "5")
        try:
            padding = max(0, int(raw_padding))
        except ValueError:
            padding = 5
        raw_offset = os.getenv("OVERLAY_TIME_OFFSET_MS", "0")
        try:
            offset = int(raw_offset)
        except ValueError:
            logger.warning(
                "OVERLAY_TIME_OFFSET_MS=%r is not a whole number; using 0",
                raw_offset,
            )
            offset = 0
        # The variable Part 1 reads; both must be given the same value.
        raw_hz = os.getenv("POSITION_SAMPLE_HZ", "5")
        try:
            sample_hz = float(raw_hz)
            if sample_hz < 0:
                raise ValueError
        except ValueError:
            logger.warning(
                "POSITION_SAMPLE_HZ=%r is not a number of 0 or more; using 5",
                raw_hz,
            )
            sample_hz = 5.0
        return cls(
            database_url=os.environ["DATABASE_URL"],
            grpc_port=int(os.getenv("PART3_GRPC_PORT", "50052")),
            part1_grpc_host=os.getenv("PART1_GRPC_HOST", "part1"),
            part1_grpc_port=int(os.getenv("PART1_GRPC_PORT", "50051")),
            clip_padding_seconds=padding,
            ai=AiSettings.from_env(),
            influx=InfluxSettings.from_env(),
            overlay_time_offset_ms=offset,
            overlay_max_box_gap_ms=max_box_gap_ms(sample_hz),
            camera_optics_enabled=os.getenv(
                "CAMERA_OPTICS_ENABLED", "false"
            ).lower()
            == "true",
        )
