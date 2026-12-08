"""Ingestion service entry point.

Flow:
  Camera Websocket → parse_axis_message → GrpcClient → Part 1
"""

import asyncio
import functools
from concurrent.futures import ThreadPoolExecutor
import json
import logging
import math
import sys
import os
import threading
from typing import Any, Awaitable, Callable
from uuid import UUID
from urllib.parse import quote, urlencode

import aiohttp
from aiohttp import WSMsgType, web
from dotenv import load_dotenv

import developer_stream
from camera_health import stream_camera_health
from camera_login import camera_session_token
from camera_snapshot import (
    SNAPSHOT_PORT,
    Snapshots,
    camera_context,
    camera_tls,
    capture_snapshots,
    snapshot_allowed,
)
from config import Config, CameraConfig
from domain import TrackObservation, Detection, TrackEvent
from grpc_client import GrpcClient
from replay import replay
from camera_optics import run_camera_optics, watch_in_thread
from sound_level import stream_sound_level
from video_streamer import (
    RedactCredentialsFilter,
    redact_url_credentials,
    stream_rtsp,
)

# Dedicated executor for continuous video streaming so RTSP captures
# do not starve asyncio's default executor used for metadata delivery.
video_executor = ThreadPoolExecutor(thread_name_prefix="video-streamer")

# --------------------------------------------------------------------
# Logging
# --------------------------------------------------------------------
_log_handler = logging.StreamHandler(sys.stdout)
# Camera passwords in RTSP URLs must never reach `docker logs`, also
# not through tracebacks that gRPC or PyAV log themselves.
_log_handler.addFilter(RedactCredentialsFilter())
logging.basicConfig(
    level=logging.INFO,
    format="%(asctime)s %(levelname)-8s %(name)s — %(message)s",
    handlers=[_log_handler],
)
logger = logging.getLogger(__name__)


def _classification(raw: dict[str, Any]) -> tuple[str, float]:
    """Return a detection's class type and score as the camera reports
    them in its `class` object, falling back to top-level fields."""
    classification = raw.get("class", {}) or {}
    class_type = str(
        classification.get("type") or raw.get("type") or "unknown"
    )
    class_score = float(
        classification.get("score")
        if classification.get("score") is not None
        else raw.get("score", 0.0)
    )
    return class_type, class_score


_BOX_SIDES = ("top", "bottom", "left", "right")


def _bounding_box(raw: dict[str, Any]) -> dict[str, float] | None:
    """Return a detection's box sides, or None when the camera sent no
    usable position. A missing or null box or side must not become 0.0,
    since that places the object in the image corner. A NaN or infinite
    side is not a position either, and InfluxDB rejects the events that
    would carry it."""
    bbox = raw.get("bounding_box")
    if not isinstance(bbox, dict):
        return None
    if any(bbox.get(side) is None for side in _BOX_SIDES):
        return None
    box = {side: float(bbox[side]) for side in _BOX_SIDES}
    if not all(math.isfinite(value) for value in box.values()):
        return None
    return box


def parse_camera_message(
    parsed: dict[str, Any], camera_id: str = ""
) -> TrackObservation | None:
    """Parse a websocket JSON payload into a TrackObservation from the
    camera with camera_id. The payload only names the channel, which
    repeats across cameras."""
    try:
        # Example format from demo.py
        data = parsed.get("params", {}).get("data", {})
        if not data:
            return None

        channel_id = str(data.get("channel_id", "unknown"))
        timestamp = str(data.get("timestamp", ""))

        raw_detections = data.get("detections", [])
        detections = []
        for raw in raw_detections:
            try:
                # The payload has box, track ID, type, and score fields.
                # Using defaults for type/score if they are missing
                bbox = _bounding_box(raw)
                if bbox is None:
                    logger.warning(
                        "Skipping detection without a position: %s", raw
                    )
                    continue
                class_type, class_score = _classification(raw)
                detections.append(
                    Detection(
                        object_track_id=str(
                            raw.get("object_track_id", "unknown")
                        ),
                        class_type=class_type,
                        class_score=class_score,
                        bounding_box_top=bbox["top"],
                        bounding_box_bottom=bbox["bottom"],
                        bounding_box_left=bbox["left"],
                        bounding_box_right=bbox["right"],
                        carries_bag=bool(
                            (raw.get("class") or {}).get("carries_bag", False)
                        ),
                    )
                )
            except (KeyError, TypeError, ValueError) as exc:
                logger.warning(
                    "Skipping malformed detection entry: %s — %s", raw, exc
                )

        raw_events = data.get("track_events", [])
        track_events = []
        for raw_event in raw_events:
            try:
                track_events.append(
                    TrackEvent(
                        object_track_id=str(
                            raw_event.get("object_track_id", "unknown")
                        ),
                        event_type=str(raw_event.get("type", "unknown")),
                    )
                )
            except (KeyError, TypeError, ValueError) as exc:
                logger.warning(
                    "Skipping malformed event entry: %s — %s", raw_event, exc
                )

        return TrackObservation(
            channel_id=channel_id,
            timestamp=timestamp,
            detections=detections,
            track_events=track_events,
            camera_id=camera_id,
        )

    except Exception as exc:
        logger.error(
            "Unexpected error parsing Axis message: %s", exc, exc_info=True
        )
        return None


async def forward_camera_message(
    data: str, camera_id: str, grpc_client: GrpcClient
) -> str:
    """Parse one camera WebSocket message and send it to Part 1.

    Direct camera ingestion and the developer stream share this path.
    Returns "accepted" or "rejected" from Part 1's answer, or "ignored"
    for a message without observation data, such as a subscription
    reply. Raises ValueError when the message is not valid JSON.
    """
    observation = parse_camera_message(json.loads(data), camera_id)
    if observation is None:
        return "ignored"
    # Cameras share channel IDs, so the observation carries the camera
    # ID to tell them apart.
    sent = await asyncio.to_thread(grpc_client.send, observation)
    return "accepted" if sent else "rejected"


async def request_json(
    websocket: aiohttp.ClientWebSocketResponse, request: dict[str, Any]
) -> dict[str, Any]:
    await websocket.send_json(request)
    message = await websocket.receive(timeout=10)
    if message.type != WSMsgType.TEXT:
        raise RuntimeError(f"Expected JSON response, got {message.type}")
    response = json.loads(message.data)
    if "error" in response:
        raise RuntimeError(f"JSON-RPC request failed: {response['error']}")
    return response


# WebSocket ping interval of the metadata stream. Without a pong within
# half of it, aiohttp closes the stream, so a camera that reboots or
# loses its cable ends the stream instead of leaving it half open.
METADATA_PING_SECONDS = 10.0
# Wait before the metadata stream reconnects. It doubles after each
# attempt up to the maximum, and starts again from the first value
# after a subscription succeeds.
METADATA_RECONNECT_SECONDS = 2.0
METADATA_RECONNECT_MAX_SECONDS = 30.0


async def stream_camera(
    camera: CameraConfig,
    session: aiohttp.ClientSession,
    handle: Callable[[str], Awaitable[Any]],
    session_token: str | None = None,
) -> bool:
    """Subscribe to the camera's metadata and pass each message to
    handle: forward_camera_message here, the developer sender
    sends it on to staging unchanged. The sender passes the
    session_token it got when it checked the camera; ingestion logs in
    here.

    Connects once and returns when the stream fails or ends, True if
    the subscription succeeded first. follow_camera_metadata and the
    developer sender's _run_leg connect again."""
    subscribed = False
    try:
        logger.info("Connecting to camera %s", camera.host)
        if session_token is None:
            session_token = await camera_session_token(camera, session)
        query = urlencode({"wssession": session_token, "apis": "data-hub"})
        websocket_url = f"wss://{camera.host}/vapix/ws/v1?{query}"

        async with session.ws_connect(
            websocket_url,
            ssl=camera_tls(camera),
            heartbeat=METADATA_PING_SECONDS,
        ) as websocket:
            # Subscribe to metadata
            subscription = await request_json(
                websocket,
                {
                    "jsonrpc": "2.0",
                    "id": f"subscribe-scene-metadata-{camera.host}",
                    "method": "data-hub_v1:subscribe",
                    "params": {
                        "filters": [
                            {
                                "topics": [camera.topic],
                                "instanceFilter": [
                                    {"channel_id": camera.channel_id}
                                ],
                            }
                        ],
                        "startFrom": {"position": "new"},
                    },
                },
            )
            logger.info(
                "Subscription successful for %s: %s", camera.host, subscription
            )
            subscribed = True

            async for message in websocket:
                if message.type == WSMsgType.TEXT:
                    logger.debug("Received msg: %s", message.data[:200])
                    await handle(message.data)
                elif message.type == WSMsgType.ERROR:
                    logger.error(
                        "Websocket error on %s: %s",
                        camera.host,
                        websocket.exception(),
                    )
                    break
                else:
                    break
            logger.warning(
                "Metadata stream from %s closed (code %s)",
                camera.host,
                websocket.close_code,
            )
    except Exception as exc:
        logger.error("Error streaming from camera %s: %s", camera.host, exc)
    return subscribed


async def follow_camera_metadata(
    camera: CameraConfig,
    session: aiohttp.ClientSession,
    handle: Callable[[str], Awaitable[Any]],
) -> None:
    """Stream the camera's metadata until cancelled, connecting again
    after each failed or ended stream, so detections come back after a
    camera reboot without restarting ingestion."""
    delay = METADATA_RECONNECT_SECONDS
    while True:
        if await stream_camera(camera, session, handle):
            delay = METADATA_RECONNECT_SECONDS
        logger.warning(
            "Metadata stream from %s ended, reconnecting in %gs",
            camera.host,
            delay,
        )
        await asyncio.sleep(delay)
        delay = min(delay * 2, METADATA_RECONNECT_MAX_SECONDS)


def camera_rtsp_url(camera: CameraConfig) -> str:
    if camera.rtsp_url:
        return camera.rtsp_url
    user = quote(camera.username, safe="")
    pwd = quote(camera.password, safe="")
    return f"rtsp://{user}:{pwd}@{camera.host}/axis-media/media.amp"


async def stream_camera_video(
    camera: CameraConfig, grpc_client: GrpcClient
) -> None:
    camera_id = camera.camera_id or f"camera{camera.channel_id}"
    rtsp_url = camera_rtsp_url(camera)
    loop = asyncio.get_running_loop()
    while True:
        try:
            logger.info(
                "Starting video stream for %s from %s", camera_id, camera.host
            )
            await loop.run_in_executor(
                video_executor, stream_rtsp, camera_id, rtsp_url, grpc_client
            )
        except asyncio.CancelledError:
            logger.info("Video stream for %s cancelled", camera_id)
            raise
        except Exception as exc:
            logger.error(
                "Video stream error for %s: %s",
                camera_id,
                redact_url_credentials(str(exc), rtsp_url),
            )

        logger.info(
            "Video stream for %s ended or interrupted, reconnecting in 2s...",
            camera_id,
        )
        await asyncio.sleep(2)


def watch_desired_optics(
    grpc_client: GrpcClient, camera_id: str, deliver
) -> Callable[[], None]:
    """Follow Part 1's desired optics of one developer camera in a
    thread, as ingestion does for its cameras, and return the function
    that ends it. Ending also cancels the open stream, so the thread
    does not wait in it for a change that may never come."""
    stopped = threading.Event()
    calls: list = []

    def open_stream(camera_ids):
        call = grpc_client.watch_camera_optics(camera_ids)
        if call is not None:
            calls.append(call)
            if stopped.is_set():  # ended while it opened
                call.cancel()
        return call

    threading.Thread(
        target=watch_in_thread,
        args=(open_stream, [camera_id], deliver, stopped),
        name=f"developer-optics-{camera_id}",
        daemon=True,
    ).start()

    def stop() -> None:
        stopped.set()
        for call in calls:
            call.cancel()

    return stop


def developer_camera_ids() -> list[str]:
    """The cameras that may send image health, sound and zoom and focus
    to the developer receiver, never a real camera's ID:
    DEVELOPER_CAMERAS, or the d1 and d2 slots when it is unset or
    empty."""
    return os.getenv("DEVELOPER_CAMERAS", "").split() or list(
        developer_stream.DEFAULT_DEVELOPER_CAMERAS
    )


async def serve_developer_stream(
    config: Config, grpc_client: GrpcClient
) -> None:
    """Receive metadata and video forwarded from developer cameras."""

    async def forward(data: str, camera_id: str) -> str:
        return await forward_camera_message(data, camera_id, grpc_client)

    def forward_video(chunks) -> bool:
        # The same Part 1 entry point as stream_camera_video.
        response = grpc_client.stream_video(chunks)
        return bool(response is not None and response.success)

    # The same Part 1 calls as direct ingestion.
    async def forward_health(health):
        return await asyncio.to_thread(grpc_client.send_camera_health, health)

    async def forward_sound(sound):
        return await asyncio.to_thread(grpc_client.send_sound_level, sound)

    async def forward_optics(optics):
        return await asyncio.to_thread(grpc_client.send_camera_optics, optics)

    def watch_optics(camera_id, deliver):
        return watch_desired_optics(grpc_client, camera_id, deliver)

    app = developer_stream.create_app(
        forward,
        enabled=config.developer_streaming_enabled,
        forward_video=forward_video,
        snapshot_camera_ids=os.getenv(
            "DEVELOPER_SNAPSHOT_CAMERAS", ""
        ).split(),
        forward_health=forward_health,
        forward_sound=forward_sound,
        forward_optics=forward_optics,
        watch_optics=watch_optics,
        developer_camera_ids=developer_camera_ids(),
    )
    runner = web.AppRunner(app)
    await runner.setup()
    try:
        site = web.TCPSite(runner, "0.0.0.0", config.developer_stream_port)
        await site.start()
        logger.info(
            "Developer stream receiver on port %d, streaming %s",
            config.developer_stream_port,
            "enabled" if config.developer_streaming_enabled else "disabled",
        )
        await asyncio.Event().wait()
    finally:
        await runner.cleanup()
        grpc_client.close()


async def serve_camera_snapshots(cameras, session):
    cameras = [camera for camera in cameras if snapshot_allowed(camera)]
    try:
        camera_ids = [str(UUID(camera.camera_id)) for camera in cameras]
        if len(set(camera_ids)) != len(camera_ids):
            raise ValueError("Camera UUIDs must be distinct")
        context = camera_context() if cameras else None
    except (OSError, ValueError) as exc:
        logger.error(
            "Camera snapshot setup failed. Check camera UUIDs and CA: %s", exc
        )
        return

    app = web.Application()
    snapshots = Snapshots(app)

    async def capture(camera, camera_id):
        async def publish(image):
            snapshots.put(camera_id, image)

        await capture_snapshots(camera, session, context, publish)

    runner = web.AppRunner(app)
    await runner.setup()
    try:
        await web.TCPSite(runner, "0.0.0.0", SNAPSHOT_PORT).start()
        await asyncio.gather(
            asyncio.Event().wait(),
            *(
                capture(camera, camera_id)
                for camera, camera_id in zip(cameras, camera_ids, strict=True)
            ),
        )
    except OSError as exc:
        logger.error("Camera snapshot server failed: %s", exc)
    finally:
        await runner.cleanup()


async def async_main() -> None:
    load_dotenv()
    metadata_path = os.getenv("DEMO_METADATA_FILE")
    # The replay and the developer receiver read no camera.
    receiver = bool(os.getenv("DEVELOPER_STREAM_PORT"))
    config = Config.from_env(require_cameras=not (metadata_path or receiver))

    # --- gRPC client ---
    grpc_client = GrpcClient(target=config.grpc_target)
    grpc_client.connect()

    if config.developer_stream_port is not None:
        await serve_developer_stream(config, grpc_client)
        return

    # Staging and the replay Job use a finite metadata capture.
    # Shift it to current time while preserving frame offsets.
    if metadata_path:
        try:
            report = await replay(
                metadata_path,
                grpc_client,
                # Part 1 finds a camera's zones by its ID, so the replay
                # names the camera it stands in for.
                functools.partial(
                    parse_camera_message, camera_id=os.getenv("CAMERA_ID", "")
                ),
                os.getenv("DEMO_REPLAY_REPORT"),
                id_prefix=os.getenv("DEMO_REPLAY_RUN_ID"),
            )
        finally:
            grpc_client.close()
        logger.info(
            "Replayed %d observations with %d isolated track IDs",
            report["observations_sent"],
            len(report["track_ids"]),
        )
        return

    logger.info(
        "Starting ingestion service via Websocket for %d camera(s)",
        len(config.cameras),
    )
    timeout = aiohttp.ClientTimeout(total=None, connect=10)
    async with aiohttp.ClientSession(timeout=timeout) as session:
        tasks = [
            follow_camera_metadata(
                cam,
                session,
                functools.partial(
                    forward_camera_message,
                    camera_id=cam.camera_id,
                    grpc_client=grpc_client,
                ),
            )
            for cam in config.cameras
        ]
        if config.enable_video_stream:
            tasks.extend(
                [
                    stream_camera_video(cam, grpc_client)
                    for cam in config.cameras
                ]
            )
        if os.getenv("CAMERA_SNAPSHOTS_ENABLED", "true").lower() == "true":
            tasks.append(serve_camera_snapshots(config.cameras, session))
        if config.camera_health_enabled:

            async def send_health(health):
                return await asyncio.to_thread(
                    grpc_client.send_camera_health, health
                )

            tasks.extend(
                stream_camera_health(cam, session, send_health)
                for cam in config.cameras
            )
        if config.camera_optics_enabled:

            async def send_optics(optics):
                return await asyncio.to_thread(
                    grpc_client.send_camera_optics, optics
                )

            tasks.append(
                run_camera_optics(
                    config.cameras,
                    session,
                    grpc_client.watch_camera_optics,
                    send_optics,
                )
            )
        if config.sound_level_enabled:

            async def send_sound(sound):
                return await asyncio.to_thread(
                    grpc_client.send_sound_level, sound
                )

            tasks.extend(
                stream_sound_level(
                    cam,
                    session,
                    send_sound,
                    config.sound_merge_seconds,
                    config.sound_max_length_seconds,
                )
                for cam in config.cameras
            )
        if tasks:
            await asyncio.gather(*tasks)
        else:
            logger.warning("No cameras configured.")


def main() -> None:
    try:
        asyncio.run(async_main())
    except KeyboardInterrupt:
        logger.info("Stopped by user.")
    except Exception as exc:
        logger.error("Ingestion service failed: %s", exc, exc_info=True)
        sys.exit(1)


if __name__ == "__main__":
    main()
