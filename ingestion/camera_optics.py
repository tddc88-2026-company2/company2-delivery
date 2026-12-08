"""Camera zoom and focus from the dashboard (story T1-21, AD-18).

Part 3 cannot connect to cameras, and Part 1 cannot connect to the edge,
so ingestion follows the zoom and focus Part 3 wants from Part 1, with a
stream it opens itself (WatchCameraOptics), applies them to its cameras
with AXIS Optics Control, and reports each camera's actual optics back
(SendCameraOptics): on every change, and every HEARTBEAT_SECONDS so that
Part 1 can tell a camera it no longer hears from.

Only the Optics Control methods below are called. They need the camera
account's administrator rights, which the system otherwise does not use.

Rules:
- A desired zoom is applied when it differs from the camera's, and is
  followed by the camera's autofocus, since the focus moves when
  zooming.
  A desired manual focus is applied when it differs.
- Autofocus and Reset focus are one-off actions with a growing number.
  The first desired optics after ingestion starts are taken as the
  starting point for that number, so that a restart of ingestion does
  not repeat an action that was done before it; their zoom and manual
  focus are still applied, which sets the camera back to what was set
  from the dashboard. The number is kept while ingestion runs, so an
  action asked for while the stream from Part 1 was reopening is still
  carried out, and the same number received again is not.
- A change that fails is reported with its error and not tried again
  until the desired optics change: when the camera refuses it, answers
  with an HTTP error (for example 500 or 403) or with something that is
  not JSON, does not answer in time, or the connection drops
  (U1-21-11). The next desired optics clear the error, also when they
  need nothing from the camera. Only a camera whose optics cannot
  be read is taken as not reachable; the desired optics are checked
  again once it answers (U1-21-06).
- A camera without Optics Control (it answers getCapabilities with an
  Optics Control error or HTTP 404) has no zoom: it is reported as such,
  is never read or changed, and is asked again only every
  CAPABILITIES_RECHECK_SECONDS, so that a firmware upgrade that adds
  Optics Control is noticed.
"""

import asyncio
import logging
import threading
import time
from dataclasses import dataclass, replace
from datetime import datetime, timezone
from typing import Any, Awaitable, Callable, Optional

import aiohttp

from camera_snapshot import camera_tls
from config import CameraConfig
from domain import CameraOptics, DesiredOptics, FocusRequest

logger = logging.getLogger(__name__)

OPTICS_PATH = "/axis-cgi/opticscontrol.cgi"
API_VERSION = "1.0"
OPTICS_ID = "0"

# How often a camera's optics are read; a change shows in the dashboard
# within about this time plus Part 1 and Part 3's forwarding (U1-21-14).
POLL_SECONDS = 1.0
HEARTBEAT_SECONDS = 10.0
RECONNECT_SECONDS = 5.0
# How often a camera without Optics Control is asked again whether it
# has it, for example after a firmware upgrade.
CAPABILITIES_RECHECK_SECONDS = 600.0
# How long to wait for a zoom to stop before focusing anyway.
ZOOM_WAIT_SECONDS = 10.0
# Differences smaller than these are the camera's own rounding, not a
# change to apply (it reports 1.4997 for 1.5).
ZOOM_TOLERANCE = 0.01
FOCUS_TOLERANCE = 0.01
# How long one Optics Control request may take; an autofocus takes
# about 5 s.
REQUEST_TIMEOUT_SECONDS = 30.0


class OpticsError(Exception):
    """The camera refused an Optics Control request."""


@dataclass(frozen=True)
class Capabilities:
    """What a camera's Optics Control can do."""

    optics_control: bool
    zoom: bool = False
    max_magnification: Optional[float] = None


def now_utc() -> str:
    return (
        datetime.now(timezone.utc)
        .isoformat(timespec="milliseconds")
        .replace("+00:00", "Z")
    )


class OpticsControl:
    """AXIS Optics Control on one camera."""

    def __init__(
        self, camera: CameraConfig, session: aiohttp.ClientSession
    ) -> None:
        self.camera = camera
        self.session = session

    async def _call(
        self, method: str, params: Optional[dict] = None
    ) -> dict[str, Any]:
        body: dict[str, Any] = {"apiVersion": API_VERSION, "method": method}
        if params is not None:
            body["params"] = params
        async with self.session.post(
            f"https://{self.camera.host}{OPTICS_PATH}",
            json=body,
            headers={
                "Authorization": aiohttp.encode_basic_auth(
                    self.camera.username, self.camera.password
                )
            },
            ssl=camera_tls(self.camera),
            timeout=aiohttp.ClientTimeout(total=REQUEST_TIMEOUT_SECONDS),
        ) as response:
            response.raise_for_status()
            reply = await response.json(content_type=None)
        error = reply.get("error")
        if error:
            raise OpticsError(
                f"{error.get('message', 'Optics Control error')}"
                f" ({error.get('code', '?')})"
            )
        return reply.get("data") or {}

    def _optics(self, **values: Any) -> dict:
        return {"optics": [{"opticsId": OPTICS_ID, **values}]}

    async def capabilities(self) -> Capabilities:
        """Whether the camera has Optics Control and can zoom, and its
        maximum zoom. A camera that cannot be reached raises, as do HTTP
        errors other than 404 (401 and 403 are a configuration error,
        not a camera without Optics Control)."""
        try:
            data = await self._call("getCapabilities")
        except OpticsError:
            return Capabilities(optics_control=False)
        except aiohttp.ClientResponseError as exc:
            if exc.status == 404:
                return Capabilities(optics_control=False)
            raise
        optics = (data.get("optics") or [{}])[0]
        zoom = "zoom" in (optics.get("capabilities") or [])
        return Capabilities(
            optics_control=True,
            zoom=zoom,
            max_magnification=(
                _number(optics.get("maxMagnification")) if zoom else None
            ),
        )

    async def read(self) -> dict[str, Any]:
        optics = ((await self._call("getOptics")).get("optics") or [{}])[0]
        return {
            "magnification": _number(optics.get("magnification")),
            "focus_position": _number(optics.get("focusPosition")),
            "zoom_moving": bool(optics.get("zoomMoving")),
            "focus_moving": bool(optics.get("focusMoving")),
        }

    async def set_magnification(self, magnification: float) -> None:
        await self._call(
            "setMagnification", self._optics(magnification=magnification)
        )

    async def set_focus(self, position: float) -> None:
        await self._call("setFocus", self._optics(position=position))

    async def autofocus(self) -> None:
        await self._call("performAutofocus", self._optics())

    async def reset_focus(self) -> None:
        await self._call("reset", self._optics(focus=True))


def failure_text(exc: BaseException) -> str:
    """Why a zoom or focus change failed, as the dashboard shows it
    after "The camera could not:"."""
    if isinstance(exc, OpticsError):
        return str(exc)
    if isinstance(exc, aiohttp.ClientResponseError):
        text = f"HTTP {exc.status} {exc.message or ''}".strip()
        if exc.status == 403:
            text += " (the camera account may lack administrator rights)"
        return text
    if isinstance(exc, asyncio.TimeoutError):
        return f"No answer within {REQUEST_TIMEOUT_SECONDS:g} s"
    if isinstance(exc, ValueError):
        # A 200 reply that is not JSON, for example a login page.
        return "The camera's answer could not be read"
    return f"Connection to the camera failed: {exc}"


def _number(value: Any) -> Optional[float]:
    try:
        return float(value)
    except (TypeError, ValueError):
        return None


@dataclass
class Plan:
    """What to do with a camera to reach its desired optics."""

    magnification: Optional[float] = None
    focus_position: Optional[float] = None
    reset_focus: bool = False
    autofocus: bool = False

    @property
    def empty(self) -> bool:
        return (
            self.magnification is None
            and self.focus_position is None
            and not self.reset_focus
            and not self.autofocus
        )


def plan_optics(
    desired: DesiredOptics,
    magnification: Optional[float],
    focus_position: Optional[float],
    max_magnification: Optional[float],
    seen_request: Optional[int],
) -> tuple[Plan, int]:
    """The plan to reach desired from the camera's optics now, and the
    focus action number it covers. seen_request is None when this is the
    first desired optics since ingestion started (U1-21-06)."""
    plan = Plan()
    target = desired.magnification
    if target is not None:
        if max_magnification is not None:
            target = min(target, max_magnification)
        target = max(target, 1.0)
        if (
            magnification is None
            or abs(magnification - target) > ZOOM_TOLERANCE
        ):
            plan.magnification = target
    if (
        desired.focus_position is not None
        and 0.0 <= desired.focus_position <= 1.0
        and (
            plan.magnification is not None
            or focus_position is None
            or abs(focus_position - desired.focus_position) > FOCUS_TOLERANCE
        )
    ):
        plan.focus_position = desired.focus_position
    elif plan.magnification is not None and desired.focus_position is None:
        # The focus moves while zooming (U1-21-01).
        plan.autofocus = True

    request = desired.focus_request_id
    if seen_request is not None and request > seen_request:
        if desired.focus_request == FocusRequest.RESET:
            plan.reset_focus = True
            plan.autofocus = True
        elif desired.focus_request == FocusRequest.AUTOFOCUS:
            plan.autofocus = True
    return plan, request


SendOptics = Callable[[CameraOptics], Awaitable[Any]]


class OpticsFollower:
    """Follows the desired optics of one camera and reports its actual
    optics."""

    def __init__(self, camera_id: str) -> None:
        self.camera_id = camera_id
        self.desired: Optional[DesiredOptics] = None
        self.pending = False
        self.seen_request: Optional[int] = None
        self.applied_version = 0
        self.error = ""
        self.capabilities: Optional[Capabilities] = None
        self._capabilities_at = 0.0
        self._last_sent: Optional[CameraOptics] = None
        self._last_sent_at = 0.0

    def receive(self, desired: DesiredOptics) -> None:
        self.desired = desired
        self.pending = True

    def stream_restarted(self) -> None:
        """The stream from Part 1 (re)opens, for example after Part 1
        restarted: check the camera against the desired optics again.
        The focus action number is kept, so an action done before is not
        repeated and one asked for meanwhile is not lost (U1-21-06)."""
        self.pending = self.desired is not None

    async def step(
        self,
        control: OpticsControl,
        send: SendOptics,
        clock: Callable[[], float] = time.monotonic,
        sleep: Callable[[float], Awaitable[Any]] = asyncio.sleep,
    ) -> None:
        """Read the camera, apply what is pending, and report."""
        try:
            if self.capabilities is None or (
                not self.capabilities.optics_control
                and clock() - self._capabilities_at
                >= CAPABILITIES_RECHECK_SECONDS
            ):
                self.capabilities = await control.capabilities()
                self._capabilities_at = clock()
            if not self.capabilities.optics_control:
                await self._report(self._without_optics_control(), send, clock)
                return
            current = await control.read()
        except (aiohttp.ClientError, asyncio.TimeoutError, OpticsError) as exc:
            self.capabilities = None
            # The camera may come back from a restart with other optics:
            # check them against the desired ones once it answers again
            # (U1-21-06). A focus action already done is not repeated.
            self.pending = self.desired is not None
            await self._report(
                CameraOptics(
                    self.camera_id,
                    available=False,
                    error=f"Camera not reachable: {exc}",
                    observed_at=now_utc(),
                ),
                send,
                clock,
            )
            return
        if (
            self.pending
            and self.desired is not None
            and self.capabilities.zoom
        ):
            desired = self.desired
            self.pending = False
            plan, request = plan_optics(
                desired,
                current["magnification"],
                current["focus_position"],
                self.capabilities.max_magnification,
                self.seen_request,
            )
            self.seen_request = request
            # An earlier failure is not shown after a newer change, also
            # one that needs nothing from the camera, nor after the
            # change is sent again. The same change handled again after
            # the stream or camera comes back with nothing to send (a
            # failed Autofocus is not repeated) keeps it (U1-21-11).
            if desired.version != self.applied_version or not plan.empty:
                self.error = ""
            if not plan.empty:
                try:
                    await self._apply(plan, control, send, clock, sleep)
                except (
                    OpticsError,
                    aiohttp.ClientError,
                    asyncio.TimeoutError,
                    ValueError,
                ) as exc:
                    # Failed: shown, and not tried again until the
                    # desired optics change (U1-21-11).
                    self.error = failure_text(exc)
                    logger.warning(
                        "Camera %s could not change zoom or focus: %s",
                        self.camera_id,
                        self.error,
                    )
            self.applied_version = desired.version
            current = await control.read()
        await self._report(self._optics(current), send, clock)

    async def _apply(
        self,
        plan: Plan,
        control: OpticsControl,
        send: SendOptics,
        clock: Callable[[], float],
        sleep: Callable[[float], Awaitable[Any]],
    ) -> None:
        if plan.magnification is not None:
            await control.set_magnification(plan.magnification)
            deadline = clock() + ZOOM_WAIT_SECONDS
            while clock() < deadline:
                current = await control.read()
                await self._report(self._optics(current), send, clock)
                if not current["zoom_moving"]:
                    break
                await sleep(POLL_SECONDS)
        if plan.focus_position is not None:
            await control.set_focus(plan.focus_position)
        if plan.reset_focus:
            await control.reset_focus()
        if plan.autofocus:
            # The camera answers when the autofocus is done, about 5 s;
            # meanwhile the dashboard shows it focusing.
            focusing = asyncio.ensure_future(control.autofocus())
            try:
                while not focusing.done():
                    await self._report(
                        replace(
                            self._optics(await control.read()),
                            focus_moving=True,
                        ),
                        send,
                        clock,
                    )
                    await asyncio.wait({focusing}, timeout=POLL_SECONDS)
            finally:
                if not focusing.done():
                    focusing.cancel()
            await focusing

    def _without_optics_control(self) -> CameraOptics:
        """A camera without Optics Control: reachable, with no zoom and
        no optics to report."""
        return CameraOptics(
            camera_id=self.camera_id,
            available=True,
            zoom_supported=False,
            applied_version=self.applied_version,
            done_focus_request_id=self.seen_request or 0,
            observed_at=now_utc(),
        )

    def _optics(self, current: dict[str, Any]) -> CameraOptics:
        capabilities = self.capabilities or Capabilities(optics_control=True)
        return CameraOptics(
            camera_id=self.camera_id,
            available=True,
            zoom_supported=capabilities.zoom,
            magnification=current["magnification"],
            max_magnification=capabilities.max_magnification,
            focus_position=current["focus_position"],
            zoom_moving=current["zoom_moving"],
            focus_moving=current["focus_moving"],
            applied_version=self.applied_version,
            done_focus_request_id=self.seen_request or 0,
            error=self.error,
            observed_at=now_utc(),
        )

    async def _report(
        self,
        optics: CameraOptics,
        send: SendOptics,
        clock: Callable[[], float],
    ) -> None:
        """Send on a change, or when the heartbeat is due."""
        unchanged = self._last_sent is not None and replace(
            self._last_sent, observed_at=""
        ) == replace(optics, observed_at="")
        if unchanged and clock() - self._last_sent_at < HEARTBEAT_SECONDS:
            return
        try:
            sent = await send(optics)
        except Exception as exc:  # Part 1 down: try with the next reading
            logger.warning("Could not send camera optics: %s", exc)
            return
        if sent is not False:
            self._last_sent = optics
            self._last_sent_at = clock()


def desired_from_proto(message: Any) -> DesiredOptics:
    """A DesiredCameraOptics message as DesiredOptics."""
    try:
        request = FocusRequest(message.focus_request)
    except ValueError:
        request = FocusRequest.NONE
    return DesiredOptics(
        camera_id=message.camera_id,
        magnification=(
            message.magnification
            if message.HasField("magnification")
            else None
        ),
        focus_position=(
            message.focus_position
            if message.HasField("focus_position")
            else None
        ),
        focus_request_id=message.focus_request_id,
        focus_request=request,
        version=message.version,
    )


def watch_in_thread(
    open_stream: Callable[[list[str]], Any],
    camera_ids: list[str],
    deliver: Callable[[Optional[DesiredOptics]], None],
    stopped: threading.Event,
    reconnect: float = RECONNECT_SECONDS,
) -> None:
    """Follow Part 1's stream in a thread until stopped. deliver(None)
    marks each (re)opening of the stream."""
    while not stopped.is_set():
        call = None
        try:
            call = open_stream(camera_ids)
            if call is None:
                raise RuntimeError("gRPC stub not initialised")
            deliver(None)
            for message in call:
                if stopped.is_set():
                    break
                deliver(desired_from_proto(message))
        except Exception as exc:
            if not stopped.is_set():
                logger.warning(
                    "Camera optics stream from Part 1 ended: %s", exc
                )
        finally:
            if call is not None and hasattr(call, "cancel"):
                call.cancel()
        stopped.wait(reconnect)


async def run_camera_optics(
    cameras: list[CameraConfig],
    session: aiohttp.ClientSession,
    open_stream: Callable[[list[str]], Any],
    send: SendOptics,
    poll: float = POLL_SECONDS,
) -> None:
    """Follow and report the optics of every camera with a camera_id,
    until cancelled."""
    cameras = [c for c in cameras if c.camera_id]
    if not cameras:
        logger.warning(
            "No camera has a camera_id; zoom and focus are not followed"
        )
        return
    followers = {c.camera_id: OpticsFollower(c.camera_id) for c in cameras}
    loop = asyncio.get_running_loop()
    stopped = threading.Event()

    def deliver(desired: Optional[DesiredOptics]) -> None:
        def handle() -> None:
            if desired is None:
                for follower in followers.values():
                    follower.stream_restarted()
            elif desired.camera_id in followers:
                followers[desired.camera_id].receive(desired)

        loop.call_soon_threadsafe(handle)

    watcher = threading.Thread(
        target=watch_in_thread,
        args=(open_stream, list(followers), deliver, stopped),
        name="camera-optics-watch",
        daemon=True,
    )
    watcher.start()

    try:
        await asyncio.gather(
            *(
                follow_camera_optics(
                    c, session, followers[c.camera_id], send, poll
                )
                for c in cameras
            )
        )
    finally:
        stopped.set()


async def follow_camera_optics(
    camera: CameraConfig,
    session: aiohttp.ClientSession,
    follower: OpticsFollower,
    send: SendOptics,
    poll: float = POLL_SECONDS,
) -> None:
    """Read and report one camera's optics and apply what is desired,
    every poll seconds until cancelled. The developer sender
    uses it with desired optics from staging instead of Part 1."""
    control = OpticsControl(camera, session)
    logger.info("Following zoom and focus of %s", camera.host)
    while True:
        try:
            await follower.step(control, send)
        except asyncio.CancelledError:
            raise
        except Exception as exc:
            logger.warning("Zoom and focus of %s: %s", camera.host, exc)
        await asyncio.sleep(poll)
