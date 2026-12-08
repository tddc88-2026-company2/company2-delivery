"""Receive camera metadata forwarded by a developer.

Staging cannot reach a camera on a developer's network, so a sender on
that network forwards the camera's metadata here over a WebSocket:

    GET /developer/stream?camera_id=<uuid>   metadata WebSocket
    GET /developer/video?camera_id=<uuid>    video WebSocket
    GET /developer/snapshot?camera_id=<uuid> JPEG WebSocket
    GET /developer/health?camera_id=<uuid>   image health WebSocket
    GET /developer/sound?camera_id=<uuid>    sound level WebSocket
    GET /developer/optics?camera_id=<uuid>   zoom and focus WebSocket
    GET /developer/sessions                  active sessions as JSON
    POST /developer/sessions/<uuid>/stop     end a camera's sessions

Stop is the Developer tab's Stop button. The server sends
{"type": "error", "reason": "stopped"} on each of the camera's sessions
and closes them, and the sender then stops instead of reconnecting.

Each text frame is one original camera WebSocket message. It goes
through the same parsing and Part 1 path as direct camera ingestion, in
the order received. The server answers every frame with
{"type": "ack", "seq": n, "status": ...} once Part 1 has answered, where
n counts the session's text frames from 1. The status is "accepted",
"rejected" (Part 1 refused or was unreachable), "ignored" (no
observation data) or "malformed" (not JSON, or a binary frame). An ack
means Part 1 accepted the observation, not that it is stored.

A session holds at most `queue_limit` frames that are not yet sent to
Part 1. When the sender exceeds that, the server sends
{"type": "error", "reason": "overflow"} and closes the session. Frames
that were queued but not acknowledged are dropped, never replayed.

The video WebSocket carries the camera's H.264 stream (Annex-B) in
binary frames: an 8-byte big-endian timestamp in milliseconds, the one
stream_rtsp stamps from the camera's clock, then the chunk's bytes. The
server sends each chunk unchanged to Part 1's StreamVideo, the same
entry point as direct ingestion, so the videohub serves live playback
and the Video Service alike. A session holds at most `queue_limit`
chunks not yet sent; on overflow the server sends
{"type": "error", "reason": "overflow"}, and when Part 1 ends the
stream it sends {"type": "error", "reason": "part1_failed"}, closing
the session either way. Video and metadata sessions are separate, so
one can fail while the other keeps running.

The health, sound and optics WebSockets carry what ingestion's
camera_health, sound_level and camera_optics modules on the sender
would send to Part 1, one JSON text frame each (developer_messages.py).
The server checks each frame, sends it to Part 1 with the same call as
direct ingestion, and answers it with {"type": "ack", "seq": n,
"status": ...} once Part 1 has answered, in order: "accepted" or
"rejected" for health and optics, "sent", "retry" or "rejected" for a
sound (SendResult), and "malformed" for a frame that is not a valid
message. On the optics WebSocket the server also follows Part 1's
desired zoom and focus of the camera and sends {"type": "watch_opened"}
each time that stream opens and {"type": "desired", ...} for each
change, so the sender can move the lens. These sessions read the next
frame only once the last one is answered, so they need no queue limit.
They are open only to the developer cameras (`developer_camera_ids`,
DEVELOPER_CAMERAS), so a sender with another camera_id cannot report
health, sound or optics for a real camera; it is refused with 403
before anything reaches Part 1.

The camera_id names the camera downstream. Part 1 keys tracks by camera,
channel and track ID, so two sessions must never share a camera_id.
"""

import asyncio
import logging
import queue
import struct
import threading
import time
import uuid
from dataclasses import asdict, dataclass
from typing import Awaitable, Callable, Iterator, Optional
from urllib.parse import urlsplit

from aiohttp import WSCloseCode, WSMsgType, web

import json

from camera_snapshot import MAX_JPEG_BYTES, Snapshots, valid_jpeg
from developer_messages import (
    MalformedMessage,
    desired_to_json,
    health_from_json,
    optics_from_json,
    sound_from_json,
)
from domain import (
    CameraHealth,
    CameraOptics,
    DesiredOptics,
    SendResult,
    SoundLevel,
    VideoChunk,
)

logger = logging.getLogger(__name__)

QUEUE_LIMIT = 100

# forward(data, camera_id) returns the ack status, or raises ValueError
# when data is not JSON.
Forward = Callable[[str, str], Awaitable[str]]
# forward_video(chunks) sends the chunks to Part 1 until the iterator
# ends and returns whether Part 1 accepted the stream. It blocks, as
# GrpcClient.stream_video does, so it runs in a thread.
ForwardVideo = Callable[[Iterator[VideoChunk]], bool]
TIMESTAMP = struct.Struct(">Q")
# forward_health(health) and forward_optics(optics) return whether
# Part 1 accepted it, as GrpcClient.send_camera_health and
# send_camera_optics;
# forward_sound(sound) the SendResult of send_sound_level.
ForwardHealth = Callable[[CameraHealth], Awaitable[bool]]
ForwardSound = Callable[[SoundLevel], Awaitable[SendResult]]
ForwardOptics = Callable[[CameraOptics], Awaitable[bool]]
# watch_optics(camera_id, deliver) follows Part 1's desired optics of
# the camera from another thread: deliver(None) each time the stream
# opens, deliver(desired) for each change. It returns a function that
# ends it.
Deliver = Callable[[Optional[DesiredOptics]], None]
WatchOptics = Callable[[str, Deliver], Callable[[], None]]

FORWARD_KEY = web.AppKey("forward", object)
ENABLED_KEY = web.AppKey("enabled", bool)
QUEUE_LIMIT_KEY = web.AppKey("queue_limit", int)
SESSIONS_KEY = web.AppKey("sessions", dict)
FORWARD_VIDEO_KEY = web.AppKey("forward_video", object)
VIDEO_SESSIONS_KEY = web.AppKey("video_sessions", dict)
# (kind, camera_id) -> open WebSocket, so Stop can close it.
SOCKETS_KEY = web.AppKey("sockets", dict)
SNAPSHOTS_KEY = web.AppKey("snapshots", Snapshots)
SNAPSHOT_CAMERAS_KEY = web.AppKey("snapshot_cameras", set)
SNAPSHOT_SESSIONS_KEY = web.AppKey("snapshot_sessions", dict)
# kind -> (parse, forward) for the health, sound and optics sessions,
# and kind -> {camera_id: SessionStatus} for the open ones.
FEATURES_KEY = web.AppKey("features", dict)
FEATURE_SESSIONS_KEY = web.AppKey("feature_sessions", dict)
DEVELOPER_CAMERAS_KEY = web.AppKey("developer_cameras", set)
# The developer cameras on staging, d1 and d2, as in the sender's SLOTS
# and scripts/customer_resources.py; DEVELOPER_CAMERAS overrides them.
DEFAULT_DEVELOPER_CAMERAS = (
    "00000000-0000-0000-0000-0000000000d1",
    "00000000-0000-0000-0000-0000000000d2",
)
WATCH_OPTICS_KEY = web.AppKey("watch_optics", object)


@dataclass
class SessionStatus:
    """What the Developer tab shows for one session."""

    camera_id: str
    started_at: float
    received: int = 0
    accepted: int = 0
    rejected: int = 0
    # Sounds Part 1 could not take now; the sender sends them again.
    retry: int = 0
    ignored: int = 0
    malformed: int = 0
    last_message_at: Optional[float] = None


@dataclass
class VideoSessionStatus:
    """What the Developer tab shows for one video session."""

    camera_id: str
    started_at: float
    chunks: int = 0
    bytes: int = 0
    malformed: int = 0
    last_chunk_at: Optional[float] = None


def create_app(
    forward: Forward,
    enabled: bool,
    queue_limit: int = QUEUE_LIMIT,
    forward_video: Optional[ForwardVideo] = None,
    snapshot_camera_ids=(),
    forward_health: Optional[ForwardHealth] = None,
    forward_sound: Optional[ForwardSound] = None,
    forward_optics: Optional[ForwardOptics] = None,
    watch_optics: Optional[WatchOptics] = None,
    developer_camera_ids=(),
) -> web.Application:
    """Without forward_video, /developer/video does not exist, and the
    same for health, sound and optics (both forward_optics and
    watch_optics). Health, sound and optics are open only to the
    cameras in developer_camera_ids."""
    app = web.Application()
    app[FORWARD_KEY] = forward
    app[ENABLED_KEY] = enabled
    app[QUEUE_LIMIT_KEY] = queue_limit
    app[SESSIONS_KEY] = {}
    app[VIDEO_SESSIONS_KEY] = {}
    app[SOCKETS_KEY] = {}
    app.router.add_get("/developer/stream", stream)
    app.router.add_get("/developer/sessions", sessions)
    app.router.add_post("/developer/sessions/{camera_id}/stop", stop)
    if forward_video is not None:
        app[FORWARD_VIDEO_KEY] = forward_video
        app.router.add_get("/developer/video", video)
    app[SNAPSHOT_CAMERAS_KEY] = {
        str(uuid.UUID(cid)) for cid in snapshot_camera_ids
    }
    app[SNAPSHOT_SESSIONS_KEY] = {}
    app[SNAPSHOTS_KEY] = Snapshots(app)
    app[DEVELOPER_CAMERAS_KEY] = {
        str(uuid.UUID(cid)) for cid in developer_camera_ids
    }
    app.router.add_get("/developer/snapshot", snapshot)
    _add_features(
        app, forward_health, forward_sound, forward_optics, watch_optics
    )
    return app


def _add_features(
    app, forward_health, forward_sound, forward_optics, watch_optics
):
    features = {}
    if forward_health is not None:

        async def health(item: CameraHealth) -> str:
            return "accepted" if await forward_health(item) else "rejected"

        features["health"] = (health_from_json, health)
    if forward_sound is not None:

        async def sound(item: SoundLevel) -> str:
            return SendResult(await forward_sound(item)).value

        features["sound"] = (sound_from_json, sound)
    if forward_optics is not None and watch_optics is not None:

        async def optics(item: CameraOptics) -> str:
            return "accepted" if await forward_optics(item) else "rejected"

        features["optics"] = (optics_from_json, optics)
        app[WATCH_OPTICS_KEY] = watch_optics
    app[FEATURES_KEY] = features
    app[FEATURE_SESSIONS_KEY] = {kind: {} for kind in features}
    for kind in features:
        app.router.add_get(f"/developer/{kind}", _feature_handler(kind))


def _disabled() -> web.Response:
    return web.json_response(
        {"error": "developer camera streaming is disabled"}, status=403
    )


def origin_allowed(request: web.Request) -> bool:
    """Return False if a web page on another host sent the request.

    The same policy as Part 3's anomaly feed (anomaly_feed.py): browsers
    do not apply CORS to WebSockets, and a cross-site form can POST to
    Stop, so a hostile page could otherwise use a visitor's saved
    staging login to inject camera data or stop sessions. The developer
    sender sends no Origin and is let through, as is the Developer tab
    on the same host. Ports are not compared, as nginx forwards $host
    without one.
    """
    origin = request.headers.get("Origin")
    if origin is None:
        return True
    try:
        origin_host = urlsplit(origin).hostname
        request_host = urlsplit(
            f"//{request.headers.get('Host', '')}"
        ).hostname
    except ValueError:
        return False
    return origin_host is not None and origin_host == request_host


def _foreign_origin() -> web.Response:
    return web.json_response(
        {"error": "requests from other sites are not allowed"}, status=403
    )


def _camera_id(request: web.Request) -> Optional[str]:
    raw = request.query.get("camera_id", "")
    try:
        return str(uuid.UUID(raw))
    except ValueError:
        return None


async def sessions(request: web.Request) -> web.Response:
    if not request.app[ENABLED_KEY]:
        return _disabled()
    app = request.app
    result = {
        "metadata": [asdict(s) for s in app[SESSIONS_KEY].values()],
        "video": [asdict(s) for s in app[VIDEO_SESSIONS_KEY].values()],
    }
    if app[SNAPSHOT_CAMERAS_KEY]:
        result["snapshots"] = [
            cid for cid, active in app[SNAPSHOT_SESSIONS_KEY].items() if active
        ]
    for kind, active in app[FEATURE_SESSIONS_KEY].items():
        result[kind] = [asdict(s) for s in active.values()]
    return web.json_response(result)


async def stop(request: web.Request) -> web.Response:
    app = request.app
    if not app[ENABLED_KEY]:
        return _disabled()
    if not origin_allowed(request):
        return _foreign_origin()
    try:
        camera_id = str(uuid.UUID(request.match_info["camera_id"]))
    except ValueError:
        return web.json_response(
            {"error": "camera_id must be a UUID"}, status=400
        )
    sockets = [
        ws
        for (_, cid), ws in list(app[SOCKETS_KEY].items())
        if cid == camera_id
    ]
    snapshot_active = camera_id in app[SNAPSHOT_SESSIONS_KEY]
    if not sockets and not snapshot_active:
        return web.json_response(
            {"error": f"camera {camera_id} has no session"}, status=404
        )
    if snapshot_active:
        app[SNAPSHOT_SESSIONS_KEY][camera_id] = False
        app[SNAPSHOTS_KEY].clear(camera_id)
    # Closing waits for the sender to answer, so each session closes in
    # a task of its own and Stop answers at once.
    for ws in sockets:
        task = asyncio.create_task(_close_stopped(ws))
        _BACKGROUND.add(task)
        task.add_done_callback(_BACKGROUND.discard)
    logger.info("Developer sessions for camera %s stopped", camera_id)
    count = len(sockets) + int(
        snapshot_active and ("snapshot", camera_id) not in app[SOCKETS_KEY]
    )
    return web.json_response({"camera_id": camera_id, "stopped": count})


_BACKGROUND: set[asyncio.Task] = set()


async def _close_stopped(ws: web.WebSocketResponse) -> None:
    if not ws.closed:
        await ws.send_json({"type": "error", "reason": "stopped"})
        await ws.close(code=WSCloseCode.GOING_AWAY, message=b"stopped")


def _check_new_session(
    request: web.Request, active: dict
) -> tuple[Optional[str], Optional[web.Response]]:
    """Return the camera_id, or the response refusing the session."""
    if not request.app[ENABLED_KEY]:
        return None, _disabled()
    if not origin_allowed(request):
        return None, _foreign_origin()
    camera_id = _camera_id(request)
    if camera_id is None:
        return None, web.json_response(
            {"error": "camera_id must be a UUID"}, status=400
        )
    if camera_id in active:
        return None, web.json_response(
            {"error": f"camera {camera_id} already has a session"},
            status=409,
        )
    return camera_id, None


async def snapshot(request: web.Request) -> web.StreamResponse:
    app = request.app
    active = app[SNAPSHOT_SESSIONS_KEY]
    camera_id, refusal = _check_new_session(request, active)
    if refusal is not None:
        return refusal
    if camera_id not in app[SNAPSHOT_CAMERAS_KEY]:
        return web.json_response(
            {"error": "snapshots are disabled for this camera"}, status=403
        )

    ws = web.WebSocketResponse(
        heartbeat=30, max_msg_size=MAX_JPEG_BYTES + 1, compress=False
    )
    active[camera_id] = True
    snapshots = app[SNAPSHOTS_KEY]
    try:
        await ws.prepare(request)
        if not active[camera_id]:
            await _close_stopped(ws)
            return ws
        app[SOCKETS_KEY][("snapshot", camera_id)] = ws
        async for message in ws:
            if not active[camera_id]:
                break
            if message.type != WSMsgType.BINARY or not valid_jpeg(
                message.data
            ):
                await ws.close(code=WSCloseCode.UNSUPPORTED_DATA)
                break
            snapshots.put(camera_id, message.data)
    finally:
        snapshots.clear(camera_id)
        del active[camera_id]
        app[SOCKETS_KEY].pop(("snapshot", camera_id), None)
    return ws


async def stream(request: web.Request) -> web.StreamResponse:
    app = request.app
    active = app[SESSIONS_KEY]
    camera_id, refusal = _check_new_session(request, active)
    if refusal is not None:
        return refusal

    ws = web.WebSocketResponse(heartbeat=30)
    await ws.prepare(request)
    status = SessionStatus(camera_id=camera_id, started_at=time.time())
    active[camera_id] = status
    app[SOCKETS_KEY][("metadata", camera_id)] = ws
    queue: asyncio.Queue = asyncio.Queue(maxsize=app[QUEUE_LIMIT_KEY])
    worker = asyncio.create_task(
        _send_in_order(queue, ws, app[FORWARD_KEY], status)
    )
    logger.info("Developer stream opened for camera %s", camera_id)
    try:
        await _receive(ws, queue, status)
    finally:
        # aiohttp cancels this handler when the connection drops, so the
        # cleanup must not await anything. Otherwise the camera_id stays
        # taken and the camera can never reconnect.
        del active[camera_id]
        del app[SOCKETS_KEY][("metadata", camera_id)]
        worker.cancel()
        logger.info(
            "Developer stream closed for camera %s: %s",
            camera_id,
            asdict(status),
        )
    return ws


async def _receive(
    ws: web.WebSocketResponse, queue: asyncio.Queue, status: SessionStatus
) -> None:
    seq = 0
    async for message in ws:
        if message.type == WSMsgType.TEXT:
            data = message.data
        elif message.type == WSMsgType.BINARY:
            data = None
        else:
            break
        seq += 1
        status.received += 1
        status.last_message_at = time.time()
        try:
            queue.put_nowait((seq, data))
        except asyncio.QueueFull:
            logger.warning(
                "Developer stream for camera %s overflowed at frame %d",
                status.camera_id,
                seq,
            )
            await ws.send_json({"type": "error", "reason": "overflow"})
            await ws.close(
                code=WSCloseCode.TRY_AGAIN_LATER, message=b"overflow"
            )
            break


async def _send_in_order(
    queue: asyncio.Queue,
    ws: web.WebSocketResponse,
    forward: Forward,
    status: SessionStatus,
) -> None:
    while True:
        seq, data = await queue.get()
        try:
            if data is None:
                result = "malformed"
            else:
                result = await forward(data, status.camera_id)
        except ValueError:
            result = "malformed"
        except Exception:
            logger.exception(
                "Developer stream for camera %s failed at frame %d",
                status.camera_id,
                seq,
            )
            if not ws.closed:
                await ws.send_json({"type": "error", "reason": "internal"})
                await ws.close(code=WSCloseCode.INTERNAL_ERROR)
            return
        setattr(status, result, getattr(status, result) + 1)
        if ws.closed:
            return
        await ws.send_json({"type": "ack", "seq": seq, "status": result})


async def video(request: web.Request) -> web.StreamResponse:
    app = request.app
    active = app[VIDEO_SESSIONS_KEY]
    camera_id, refusal = _check_new_session(request, active)
    if refusal is not None:
        return refusal

    ws = web.WebSocketResponse(heartbeat=30)
    await ws.prepare(request)
    status = VideoSessionStatus(camera_id=camera_id, started_at=time.time())
    active[camera_id] = status
    app[SOCKETS_KEY][("video", camera_id)] = ws
    chunks = ChunkQueue(app[QUEUE_LIMIT_KEY])
    to_part1 = asyncio.create_task(
        asyncio.to_thread(app[FORWARD_VIDEO_KEY], iter(chunks))
    )
    watcher = asyncio.create_task(_watch_part1(to_part1, ws, camera_id))
    logger.info("Developer video opened for camera %s", camera_id)
    try:
        await _receive_video(ws, chunks, status)
    finally:
        # As in stream(): nothing here may await, as aiohttp cancels
        # the handler when the connection drops. Closing the queue ends
        # the stream to Part 1 once the queued chunks are sent.
        del active[camera_id]
        del app[SOCKETS_KEY][("video", camera_id)]
        chunks.close()
        watcher.cancel()
        logger.info(
            "Developer video closed for camera %s: %s",
            camera_id,
            asdict(status),
        )
    return ws


class ChunkQueue:
    """Hands chunks from the WebSocket handler to the Part 1 thread."""

    def __init__(self, limit: int):
        self._queue: queue.Queue = queue.Queue(maxsize=limit)
        self._closed = threading.Event()

    def put(self, chunk: VideoChunk) -> bool:
        """Queue a chunk; False when the queue is full."""
        try:
            self._queue.put_nowait(chunk)
        except queue.Full:
            return False
        return True

    def close(self) -> None:
        self._closed.set()

    def __iter__(self) -> Iterator[VideoChunk]:
        while True:
            try:
                yield self._queue.get(timeout=0.2)
            except queue.Empty:
                if self._closed.is_set():
                    return


async def _receive_video(
    ws: web.WebSocketResponse, chunks: ChunkQueue, status: VideoSessionStatus
) -> None:
    seq = 0
    async for message in ws:
        if message.type == WSMsgType.TEXT:
            continue  # video comes in binary frames only
        if message.type != WSMsgType.BINARY:
            break
        data = message.data
        if len(data) <= TIMESTAMP.size:
            status.malformed += 1
            continue
        (timestamp_ms,) = TIMESTAMP.unpack_from(data)
        seq += 1
        payload = data[TIMESTAMP.size :]
        chunk = VideoChunk(
            camera_id=status.camera_id,
            timestamp_ms=timestamp_ms,
            payload=payload,
            sequence_number=seq,
            codec="h264",
        )
        if not chunks.put(chunk):
            logger.warning(
                "Developer video for camera %s overflowed at chunk %d",
                status.camera_id,
                seq,
            )
            await ws.send_json({"type": "error", "reason": "overflow"})
            await ws.close(
                code=WSCloseCode.TRY_AGAIN_LATER, message=b"overflow"
            )
            break
        status.chunks += 1
        status.bytes += len(payload)
        status.last_chunk_at = time.time()


async def _watch_part1(
    to_part1: asyncio.Task, ws: web.WebSocketResponse, camera_id: str
) -> None:
    """Close the session with an error when Part 1 ends the stream."""
    try:
        accepted = await to_part1
    except Exception:
        logger.exception("Video stream to Part 1 failed for %s", camera_id)
        accepted = False
    logger.error(
        "Part 1 ended the video stream for camera %s (accepted: %s)",
        camera_id,
        accepted,
    )
    if not ws.closed:
        await ws.send_json({"type": "error", "reason": "part1_failed"})
        await ws.close(
            code=WSCloseCode.INTERNAL_ERROR, message=b"part1_failed"
        )


# ------------------------------------------------------------------
# Image health, sound level and zoom and focus
# ------------------------------------------------------------------


def _feature_handler(kind: str):
    async def handler(request: web.Request) -> web.StreamResponse:
        return await _feature_session(request, kind)

    return handler


async def _feature_session(
    request: web.Request, kind: str
) -> web.StreamResponse:
    app = request.app
    active = app[FEATURE_SESSIONS_KEY][kind]
    camera_id, refusal = _check_new_session(request, active)
    if refusal is not None:
        return refusal
    if camera_id not in app[DEVELOPER_CAMERAS_KEY]:
        return web.json_response(
            {"error": f"camera {camera_id} is not a developer camera"},
            status=403,
        )
    parse, forward = app[FEATURES_KEY][kind]

    ws = web.WebSocketResponse(heartbeat=30)
    await ws.prepare(request)
    status = SessionStatus(camera_id=camera_id, started_at=time.time())
    active[camera_id] = status
    app[SOCKETS_KEY][(kind, camera_id)] = ws
    # The acks and the desired optics are sent by different tasks.
    lock = asyncio.Lock()
    pusher = stop_watch = None
    if kind == "optics":
        pusher, stop_watch = _follow_desired(app, ws, lock, camera_id)
    logger.info("Developer %s opened for camera %s", kind, camera_id)
    try:
        await _answer_each(ws, lock, status, parse, forward, kind)
    finally:
        # As in stream(): nothing here may await.
        del active[camera_id]
        app[SOCKETS_KEY].pop((kind, camera_id), None)
        if stop_watch is not None:
            stop_watch()
        if pusher is not None:
            pusher.cancel()
        logger.info(
            "Developer %s closed for camera %s: %s",
            kind,
            camera_id,
            asdict(status),
        )
    return ws


async def _answer_each(ws, lock, status, parse, forward, kind) -> None:
    """Send each frame to Part 1 and answer it, one at a time."""
    seq = 0
    async for message in ws:
        if message.type not in (WSMsgType.TEXT, WSMsgType.BINARY):
            break
        seq += 1
        status.received += 1
        status.last_message_at = time.time()
        try:
            if message.type != WSMsgType.TEXT:
                raise MalformedMessage("binary frame")
            item = parse(json.loads(message.data), status.camera_id)
        except (ValueError, TypeError) as exc:
            # JSONDecodeError and MalformedMessage are ValueErrors.
            logger.warning(
                "Malformed developer %s frame %d for camera %s: %s",
                kind,
                seq,
                status.camera_id,
                exc,
            )
            result = "malformed"
        else:
            try:
                result = await forward(item)
            except Exception:
                logger.exception(
                    "Developer %s for camera %s failed at frame %d",
                    kind,
                    status.camera_id,
                    seq,
                )
                if not ws.closed:
                    async with lock:
                        await ws.send_json(
                            {"type": "error", "reason": "internal"}
                        )
                    await ws.close(code=WSCloseCode.INTERNAL_ERROR)
                return
        if result in ("accepted", "sent"):
            status.accepted += 1
        elif result == "retry":
            status.retry += 1
        elif result == "malformed":
            status.malformed += 1
        else:
            status.rejected += 1
        if ws.closed:
            return
        async with lock:
            await ws.send_json({"type": "ack", "seq": seq, "status": result})


def _follow_desired(app, ws, lock, camera_id):
    """Follow Part 1's desired optics of the camera and send them to the
    sender. Returns the sending task and the function that stops
    following."""
    loop = asyncio.get_running_loop()
    desired: asyncio.Queue = asyncio.Queue()

    def deliver(item: Optional[DesiredOptics]) -> None:
        # From the watching thread.
        loop.call_soon_threadsafe(desired.put_nowait, item)

    stop_watch = app[WATCH_OPTICS_KEY](camera_id, deliver)
    pusher = asyncio.create_task(_push_desired(ws, lock, desired))
    return pusher, stop_watch


async def _push_desired(ws, lock, desired: asyncio.Queue) -> None:
    while True:
        item = await desired.get()
        body = (
            {"type": "watch_opened"} if item is None else desired_to_json(item)
        )
        if ws.closed:
            return
        try:
            async with lock:
                await ws.send_json(body)
        except (ConnectionResetError, RuntimeError):
            return  # the sender left; the session ends
