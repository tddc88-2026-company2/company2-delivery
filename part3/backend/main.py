"""Part 3 — FastAPI REST API service.

Exposes PostgreSQL analytics endpoints for baselines and anomalies,
including saving anomalies and adding notes.
"""

import asyncio
import logging
import os
import sys
import time as time_mod
from contextlib import asynccontextmanager
from datetime import date, datetime, time, timezone
from typing import Annotated, AsyncGenerator, List, Literal
from uuid import UUID

from dotenv import load_dotenv
import grpc
from fastapi import (
    Depends,
    FastAPI,
    HTTPException,
    Query,
    Request,
    WebSocket,
    WebSocketDisconnect,
)
from fastapi.responses import JSONResponse, Response, StreamingResponse
from pydantic import ValidationError
from starlette.datastructures import Headers
from starlette.status import WS_1008_POLICY_VIOLATION
from repositories.mediamtx_repo import get_camera_paths
from repositories.axis_snapshot import (
    get_snapshot,
    snapshot_configured,
    snapshot_upstream,
    upstream_has_snapshot,
)
from repositories.camera_config import camera_labels, configured_cameras
from repositories.track_positions import TrackPositionsRepo
from services.video_service_client import VideoServiceClient

from anomaly_feed import AnomalyFeed, origin_allowed
from camera_health import CameraHealthMonitor
from camera_optics import CameraOpticsLink, ViewChanges
from domain.camera_optics import (
    CameraOpticsOut,
    FocusIn,
    ZoomIn,
    is_pending,
    zoom_unchanged,
)
from config import Config
from domain.models import (
    AnomalyCount,
    AnomalyDetail,
    AnomalyComment,
    AnomalyHourlyCount,
    CommentCreate,
    AnomalyRecord,
    BaselineRecord,
    CameraHealth,
    CameraHealthNotifications,
    CameraHealthOverview,
    CameraHealthPeriod,
    DaySummaryOut,
    DaySummaryState,
    EventDetail,
    EventRecord,
    HealthResponse,
    HourlyCount,
    OverlayTrack,
    OverlayLine,
    OverlayZone,
    SavedLine,
    SavedZone,
    VideoOverlay,
    ZoneSuggestionsOut,
)
from domain.baseline_selector import BaselineSelector
from domain.statistics import Statistics, WhatIfResult, check_period
from domain.threshold_rules import (
    ActiveRule,
    RuleCount,
    ThresholdChange,
    ThresholdChangeError,
    ThresholdChangeResult,
    ThresholdPreview,
)
from domain.zone_input import LineSaveList, ZoneSaveList
from domain.zone_save import (
    ChannelChangedError,
    DuplicateIdError,
    UnknownCameraChannelError,
    UnknownCameraError,
    UnknownIdError,
)
from repositories.postgres_repo import PostgresRepo
from services.baseline_assistant import (
    AssistantError,
    AssistantRequest,
    AssistantResult,
    BaselineAssistant,
)
from services.day_summary import DaySummarizer, DaySummary, DaySummaryError
from transmuxer import StreamTransmuxer
from video_client import VideoClient
from services.zone_suggestions import ZoneSuggester, ZoneSuggestionError
from zone_config import ZoneConfigPusher, ZoneConfigProvider, start_server

# --------------------------------------------------------------------
# Logging
# --------------------------------------------------------------------
logging.basicConfig(
    level=logging.INFO,
    format="%(asctime)s %(levelname)-8s %(name)s — %(message)s",
    handlers=[logging.StreamHandler(sys.stdout)],
)
logger = logging.getLogger(__name__)

# --------------------------------------------------------------------
# App state (populated in lifespan)
# --------------------------------------------------------------------
load_dotenv()
config = Config.from_env()

pg_repo: PostgresRepo | None = None
# Reads stored bounding boxes from InfluxDB (T3-34). None when InfluxDB
# is not configured: the anomaly videos then play without markings.
positions_repo: TrackPositionsRepo | None = (
    TrackPositionsRepo(config.influx) if config.influx.enabled else None
)
anomaly_feed = AnomalyFeed(lambda: pg_repo)
# Sends zones and lines to Part 1. Endpoints that create, change or
# remove a zone or line call zone_config_pusher.notify_changed().
zone_config_pusher: ZoneConfigPusher | None = None
# Live video from Part 1 for /ws/video.
video_client: VideoClient | None = None
# Follows the cameras' image health from Part 1 (story T1-19).
camera_health_monitor: CameraHealthMonitor | None = None
# Sends the zoom and focus set from the dashboard to Part 1 and follows
# the cameras' actual optics (story T1-21); None while turned off.
camera_optics_link: CameraOpticsLink | None = None
camera_view_changes: ViewChanges | None = None
# Suggests zones from a camera image with the configured AI service
# (T3-12, services/ai); off without AI_API_KEY.
zone_suggester = ZoneSuggester(config.ai)
# Summarizes a start page day with the AI service (T3-30); off without
# AI_API_KEY.
day_summarizer = DaySummarizer(config.ai)
# Turns threshold changes and questions in plain language into
# proposals and answers (T3-29); off without AI_API_KEY.
baseline_assistant = BaselineAssistant(config.ai)


async def load_zone_config():
    """All active zones and lines; raises if PostgreSQL is not ready."""
    if pg_repo is None:
        raise RuntimeError("PostgreSQL is not connected")
    return await pg_repo.get_zone_config()


def snapshots_enabled():
    return os.getenv("CAMERA_SNAPSHOTS_ENABLED", "true").lower() == "true"


video_service_client = VideoServiceClient()


@asynccontextmanager
async def lifespan(app: FastAPI) -> AsyncGenerator:
    global pg_repo, zone_config_pusher, camera_health_monitor, video_client
    global camera_optics_link, camera_view_changes
    logger.info("Part 3 starting up")
    pg_repo = await PostgresRepo.connect(
        config.database_url, configured_camera_labels()
    )
    logger.info("Repositories ready")
    grpc_server, grpc_port = await start_server(
        ZoneConfigProvider(load_zone_config), config.grpc_port
    )
    logger.info("Serving ZoneConfigProvider on gRPC port %d", grpc_port)
    zone_config_pusher = ZoneConfigPusher.connect(
        load_zone_config, f"{config.part1_grpc_host}:{config.part1_grpc_port}"
    )
    zone_config_pusher.notify_changed()
    camera_health_monitor = CameraHealthMonitor.connect(
        lambda: pg_repo, f"{config.part1_grpc_host}:{config.part1_grpc_port}"
    )
    camera_health_monitor.start()
    video_client = VideoClient(config.part1_grpc_host, config.part1_grpc_port)
    await video_client.connect()
    logger.info("VideoClient connected to Part 1")
    if config.camera_optics_enabled:
        camera_view_changes = ViewChanges(
            pg_repo.get_camera_optics,
            pg_repo.get_recorded_zoom,
            pg_repo.add_view_change,
        )
        camera_optics_link = CameraOpticsLink.connect(
            pg_repo.get_all_camera_optics,
            f"{config.part1_grpc_host}:{config.part1_grpc_port}",
            on_actual=camera_view_changes.check,
        )
        camera_optics_link.start()
    yield
    logger.info("Part 3 shutting down")
    if camera_optics_link is not None:
        await camera_optics_link.close()
    await camera_health_monitor.close()
    await zone_config_pusher.close()
    await grpc_server.stop(grace=1)
    if pg_repo:
        await pg_repo.close()
    video_service_client.close()
    if video_client:
        await video_client.close()


def configured_camera_labels():
    """DASHBOARD_CAMERAS_JSON names and locations for the anomaly views.

    An invalid configuration gives {}: the anomaly views then show the
    cameras table's names, and GET /cameras reports the error.
    """
    try:
        return camera_labels(configured_cameras())
    except Exception:
        logger.exception("Could not read camera names from the configuration")
        return {}


app = FastAPI(
    title="Axis Camera Analytics API",
    description="API for baselines and anomalies.",
    version="0.1.0",
    lifespan=lifespan,
)


# Methods that change something. Browsers send a POST without a body,
# or with a form body, from another site without asking first (no CORS
# preflight), with the visitor's saved login; only the answer is hidden.
UNSAFE_METHODS = frozenset({"POST", "PUT", "PATCH", "DELETE"})


class CrossSiteWriteGuard:
    """Refuse, with 403, a write sent by a page on another host.

    The same Origin check as the WebSockets; requests without Origin,
    such as curl, scripts and tests, are let through.
    """

    def __init__(self, app) -> None:
        self.app = app

    async def __call__(self, scope, receive, send) -> None:
        if (
            scope["type"] == "http"
            and scope["method"] in UNSAFE_METHODS
            and not origin_allowed(Headers(scope=scope))
        ):
            logger.warning(
                "Refused a cross-site %s %s", scope["method"], scope["path"]
            )
            response = JSONResponse(
                status_code=403, content={"detail": "Cross-site request"}
            )
            await response(scope, receive, send)
            return
        await self.app(scope, receive, send)


app.add_middleware(CrossSiteWriteGuard)


# --------------------------------------------------------------------
# Endpoints
# --------------------------------------------------------------------


@app.get("/health", response_model=HealthResponse, tags=["health"])
async def health() -> HealthResponse:
    """Liveness check."""
    return HealthResponse(
        status="ok",
        service="part3",
        timestamp=datetime.now(tz=timezone.utc),
    )


TimeOfDay = Annotated[
    str | None, Query(pattern=r"^([01][0-9]|2[0-3]):[0-5][0-9]$")
]

# An event type filter; it must fit the database's smallint.
EventTypeId = Annotated[int | None, Query(ge=0, le=32767)]


def _anomaly_filters(
    camera_id: UUID | None,
    location: str | None,
    event_type_id: int | None,
    anomaly_type: str | None,
    start_time: datetime | None,
    end_time: datetime | None,
    start_time_of_day: str | None,
    end_time_of_day: str | None,
    zone_id: UUID | None,
) -> dict:
    """Check the filters shared by the anomaly list and hourly counts.

    Returns them as repository arguments; raises HTTP 422 if invalid.
    """
    if (start_time_of_day is None) != (end_time_of_day is None):
        raise HTTPException(
            status_code=422,
            detail=(
                "start_time_of_day and end_time_of_day "
                "must be provided together"
            ),
        )
    if (
        start_time
        and end_time
        and (start_time.tzinfo is None) != (end_time.tzinfo is None)
    ):
        # A naive and an aware time cannot be compared.
        raise HTTPException(
            status_code=422,
            detail=(
                "start_time and end_time must both have a time zone "
                "or both have none"
            ),
        )
    if start_time and end_time and start_time > end_time:
        raise HTTPException(
            status_code=422,
            detail="start_time must be before or equal to end_time",
        )
    return {
        "camera_id": camera_id,
        "location": location,
        "event_type_id": event_type_id,
        "anomaly_type": anomaly_type,
        "start_time": start_time,
        "end_time": end_time,
        "start_time_of_day": (
            time.fromisoformat(start_time_of_day)
            if start_time_of_day
            else None
        ),
        "end_time_of_day": (
            time.fromisoformat(end_time_of_day) if end_time_of_day else None
        ),
        "zone_id": zone_id,
    }


@app.get("/anomalies", response_model=List[AnomalyRecord], tags=["analytics"])
async def get_anomalies(
    limit: int = Query(default=50, ge=1, le=500),
    offset: int = Query(default=0, ge=0),
    camera_id: UUID | None = None,
    location: str | None = None,
    event_type_id: EventTypeId = None,
    anomaly_type: str | None = None,
    start_time: datetime | None = None,
    end_time: datetime | None = None,
    saved: bool | None = None,
    start_time_of_day: TimeOfDay = None,
    end_time_of_day: TimeOfDay = None,
    zone_id: UUID | None = None,
    order: Literal["desc", "asc"] = "desc",
) -> List[AnomalyRecord]:
    """Return anomaly records from PostgreSQL, newest first by default.

    order=asc returns them oldest first (U3-20-01).
    """
    filters = _anomaly_filters(
        camera_id,
        location,
        event_type_id,
        anomaly_type,
        start_time,
        end_time,
        start_time_of_day,
        end_time_of_day,
        zone_id,
    )
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        return await pg_repo.get_anomalies(
            limit=limit, offset=offset, saved=saved, order=order, **filters
        )
    except Exception:
        logger.exception("Could not retrieve anomalies")
        raise HTTPException(status_code=503, detail="Could not load anomalies")


# Declared before /anomalies/{anomaly_id}, which would also match it.
@app.get(
    "/anomalies/hourly-counts",
    response_model=List[AnomalyHourlyCount],
    tags=["analytics"],
)
async def get_anomaly_hourly_counts(
    day: Annotated[date, Query(alias="date")],
    camera_id: UUID | None = None,
    location: str | None = None,
    event_type_id: EventTypeId = None,
    anomaly_type: str | None = None,
    start_time: datetime | None = None,
    end_time: datetime | None = None,
    start_time_of_day: TimeOfDay = None,
    end_time_of_day: TimeOfDay = None,
    zone_id: UUID | None = None,
) -> List[AnomalyHourlyCount]:
    """Return the number of anomalies in each hour, 00–23, of a date.

    Hours are Europe/Stockholm hours, and hours without anomalies are 0.
    Each hour also counts its anomalies per severity, high, medium and
    low, as GET /anomalies gives them. Takes the same filters as
    GET /anomalies.
    """
    filters = _anomaly_filters(
        camera_id,
        location,
        event_type_id,
        anomaly_type,
        start_time,
        end_time,
        start_time_of_day,
        end_time_of_day,
        zone_id,
    )
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        return await pg_repo.get_hourly_counts(day, **filters)
    except Exception:
        logger.exception("Could not count anomalies per hour of %s", day)
        raise HTTPException(
            status_code=503, detail="Could not load anomaly counts"
        )


def _day_summary_out(summary: DaySummary) -> DaySummaryOut:
    return DaySummaryOut(
        date=summary.date,
        title=summary.title,
        so_far=summary.so_far,
        until=summary.until,
        quiet=summary.quiet,
        points=summary.points,
        model=summary.model,
        created_at=summary.created_at,
    )


@app.get("/day-summary", response_model=DaySummaryState, tags=["analytics"])
async def get_day_summary(
    day: Annotated[date, Query(alias="date")],
) -> DaySummaryState:
    """Whether AI day summaries are on, and a day's summary (T3-30).

    summary is the stored summary of a finished day, or today's from
    the last minute; otherwise null, and POST /day-summary makes one.
    available is false without AI_API_KEY, and the start page then
    hides its button (U3-30-06).
    """
    if not day_summarizer.enabled:
        return DaySummaryState(available=False)
    recent = day_summarizer.recent(day.isoformat())
    if recent is not None:
        return DaySummaryState(
            available=True, summary=_day_summary_out(recent)
        )
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        stored = await pg_repo.get_day_summary(day)
    except Exception:
        logger.exception("Could not load the day summary of %s", day)
        raise HTTPException(
            status_code=503, detail="Could not load the day summary"
        )
    if stored is None:
        return DaySummaryState(available=True)
    summary = DaySummary.from_stored(
        stored["summary"], stored["model"], stored["created_at"]
    )
    return DaySummaryState(available=True, summary=_day_summary_out(summary))


@app.post("/day-summary", response_model=DaySummaryOut, tags=["analytics"])
async def make_day_summary(
    day: Annotated[date, Query(alias="date")],
) -> DaySummaryOut:
    """Summarize a Europe/Stockholm day with AI (T3-30).

    Part 3 counts the day's facts and the AI puts them into a few
    points, which are checked against the facts. A finished day's
    summary is stored and replaces the one before; today's covers the
    day so far. A day is summarized at most once a minute: within that
    minute the latest summary is returned, or 429 if there is none.
    Only counts, times and the names of cameras, zones and types are
    sent to the AI (U3-30-07).
    """
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        summary = await day_summarizer.summarize(
            pg_repo, day, datetime.now(timezone.utc)
        )
    except DaySummaryError as error:
        raise HTTPException(status_code=error.status, detail=error.message)
    except ValueError as error:
        raise HTTPException(status_code=400, detail=str(error))
    except Exception:
        logger.exception("Could not summarize %s", day)
        raise HTTPException(
            status_code=503, detail="Could not summarize the day"
        )
    return _day_summary_out(summary)


# Declared before /anomalies/{anomaly_id}, which would also match it.
@app.get("/anomalies/count", response_model=AnomalyCount, tags=["analytics"])
async def count_anomalies(
    camera_id: UUID | None = None,
    location: str | None = None,
    event_type_id: EventTypeId = None,
    anomaly_type: str | None = None,
    start_time: datetime | None = None,
    end_time: datetime | None = None,
    saved: bool | None = None,
    start_time_of_day: TimeOfDay = None,
    end_time_of_day: TimeOfDay = None,
    zone_id: UUID | None = None,
) -> AnomalyCount:
    """Return how many anomalies match the filters, on all pages.

    Takes the same filters as GET /anomalies, so the total agrees with
    the pages it returns (U3-19-01, U3-19-02).
    """
    filters = _anomaly_filters(
        camera_id,
        location,
        event_type_id,
        anomaly_type,
        start_time,
        end_time,
        start_time_of_day,
        end_time_of_day,
        zone_id,
    )
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        total = await pg_repo.count_anomalies(saved=saved, **filters)
    except Exception:
        logger.exception("Could not count anomalies")
        raise HTTPException(
            status_code=503, detail="Could not count anomalies"
        )
    return AnomalyCount(total=total)


@app.get("/anomalies/filter-options", tags=["analytics"])
async def get_anomaly_filter_options(
    camera_id: UUID | None = None,
    zone_id: UUID | None = None,
    event_type_id: EventTypeId = None,
    location: str | None = None,
    saved: bool = False,
    refresh: bool = False,
):
    """Return filter options available in anomaly data.

    The selected camera (or location), zone and event type narrow the
    options after them, so the Event log only offers values that can
    match. saved=true offers only values of saved anomalies, for the
    Saved page (U3-20-06). refresh=true reads the options again instead
    of reusing them for up to a minute, as a link to a camera or
    type that may be newer than them asks.
    """
    if pg_repo is None:
        raise HTTPException(
            status_code=503,
            detail="PostgreSQL repository not ready",
        )

    try:
        return await pg_repo.get_anomaly_filter_options(
            camera_id=camera_id,
            zone_id=zone_id,
            event_type_id=event_type_id,
            location=location,
            saved=saved,
            refresh=refresh,
        )
    except Exception:
        logger.exception("Could not retrieve anomaly filter options")
        raise HTTPException(
            status_code=503,
            detail="Could not load anomaly filter options",
        )


@app.get(
    "/anomalies/{anomaly_id}", response_model=AnomalyDetail, tags=["analytics"]
)
async def get_anomaly(anomaly_id: UUID) -> AnomalyDetail:
    """Return one anomaly with the supporting data of its event."""
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        anomaly = await pg_repo.get_anomaly(anomaly_id)
    except Exception:
        logger.exception("Could not retrieve anomaly %s", anomaly_id)
        raise HTTPException(status_code=503, detail="Could not load anomaly")
    if anomaly is None:
        raise HTTPException(status_code=404, detail="Anomaly not found")
    return anomaly


def _require_repo() -> PostgresRepo:
    """Return the ready PostgreSQL repository or raise HTTP 503."""
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    return pg_repo


@app.get("/events", response_model=List[EventRecord], tags=["analytics"])
async def get_events(
    limit: int = Query(default=50, ge=1, le=500),
    offset: int = Query(default=0, ge=0),
    camera_id: UUID | None = None,
    location: str | None = None,
    event_type_id: EventTypeId = None,
    anomaly_type: str | None = None,
    start_time: datetime | None = None,
    end_time: datetime | None = None,
    saved: bool | None = None,
    start_time_of_day: TimeOfDay = None,
    end_time_of_day: TimeOfDay = None,
    zone_id: UUID | None = None,
    order: Literal["desc", "asc"] = "desc",
) -> List[EventRecord]:
    """Return evaluated events (anomalies and normal events)."""
    filters = _anomaly_filters(
        camera_id,
        location,
        event_type_id,
        anomaly_type,
        start_time,
        end_time,
        start_time_of_day,
        end_time_of_day,
        zone_id,
    )
    repo = _require_repo()
    try:
        return await repo.get_events(
            limit=limit, offset=offset, saved=saved, order=order, **filters
        )
    except Exception:
        logger.exception("Could not retrieve events")
        raise HTTPException(status_code=503, detail="Could not load events")


# Declared before /events/{event_id}, which would also match it.
@app.get(
    "/events/hourly-counts",
    response_model=List[HourlyCount],
    tags=["analytics"],
)
async def get_event_hourly_counts(
    day: Annotated[date, Query(alias="date")],
    camera_id: UUID | None = None,
    location: str | None = None,
    event_type_id: EventTypeId = None,
    anomaly_type: str | None = None,
    start_time: datetime | None = None,
    end_time: datetime | None = None,
    start_time_of_day: TimeOfDay = None,
    end_time_of_day: TimeOfDay = None,
    zone_id: UUID | None = None,
) -> List[HourlyCount]:
    """Return the number of evaluated events per Stockholm hour."""
    filters = _anomaly_filters(
        camera_id,
        location,
        event_type_id,
        anomaly_type,
        start_time,
        end_time,
        start_time_of_day,
        end_time_of_day,
        zone_id,
    )
    repo = _require_repo()
    try:
        return await repo.get_event_hourly_counts(day, **filters)
    except Exception:
        logger.exception("Could not count events per hour of %s", day)
        raise HTTPException(
            status_code=503, detail="Could not load event counts"
        )


# Declared before /events/{event_id}, which would also match it.
@app.get("/events/count", response_model=AnomalyCount, tags=["analytics"])
async def count_events(
    camera_id: UUID | None = None,
    location: str | None = None,
    event_type_id: EventTypeId = None,
    anomaly_type: str | None = None,
    start_time: datetime | None = None,
    end_time: datetime | None = None,
    saved: bool | None = None,
    start_time_of_day: TimeOfDay = None,
    end_time_of_day: TimeOfDay = None,
    zone_id: UUID | None = None,
) -> AnomalyCount:
    """Return how many evaluated events match the filters."""
    filters = _anomaly_filters(
        camera_id,
        location,
        event_type_id,
        anomaly_type,
        start_time,
        end_time,
        start_time_of_day,
        end_time_of_day,
        zone_id,
    )
    repo = _require_repo()
    try:
        total = await repo.count_events(saved=saved, **filters)
    except Exception:
        logger.exception("Could not count events")
        raise HTTPException(status_code=503, detail="Could not count events")
    return AnomalyCount(total=total)


@app.get("/events/filter-options", tags=["analytics"])
async def get_event_filter_options(
    camera_id: UUID | None = None,
    zone_id: UUID | None = None,
    event_type_id: EventTypeId = None,
    location: str | None = None,
    refresh: bool = False,
):
    """Return filter options available across all evaluated events.

    refresh=true reads them again, as for /anomalies/filter-options.
    """
    repo = _require_repo()
    try:
        return await repo.get_event_filter_options(
            camera_id=camera_id,
            zone_id=zone_id,
            event_type_id=event_type_id,
            location=location,
            refresh=refresh,
        )
    except Exception:
        logger.exception("Could not retrieve event filter options")
        raise HTTPException(
            status_code=503,
            detail="Could not load event filter options",
        )


@app.get("/events/{event_id}", response_model=EventDetail, tags=["analytics"])
async def get_event(event_id: UUID) -> EventDetail:
    """Return one evaluated event with supporting data."""
    repo = _require_repo()
    try:
        event = await repo.get_event(event_id)
    except Exception:
        logger.exception("Could not retrieve event %s", event_id)
        raise HTTPException(status_code=503, detail="Could not load event")
    if event is None:
        raise HTTPException(status_code=404, detail="Event not found")
    return event


def _statistics_filters(
    from_date: Annotated[date, Query(alias="from")],
    to_date: Annotated[date, Query(alias="to")],
    camera_id: UUID | None = None,
    zone_id: UUID | None = None,
    event_type_id: Annotated[int | None, Query(ge=0, le=32767)] = None,
    object_type: str | None = None,
    weekday: Annotated[int | None, Query(ge=1, le=7)] = None,
    hour: Annotated[int | None, Query(ge=0, le=23)] = None,
    outside_zones: bool = False,
) -> dict:
    """Check the period and filters of the statistics endpoints.

    from and to are Stockholm dates, both included, at most 90 days.
    weekday is 1 (Monday) to 7 and hour 0 to 23, in Stockholm time.
    event_type_id must fit the database's smallint. outside_zones keeps
    the events outside every zone ("No zone"), so it cannot be
    combined with a zone_id.
    Returns them as repository arguments; raises HTTP 422 if invalid.
    """
    try:
        check_period(from_date, to_date)
    except ValueError as error:
        raise HTTPException(status_code=422, detail=str(error)) from None
    if outside_zones and zone_id is not None:
        raise HTTPException(
            status_code=422,
            detail="choose either a zone or outside_zones, not both",
        )
    return {
        "from_date": from_date,
        "to_date": to_date,
        "camera_id": camera_id,
        "zone_id": zone_id,
        "event_type_id": event_type_id,
        "object_type": object_type,
        "weekday": weekday,
        "hour": hour,
        "outside_zones": outside_zones,
    }


StatisticsFilters = Annotated[dict, Depends(_statistics_filters)]


@app.get("/statistics", response_model=Statistics, tags=["analytics"])
async def get_statistics(filters: StatisticsFilters) -> Statistics:
    """Return what the Statistics view shows for a period (T3-35).

    Counts events and anomalies in total, per hour or day, per weekday
    and hour, per camera, zone, object type and event type, and the same
    totals for the period of equal length before. A filter narrows the
    totals and the trend; each other part applies every filter except
    its own, so it keeps showing its alternatives (U3-35-05).
    """
    try:
        return await _require_repo().get_statistics(**filters)
    except HTTPException:
        raise
    except Exception:
        logger.exception("Could not load statistics")
        raise HTTPException(
            status_code=503, detail="Could not load statistics"
        )


@app.get(
    "/statistics/what-if", response_model=WhatIfResult, tags=["analytics"]
)
async def get_statistics_what_if(
    filters: StatisticsFilters,
    threshold: Annotated[float, Query(gt=0, allow_inf_nan=False)],
) -> WhatIfResult:
    """Return how many events another threshold would have flagged.

    Takes the filters of GET /statistics with an event type whose events
    carry one measured value, and counts the events whose value is
    greater than threshold (U3-35-23). It is an estimate: the real
    threshold differs per baseline. Nothing is stored.
    """
    if filters["event_type_id"] is None:
        raise HTTPException(status_code=422, detail="choose one event type")
    try:
        result = await _require_repo().get_statistics_what_if(
            threshold=threshold, **filters
        )
    except HTTPException:
        raise
    except Exception:
        logger.exception("Could not load statistics")
        raise HTTPException(
            status_code=503, detail="Could not load statistics"
        )
    if result is None:
        raise HTTPException(
            status_code=422,
            detail="this event type has no threshold that can be tried",
        )
    return result


async def _set_anomaly_saved(anomaly_id: UUID, saved: bool) -> None:
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        found = await pg_repo.set_anomaly_saved(anomaly_id, saved)
    except Exception:
        logger.exception("Could not update saved anomaly %s", anomaly_id)
        raise HTTPException(status_code=503, detail="Could not update anomaly")
    if not found:
        raise HTTPException(status_code=404, detail="Anomaly not found")
    logger.info(
        "Anomaly %s saved status updated to %s",
        anomaly_id,
        "saved" if saved else "unsaved",
    )


@app.put("/anomalies/{anomaly_id}/saved", status_code=204, tags=["analytics"])
async def save_anomaly(anomaly_id: UUID) -> None:
    """Save an anomaly; saving again keeps its saved_at."""
    await _set_anomaly_saved(anomaly_id, True)


@app.delete(
    "/anomalies/{anomaly_id}/saved", status_code=204, tags=["analytics"]
)
async def unsave_anomaly(anomaly_id: UUID) -> None:
    """Unsave an anomaly and clear its saved_at."""
    await _set_anomaly_saved(anomaly_id, False)


# A normal event is saved like an anomaly. An event with an
# anomaly is saved as that anomaly, so its own save is refused (409).
async def _set_event_saved(event_id: UUID, saved: bool) -> None:
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        result = await pg_repo.set_event_saved(event_id, saved)
    except Exception:
        logger.exception("Could not update saved event %s", event_id)
        raise HTTPException(status_code=503, detail="Could not update event")
    if result == "unknown":
        raise HTTPException(status_code=404, detail="Event not found")
    if result == "has_anomaly":
        raise HTTPException(
            status_code=409,
            detail="The event has an anomaly; save the anomaly instead",
        )
    logger.info(
        "Event %s saved status updated to %s",
        event_id,
        "saved" if saved else "unsaved",
    )


@app.put("/events/{event_id}/saved", status_code=204, tags=["analytics"])
async def save_event(event_id: UUID) -> None:
    """Save a normal event; saving again keeps its saved_at."""
    await _set_event_saved(event_id, True)


@app.delete("/events/{event_id}/saved", status_code=204, tags=["analytics"])
async def unsave_event(event_id: UUID) -> None:
    """Unsave a normal event."""
    await _set_event_saved(event_id, False)


# A user marks an anomalous event as normal, or as an anomaly again. Its
# anomalies are then shown as a normal event, and their save moves with
# them. Detection is not affected. An event without an anomaly row has
# nothing to mark (409).
async def _set_event_normal(event_id: UUID, normal: bool) -> None:
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        result = await pg_repo.set_event_normal(event_id, normal)
    except Exception:
        logger.exception("Could not mark event %s", event_id)
        raise HTTPException(status_code=503, detail="Could not update event")
    if result == "unknown":
        raise HTTPException(status_code=404, detail="Event not found")
    if result == "no_anomaly":
        raise HTTPException(
            status_code=409, detail="The event has no anomaly to mark"
        )
    logger.info(
        "Event %s marked as %s",
        event_id,
        "normal" if normal else "an anomaly again",
    )


@app.put("/events/{event_id}/normal", status_code=204, tags=["analytics"])
async def mark_event_normal(event_id: UUID) -> None:
    """Mark an anomalous event as normal; marking again is a no-op."""
    await _set_event_normal(event_id, True)


@app.delete("/events/{event_id}/normal", status_code=204, tags=["analytics"])
async def unmark_event_normal(event_id: UUID) -> None:
    """Mark an event marked as normal as an anomaly again."""
    await _set_event_normal(event_id, False)


@app.get(
    "/anomalies/{anomaly_id}/comments",
    response_model=List[AnomalyComment],
    tags=["analytics"],
)
async def list_anomaly_comments(
    anomaly_id: UUID,
) -> List[AnomalyComment]:
    """List an anomaly's notes oldest-first."""
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        comments = await pg_repo.get_comments(anomaly_id)
    except Exception:
        logger.exception("Could not load comments for %s", anomaly_id)
        raise HTTPException(
            status_code=503, detail="Could not load anomaly comments"
        )
    if comments is None:
        raise HTTPException(status_code=404, detail="Anomaly not found")
    return comments


@app.post(
    "/anomalies/{anomaly_id}/comments",
    response_model=AnomalyComment,
    status_code=201,
    tags=["analytics"],
)
async def create_anomaly_comment(
    anomaly_id: UUID, body: CommentCreate
) -> AnomalyComment:
    """Add a note, returning its database-generated timestamp."""
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        comment = await pg_repo.add_comment(anomaly_id, body.text)
    except Exception:
        logger.exception("Could not add comment to %s", anomaly_id)
        raise HTTPException(
            status_code=503, detail="Could not add anomaly comment"
        )
    if comment is None:
        raise HTTPException(status_code=404, detail="Anomaly not found")
    return comment


# A normal event has notes like an anomaly. An event with an
# anomaly has its anomaly's notes, so its own are refused (409).
def _event_comment_refusal(result: str) -> HTTPException | None:
    if result == "unknown":
        return HTTPException(status_code=404, detail="Event not found")
    if result == "has_anomaly":
        return HTTPException(
            status_code=409,
            detail="The event has an anomaly; use the anomaly's notes",
        )
    return None


@app.get(
    "/events/{event_id}/comments",
    response_model=List[AnomalyComment],
    tags=["analytics"],
)
async def list_event_comments(event_id: UUID) -> List[AnomalyComment]:
    """List a normal event's notes oldest-first."""
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        result = await pg_repo.get_event_comments(event_id)
    except Exception:
        logger.exception("Could not load comments for event %s", event_id)
        raise HTTPException(
            status_code=503, detail="Could not load event comments"
        )
    refusal = _event_comment_refusal(result)
    if refusal is not None:
        raise refusal
    return result


@app.post(
    "/events/{event_id}/comments",
    response_model=AnomalyComment,
    status_code=201,
    tags=["analytics"],
)
async def create_event_comment(
    event_id: UUID, body: CommentCreate
) -> AnomalyComment:
    """Add a note to a normal event, with its database timestamp."""
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        result = await pg_repo.add_event_comment(event_id, body.text)
    except Exception:
        logger.exception("Could not add comment to event %s", event_id)
        raise HTTPException(
            status_code=503, detail="Could not add event comment"
        )
    refusal = _event_comment_refusal(result)
    if refusal is not None:
        raise refusal
    return result


@app.websocket("/ws/anomalies")
async def anomalies_ws(websocket: WebSocket) -> None:
    """Push each new anomaly as {"type": "anomaly", "anomaly": {...}}.

    The anomaly has the same fields as in GET /anomalies.
    """
    await anomaly_feed.serve(websocket)


Weekdays = Annotated[str | None, Query(pattern=r"^[1-7](,[1-7])*$")]


def _baseline_selector(
    camera_id: UUID | None = None,
    channel_id: str | None = None,
    zone_id: UUID | None = None,
    outside_zones: bool = False,
    weekdays: Weekdays = None,
    slot_from: int | None = None,
    slot_to: int | None = None,
    event_type_id: EventTypeId = None,
    metric_name: str | None = None,
    object_type: str | None = None,
) -> BaselineSelector:
    """The Baselines filters as a selector (U3-25-02, U3-25-03).

    weekdays is a comma-separated list such as "1,2,3,4,5"; the slots
    are the first and last half-hour slot, 0-47, both included. Invalid
    combinations are refused with HTTP 422.
    """
    try:
        return BaselineSelector(
            camera_id=camera_id,
            channel_id=channel_id or None,
            zone_id=zone_id,
            outside_zones=outside_zones,
            weekdays=(
                [int(day) for day in weekdays.split(",")] if weekdays else None
            ),
            slot_from=slot_from,
            slot_to=slot_to,
            event_type_id=event_type_id,
            metric_name=metric_name or None,
            object_type=object_type or None,
        )
    except ValidationError as error:
        raise HTTPException(
            status_code=422,
            detail="; ".join(
                str(item["msg"]).removeprefix("Value error, ")
                for item in error.errors()
            ),
        ) from None


BaselineFilters = Annotated[BaselineSelector, Depends(_baseline_selector)]


@app.get("/baselines", response_model=List[BaselineRecord], tags=["analytics"])
async def get_baselines(
    selector: BaselineFilters,
    limit: int = Query(default=50, ge=1, le=500),
    offset: int = Query(default=0, ge=0),
    changed: bool = False,
) -> List[BaselineRecord]:
    """Return one page of the active baselines that match the filters.

    Only active baselines are listed (U3-25-01), and
    every filter given must match (U3-25-03). They are grouped by
    camera, zone, event type and object, then by weekday and time.
    Each has the threshold that applies now and the user's rule behind
    it (U3-24-01); changed=true lists only the baselines a rule changes.
    """
    repo = _require_repo()
    try:
        return await repo.get_baselines(
            selector=selector,
            limit=limit,
            offset=offset,
            changed_only=changed,
        )
    except Exception:
        logger.exception("Could not retrieve baselines")
        raise HTTPException(status_code=503, detail="Could not load baselines")


@app.get("/baselines/count", response_model=AnomalyCount, tags=["analytics"])
async def count_baselines(
    selector: BaselineFilters, changed: bool = False
) -> AnomalyCount:
    """Return how many active baselines match the filters, on all
    pages."""
    repo = _require_repo()
    try:
        total = await repo.count_baselines(
            selector=selector, changed_only=changed
        )
    except Exception:
        logger.exception("Could not count baselines")
        raise HTTPException(
            status_code=503, detail="Could not count baselines"
        )
    return AnomalyCount(total=total)


@app.get("/baselines/summary", tags=["analytics"])
async def get_baselines_summary(selector: BaselineFilters):
    """Describe what applies to the baselines that match the filters.

    {"total", "changed", "by_mode"}: how many there are, how many a
    user's rule changes, and how many follow each kind of threshold
    (default, p95, p99, value, flag, ignore). Meant for questions such
    as "which threshold applies to fast movement on Thursdays".
    """
    repo = _require_repo()
    try:
        return await repo.get_baselines_summary(selector)
    except Exception:
        logger.exception("Could not summarise baselines")
        raise HTTPException(
            status_code=503, detail="Could not summarise baselines"
        )


async def _threshold_change(action: str, change: ThresholdChange):
    """Run the repository's preview or save, turning a misfit into HTTP
    422 and a missing repository into 503."""
    repo = _require_repo()
    try:
        return await getattr(repo, action)(change)
    except ThresholdChangeError as error:
        raise HTTPException(status_code=422, detail=str(error)) from None
    except Exception:
        logger.exception("Could not change the threshold")
        raise HTTPException(
            status_code=503, detail="Could not change the threshold"
        )


@app.post(
    "/threshold-overrides/preview",
    response_model=ThresholdPreview,
    tags=["analytics"],
)
async def preview_threshold_change(
    change: ThresholdChange,
) -> ThresholdPreview:
    """Say what a threshold change would do, without saving it.

    How many active baselines the selector matches and how many earlier
    changes inside it would be replaced, for the confirmation before
    changing all filtered baselines (T3-24).
    """
    return await _threshold_change("preview_threshold_change", change)


@app.post(
    "/threshold-overrides",
    response_model=ThresholdChangeResult,
    status_code=201,
    tags=["analytics"],
)
async def save_threshold_change(
    change: ThresholdChange,
) -> ThresholdChangeResult:
    """Change the anomaly threshold of the baselines a selector matches.

    Saved as one rule that Part 2 applies to observations from now on
    (U3-24-02, U3-24-03, U3-24-05); the calculated baselines are kept.
    The selector names one event type. A value that does not fit is
    refused with 422 and nothing is saved (U3-24-04).
    """
    return await _threshold_change("save_threshold_change", change)


@app.get(
    "/threshold-overrides",
    response_model=List[ActiveRule],
    tags=["analytics"],
)
async def get_threshold_rules(
    selector: BaselineFilters,
    limit: int = Query(default=20, ge=1, le=200),
    offset: int = Query(default=0, ge=0),
) -> List[ActiveRule]:
    """One page of the user's rules that apply now, newest first
    (U3-31-06).

    Takes the Baselines filters: a rule is listed when it applies to
    some of what they cover, including a rule for all cameras, zones
    or days. Each has the selector it covers, with the names of its
    event type, camera and zone, what it does, when it was added, and
    how many active baselines it covers now, which is 0 for a rule set
    before any baseline exists.
    """
    repo = _require_repo()
    try:
        return await repo.get_threshold_rules(
            selector=selector, limit=limit, offset=offset
        )
    except Exception:
        logger.exception("Could not retrieve threshold rules")
        raise HTTPException(status_code=503, detail="Could not load the rules")


# Declared before /threshold-overrides/{override_id}.
@app.get(
    "/threshold-overrides/count",
    response_model=RuleCount,
    tags=["analytics"],
)
async def count_threshold_rules(selector: BaselineFilters) -> RuleCount:
    """How many active rules apply to the filters (total), and how many
    there are in all (all), for "Your rules (4 of 120)"."""
    repo = _require_repo()
    try:
        return await repo.count_threshold_rules(selector=selector)
    except Exception:
        logger.exception("Could not count threshold rules")
        raise HTTPException(
            status_code=503, detail="Could not count the rules"
        )


@app.delete(
    "/threshold-overrides/{override_id}",
    status_code=204,
    tags=["analytics"],
)
async def remove_threshold_rule(override_id: UUID) -> Response:
    """Remove a rule: it no longer applies to new events, and is kept
    in the history (U3-31-07). 404 when no active rule has the id."""
    repo = _require_repo()
    try:
        removed = await repo.remove_threshold_rule(override_id)
    except Exception:
        logger.exception("Could not remove threshold rule %s", override_id)
        raise HTTPException(
            status_code=503, detail="Could not remove the rule"
        )
    if not removed:
        raise HTTPException(status_code=404, detail="No such active rule")
    return Response(status_code=204)


@app.get("/baselines/assistant", tags=["analytics"])
async def get_baseline_assistant():
    """Whether the Baselines view offers changes and questions in plain
    language (T3-29): false without AI_API_KEY, and the field is then
    hidden (U3-29-07)."""
    return {"available": baseline_assistant.enabled}


@app.post(
    "/baselines/assistant",
    response_model=AssistantResult,
    tags=["analytics"],
)
async def ask_baseline_assistant(request: AssistantRequest) -> AssistantResult:
    """Turn a threshold change or a question in plain language into a
    proposal, an answer or a question back (T3-29).

    The AI only interprets the text; Part 3 matches its names to the
    cameras, zones, event types and objects, previews a change without
    saving it (U3-29-01), and answers a question from the stored
    baselines and rules (U3-29-05). A proposal is saved with POST
    /threshold-overrides and source "ai" when the user confirms. Only
    the text and those names are sent to the AI (U3-29-08).
    """
    repo = _require_repo()
    try:
        return await baseline_assistant.handle(repo, request.text)
    except AssistantError as error:
        raise HTTPException(status_code=error.status, detail=error.message)
    except Exception:
        logger.exception("Could not interpret a baseline request")
        raise HTTPException(
            status_code=503, detail="Could not answer right now. Try again."
        )


@app.get("/baselines/filter-options", tags=["analytics"])
async def get_baseline_filter_options(
    camera_id: UUID | None = None,
    zone_id: UUID | None = None,
    event_type_id: EventTypeId = None,
    outside_zones: bool = False,
):
    """Return the values the Baselines filters can offer (U3-25-02).

    The values of the active baselines are offered, and every camera,
    zone, event type and object type a rule can be set for before it
    has a baseline (T3-31). A measured event type has its unit and
    whether a limit applies without a baseline. The camera, zone (or
    outside_zones) and event type narrow the options after them.
    """
    repo = _require_repo()
    try:
        return await repo.get_baseline_filter_options(
            camera_id=camera_id,
            zone_id=zone_id,
            event_type_id=event_type_id,
            outside_zones=outside_zones,
        )
    except Exception:
        logger.exception("Could not retrieve baseline filter options")
        raise HTTPException(
            status_code=503,
            detail="Could not load baseline filter options",
        )


@app.get("/cameras", tags=["cameras"])
async def get_cameras():
    """List configured cameras and stream availability."""
    try:
        registered = configured_cameras()
    except Exception:
        logger.exception("Could not retrieve camera configuration")
        raise HTTPException(
            status_code=503, detail="Camera configuration unavailable"
        )

    status_available = True
    # Part 1 tells the status only where there is no MediaMTX to ask;
    # a configured MediaMTX that does not answer leaves it unknown.
    without_mediamtx = False
    try:
        paths = await get_camera_paths()
        without_mediamtx = paths is None
    except Exception:
        logger.exception("Could not retrieve camera stream status")
        paths = None
    if paths is None:
        # MediaMTX is not configured, or did not answer.
        paths = []
        status_available = False

    cameras = camera_overview(registered, paths, status_available)
    if without_mediamtx:
        apply_part1_status(cameras, camera_health_monitor)
    upstream = snapshot_upstream()
    if upstream:
        candidates = [camera for camera in cameras if camera["snapshot_url"]]
        available = await asyncio.gather(
            *(
                upstream_has_snapshot(upstream, camera["camera_id"])
                for camera in candidates
            )
        )
        for camera, fresh in zip(candidates, available, strict=True):
            if not fresh:
                camera["snapshot_url"] = None
                camera["zone_suggestions"] = False

    camera_ids = [
        UUID(camera["camera_id"])
        for camera in cameras
        if camera.get("camera_id")
    ]

    counts = None

    if camera_ids and pg_repo is not None:
        try:
            counts = await pg_repo.get_camera_zone_line_counts(camera_ids)
        except Exception:
            logger.exception("Could not retrieve zone and line counts")
    elif camera_ids:
        logger.warning("PostgreSQL unavailable; camera counts unknown")

    for camera in cameras:
        camera_id = camera.get("camera_id")
        if counts is None or not camera_id:
            camera["zone_count"] = None
            camera["line_count"] = None
        else:
            camera_counts = counts.get(camera_id, {})
            camera["zone_count"] = camera_counts.get("zone_count", 0)
            camera["line_count"] = camera_counts.get("line_count", 0)

    return cameras


def apply_part1_status(cameras, monitor):
    """The cameras' status from Part 1 when MediaMTX is not asked.

    Without MediaMTX, as on staging, the video goes through Part 1
    (AD-19). A camera is online while its image health from Part 1 is
    available: Part 1 has heard from it within 30 seconds and
    knows its state. Every other camera stays unknown, not offline: an
    unavailable state also means a camera without AXIS Image Health
    Analytics, or whose state is not fully known yet, and its video may
    still reach Part 1.
    """
    if monitor is None or not monitor.connected:
        return
    online = {state.camera_id for state in monitor.states() if state.available}
    for camera in cameras:
        try:
            camera_id = UUID(camera.get("camera_id") or "")
        except ValueError:
            continue
        if camera_id in online:
            camera["status"] = "online"


def camera_overview(registered, paths, status_available):
    """Merge camera metadata with discovered streams and status."""
    # A missing stream is offline, not absent from the camera registry.
    ready_by_path = {p["name"]: bool(p.get("ready")) for p in paths}
    # Also discover MediaMTX paths absent from the metadata config.
    by_path = {c["stream_path"]: c for c in registered}
    for path in paths:
        name = path["name"]
        if name not in by_path:
            by_path[name] = {
                "id": name,
                "name": name.replace("camera", "Camera "),
                "location": "",
                "stream_path": name,
                "host": "",
            }
    return [
        {
            "id": c["id"],
            # The camera's UUID in the anomaly data, if configured.
            "camera_id": c.get("camera_id"),
            "name": c["name"],
            "location": c["location"],
            "stream_path": c["stream_path"],
            "status": "unknown"
            if not status_available
            else "online"
            if ready_by_path.get(c["stream_path"], False)
            else "offline",
            "snapshot_url": f"/api/cameras/{c['id']}/snapshot"
            if snapshots_enabled() and snapshot_configured(c)
            else None,
            # Whether "Suggest with AI" can be offered (T3-12): it needs
            # the API key, a snapshot and the camera's UUID.
            "zone_suggestions": zone_suggester.enabled
            and snapshots_enabled()
            and snapshot_configured(c)
            and bool(c.get("camera_id")),
        }
        for c in by_path.values()
    ]


@app.get("/cameras/{camera_id}/snapshot", tags=["cameras"])
async def camera_snapshot(camera_id: str):
    """Return a cached JPEG from a configured Axis camera."""
    if not snapshots_enabled():
        raise HTTPException(
            status_code=404,
            detail="Camera snapshots are disabled",
        )

    try:
        image = await get_snapshot(camera_id)
    except KeyError:
        raise HTTPException(status_code=404, detail="Camera not configured")
    except Exception:
        logger.exception("Could not retrieve snapshot for %s", camera_id)
        raise HTTPException(
            status_code=502, detail="Could not retrieve camera snapshot"
        )

    if image is None:
        raise HTTPException(
            status_code=404,
            detail="No fresh camera snapshot",
            headers={"Cache-Control": "no-store"},
        )

    return Response(
        content=image,
        media_type="image/jpeg",
        headers={"Cache-Control": "no-store"},
    )


def live_video_camera(dashboard_id: str) -> str | None:
    """The id Part 1 has a camera's live video under, or None.

    The browser names a camera by its dashboard id, as in GET /cameras.
    Ingestion sends the video under the camera's UUID, so that is what
    Part 1 knows; a camera without one uses its dashboard id.
    """
    camera = next(
        (c for c in configured_cameras() if c["id"] == dashboard_id), None
    )
    if camera is None:
        return None
    return camera.get("camera_id") or camera["id"]


@app.websocket("/ws/video/{camera_id}")
async def video_websocket(websocket: WebSocket, camera_id: str):
    """Live video of one camera for the Cameras view (AD-19).

    Subscribes to the camera's video in Part 1 over gRPC, repackages
    the H.264 as fragmented MP4 with one ffmpeg process per connection,
    and sends it to the browser as binary messages. camera_id is the
    camera's dashboard id, as in GET /cameras.
    """
    # The same rule as /ws/anomalies: no web page on another host.
    if not origin_allowed(websocket.headers):
        await websocket.close(code=WS_1008_POLICY_VIOLATION)
        return
    await websocket.accept()

    if video_client is None:
        await websocket.close(code=1011, reason="Video client not initialized")
        return
    try:
        stream_id = live_video_camera(camera_id)
    except Exception:
        logger.exception("Could not retrieve camera configuration")
        await websocket.close(code=1011, reason="Camera configuration error")
        return
    if stream_id is None:
        await websocket.close(
            code=WS_1008_POLICY_VIOLATION, reason="Camera not configured"
        )
        return

    transmuxer = StreamTransmuxer()
    if not transmuxer.available:
        # A browser cannot play the raw H.264 that Part 1 sends.
        logger.error("ffmpeg is not installed, so there is no live video")
        await websocket.close(code=1011, reason="Live video unavailable")
        return
    await transmuxer.start()
    logger.info("Live video started for camera %s", camera_id)

    async def feed():
        """Part 1's video chunks to ffmpeg, until Part 1 ends them."""
        try:
            async for chunk in video_client.subscribe_video_stream(stream_id):
                await transmuxer.feed(chunk.payload)
        except grpc.RpcError as exc:
            logger.error("gRPC error feeding video for %s: %s", camera_id, exc)

    async def send():
        """ffmpeg's fragmented MP4 to the browser, until ffmpeg ends."""
        try:
            async for segment in transmuxer.segments():
                await websocket.send_bytes(segment)
        except WebSocketDisconnect:
            pass

    async def watch():
        """Returns when the browser closes the WebSocket.

        The browser sends nothing, so only receiving notices that it
        left. Sending would notice it too, but a camera that is silent
        gives nothing to send, and its Part 1 subscription and ffmpeg
        would stay open after the tab was closed.
        """
        while True:
            message = await websocket.receive()
            if message["type"] == "websocket.disconnect":
                return

    feeding, sending, watching = tasks = [
        asyncio.create_task(step()) for step in (feed, send, watch)
    ]
    try:
        # Whichever ends first ends the stream: the camera's video in
        # Part 1, ffmpeg, or the browser.
        await asyncio.wait(tasks, return_when=asyncio.FIRST_COMPLETED)
        browser_left = watching.done()
    finally:
        for task in tasks:
            task.cancel()
        try:
            # Cancelling feed ends the subscription in Part 1.
            await asyncio.wait(tasks)
        finally:
            await transmuxer.close()

    for task in tasks:
        if not task.cancelled() and task.exception():
            logger.error(
                "Live video for %s failed: %r", camera_id, task.exception()
            )
    if not browser_left:
        # Tell the browser that the stream is over.
        try:
            await websocket.close(code=1011, reason="Video stream ended")
        except (RuntimeError, OSError, WebSocketDisconnect):
            pass  # It left while the stream was closed.
    logger.info("Live video ended for camera %s", camera_id)


@app.get(
    "/cameras/{camera_id}/zones",
    response_model=List[SavedZone],
    tags=["cameras"],
)
async def get_camera_zones(camera_id: UUID) -> List[SavedZone]:
    """Return the camera's saved zones, each with its active polygon.

    camera_id is the camera's UUID, as in GET /cameras.
    """
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        return await pg_repo.get_camera_zones(camera_id)
    except Exception:
        logger.exception("Could not retrieve zones for camera %s", camera_id)
        raise HTTPException(status_code=503, detail="Could not load zones")


@app.put(
    "/cameras/{camera_id}/zones",
    response_model=List[SavedZone],
    tags=["cameras"],
)
async def save_camera_zones(
    camera_id: UUID, zones: ZoneSaveList
) -> List[SavedZone]:
    """Save the camera's full list of zones after an edit, at once.

    A zone without zone_id is created, a saved zone with a new polygon
    gets a new version, a new name renames it, and an active zone that
    is missing from the list is removed. Returns the saved zones, as
    GET /cameras/{camera_id}/zones does. Nothing is written if one zone
    is invalid or two zones have the same name.
    """
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        saved, changed = await pg_repo.save_camera_zones(camera_id, zones)
    except (DuplicateIdError, ChannelChangedError) as error:
        raise HTTPException(status_code=422, detail=str(error))
    except (
        UnknownIdError,
        UnknownCameraError,
        UnknownCameraChannelError,
    ) as error:
        raise HTTPException(status_code=404, detail=str(error))
    except Exception:
        logger.exception("Could not save zones for camera %s", camera_id)
        raise HTTPException(status_code=503, detail="Could not save zones")
    if changed:
        logger.info("Saved zones for camera %s", camera_id)
        # Part 1 keeps zones in memory and gets them only from Part 3.
        if zone_config_pusher is not None:
            zone_config_pusher.notify_changed()
    return saved


@app.post(
    "/cameras/{camera_id}/zones/suggestions",
    response_model=ZoneSuggestionsOut,
    tags=["cameras"],
)
async def suggest_camera_zones(camera_id: UUID) -> ZoneSuggestionsOut:
    """Suggest zones from the camera's current image with AI (T3-12).

    Sends the camera's snapshot and saved zones to the AI service and
    returns the suggested zones that pass the zone checks. Nothing is
    saved: the operator saves the suggestions with PUT
    /cameras/{camera_id}/zones. zones is empty when the AI found none.
    """
    if not zone_suggester.enabled:
        raise HTTPException(
            status_code=503,
            detail="AI zone suggestions are not set up: "
            "AI_API_KEY is not configured or AI_PROVIDER is unknown.",
        )
    try:
        camera = next(
            (
                c
                for c in configured_cameras()
                if c.get("camera_id") == str(camera_id)
            ),
            None,
        )
    except Exception:
        logger.exception("Could not retrieve camera configuration")
        raise HTTPException(
            status_code=503, detail="Camera configuration unavailable"
        )
    if camera is None:
        raise HTTPException(status_code=404, detail="Camera not configured")
    if not snapshots_enabled() or not snapshot_configured(camera):
        raise HTTPException(
            status_code=409,
            detail="This camera has no camera image to suggest zones from.",
        )
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )

    try:
        image = await get_snapshot(camera["id"])
    except Exception:
        logger.exception("Could not retrieve snapshot for %s", camera["id"])
        raise HTTPException(
            status_code=502, detail="Could not retrieve the camera image."
        )
    if image is None:
        raise HTTPException(
            status_code=409,
            detail="This camera has no fresh image to suggest zones from.",
        )
    try:
        existing = await pg_repo.get_camera_zones(camera_id)
    except Exception:
        logger.exception("Could not retrieve zones for camera %s", camera_id)
        raise HTTPException(status_code=503, detail="Could not load zones")

    try:
        result = await zone_suggester.suggest(image, existing)
    except ZoneSuggestionError as error:
        raise HTTPException(status_code=error.status, detail=error.message)
    logger.info(
        "Suggested %d zones for camera %s (%d left out)",
        len(result.zones),
        camera_id,
        result.discarded,
    )
    return ZoneSuggestionsOut(
        zones=result.zones, discarded=result.discarded, model=result.model
    )


@app.get(
    "/cameras/{camera_id}/lines",
    response_model=List[SavedLine],
    tags=["cameras"],
)
async def get_camera_lines(camera_id: UUID) -> List[SavedLine]:
    """Return the camera's saved lines, each with its active endpoints.

    camera_id is the camera's UUID, as in GET /cameras. points is
    [start, end], in the direction the line was drawn.
    """
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        return await pg_repo.get_camera_lines(camera_id)
    except Exception:
        logger.exception("Could not retrieve lines for camera %s", camera_id)
        raise HTTPException(status_code=503, detail="Could not load lines")


@app.put(
    "/cameras/{camera_id}/lines",
    response_model=List[SavedLine],
    tags=["cameras"],
)
async def save_camera_lines(
    camera_id: UUID, lines: LineSaveList
) -> List[SavedLine]:
    """Save the camera's full list of lines after an edit, at once.

    As PUT /cameras/{camera_id}/zones does for zones: a line without
    line_id is created, a saved line with new points (moved, or start
    and end swapped) gets a new version, a new name renames it, and an
    active line that is missing from the list is removed. Returns the
    saved lines, as GET /cameras/{camera_id}/lines does. Nothing is
    written if one line is invalid or two lines have the same name.
    """
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        saved, changed = await pg_repo.save_camera_lines(camera_id, lines)
    except (DuplicateIdError, ChannelChangedError) as error:
        raise HTTPException(status_code=422, detail=str(error))
    except (
        UnknownIdError,
        UnknownCameraError,
        UnknownCameraChannelError,
    ) as error:
        raise HTTPException(status_code=404, detail=str(error))
    except Exception:
        logger.exception("Could not save lines for camera %s", camera_id)
        raise HTTPException(status_code=503, detail="Could not save lines")
    if changed:
        logger.info("Saved lines for camera %s", camera_id)
        # Part 1 gets lines with the zones, only from Part 3.
        if zone_config_pusher is not None:
            zone_config_pusher.notify_changed()
    return saved


# --------------------------------------------------------------------
# Camera zoom and focus (story T1-21, AD-18)
# --------------------------------------------------------------------


async def _camera_optics(camera_id: UUID) -> CameraOpticsOut:
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    if not config.camera_optics_enabled or camera_optics_link is None:
        return CameraOpticsOut(
            camera_id=camera_id, enabled=False, connected=False
        )
    try:
        desired = await pg_repo.get_camera_optics(camera_id)
        view = await pg_repo.get_view_change(camera_id)
    except Exception:
        logger.exception("Could not load the optics of camera %s", camera_id)
        raise HTTPException(
            status_code=503, detail="Could not load zoom and focus"
        )
    actual = camera_optics_link.actual(camera_id)
    values = {}
    if actual is not None:
        values = {
            "available": actual.available,
            "zoom_supported": actual.zoom_supported,
            "magnification": actual.magnification,
            "max_magnification": actual.max_magnification,
            "focus_position": actual.focus_position,
            "zoom_moving": actual.zoom_moving,
            "focus_moving": actual.focus_moving,
            "error": actual.error,
        }
    return CameraOpticsOut(
        camera_id=camera_id,
        enabled=True,
        connected=camera_optics_link.connected,
        pending=is_pending(desired, actual),
        desired_magnification=desired.magnification if desired else None,
        desired_focus_position=desired.focus_position if desired else None,
        view_changed_at=view.changed_at,
        zones_need_check=bool(view.zones or view.lines),
        zones_to_check=view.zones,
        lines_to_check=view.lines,
        **values,
    )


def _controllable(camera_id: UUID):
    """The camera's actual optics, if it can be zoomed and focused now
    (U1-21-10); otherwise a 409 that says why."""
    if not config.camera_optics_enabled or camera_optics_link is None:
        raise HTTPException(
            status_code=409, detail="Zoom and focus are turned off"
        )
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    actual = camera_optics_link.actual(camera_id)
    if not camera_optics_link.connected or actual is None:
        raise HTTPException(
            status_code=409,
            detail="The camera's zoom and focus are not known; "
            "is ingestion following it?",
        )
    if not actual.available:
        raise HTTPException(
            status_code=409, detail="The camera cannot be reached"
        )
    if not actual.zoom_supported:
        raise HTTPException(
            status_code=409, detail="The camera has no zoom lens"
        )
    return actual


async def _write_optics(
    camera_id: UUID, write, before: float | None = None
) -> CameraOpticsOut:
    """Store a change from the dashboard and send it on; before is the
    camera's zoom when a new zoom is stored."""
    try:
        await write()
    except UnknownCameraError as error:
        raise HTTPException(status_code=404, detail=str(error))
    except Exception:
        logger.exception("Could not store the optics of camera %s", camera_id)
        raise HTTPException(
            status_code=503, detail="Could not store zoom and focus"
        )
    if camera_view_changes is not None:
        camera_view_changes.changed(camera_id, before)
    # Part 1 keeps the desired optics in memory, from Part 3 only.
    camera_optics_link.notify_changed()
    return await _camera_optics(camera_id)


@app.get(
    "/cameras/{camera_id}/optics",
    response_model=CameraOpticsOut,
    tags=["cameras"],
)
async def get_camera_optics(camera_id: UUID) -> CameraOpticsOut:
    """The camera's zoom and focus as it reports them, what was last set
    from the dashboard, and whether its zones need a check after a zoom
    (T1-21, U1-21-05, U1-21-08)."""
    return await _camera_optics(camera_id)


@app.put(
    "/cameras/{camera_id}/optics/zoom",
    response_model=CameraOpticsOut,
    tags=["cameras"],
)
async def set_camera_zoom(camera_id: UUID, body: ZoomIn) -> CameraOpticsOut:
    """Zoom the camera; its autofocus runs after it (U1-21-01).

    A zoom starts a new view of the camera: once the camera has zoomed,
    its zones and lines are marked for a check and Part 2 learns its
    baselines again from data after it. So it needs confirmed
    true (U1-21-07); 409 when the camera
    cannot be zoomed now (U1-21-10), 422 beyond its range. A zoom to the
    camera's current zoom changes nothing and is not stored.
    """
    actual = _controllable(camera_id)
    try:
        desired = await pg_repo.get_camera_optics(camera_id)
    except Exception:
        logger.exception("Could not load the optics of camera %s", camera_id)
        raise HTTPException(
            status_code=503, detail="Could not load zoom and focus"
        )
    if zoom_unchanged(body.magnification, desired, actual):
        return await _camera_optics(camera_id)
    if not body.confirmed:
        raise HTTPException(
            status_code=422,
            detail="Confirm that the camera's zones, lines and baselines "
            "are affected by a zoom",
        )
    top = actual.max_magnification
    if top is not None and body.magnification > top + 1e-6:
        raise HTTPException(
            status_code=422,
            detail=f"The camera zooms from 1.0 to {top:.2f}",
        )
    return await _write_optics(
        camera_id,
        lambda: pg_repo.set_camera_zoom(camera_id, body.magnification),
        before=actual.magnification,
    )


@app.put(
    "/cameras/{camera_id}/optics/focus",
    response_model=CameraOpticsOut,
    tags=["cameras"],
)
async def set_camera_focus(camera_id: UUID, body: FocusIn) -> CameraOpticsOut:
    """Set the camera's focus by hand, 0 (near) to 1 (far), U1-21-03."""
    _controllable(camera_id)
    return await _write_optics(
        camera_id, lambda: pg_repo.set_camera_focus(camera_id, body.position)
    )


@app.post(
    "/cameras/{camera_id}/optics/autofocus",
    response_model=CameraOpticsOut,
    tags=["cameras"],
)
async def run_camera_autofocus(camera_id: UUID) -> CameraOpticsOut:
    """Run the camera's autofocus (U1-21-02)."""
    _controllable(camera_id)
    return await _write_optics(
        camera_id,
        lambda: pg_repo.request_camera_focus(camera_id, "autofocus"),
    )


@app.post(
    "/cameras/{camera_id}/optics/reset-focus",
    response_model=CameraOpticsOut,
    tags=["cameras"],
)
async def reset_camera_focus(camera_id: UUID) -> CameraOpticsOut:
    """Reset the camera's focus, then run its autofocus (U1-21-04)."""
    _controllable(camera_id)
    return await _write_optics(
        camera_id, lambda: pg_repo.request_camera_focus(camera_id, "reset")
    )


@app.post(
    "/cameras/{camera_id}/zones/checked",
    response_model=CameraOpticsOut,
    tags=["cameras"],
)
async def mark_camera_zones_checked(camera_id: UUID) -> CameraOpticsOut:
    """The operator confirms that all the camera's zones and lines still
    fit after a zoom. Returns the camera's optics; 409, as the other
    zoom and focus endpoints, when zoom and focus are turned off. It
    works while the camera cannot be reached."""
    return await _mark_checked(
        camera_id, lambda: pg_repo.mark_zones_checked(camera_id)
    )


@app.post(
    "/cameras/{camera_id}/zones/{zone_id}/checked",
    response_model=CameraOpticsOut,
    tags=["cameras"],
)
async def mark_camera_zone_checked(
    camera_id: UUID, zone_id: UUID
) -> CameraOpticsOut:
    """The operator confirms that one zone still fits after a zoom; the
    camera's other zones and lines keep their marks. As
    POST /cameras/{camera_id}/zones/checked, and 404 when the camera
    has no such zone."""
    return await _mark_checked(
        camera_id,
        lambda: pg_repo.mark_zone_checked(camera_id, zone_id),
        missing="zone",
    )


@app.post(
    "/cameras/{camera_id}/lines/{line_id}/checked",
    response_model=CameraOpticsOut,
    tags=["cameras"],
)
async def mark_camera_line_checked(
    camera_id: UUID, line_id: UUID
) -> CameraOpticsOut:
    """As POST /cameras/{camera_id}/zones/{zone_id}/checked, for one
    line."""
    return await _mark_checked(
        camera_id,
        lambda: pg_repo.mark_line_checked(camera_id, line_id),
        missing="line",
    )


async def _mark_checked(
    camera_id: UUID, mark, missing: str = ""
) -> CameraOpticsOut:
    """Run mark, which confirms zones or lines after a zoom, and return
    the camera's optics. When missing names a kind, mark returns False
    for an item the camera does not have, which is a 404."""
    if not config.camera_optics_enabled:
        raise HTTPException(
            status_code=409, detail="Zoom and focus are turned off"
        )
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        found = await mark()
    except Exception:
        logger.exception("Could not mark the zones of %s checked", camera_id)
        raise HTTPException(
            status_code=503, detail="Could not mark the zones checked"
        )
    if missing and not found:
        raise HTTPException(
            status_code=404, detail=f"The camera has no such {missing}"
        )
    return await _camera_optics(camera_id)


MAX_CLIP_DURATION_MS = 10 * 60 * 1000
# shortcut: caches positive clip sizes for 120 s; if video-service
# rebuilds after cache expiry, seeks past 120 s read a new MP4.
CLIP_INFO_CACHE_TTL_SECONDS = 120.0
_CLIP_INFO_CACHE_MAX_ENTRIES = 512
_clip_info_cache: dict[tuple[str, int, int], tuple[float, dict]] = {}


def _get_cached_clip_info(key: tuple[str, int, int]) -> dict | None:
    entry = _clip_info_cache.get(key)
    if entry is None:
        return None
    expires_at, info = entry
    if time_mod.monotonic() >= expires_at:
        _clip_info_cache.pop(key, None)
        return None
    return dict(info)


def _store_clip_info(key: tuple[str, int, int], info: dict) -> None:
    if not info.get("available") or int(info.get("file_size", 0)) <= 0:
        return
    now = time_mod.monotonic()
    if len(_clip_info_cache) >= _CLIP_INFO_CACHE_MAX_ENTRIES:
        expired = [k for k, (exp, _) in _clip_info_cache.items() if exp <= now]
        for k in expired:
            _clip_info_cache.pop(k, None)
        if len(_clip_info_cache) >= _CLIP_INFO_CACHE_MAX_ENTRIES:
            _clip_info_cache.pop(next(iter(_clip_info_cache)), None)
    _clip_info_cache[key] = (now + CLIP_INFO_CACHE_TTL_SECONDS, dict(info))


async def _get_or_fetch_clip_info(
    camera_id: str,
    start_time_ms: int,
    end_time_ms: int,
    anomaly_id: str = "",
) -> dict:
    key = (camera_id, start_time_ms, end_time_ms)
    cached = _get_cached_clip_info(key)
    if cached is not None:
        return cached
    info = await _fetch_clip_info_or_503(
        camera_id, start_time_ms, end_time_ms, anomaly_id=anomaly_id
    )
    _store_clip_info(key, info)
    return info


def _compute_clip_window(
    camera_id: UUID,
    start_dt: datetime,
    end_dt: datetime,
    center_dt: datetime,
) -> tuple[str, int, int]:
    """Return padded (camera_id, start_ms, end_ms) capped to 10 min.

    A window longer than 10 minutes is cut around center_dt.
    """
    if end_dt < start_dt:
        end_dt = start_dt

    pad_ms = max(0, config.clip_padding_seconds) * 1000
    start_ms = max(1, int(start_dt.timestamp() * 1000) - pad_ms)
    end_ms = max(start_ms, int(end_dt.timestamp() * 1000) + pad_ms)

    if end_ms - start_ms > MAX_CLIP_DURATION_MS:
        center_ms = max(1, int(center_dt.timestamp() * 1000))
        half_ms = MAX_CLIP_DURATION_MS // 2
        clamped_start = max(start_ms, center_ms - half_ms)
        clamped_end = min(end_ms, clamped_start + MAX_CLIP_DURATION_MS)
        if clamped_end - clamped_start < MAX_CLIP_DURATION_MS:
            clamped_start = max(start_ms, clamped_end - MAX_CLIP_DURATION_MS)
        start_ms, end_ms = clamped_start, clamped_end

    return str(camera_id), start_ms, end_ms


def _compute_anomaly_clip_window(
    anomaly: AnomalyDetail,
) -> tuple[str, int, int]:
    """Clip window for an anomaly, centred on its detection time."""
    return _compute_clip_window(
        anomaly.camera_id,
        anomaly.event_start or anomaly.detected_at,
        anomaly.event_end or anomaly.detected_at,
        anomaly.detected_at,
    )


def _compute_event_clip_window(event: EventDetail) -> tuple[str, int, int]:
    """Clip window for an event (U3-33-03), centred on when it occurred.

    occurred_at is the event's end time, or its start time without one.
    """
    return _compute_clip_window(
        event.camera_id,
        event.event_start or event.occurred_at,
        event.event_end or event.occurred_at,
        event.occurred_at,
    )


async def _load_anomaly_for_video(anomaly_id: UUID) -> AnomalyDetail:
    """The anomaly a video request is about, or 404, or 503."""
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    try:
        anomaly = await pg_repo.get_anomaly(anomaly_id)
    except Exception:
        logger.exception("Could not load anomaly %s for video", anomaly_id)
        raise HTTPException(status_code=503, detail="Could not load anomaly")
    if anomaly is None:
        raise HTTPException(status_code=404, detail="Anomaly not found")
    return anomaly


async def _resolve_anomaly_clip_target(
    anomaly_id: UUID,
) -> tuple[str, int, int]:
    """Look up anomaly camera and padded time range from PostgreSQL."""
    return _compute_anomaly_clip_window(
        await _load_anomaly_for_video(anomaly_id)
    )


async def _load_event_for_video(event_id: UUID) -> EventDetail:
    """The event a video request is about, or 404, or 503."""
    repo = _require_repo()
    try:
        event = await repo.get_event(event_id)
    except Exception:
        logger.exception("Could not load event %s for video", event_id)
        raise HTTPException(status_code=503, detail="Could not load event")
    if event is None:
        raise HTTPException(status_code=404, detail="Event not found")
    return event


async def _resolve_event_clip_target(event_id: UUID) -> tuple[str, int, int]:
    """Look up event camera and padded time range from PostgreSQL."""
    return _compute_event_clip_window(await _load_event_for_video(event_id))


async def _fetch_clip_info_or_503(
    camera_id: str,
    start_time_ms: int,
    end_time_ms: int,
    anomaly_id: str = "",
) -> dict:
    info = await asyncio.to_thread(
        video_service_client.get_clip_info,
        camera_id,
        start_time_ms,
        end_time_ms,
        anomaly_id,
    )
    if info is None:
        raise HTTPException(
            status_code=503, detail="Video service unavailable"
        )
    return info


def _parse_range_header(range_header: str, file_size: int) -> tuple[int, int]:
    """Parse HTTP Range 'bytes=...' header and return (start, end)."""
    range_spec = range_header[6:].strip()
    parts = range_spec.split("-", 1)
    try:
        if not parts[0]:
            if len(parts) <= 1 or not parts[1]:
                raise ValueError
            suffix_len = int(parts[1])
            if suffix_len <= 0:
                raise ValueError
            start = max(0, file_size - suffix_len) if file_size > 0 else 0
            end = file_size - 1 if file_size > 0 else 0
        else:
            start = int(parts[0])
            end = (
                int(parts[1])
                if len(parts) > 1 and parts[1]
                else (file_size - 1 if file_size > 0 else 0)
            )
    except ValueError:
        raise HTTPException(
            status_code=416,
            detail="Invalid Range header",
            headers={"Content-Range": f"bytes */{file_size}"},
        )

    if file_size > 0 and (start < 0 or start >= file_size or end < start):
        raise HTTPException(
            status_code=416,
            detail="Requested range not satisfiable",
            headers={"Content-Range": f"bytes */{file_size}"},
        )

    end = min(end, file_size - 1) if file_size > 0 else 0
    return start, end


def _build_clip_stream_response(
    request: Request,
    camera_id: str,
    start_time_ms: int,
    end_time_ms: int,
    file_size: int,
    filename: str,
    anomaly_id: str = "",
) -> StreamingResponse:
    """Build a 200 or 206 MP4 StreamingResponse from video-service."""
    range_header = request.headers.get("Range")

    if range_header and range_header.startswith("bytes="):
        start, end = _parse_range_header(range_header, file_size)
        content_length = (end - start + 1) if file_size > 0 else 0

        def iter_range_stream():
            bytes_left = content_length
            try:
                for chunk in video_service_client.stream_clip(
                    camera_id,
                    start_time_ms,
                    end_time_ms,
                    offset_bytes=start,
                    anomaly_id=anomaly_id,
                ):
                    if not chunk or bytes_left <= 0:
                        break
                    if len(chunk) > bytes_left:
                        yield chunk[:bytes_left]
                        break
                    yield chunk
                    bytes_left -= len(chunk)
            except Exception as e:
                _clip_info_cache.pop(
                    (camera_id, start_time_ms, end_time_ms), None
                )
                logger.error(
                    "Error streaming clip range for camera=%s: %s",
                    camera_id,
                    e,
                )
                raise

        headers = {
            "Content-Range": f"bytes {start}-{end}/{file_size}",
            "Accept-Ranges": "bytes",
            "Content-Length": str(content_length),
            "Content-Disposition": f'inline; filename="{filename}"',
        }
        return StreamingResponse(
            iter_range_stream(),
            status_code=206,
            media_type="video/mp4",
            headers=headers,
        )

    def iter_full_stream():
        try:
            yield from video_service_client.stream_clip(
                camera_id,
                start_time_ms,
                end_time_ms,
                offset_bytes=0,
                anomaly_id=anomaly_id,
            )
        except Exception as e:
            _clip_info_cache.pop((camera_id, start_time_ms, end_time_ms), None)
            logger.error(
                "Error streaming full clip for camera=%s: %s",
                camera_id,
                e,
            )
            raise

    headers = {
        "Accept-Ranges": "bytes",
        "Content-Disposition": f'inline; filename="{filename}"',
    }
    if file_size > 0:
        headers["Content-Length"] = str(file_size)

    return StreamingResponse(
        iter_full_stream(),
        status_code=200,
        media_type="video/mp4",
        headers=headers,
    )


@app.get("/anomalies/{anomaly_id}/video/info", tags=["analytics"])
async def get_anomaly_video_info(anomaly_id: UUID):
    """Retrieve metadata about the anomaly clip from video-service."""
    camera_id, start_ms, end_ms = await _resolve_anomaly_clip_target(
        anomaly_id
    )
    return await _get_or_fetch_clip_info(
        camera_id, start_ms, end_ms, anomaly_id=str(anomaly_id)
    )


# How far outside the clip boxes are read, so that a box can be placed
# between two stored ones also at the clip's first and last second.
_OVERLAY_MARGIN_MS = 2000


async def _overlay_boxes(
    item: AnomalyDetail | EventDetail, start_ms: int, end_ms: int
) -> dict[str, list[list[float]]]:
    """The stored boxes of the event's tracks, or {} when unavailable.

    The markings are an extra on top of the video, so InfluxDB being off
    or failing gives none rather than an error.
    """
    if positions_repo is None or not item.tracks:
        return {}
    # Sign: a box stored at camera time t is drawn at t + offset in the
    # clip, so a positive offset draws it later and the clip window maps
    # to camera times offset earlier.
    offset = config.overlay_time_offset_ms
    try:
        return await positions_repo.boxes(
            str(item.camera_id),
            item.channel_id,
            [track.track_id for track in item.tracks],
            start_ms - _OVERLAY_MARGIN_MS - offset,
            end_ms + _OVERLAY_MARGIN_MS - offset,
        )
    except Exception:
        logger.warning(
            "Could not read stored boxes for event %s",
            item.event_id,
            exc_info=True,
        )
        return {}


async def _overlay_zone(event_id: UUID) -> OverlayZone | None:
    """The zone of the event, or None also when it fails."""
    try:
        return await pg_repo.get_event_zone(event_id)
    except Exception:
        logger.warning(
            "Could not read the zone of event %s", event_id, exc_info=True
        )
        return None


async def _overlay_places(
    item: AnomalyDetail | EventDetail, at: datetime
) -> tuple[list[OverlayZone], list[OverlayLine]]:
    """The camera's zones and lines at the event; none if it fails."""
    try:
        return await pg_repo.get_places_at(
            item.camera_id, item.channel_id, at, item.event_id
        )
    except Exception:
        logger.warning(
            "Could not read the zones and lines of event %s",
            item.event_id,
            exc_info=True,
        )
        return [], []


async def _video_overlay(
    item: AnomalyDetail | EventDetail,
    start_ms: int,
    end_ms: int,
    at: datetime,
) -> VideoOverlay:
    """What to mark in the clip from start_ms to end_ms of an event.

    item is the event, or an anomaly of it: both carry the event's
    camera, channel and tracks. at is when the event occurred, for the
    zones and lines as they were then. An anomaly and a regular event
    are marked by this one function, so their markings are the same.
    """
    boxes, zone, (zones, lines) = await asyncio.gather(
        _overlay_boxes(item, start_ms, end_ms),
        _overlay_zone(item.event_id),
        _overlay_places(item, at),
    )
    # Camera time t to clip time: t + offset - clip start (see
    # _overlay_boxes for the sign of the offset).
    shift = config.overlay_time_offset_ms - start_ms
    tracks = [
        OverlayTrack(
            track_id=track.track_id,
            role=track.role,
            object_type=track.object_type,
            boxes=[[box[0] + shift, *box[1:]] for box in track_boxes],
        )
        for track in item.tracks
        if (track_boxes := boxes.get(track.track_id))
    ]
    return VideoOverlay(
        clip_start=datetime.fromtimestamp(start_ms / 1000, tz=timezone.utc),
        clip_end=datetime.fromtimestamp(end_ms / 1000, tz=timezone.utc),
        tracks=tracks,
        zone=zone,
        zones=zones,
        lines=lines,
        max_box_age_ms=config.overlay_max_box_gap_ms,
    )


@app.get(
    "/anomalies/{anomaly_id}/overlay",
    response_model=VideoOverlay,
    tags=["analytics"],
)
async def get_anomaly_overlay(anomaly_id: UUID):
    """What to mark in the anomaly's video (U3-34-02).

    The stored bounding boxes of the tracks of the anomaly's event,
    timed from the start of the clip that GET /anomalies/{id}/video
    serves, and the event's zone. Only the event's own tracks are
    returned (U3-34-04). zones and lines are all of the camera's, as
    they were at the event, for the user to show on request; the
    event's own zone or line is marked involved.
    """
    anomaly = await _load_anomaly_for_video(anomaly_id)
    _, start_ms, end_ms = _compute_anomaly_clip_window(anomaly)
    return await _video_overlay(
        anomaly,
        start_ms,
        end_ms,
        anomaly.event_start or anomaly.detected_at,
    )


@app.get(
    "/events/{event_id}/overlay",
    response_model=VideoOverlay,
    tags=["analytics"],
)
async def get_event_overlay(event_id: UUID):
    """What to mark in a regular event's video (U3-34-11).

    The same as GET /anomalies/{id}/overlay, for an event whether or not
    it has an anomaly: the boxes are timed from the start of the clip
    that GET /events/{id}/video serves.
    """
    event = await _load_event_for_video(event_id)
    _, start_ms, end_ms = _compute_event_clip_window(event)
    return await _video_overlay(
        event, start_ms, end_ms, event.event_start or event.occurred_at
    )


@app.get("/anomalies/{anomaly_id}/video", tags=["analytics"])
async def get_anomaly_video_clip(anomaly_id: UUID, request: Request):
    """Stream anomaly MP4 video clip via gRPC with Range support."""
    camera_id, start_ms, end_ms = await _resolve_anomaly_clip_target(
        anomaly_id
    )
    info = await _get_or_fetch_clip_info(
        camera_id, start_ms, end_ms, anomaly_id=str(anomaly_id)
    )
    if not info.get("available"):
        raise HTTPException(
            status_code=404, detail="Clip not found for anomaly"
        )

    return _build_clip_stream_response(
        request=request,
        camera_id=camera_id,
        start_time_ms=start_ms,
        end_time_ms=end_ms,
        file_size=int(info.get("file_size", 0)),
        filename=f"{anomaly_id}.mp4",
        anomaly_id=str(anomaly_id),
    )


@app.get("/events/{event_id}/video/info", tags=["analytics"])
async def get_event_video_info(event_id: UUID):
    """Retrieve metadata about an event's clip from video-service."""
    camera_id, start_ms, end_ms = await _resolve_event_clip_target(event_id)
    return await _get_or_fetch_clip_info(camera_id, start_ms, end_ms)


@app.get("/events/{event_id}/video", tags=["analytics"])
async def get_event_video_clip(event_id: UUID, request: Request):
    """Stream an event's MP4 video clip via gRPC with Range support."""
    camera_id, start_ms, end_ms = await _resolve_event_clip_target(event_id)
    info = await _get_or_fetch_clip_info(camera_id, start_ms, end_ms)
    if not info.get("available"):
        raise HTTPException(status_code=404, detail="Clip not found for event")

    return _build_clip_stream_response(
        request=request,
        camera_id=camera_id,
        start_time_ms=start_ms,
        end_time_ms=end_ms,
        file_size=int(info.get("file_size", 0)),
        filename=f"{event_id}.mp4",
    )


# --------------------------------------------------------------------
# Camera image health (story T1-19)
# --------------------------------------------------------------------


def _camera_name(labels: dict, camera_id) -> str | None:
    return (labels.get(str(camera_id)) or {}).get("name")


def _require_repo() -> PostgresRepo:
    if pg_repo is None:
        raise HTTPException(
            status_code=503, detail="PostgreSQL repository not ready"
        )
    return pg_repo


def _named_periods(periods: List[CameraHealthPeriod]):
    labels = configured_camera_labels()
    for period in periods:
        period.camera_name = _camera_name(labels, period.camera_id)
    return periods


@app.get(
    "/camera-health", response_model=CameraHealthOverview, tags=["cameras"]
)
async def get_camera_health() -> CameraHealthOverview:
    """The current image health of every camera Part 1 knows.

    Not stored: it comes from Part 1's stream. connected is False while
    there is no stream, and every camera is then unknown.
    """
    if camera_health_monitor is None:
        return CameraHealthOverview(connected=False, cameras=[])
    labels = configured_camera_labels()
    cameras = [
        CameraHealth(
            **{
                **state.model_dump(),
                "camera_name": _camera_name(labels, state.camera_id),
            }
        )
        for state in camera_health_monitor.states()
    ]
    return CameraHealthOverview(
        connected=camera_health_monitor.connected, cameras=cameras
    )


@app.get(
    "/camera-health/periods",
    response_model=List[CameraHealthPeriod],
    tags=["cameras"],
)
async def get_camera_health_periods(
    camera_id: UUID | None = None,
    limit: int = Query(default=100, ge=1, le=500),
) -> List[CameraHealthPeriod]:
    """Stored periods of image health problems, newest first."""
    repo = _require_repo()
    try:
        periods = await repo.get_camera_health_periods(camera_id, limit)
    except Exception:
        logger.exception("Could not load camera health periods")
        raise HTTPException(
            status_code=503, detail="Could not load camera health periods"
        )
    return _named_periods(periods)


@app.get(
    "/camera-health/notifications",
    response_model=CameraHealthNotifications,
    tags=["cameras"],
)
async def get_camera_health_notifications(
    limit: int = Query(default=50, ge=1, le=500),
) -> CameraHealthNotifications:
    """The newest periods of every camera, and how many are unseen."""
    repo = _require_repo()
    try:
        periods = await repo.get_camera_health_periods(None, limit)
        unseen = await repo.count_unseen_camera_health_periods()
    except Exception:
        logger.exception("Could not load camera health notifications")
        raise HTTPException(
            status_code=503,
            detail="Could not load camera health notifications",
        )
    return CameraHealthNotifications(
        unseen_count=unseen, periods=_named_periods(periods)
    )


@app.put(
    "/camera-health/periods/seen",
    status_code=204,
    tags=["cameras"],
)
async def mark_all_camera_health_periods_seen(
    up_to: datetime | None = None,
) -> None:
    """Mark every unseen period seen for every user, also those beyond
    the notification list. With up_to, only periods that started at or
    before it, so a period that started after the list was shown stays
    unseen."""
    repo = _require_repo()
    try:
        await repo.mark_all_camera_health_periods_seen(up_to)
    except Exception:
        logger.exception("Could not mark the periods seen")
        raise HTTPException(
            status_code=503, detail="Could not update the periods"
        )


@app.put(
    "/camera-health/periods/{period_id}/seen",
    status_code=204,
    tags=["cameras"],
)
async def mark_camera_health_period_seen(period_id: UUID) -> None:
    """Mark a period seen for every user."""
    repo = _require_repo()
    try:
        found = await repo.mark_camera_health_period_seen(period_id)
    except Exception:
        logger.exception("Could not mark period %s seen", period_id)
        raise HTTPException(
            status_code=503, detail="Could not update the period"
        )
    if not found:
        raise HTTPException(status_code=404, detail="Period not found")
