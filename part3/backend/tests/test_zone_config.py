"""Tests for sending zones and lines to Part 1 (zone_config.py).

GetZoneConfig is called over real gRPC on a free local port. The pusher
is tested against a fake Part 1 stub whose answers the tests choose, and
once against a real fake Part 1 server.
"""

import asyncio
from uuid import UUID

import grpc
import pytest

from domain.models import ActiveLine, ActiveZone, ZoneConfigSnapshot
from part1_part3 import part1_part3_pb2 as pb
from part1_part3 import part1_part3_pb2_grpc as pb_grpc
from zone_config import (
    ZoneConfigProvider,
    ZoneConfigPusher,
    start_server,
    to_proto,
)

CAMERA_ID = UUID("00000000-0000-0000-0000-0000000000c1")
ZONE_ID = UUID("00000000-0000-0000-0000-00000000a001")
LINE_ID = UUID("00000000-0000-0000-0000-00000000b001")


def snapshot(version=1_794_916_800_123, zones=None, lines=None):
    return ZoneConfigSnapshot(
        zones=zones
        if zones is not None
        else [
            ActiveZone(
                zone_id=ZONE_ID,
                camera_id=CAMERA_ID,
                channel_id="1",
                polygon=[
                    {"x": 0.1, "y": 0.2},
                    {"x": 0.5, "y": 0.2},
                    {"x": 0.3, "y": 0.8},
                ],
            )
        ],
        lines=lines
        if lines is not None
        else [
            ActiveLine(
                line_id=LINE_ID,
                camera_id=CAMERA_ID,
                channel_id="1",
                points=[{"x": 0.0, "y": 0.5}, {"x": 1.0, "y": 0.5}],
            )
        ],
        version=version,
    )


def rpc_error(code, details="boom"):
    return grpc.aio.AioRpcError(
        code, grpc.aio.Metadata(), grpc.aio.Metadata(), details
    )


# --------------------------------------------------------------------
# to_proto
# --------------------------------------------------------------------


def test_to_proto_fills_ids_camera_channel_and_points():
    """zone_id/line_id and the camera UUID are sent as strings."""
    config = to_proto(snapshot())

    assert config.version == 1_794_916_800_123
    zone = config.zones[0]
    assert zone.zone_id == str(ZONE_ID)
    assert zone.camera_id == str(CAMERA_ID)
    assert zone.channel_id == "1"
    assert [(p.x, p.y) for p in zone.polygon] == [
        (0.1, 0.2),
        (0.5, 0.2),
        (0.3, 0.8),
    ]
    line = config.lines[0]
    assert line.line_id == str(LINE_ID)
    assert line.camera_id == str(CAMERA_ID)
    assert line.channel_id == "1"
    assert (line.start.x, line.start.y) == (0.0, 0.5)
    assert (line.end.x, line.end.y) == (1.0, 0.5)


def test_to_proto_line_without_two_points_has_no_end():
    """Sent as stored: Part 1 rejects it, Part 3 does not hide it."""
    line = ActiveLine(
        line_id=LINE_ID,
        camera_id=CAMERA_ID,
        channel_id="1",
        points=[{"x": 0.0, "y": 0.5}],
    )

    message = to_proto(snapshot(zones=[], lines=[line])).lines[0]

    assert message.HasField("start")
    assert not message.HasField("end")


def test_to_proto_empty_config_has_version_0():
    config = to_proto(snapshot(version=0, zones=[], lines=[]))

    assert list(config.zones) == []
    assert list(config.lines) == []
    assert config.version == 0


# --------------------------------------------------------------------
# GetZoneConfig over gRPC
# --------------------------------------------------------------------


async def call_get_zone_config(load):
    server, port = await start_server(ZoneConfigProvider(load), 0)
    try:
        async with grpc.aio.insecure_channel(f"localhost:{port}") as channel:
            stub = pb_grpc.ZoneConfigProviderStub(channel)
            return await stub.GetZoneConfig(pb.GetZoneConfigRequest())
    finally:
        await server.stop(None)


@pytest.mark.anyio
async def test_get_zone_config_returns_all_active_zones_and_lines():
    async def load():
        return snapshot()

    config = await call_get_zone_config(load)

    assert config == to_proto(snapshot())


@pytest.mark.anyio
async def test_get_zone_config_is_unavailable_when_database_is_down():
    """UNAVAILABLE, not an empty ZoneConfig, so Part 1 keeps asking."""

    async def load():
        raise OSError("connection refused")

    with pytest.raises(grpc.aio.AioRpcError) as raised:
        await call_get_zone_config(load)

    assert raised.value.code() == grpc.StatusCode.UNAVAILABLE


# --------------------------------------------------------------------
# ZoneConfigPusher
# --------------------------------------------------------------------


class FakePart1:
    """ZoneConfigService stub answering with the given results in order.

    A result is an exception to raise, or None for success. After the
    list runs out, every call succeeds.
    """

    def __init__(self, *results):
        self.results = list(results)
        self.calls = []

    async def ReplaceZoneConfig(self, config, timeout=None):
        self.calls.append(config)
        if self.results:
            result = self.results.pop(0)
            if result is not None:
                raise result
        return pb.ReplaceZoneConfigResponse(applied_version=config.version)


def pusher_for(part1, load):
    return ZoneConfigPusher(load, part1, retry_interval=0.01)


@pytest.mark.anyio
async def test_push_on_start_sends_the_full_config():
    part1 = FakePart1()

    async def load():
        return snapshot()

    pusher = pusher_for(part1, load)
    pusher.notify_changed()
    await pusher.wait()

    assert part1.calls == [to_proto(snapshot())]


@pytest.mark.anyio
async def test_push_after_a_change_sends_the_new_config():
    """Every change sends all zones and lines with the new version."""
    part1 = FakePart1()
    current = snapshot(version=1)

    async def load():
        return current

    pusher = pusher_for(part1, load)
    pusher.notify_changed()
    await pusher.wait()
    current = snapshot(version=2, zones=[])
    pusher.notify_changed()
    await pusher.wait()

    assert [call.version for call in part1.calls] == [1, 2]
    assert list(part1.calls[1].zones) == []
    assert len(part1.calls[1].lines) == 1


@pytest.mark.anyio
async def test_push_retries_while_part1_is_unavailable():
    part1 = FakePart1(
        rpc_error(grpc.StatusCode.UNAVAILABLE),
        rpc_error(grpc.StatusCode.DEADLINE_EXCEEDED),
        None,
    )

    async def load():
        return snapshot()

    pusher = pusher_for(part1, load)
    pusher.notify_changed()
    await pusher.wait()

    assert len(part1.calls) == 3


@pytest.mark.anyio
async def test_push_retries_while_database_is_down():
    part1 = FakePart1()
    failures = [OSError("down"), OSError("down")]

    async def load():
        if failures:
            raise failures.pop()
        return snapshot()

    pusher = pusher_for(part1, load)
    pusher.notify_changed()
    await pusher.wait()

    assert part1.calls == [to_proto(snapshot())]


@pytest.mark.anyio
async def test_push_is_not_retried_when_part1_rejects_it(caplog):
    """INVALID_ARGUMENT is logged; Part 1 keeps its old zones."""
    part1 = FakePart1(rpc_error(grpc.StatusCode.INVALID_ARGUMENT, "zone a001"))

    async def load():
        return snapshot()

    pusher = pusher_for(part1, load)
    pusher.notify_changed()
    await pusher.wait()

    assert len(part1.calls) == 1
    assert "INVALID_ARGUMENT" in caplog.text
    assert "zone a001" in caplog.text


@pytest.mark.anyio
async def test_newer_change_replaces_a_retrying_push():
    """A change while Part 1 is down sends the newer config, once."""
    part1 = FakePart1(*[rpc_error(grpc.StatusCode.UNAVAILABLE)] * 1000)
    current = snapshot(version=1)

    async def load():
        return current

    pusher = ZoneConfigPusher(load, part1, retry_interval=60)
    pusher.notify_changed()
    await asyncio.sleep(0.01)  # first attempt fails, then waits 60 s
    assert [call.version for call in part1.calls] == [1]

    part1.results = []  # Part 1 is back
    current = snapshot(version=2)
    pusher.notify_changed()
    await pusher.wait()

    assert [call.version for call in part1.calls] == [1, 2]
    await pusher.close()


@pytest.mark.anyio
async def test_close_stops_a_retrying_push():
    part1 = FakePart1(*[rpc_error(grpc.StatusCode.UNAVAILABLE)] * 1000)

    async def load():
        return snapshot()

    pusher = ZoneConfigPusher(load, part1, retry_interval=60)
    pusher.notify_changed()
    await asyncio.sleep(0.01)

    await pusher.close()

    assert len(part1.calls) == 1


class RecordingPart1(pb_grpc.ZoneConfigServiceServicer):
    def __init__(self):
        self.received = asyncio.Queue()

    async def ReplaceZoneConfig(self, request, context):
        await self.received.put(request)
        return pb.ReplaceZoneConfigResponse(applied_version=request.version)


@pytest.mark.anyio
async def test_push_reaches_part1_over_grpc():
    part1 = RecordingPart1()
    server = grpc.aio.server()
    pb_grpc.add_ZoneConfigServiceServicer_to_server(part1, server)
    port = server.add_insecure_port("localhost:0")
    await server.start()

    async def load():
        return snapshot()

    pusher = ZoneConfigPusher.connect(load, f"localhost:{port}")
    try:
        pusher.notify_changed()
        received = await asyncio.wait_for(part1.received.get(), timeout=5)
        assert received == to_proto(snapshot())
    finally:
        await pusher.close()
        await server.stop(None)
