"""Camera zoom and focus from the dashboard (story T1-21).

The fake camera answers like AXIS Optics Control on Camera 1 (AXIS
Q1656) did on 24 Nov 2026: magnification 1.0 to 2.4133, focus 0 to 1,
and a zoom that is still moving on the first reading after it is set.
"""

import asyncio
import ssl
import subprocess
import threading
from types import SimpleNamespace
from unittest.mock import MagicMock

import aiohttp
import pytest
from aiohttp import web
from aiohttp.test_utils import TestServer

import camera_optics
import grpc_client
from camera_optics import (
    CAPABILITIES_RECHECK_SECONDS,
    Capabilities,
    OpticsControl,
    OpticsError,
    OpticsFollower,
    desired_from_proto,
    failure_text,
    plan_optics,
    watch_in_thread,
)
from config import CameraConfig, Config
from domain import CameraOptics, DesiredOptics, FocusRequest
from grpc_client import GrpcClient

CAMERA_ID = "00000000-0000-0000-0000-0000000000c2"
MAX = 2.4133


def desired(**values):
    return DesiredOptics(CAMERA_ID, **{"version": 10, **values})


class FakeCamera:
    """Optics Control on one camera; records what it is asked to do."""

    def __init__(
        self, magnification=1.0, focus=0.63, zoom=True, optics_control=True
    ):
        self.magnification = magnification
        self.focus = focus
        self.zoom = zoom
        # False: a camera without Optics Control, which answers every
        # method with error 1100.
        self.optics_control = optics_control
        self.calls = []
        self.capability_calls = 0
        self.reads = 0
        self.zoom_moving_reads = 0
        self.refuse = None
        # An exception that every zoom or focus change raises.
        self.fail = None
        self.unreachable = False
        self.autofocus_seconds = 0.0

    async def capabilities(self):
        self.capability_calls += 1
        if self.unreachable:
            raise aiohttp.ClientConnectionError("no route to host")
        if not self.optics_control:
            return Capabilities(optics_control=False)
        return Capabilities(True, self.zoom, MAX if self.zoom else None)

    async def read(self):
        self.reads += 1
        if self.unreachable:
            raise aiohttp.ClientConnectionError("no route to host")
        if not self.optics_control:
            raise OpticsError("Not supported (1100)")
        moving = self.zoom_moving_reads > 0
        self.zoom_moving_reads = max(0, self.zoom_moving_reads - 1)
        return {
            "magnification": self.magnification,
            "focus_position": self.focus,
            "zoom_moving": moving,
            "focus_moving": False,
        }

    def _do(self, call):
        self.calls.append(call)
        if not self.optics_control:
            raise OpticsError("Not supported (1100)")
        if self.refuse:
            raise OpticsError(self.refuse)
        if self.fail:
            raise self.fail

    async def set_magnification(self, magnification):
        self._do(("zoom", magnification))
        self.magnification = magnification
        self.zoom_moving_reads = 1

    async def set_focus(self, position):
        self._do(("focus", position))
        self.focus = position

    async def autofocus(self):
        self._do(("autofocus",))
        await asyncio.sleep(self.autofocus_seconds)
        self.focus = 0.6

    async def reset_focus(self):
        self._do(("reset",))


class Sent:
    def __init__(self):
        self.reports = []

    async def __call__(self, optics):
        self.reports.append(optics)
        return True


async def no_sleep(_):
    return None


def step(follower, camera, sent, clock=lambda: 0.0):
    asyncio.run(follower.step(camera, sent, clock=clock, sleep=no_sleep))


def started(camera, sent, request_id=0):
    """A follower that has had the first desired optics since the stream
    opened, with focus action request_id already done."""
    follower = OpticsFollower(CAMERA_ID)
    follower.stream_restarted()
    follower.receive(desired(focus_request_id=request_id))
    step(follower, camera, sent)
    camera.calls.clear()
    sent.reports.clear()
    return follower


# ============== Planning ============================================


def test_u1_21_01_a_zoom_is_followed_by_the_autofocus():
    plan, _ = plan_optics(desired(magnification=1.5), 1.0, 0.63, MAX, 0)
    assert (plan.magnification, plan.autofocus) == (1.5, True)
    assert plan.focus_position is None


def test_u1_21_01_the_zoom_is_kept_within_the_camera_range():
    assert (
        plan_optics(desired(magnification=9), 1.0, 0.6, MAX, 0)[
            0
        ].magnification
        == MAX
    )


def test_u1_21_01_the_camera_own_rounding_is_not_a_change():
    # The camera reports 1.4997 after being set to 1.5.
    plan, _ = plan_optics(desired(magnification=1.5), 1.4997, 0.6, MAX, 0)
    assert plan.empty


def test_u1_21_01_unset_zoom_leaves_the_camera_as_it_is():
    assert plan_optics(desired(), 1.28, 0.63, MAX, 0)[0].empty


def test_u1_21_03_a_manual_focus_is_set_when_it_differs():
    plan, _ = plan_optics(desired(focus_position=0.4), 1.0, 0.63, MAX, 0)
    assert plan.focus_position == 0.4 and not plan.autofocus
    assert plan_optics(desired(focus_position=0.63), 1.0, 0.632, MAX, 0)[
        0
    ].empty


def test_u1_21_03_a_zoom_with_a_manual_focus_sets_that_focus_after_it():
    plan, _ = plan_optics(
        desired(magnification=2.0, focus_position=0.4), 1.0, 0.4, MAX, 0
    )
    assert (plan.magnification, plan.focus_position, plan.autofocus) == (
        2.0,
        0.4,
        False,
    )


@pytest.mark.parametrize(
    "request_kind, reset",
    [(FocusRequest.AUTOFOCUS, False), (FocusRequest.RESET, True)],
)
def test_u1_21_02_a_new_focus_action_is_carried_out(request_kind, reset):
    plan, seen = plan_optics(
        desired(focus_request_id=4, focus_request=request_kind),
        1.0,
        0.6,
        MAX,
        3,
    )
    assert (plan.autofocus, plan.reset_focus, seen) == (True, reset, 4)


def test_u1_21_02_a_focus_action_already_done_is_not_repeated():
    plan, _ = plan_optics(
        desired(focus_request_id=4, focus_request=FocusRequest.AUTOFOCUS),
        1.0,
        0.6,
        MAX,
        4,
    )
    assert plan.empty


def test_u1_21_06_after_a_restart_the_last_action_is_not_repeated():
    # The first desired optics after the stream opens: their action was
    # done before the restart, but their zoom is set again.
    plan, seen = plan_optics(
        desired(
            magnification=1.5,
            focus_request_id=9,
            focus_request=FocusRequest.RESET,
        ),
        1.0,
        0.6,
        MAX,
        None,
    )
    assert plan.magnification == 1.5 and not plan.reset_focus
    assert seen == 9


# ============== Applying and reporting ================================


def test_u1_21_01_zoom_then_autofocus_and_the_new_values_are_reported():
    # Arrange
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent)
    follower.receive(desired(magnification=1.5, version=20))

    # Act
    step(follower, camera, sent)

    # Assert: zoomed, then focused; reported zooming, then done
    assert camera.calls == [("zoom", 1.5), ("autofocus",)]
    assert any(r.zoom_moving for r in sent.reports)
    last = sent.reports[-1]
    assert (last.magnification, last.applied_version, last.error) == (
        1.5,
        20,
        "",
    )
    assert last.zoom_supported and last.max_magnification == MAX


def test_u1_21_05_the_dashboard_sees_the_camera_focusing(monkeypatch):
    # Arrange: an autofocus takes a while, as on the camera (about 5 s)
    monkeypatch.setattr(camera_optics, "POLL_SECONDS", 0.01)
    camera, sent = FakeCamera(), Sent()
    camera.autofocus_seconds = 0.05
    follower = started(camera, sent, request_id=1)
    follower.receive(
        desired(focus_request_id=2, focus_request=FocusRequest.AUTOFOCUS)
    )

    # Act
    step(follower, camera, sent)

    # Assert
    assert camera.calls == [("autofocus",)]
    assert sent.reports[0].focus_moving
    assert not sent.reports[-1].focus_moving
    assert sent.reports[-1].done_focus_request_id == 2


def test_u1_21_04_reset_focus_then_autofocus():
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent, request_id=1)
    follower.receive(
        desired(focus_request_id=2, focus_request=FocusRequest.RESET)
    )
    step(follower, camera, sent)
    assert camera.calls == [("reset",), ("autofocus",)]


def test_u1_21_11_a_refused_change_is_reported_and_not_retried():
    # Arrange
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent)
    camera.refuse = "Invalid parameter value (2104)"
    follower.receive(desired(magnification=1.5, version=30))

    # Act
    step(follower, camera, sent)
    step(follower, camera, sent)

    # Assert: tried once, and the error reaches the dashboard
    assert camera.calls == [("zoom", 1.5)]
    assert sent.reports[-1].error == "Invalid parameter value (2104)"
    assert sent.reports[-1].applied_version == 30


def http_error(status, message):
    return aiohttp.ClientResponseError(
        MagicMock(), (), status=status, message=message
    )


FAILURES = [
    (
        http_error(500, "Internal Server Error"),
        "HTTP 500 Internal Server Error",
    ),
    (
        http_error(403, "Forbidden"),
        "HTTP 403 Forbidden (the camera account may lack administrator"
        " rights)",
    ),
    (asyncio.TimeoutError(), "No answer within 30 s"),
    (
        aiohttp.ServerDisconnectedError(),
        "Connection to the camera failed: Server disconnected",
    ),
]


@pytest.mark.parametrize("failure, text", FAILURES)
def test_u1_21_11_a_failed_zoom_is_reported_and_not_retried(failure, text):
    # Arrange: the camera reads fine but fails the zoom (11-a)
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent)
    camera.fail = failure
    follower.receive(desired(magnification=1.5, version=30))

    # Act
    step(follower, camera, sent)
    step(follower, camera, sent)

    # Assert: tried once; the dashboard gets the error, the camera's
    # actual zoom (not the failed 1.5), and the change as done, so it
    # is no longer pending
    assert camera.calls == [("zoom", 1.5)]
    report = sent.reports[-1]
    assert report.available
    assert report.error == text
    assert report.magnification == 1.0
    assert report.applied_version == 30


@pytest.mark.parametrize(
    "values, call",
    [
        ({"focus_position": 0.3}, ("focus", 0.3)),
        (
            {"focus_request_id": 1, "focus_request": FocusRequest.AUTOFOCUS},
            ("autofocus",),
        ),
        (
            {"focus_request_id": 1, "focus_request": FocusRequest.RESET},
            ("reset",),
        ),
    ],
)
def test_u1_21_11_a_failed_focus_change_is_reported_and_not_retried(
    values, call
):
    # Arrange: manual focus, Autofocus or Reset focus fails (11-b)
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent)
    camera.fail = http_error(500, "Internal Server Error")
    follower.receive(desired(version=31, **values))

    # Act
    step(follower, camera, sent)
    step(follower, camera, sent)

    # Assert
    assert camera.calls == [call]
    report = sent.reports[-1]
    assert report.error == "HTTP 500 Internal Server Error"
    assert report.focus_position == 0.63
    assert report.applied_version == 31
    assert report.done_focus_request_id == values.get("focus_request_id", 0)


def test_u1_21_11_a_failed_change_is_not_done_when_the_camera_works_again():
    # Arrange: a zoom fails with HTTP 500
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent)
    camera.fail = http_error(500, "Internal Server Error")
    follower.receive(desired(magnification=1.5, version=30))
    step(follower, camera, sent)

    # Act: the camera works again, with no new desired optics
    camera.fail = None
    for _ in range(3):
        step(follower, camera, sent)

    # Assert: the old zoom is not carried out later
    assert camera.calls == [("zoom", 1.5)]
    assert sent.reports[-1].error == "HTTP 500 Internal Server Error"


def test_u1_21_11_the_next_change_clears_the_error():
    # Arrange
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent)
    camera.fail = http_error(403, "Forbidden")
    follower.receive(desired(magnification=1.5, version=30))
    step(follower, camera, sent)

    # Act
    camera.fail = None
    follower.receive(desired(magnification=2.0, version=31))
    step(follower, camera, sent)

    # Assert
    assert sent.reports[-1].error == ""
    assert sent.reports[-1].magnification == 2.0


@pytest.mark.parametrize(
    "failed, back",
    [
        ({"magnification": 1.5}, {"magnification": 1.0}),
        ({"focus_position": 0.3}, {"focus_position": 0.63}),
    ],
)
def test_u1_21_11_a_change_back_to_the_current_value_clears_the_error(
    failed, back
):
    # Arrange: a zoom or focus fails, so the camera stays at 1.0x / 0.63
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent)
    camera.fail = http_error(500, "Internal Server Error")
    follower.receive(desired(version=30, **failed))
    step(follower, camera, sent)
    camera.calls.clear()

    # Act: the operator sets the camera's current value again
    camera.fail = None
    follower.receive(desired(version=31, **back))
    step(follower, camera, sent)

    # Assert: nothing to send, and the old error is gone
    assert camera.calls == []
    assert sent.reports[-1].error == ""
    assert sent.reports[-1].applied_version == 31


@pytest.mark.parametrize(
    "request_kind",
    [FocusRequest.AUTOFOCUS, FocusRequest.RESET],
    ids=["autofocus", "reset"],
)
def test_u1_21_11_a_failed_focus_action_stays_shown_after_the_stream_reopens(
    request_kind,
):
    # Arrange: Autofocus or Reset focus fails with HTTP 500
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent)
    camera.fail = http_error(500, "Internal Server Error")
    failed = desired(
        version=30, focus_request_id=3, focus_request=request_kind
    )
    follower.receive(failed)
    step(follower, camera, sent)
    camera.calls.clear()

    # Act: the stream from Part 1 reopens with the same optics
    camera.fail = None
    follower.stream_restarted()
    follower.receive(failed)
    step(follower, camera, sent)

    # Assert: the action is not repeated (U1-21-06), and its failure is
    # still shown instead of "Ready"
    assert camera.calls == []
    assert sent.reports[-1].error == "HTTP 500 Internal Server Error"
    assert sent.reports[-1].applied_version == 30


def test_u1_21_11_a_failed_focus_action_stays_shown_after_the_camera_returns():
    # Arrange: an Autofocus fails, then the camera stops answering
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent)
    camera.fail = http_error(500, "Internal Server Error")
    follower.receive(
        desired(
            version=30,
            focus_request_id=3,
            focus_request=FocusRequest.AUTOFOCUS,
        )
    )
    step(follower, camera, sent)
    camera.unreachable = True
    step(follower, camera, sent)

    # Act: the camera answers again
    camera.fail = None
    camera.unreachable = False
    step(follower, camera, sent)

    # Assert
    assert ("autofocus",) not in camera.calls[1:]
    assert sent.reports[-1].available
    assert sent.reports[-1].error == "HTTP 500 Internal Server Error"


def test_u1_21_11_a_failed_zoom_sent_again_on_reconnect_clears_the_error():
    # Arrange: a zoom fails with HTTP 500, so the camera stays at 1.0x
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent)
    camera.fail = http_error(500, "Internal Server Error")
    failed = desired(magnification=1.5, version=30)
    follower.receive(failed)
    step(follower, camera, sent)
    camera.calls.clear()

    # Act: the stream reopens with the same optics; the zoom works now
    camera.fail = None
    follower.stream_restarted()
    follower.receive(failed)
    step(follower, camera, sent)

    # Assert: sent again on reconnect (U1-21-06) and no longer an error
    assert camera.calls[0] == ("zoom", 1.5)
    assert sent.reports[-1].error == ""
    assert sent.reports[-1].magnification == 1.5


@pytest.fixture
def camera_certificate(tmp_path):
    cert, key = tmp_path / "camera.pem", tmp_path / "camera.key"
    subprocess.run(
        [
            "openssl",
            "req",
            "-new",
            "-x509",
            "-newkey",
            "rsa:2048",
            "-nodes",
            "-days",
            "1",
            "-subj",
            "/CN=127.0.0.1",
            "-keyout",
            str(key),
            "-out",
            str(cert),
        ],
        check=True,
        capture_output=True,
    )
    return cert, key


@pytest.mark.parametrize(
    "answer, text",
    [
        (lambda: web.Response(status=500), "HTTP 500 Internal Server Error"),
        (
            lambda: web.Response(text="<html>Log in</html>"),
            "The camera's answer could not be read",
        ),
    ],
)
def test_u1_21_11_a_failed_optics_control_request_is_shown(
    camera_certificate, answer, text
):
    # A mock camera: getCapabilities and getOptics answer,
    # setMagnification gets HTTP 500, or a 200 page that is not JSON.
    methods = []

    async def optics_cgi(request):
        method = (await request.json())["method"]
        methods.append(method)
        if method == "getCapabilities":
            optics = {"capabilities": ["zoom"], "maxMagnification": MAX}
        elif method == "getOptics":
            optics = {"magnification": 1.0, "focusPosition": 0.63}
        else:
            return answer()
        return web.json_response({"data": {"optics": [optics]}})

    async def scenario():
        app = web.Application()
        app.router.add_post(camera_optics.OPTICS_PATH, optics_cgi)
        tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls.load_cert_chain(*camera_certificate)
        server = TestServer(app, scheme="https")
        await server.start_server(ssl=tls)
        try:
            camera = CameraConfig(
                f"127.0.0.1:{server.port}", "u", "p", False, 1, "topic"
            )
            sent = Sent()
            async with aiohttp.ClientSession() as session:
                control = OpticsControl(camera, session)
                follower = OpticsFollower(CAMERA_ID)
                follower.stream_restarted()
                follower.receive(desired(version=1))
                await follower.step(control, sent, sleep=no_sleep)
                follower.receive(desired(magnification=1.5, version=2))
                await follower.step(control, sent, sleep=no_sleep)
                await follower.step(control, sent, sleep=no_sleep)
            return sent
        finally:
            await server.close()

    sent = asyncio.run(scenario())

    assert methods.count("setMagnification") == 1
    assert sent.reports[-1].error == text
    assert sent.reports[-1].applied_version == 2


def test_u1_21_11_an_optics_control_error_is_shown_as_the_camera_gave_it():
    assert failure_text(OpticsError("The operation failed (2104)")) == (
        "The operation failed (2104)"
    )


def test_u1_21_10_an_unreachable_camera_is_reported_unavailable_and_retried():
    # Arrange: the camera cannot be reached when the zoom arrives
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent)
    camera.unreachable = True
    follower.receive(desired(magnification=1.5, version=40))

    # Act
    step(follower, camera, sent)
    camera.unreachable = False
    step(follower, camera, sent)

    # Assert: unavailable first, then zoomed once it answered
    assert not sent.reports[0].available
    assert sent.reports[0].magnification is None
    assert camera.calls == [("zoom", 1.5), ("autofocus",)]
    assert (
        sent.reports[-1].available and sent.reports[-1].applied_version == 40
    )


def test_u1_21_06_a_restarted_camera_gets_the_stored_zoom_again():
    # Arrange: the camera is at the dashboard's 1.5x after autofocus 3
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent, request_id=2)
    follower.receive(
        desired(
            magnification=1.5,
            focus_request_id=3,
            focus_request=FocusRequest.AUTOFOCUS,
        )
    )
    step(follower, camera, sent)
    camera.calls.clear()

    # Act: the camera restarts, cannot be reached for a while, and comes
    # back at 1.0x; no new desired optics arrive meanwhile
    camera.unreachable = True
    step(follower, camera, sent)
    camera.unreachable = False
    camera.magnification = 1.0
    step(follower, camera, sent)
    step(follower, camera, sent)

    # Assert: zoomed back once, with the zoom's own autofocus, and
    # autofocus 3 is not run again on its own
    assert camera.calls == [("zoom", 1.5), ("autofocus",)]
    assert sent.reports[-1].magnification == 1.5


def test_u1_21_06_a_camera_that_kept_its_zoom_is_not_changed_on_reconnect():
    # Arrange
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent)
    follower.receive(desired(magnification=1.5))
    step(follower, camera, sent)
    camera.calls.clear()

    # Act: the camera is unreachable for a while and keeps its optics
    camera.unreachable = True
    step(follower, camera, sent)
    camera.unreachable = False
    step(follower, camera, sent)

    # Assert
    assert camera.calls == []


def test_u1_21_06_an_action_asked_for_while_the_stream_reopens_is_run():
    # Arrange: autofocus 2 was done; then Part 1 restarts
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent, request_id=2)

    # Act: the stream reopens, and the first desired optics after it
    # carry autofocus 3, clicked while it was reopening
    follower.stream_restarted()
    follower.receive(
        desired(focus_request_id=3, focus_request=FocusRequest.AUTOFOCUS)
    )
    step(follower, camera, sent)

    # Assert: carried out, not taken as the starting point
    assert camera.calls == [("autofocus",)]
    assert sent.reports[-1].done_focus_request_id == 3


def test_u1_21_06_after_part_1_restarts_an_action_done_is_not_repeated():
    # Arrange: autofocus 3 was done
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent, request_id=2)
    follower.receive(
        desired(focus_request_id=3, focus_request=FocusRequest.AUTOFOCUS)
    )
    step(follower, camera, sent)
    camera.calls.clear()

    # Act: the stream reopens and Part 3 sends the same optics again
    follower.stream_restarted()
    step(follower, camera, sent)
    follower.receive(
        desired(focus_request_id=3, focus_request=FocusRequest.AUTOFOCUS)
    )
    step(follower, camera, sent)

    # Assert
    assert camera.calls == []


def test_u1_21_10_a_camera_without_zoom_is_not_changed():
    camera, sent = FakeCamera(zoom=False), Sent()
    follower = OpticsFollower(CAMERA_ID)
    follower.stream_restarted()
    follower.receive(desired(magnification=1.5))
    step(follower, camera, sent)
    assert camera.calls == []
    assert sent.reports[-1].available and not sent.reports[-1].zoom_supported


def test_u1_21_10_a_camera_without_optics_control_has_no_zoom():
    # Arrange: no Optics Control, and a zoom from the dashboard
    camera, sent = FakeCamera(optics_control=False), Sent()
    follower = OpticsFollower(CAMERA_ID)
    follower.stream_restarted()
    follower.receive(desired(magnification=1.5, focus_request_id=3))

    # Act
    step(follower, camera, sent)

    # Assert: reachable without zoom, and never read or changed
    report = sent.reports[-1]
    assert report.available and not report.zoom_supported
    assert report.error == ""
    assert (report.magnification, report.focus_position) == (None, None)
    assert camera.reads == 0
    assert camera.calls == []


def test_u1_21_10_a_camera_without_optics_control_is_asked_again_rarely():
    # Arrange
    camera, sent = FakeCamera(optics_control=False), Sent()
    follower = OpticsFollower(CAMERA_ID)
    now = 0.0

    # Act: a reading every second for almost the re-check interval
    while now < CAPABILITIES_RECHECK_SECONDS:
        step(follower, camera, sent, clock=lambda: now)
        now += 1.0

    # Assert: asked once; sent first and then with the heartbeat
    assert camera.capability_calls == 1
    assert len(sent.reports) == 1 + int(
        (CAPABILITIES_RECHECK_SECONDS - 1) // camera_optics.HEARTBEAT_SECONDS
    )

    # Act: the camera got Optics Control, and the interval has passed
    camera.optics_control = True
    step(follower, camera, sent, clock=lambda: now)

    # Assert: asked again, and now read and reported with its zoom
    assert camera.capability_calls == 2
    assert camera.reads == 1
    assert sent.reports[-1].zoom_supported
    assert sent.reports[-1].magnification == 1.0


def test_u1_21_10_a_camera_without_optics_control_that_goes_offline():
    # Arrange: no Optics Control, then unreachable at the re-check
    camera, sent = FakeCamera(optics_control=False), Sent()
    follower = OpticsFollower(CAMERA_ID)
    step(follower, camera, sent)
    camera.unreachable = True

    # Act
    step(follower, camera, sent, clock=lambda: CAPABILITIES_RECHECK_SECONDS)

    # Assert: unreachable, and asked again with the next reading
    assert not sent.reports[-1].available
    step(follower, camera, sent, clock=lambda: CAPABILITIES_RECHECK_SECONDS)
    assert camera.capability_calls == 3


def capabilities_from(camera_certificate, answer):
    """OpticsControl.capabilities() against a local HTTPS camera whose
    opticscontrol.cgi answers with answer()."""

    async def optics(request):
        assert (await request.json())["method"] == "getCapabilities"
        return answer()

    async def scenario():
        app = web.Application()
        app.router.add_post(camera_optics.OPTICS_PATH, optics)
        tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls.load_cert_chain(*camera_certificate)
        server = TestServer(app, scheme="https")
        await server.start_server(ssl=tls)
        try:
            camera = CameraConfig(
                f"127.0.0.1:{server.port}", "u", "p", False, 1, "topic"
            )
            async with aiohttp.ClientSession() as session:
                return await OpticsControl(camera, session).capabilities()
        finally:
            await server.close()

    return asyncio.run(scenario())


def test_u1_21_10_optics_control_answering_404_means_none(camera_certificate):
    result = capabilities_from(
        camera_certificate, lambda: web.Response(status=404)
    )
    assert result == Capabilities(optics_control=False)


def test_u1_21_10_an_optics_control_error_means_none(camera_certificate):
    result = capabilities_from(
        camera_certificate,
        lambda: web.json_response(
            {
                "apiVersion": "1.0",
                "method": "getCapabilities",
                "error": {"code": 1100, "message": "Not supported"},
            }
        ),
    )
    assert result == Capabilities(optics_control=False)


@pytest.mark.parametrize("status", [401, 500])
def test_u1_21_10_other_http_errors_are_not_a_missing_optics_control(
    camera_certificate, status
):
    with pytest.raises(aiohttp.ClientResponseError) as raised:
        capabilities_from(
            camera_certificate, lambda: web.Response(status=status)
        )
    assert raised.value.status == status


def test_u1_21_10_optics_control_capabilities_are_read(camera_certificate):
    result = capabilities_from(
        camera_certificate,
        lambda: web.json_response(
            {
                "apiVersion": "1.0",
                "method": "getCapabilities",
                "data": {
                    "optics": [
                        {
                            "opticsId": "0",
                            "capabilities": ["zoom", "focus"],
                            "maxMagnification": MAX,
                        }
                    ]
                },
            }
        ),
    )
    assert result == Capabilities(True, True, MAX)


def test_u1_21_06_the_stored_zoom_is_set_again_after_a_restart():
    # Arrange: the camera came back at 1.0x; the dashboard had set 1.5x
    # and its last autofocus was action 5
    camera, sent = FakeCamera(magnification=1.0), Sent()
    follower = OpticsFollower(CAMERA_ID)
    follower.stream_restarted()
    follower.receive(
        desired(
            magnification=1.5,
            focus_request_id=5,
            focus_request=FocusRequest.AUTOFOCUS,
        )
    )

    # Act
    step(follower, camera, sent)

    # Assert: zoomed back with its autofocus, without a second one
    assert camera.calls == [("zoom", 1.5), ("autofocus",)]


def test_u1_21_14_unchanged_optics_are_sent_only_with_the_heartbeat():
    # Arrange
    camera, sent = FakeCamera(), Sent()
    follower = started(camera, sent)
    now = [100.0]

    # Act
    step(follower, camera, sent, clock=lambda: now[0])
    now[0] += 5
    step(follower, camera, sent, clock=lambda: now[0])
    now[0] += 6
    step(follower, camera, sent, clock=lambda: now[0])

    # Assert: sent at the start and after 10 s, not in between
    assert len(sent.reports) == 2


def test_u1_21_05_a_failed_send_is_sent_again_with_the_next_reading():
    camera = FakeCamera()
    calls = []

    async def failing(optics):
        calls.append(optics)
        return False

    follower = OpticsFollower(CAMERA_ID)
    step(follower, camera, failing)
    step(follower, camera, failing)
    assert len(calls) == 2


# ============== Part 1's stream =====================================


def test_u1_21_06_the_stream_is_reopened_and_marked_each_time():
    # Arrange: the first stream ends after one message, the second is
    # stopped from inside
    from ingestion import ingestion_pb2 as pb2

    stopped = threading.Event()
    delivered = []
    opened = []

    def open_stream(camera_ids):
        opened.append(camera_ids)
        if len(opened) == 2:
            stopped.set()
            return iter([])
        message = pb2.DesiredCameraOptics(
            camera_id=CAMERA_ID, magnification=1.5, version=3
        )
        return iter([message])

    # Act
    watch_in_thread(
        open_stream, [CAMERA_ID], delivered.append, stopped, reconnect=0
    )

    # Assert: None marks each opening; the zoom came through
    assert opened == [[CAMERA_ID], [CAMERA_ID]]
    assert delivered[0] is None
    assert delivered[1].magnification == 1.5 and delivered[1].version == 3
    assert delivered[2] is None


def test_u1_21_01_desired_optics_from_part_1_keep_unset_values_unset():
    from ingestion import ingestion_pb2 as pb2

    got = desired_from_proto(
        pb2.DesiredCameraOptics(
            camera_id=CAMERA_ID,
            focus_request_id=2,
            focus_request=pb2.FOCUS_REQUEST_RESET,
            version=8,
        )
    )
    assert got.magnification is None and got.focus_position is None
    assert (got.focus_request, got.focus_request_id, got.version) == (
        FocusRequest.RESET,
        2,
        8,
    )


# ============== gRPC client and configuration =======================


def test_u1_21_05_grpc_client_leaves_unknown_optics_unset():
    # Arrange
    stub = MagicMock()
    stub.SendCameraOptics.return_value = SimpleNamespace(success=True)
    client = GrpcClient("localhost:50051")
    client._stub = stub

    # Act
    ok = client.send_camera_optics(
        CameraOptics(
            CAMERA_ID,
            available=True,
            zoom_supported=True,
            magnification=1.5,
            applied_version=4,
        )
    )

    # Assert
    request = stub.SendCameraOptics.call_args.args[0]
    assert ok is True
    assert isinstance(request, grpc_client.pb2.CameraOptics)
    assert request.magnification == 1.5 and request.applied_version == 4
    assert not request.HasField("focus_position")
    assert not request.HasField("max_magnification")


def test_u1_21_06_grpc_client_watches_only_its_cameras():
    stub = MagicMock()
    client = GrpcClient("localhost:50051")
    client._stub = stub
    client.watch_camera_optics([CAMERA_ID])
    assert list(stub.WatchCameraOptics.call_args.args[0].camera_ids) == [
        CAMERA_ID
    ]
    assert (
        GrpcClient("localhost:50051").watch_camera_optics([CAMERA_ID]) is None
    )


def test_u1_21_13_zoom_and_focus_are_off_by_default(monkeypatch):
    monkeypatch.delenv("CAMERA_OPTICS_ENABLED", raising=False)
    assert (
        Config.from_env(require_cameras=False).camera_optics_enabled is False
    )
    monkeypatch.setenv("CAMERA_OPTICS_ENABLED", "true")
    assert Config.from_env(require_cameras=False).camera_optics_enabled is True
