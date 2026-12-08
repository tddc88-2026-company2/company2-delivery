"""Camera zoom and focus through Part 1 (story T1-21, AD-18).

CameraOpticsLink sends Part 1 the zoom and focus set from the dashboard
for every camera (ReplaceCameraOptics), and follows the cameras' actual
optics (SubscribeCameraOptics), which it keeps in memory only. Part 1
keeps the desired optics in memory too, so Part 3 sends them again
each time its subscription opens: after a restart of Part 1 the stream
breaks, Part 3 subscribes again, and Part 1 gets them back. Part 3
never connects to a camera.

ViewChanges records a confirmed zoom as a change of the camera's view
once the camera reports that it zoomed.
"""

import asyncio
import logging
from typing import Awaitable, Callable, Dict, List, Optional, Tuple
from uuid import UUID

import grpc

from domain.camera_optics import ActualOptics, DesiredOptics, view_change
from part1_part3 import part1_part3_pb2 as pb
from part1_part3 import part1_part3_pb2_grpc as pb_grpc

logger = logging.getLogger(__name__)

RETRY_INTERVAL_SECONDS = 5.0
CALL_TIMEOUT_SECONDS = 5.0
_RETRYABLE = {grpc.StatusCode.UNAVAILABLE, grpc.StatusCode.DEADLINE_EXCEEDED}

_FOCUS_REQUESTS = {
    "autofocus": pb.FOCUS_REQUEST_AUTOFOCUS,
    "reset": pb.FOCUS_REQUEST_RESET,
}

LoadOptics = Callable[[], Awaitable[List[DesiredOptics]]]
OnActual = Callable[[ActualOptics], Awaitable[None]]


def to_proto(cameras: List[DesiredOptics]) -> pb.CameraOpticsConfig:
    """The desired optics of every camera, with the newest change in
    Unix milliseconds as the version (0 when none was ever set). Each
    camera also carries its own version, so that Part 1 passes on a
    value set again after a failed change (U1-21-11)."""
    config = pb.CameraOpticsConfig(
        version=max((c.version for c in cameras), default=0)
    )
    for c in cameras:
        message = config.cameras.add(
            camera_id=str(c.camera_id),
            version=c.version,
            focus_request_id=c.focus_request_id,
            focus_request=_FOCUS_REQUESTS.get(
                c.focus_request or "", pb.FOCUS_REQUEST_UNSPECIFIED
            ),
        )
        # Unset rather than 0: leave the zoom as it is, or leave the
        # focus to the camera's autofocus.
        if c.magnification is not None:
            message.magnification = c.magnification
        if c.focus_position is not None:
            message.focus_position = c.focus_position
    return config


def from_proto(message: pb.CameraOptics) -> Optional[ActualOptics]:
    """The optics in a message from Part 1, or None if unusable."""
    try:
        camera_id = UUID(message.camera_id)
    except ValueError:
        logger.warning(
            "Ignoring camera optics without a valid camera: %s", message
        )
        return None

    def optional(name: str) -> Optional[float]:
        return getattr(message, name) if message.HasField(name) else None

    return ActualOptics(
        camera_id=camera_id,
        available=message.available,
        zoom_supported=message.zoom_supported,
        magnification=optional("magnification"),
        max_magnification=optional("max_magnification"),
        focus_position=optional("focus_position"),
        zoom_moving=message.zoom_moving,
        focus_moving=message.focus_moving,
        applied_version=message.applied_version,
        done_focus_request_id=message.done_focus_request_id,
        error=message.error,
        observed_at=message.observed_at,
    )


class ViewChanges:
    """Records a zoom set from the dashboard as a change of the camera's
    view once the camera reports that it zoomed (U1-21-08,
    U1-21-09), so a zoom the camera failed neither marks the zones for a
    check nor makes Part 2 learn the baselines again.

    It decides from the stored desired optics and the latest recorded
    view, which it reads once per camera and again after each change
    from the dashboard, so it works the same after a restart of Part 3.
    """

    def __init__(
        self,
        load_desired: Callable[[UUID], Awaitable[Optional[DesiredOptics]]],
        load_recorded: Callable[[UUID], Awaitable[Optional[float]]],
        record: Callable[[UUID, Optional[float], float], Awaitable[None]],
    ) -> None:
        self._load_desired = load_desired
        self._load_recorded = load_recorded
        self._record = record
        self._known: Dict[
            UUID, Tuple[Optional[DesiredOptics], Optional[float]]
        ] = {}
        self._before: Dict[UUID, float] = {}
        self._generation: Dict[UUID, int] = {}

    def changed(self, camera_id: UUID, before: Optional[float] = None) -> None:
        """The camera's optics were set from the dashboard; before is
        the camera's zoom when a new zoom was set."""
        self._known.pop(camera_id, None)
        self._generation[camera_id] = self._generation.get(camera_id, 0) + 1
        if before is not None:
            self._before[camera_id] = before

    async def check(self, actual: ActualOptics) -> None:
        """Record the camera's view if this report shows a new one."""
        if not actual.available or actual.zoom_moving:
            return
        camera_id = actual.camera_id
        generation = self._generation.get(camera_id, 0)
        known = self._known.get(camera_id)
        if known is None:
            known = (
                await self._load_desired(camera_id),
                await self._load_recorded(camera_id),
            )
            if self._generation.get(camera_id, 0) != generation:
                # Set again meanwhile: decide on the next report.
                return
            self._known[camera_id] = known
        desired, recorded = known
        replaced = self._before.get(camera_id)
        magnification = view_change(desired, recorded, replaced, actual)
        if magnification is None:
            return
        before = recorded if recorded is not None else replaced
        await self._record(camera_id, before, magnification)
        logger.info(
            "Camera %s zoomed from %s to %.2f: recorded as a new view",
            camera_id,
            "?" if before is None else f"{before:.2f}",
            magnification,
        )
        self._before.pop(camera_id, None)
        if self._generation.get(camera_id, 0) == generation:
            self._known[camera_id] = (desired, magnification)


class CameraOpticsLink:
    """Sends the desired camera optics to Part 1 and follows the actual
    ones."""

    def __init__(
        self,
        load: LoadOptics,
        stub,
        retry_interval: float = RETRY_INTERVAL_SECONDS,
        call_timeout: float = CALL_TIMEOUT_SECONDS,
        on_actual: Optional[OnActual] = None,
    ) -> None:
        self._load = load
        self._stub = stub
        self._on_actual = on_actual
        self._retry_interval = retry_interval
        self._call_timeout = call_timeout
        self._actual: Dict[UUID, ActualOptics] = {}
        self._connected = False
        self._channel: Optional[grpc.aio.Channel] = None
        self._push_task: Optional[asyncio.Task] = None
        self._follow_task: Optional[asyncio.Task] = None

    @classmethod
    def connect(
        cls,
        load: LoadOptics,
        target: str,
        on_actual: Optional[OnActual] = None,
    ) -> "CameraOpticsLink":
        """A link to Part 1's gRPC server at target (host:port);
        on_actual sees each report before it is shown."""
        backoff_ms = int(RETRY_INTERVAL_SECONDS * 1000)
        channel = grpc.aio.insecure_channel(
            target,
            options=[
                ("grpc.initial_reconnect_backoff_ms", 1000),
                ("grpc.max_reconnect_backoff_ms", backoff_ms),
            ],
        )
        link = cls(
            load, pb_grpc.CameraOpticsServiceStub(channel), on_actual=on_actual
        )
        link._channel = channel
        return link

    @property
    def connected(self) -> bool:
        """True while the stream of actual optics is open."""
        return self._connected

    def actual(self, camera_id: UUID) -> Optional[ActualOptics]:
        return self._actual.get(camera_id)

    def start(self) -> None:
        self.notify_changed()
        self._follow_task = asyncio.create_task(self._follow())

    def notify_changed(self) -> None:
        """Send every camera's desired optics now, replacing a send
        still retrying."""
        if self._push_task is not None and not self._push_task.done():
            self._push_task.cancel()
        self._push_task = asyncio.create_task(self._push())

    async def wait(self) -> None:
        """Wait until the current send has finished (for tests)."""
        if self._push_task is not None:
            await asyncio.gather(self._push_task, return_exceptions=True)

    async def close(self) -> None:
        for task in (self._push_task, self._follow_task):
            if task is not None:
                task.cancel()
                await asyncio.gather(task, return_exceptions=True)
        if self._channel is not None:
            await self._channel.close()

    async def _push(self) -> None:
        attempt = 0
        while True:
            attempt += 1
            # Read again on every attempt, so a retry sends the newest.
            try:
                cameras = await self._load()
            except Exception:
                self._log_retry(attempt, "could not read camera optics")
                await asyncio.sleep(self._retry_interval)
                continue
            config = to_proto(cameras)
            try:
                response = await self._stub.ReplaceCameraOptics(
                    config, timeout=self._call_timeout
                )
            except grpc.aio.AioRpcError as err:
                if err.code() in _RETRYABLE:
                    self._log_retry(
                        attempt, f"Part 1 is unavailable ({err.code().name})"
                    )
                    await asyncio.sleep(self._retry_interval)
                    continue
                logger.error(
                    "ReplaceCameraOptics version %d failed with %s: %s; "
                    "not retrying",
                    config.version,
                    err.code().name,
                    err.details(),
                )
                return
            logger.info(
                "Sent the optics of %d cameras to Part 1 (version %d, "
                "Part 1 holds %d)",
                len(config.cameras),
                config.version,
                response.applied_version,
            )
            return

    def _log_retry(self, attempt: int, reason: str) -> None:
        log = logger.warning if attempt == 1 else logger.debug
        log(
            "ReplaceCameraOptics: %s; retrying every %g s",
            reason,
            self._retry_interval,
        )

    async def follow_once(self) -> None:
        """Read one stream from Part 1 until it ends or breaks."""
        call = self._stub.SubscribeCameraOptics(pb.CameraOpticsRequest())
        try:
            await call.wait_for_connection()
            self._connected = True
            # A restarted Part 1 has lost the desired optics.
            self.notify_changed()
            logger.info("Following camera optics from Part 1")
            async for message in call:
                optics = from_proto(message)
                if optics is not None:
                    # First, so a zoom shows as done only once its new
                    # view is recorded.
                    await self._handle(optics)
                    self._actual[optics.camera_id] = optics
        finally:
            call.cancel()
            # Without the stream nothing is known about any camera.
            self._connected = False
            self._actual.clear()

    async def _handle(self, optics: ActualOptics) -> None:
        if self._on_actual is None:
            return
        try:
            await self._on_actual(optics)
        except Exception as error:
            # Tried again with the camera's next report.
            logger.warning(
                "Could not record the view of camera %s: %s",
                optics.camera_id,
                error,
            )

    async def _follow(self) -> None:
        while True:
            try:
                await self.follow_once()
            except asyncio.CancelledError:
                raise
            except grpc.aio.AioRpcError as err:
                logger.warning(
                    "Camera optics stream from Part 1: %s; retrying in %g s",
                    err.code().name,
                    self._retry_interval,
                )
            except Exception:
                logger.exception("Camera optics stream failed")
            await asyncio.sleep(self._retry_interval)
