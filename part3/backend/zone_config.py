"""Zones and lines for Part 1 (ZoneConfig in proto/part1-part3).

Part 1 keeps zones and lines in memory and does not read PostgreSQL
(AD-08), so Part 3 sends them:

- ZoneConfigProvider answers GetZoneConfig, which Part 1 calls when it
  starts.
- ZoneConfigPusher calls ReplaceZoneConfig on Part 1 when Part 3 starts
  and after every created, changed or removed zone or line.

Both always send every active zone and line, never only the changes.
"""

import asyncio
import logging
from typing import Awaitable, Callable, Optional, Tuple

import grpc

from domain.models import ActiveLine, ImagePoint, ZoneConfigSnapshot
from part1_part3 import part1_part3_pb2 as pb
from part1_part3 import part1_part3_pb2_grpc as pb_grpc

logger = logging.getLogger(__name__)

RETRY_INTERVAL_SECONDS = 5.0
CALL_TIMEOUT_SECONDS = 5.0

# Reads the active zones and lines; raises if PostgreSQL cannot be read.
LoadZoneConfig = Callable[[], Awaitable[ZoneConfigSnapshot]]

# Part 1 is down, still starting or too slow: worth trying again.
_RETRYABLE = {grpc.StatusCode.UNAVAILABLE, grpc.StatusCode.DEADLINE_EXCEEDED}


def to_proto(snapshot: ZoneConfigSnapshot) -> pb.ZoneConfig:
    """The ZoneConfig message for a snapshot."""
    return pb.ZoneConfig(
        zones=[
            pb.Zone(
                zone_id=str(zone.zone_id),
                camera_id=str(zone.camera_id),
                channel_id=zone.channel_id,
                polygon=[_point(point) for point in zone.polygon],
            )
            for zone in snapshot.zones
        ],
        lines=[_line(line) for line in snapshot.lines],
        version=snapshot.version,
    )


def _point(point: ImagePoint) -> pb.Point:
    return pb.Point(x=point.x, y=point.y)


def _line(line: ActiveLine) -> pb.Line:
    """A Line message; start and end are points[0] and points[1].

    A line stored with fewer points is sent without start or end, and
    Part 1 rejects it, rather than Part 3 silently dropping it.
    """
    message = pb.Line(
        line_id=str(line.line_id),
        camera_id=str(line.camera_id),
        channel_id=line.channel_id,
    )
    if len(line.points) > 0:
        message.start.CopyFrom(_point(line.points[0]))
    if len(line.points) > 1:
        message.end.CopyFrom(_point(line.points[1]))
    return message


class ZoneConfigProvider(pb_grpc.ZoneConfigProviderServicer):
    """Answers Part 1's GetZoneConfig with all zones and lines."""

    def __init__(self, load: LoadZoneConfig) -> None:
        self._load = load

    async def GetZoneConfig(self, request, context) -> pb.ZoneConfig:
        try:
            snapshot = await self._load()
        except Exception:
            # Not an empty ZoneConfig: Part 1 stops asking once it has
            # one, and would then run without zones.
            logger.exception("GetZoneConfig: could not read zones and lines")
            await context.abort(
                grpc.StatusCode.UNAVAILABLE,
                "Part 3 could not read zones and lines from PostgreSQL",
            )
        logger.info(
            "GetZoneConfig: sent %d zones and %d lines, version %d",
            len(snapshot.zones),
            len(snapshot.lines),
            snapshot.version,
        )
        return to_proto(snapshot)


async def start_server(
    provider: ZoneConfigProvider, port: int
) -> Tuple[grpc.aio.Server, int]:
    """Serve ZoneConfigProvider; returns the server and its port.

    Port 0 picks a free port, which the tests use.
    """
    server = grpc.aio.server()
    pb_grpc.add_ZoneConfigProviderServicer_to_server(provider, server)
    bound_port = server.add_insecure_port(f"[::]:{port}")
    await server.start()
    return server, bound_port


class ZoneConfigPusher:
    """Sends all active zones and lines to Part 1 (ReplaceZoneConfig).

    Call notify_changed() when Part 3 starts and after every change to a
    zone or line. While Part 1 is unavailable it retries every
    retry_interval seconds, until the call succeeds or a newer change
    replaces it. A restart of Part 1 is covered by GetZoneConfig, not by
    this class.
    """

    def __init__(
        self,
        load: LoadZoneConfig,
        stub,
        retry_interval: float = RETRY_INTERVAL_SECONDS,
        call_timeout: float = CALL_TIMEOUT_SECONDS,
    ) -> None:
        self._load = load
        self._stub = stub
        self._retry_interval = retry_interval
        self._call_timeout = call_timeout
        self._channel: Optional[grpc.aio.Channel] = None
        self._task: Optional[asyncio.Task] = None

    @classmethod
    def connect(cls, load: LoadZoneConfig, target: str) -> "ZoneConfigPusher":
        """A pusher for Part 1's gRPC server at target (host:port)."""
        # gRPC waits up to 2 minutes between reconnects by default, and
        # a call during that wait fails at once. Cap it so a retry every
        # 5 seconds really reaches Part 1 within about 5 seconds.
        backoff_ms = int(RETRY_INTERVAL_SECONDS * 1000)
        channel = grpc.aio.insecure_channel(
            target,
            options=[
                ("grpc.initial_reconnect_backoff_ms", 1000),
                ("grpc.max_reconnect_backoff_ms", backoff_ms),
            ],
        )
        pusher = cls(load, pb_grpc.ZoneConfigServiceStub(channel))
        pusher._channel = channel
        return pusher

    def notify_changed(self) -> None:
        """Send the full config now, replacing a send still retrying."""
        if self._task is not None and not self._task.done():
            self._task.cancel()
        self._task = asyncio.create_task(self._push())

    async def wait(self) -> None:
        """Wait until the current send has finished (for tests)."""
        if self._task is not None:
            await asyncio.gather(self._task, return_exceptions=True)

    async def close(self) -> None:
        if self._task is not None:
            self._task.cancel()
            await asyncio.gather(self._task, return_exceptions=True)
        if self._channel is not None:
            await self._channel.close()

    async def _push(self) -> None:
        attempt = 0
        while True:
            attempt += 1
            # Read again on every attempt, so a retry sends the newest
            # zones and lines.
            try:
                snapshot = await self._load()
            except Exception:
                self._log_retry(
                    attempt, "could not read zones and lines from PostgreSQL"
                )
                await asyncio.sleep(self._retry_interval)
                continue

            try:
                response = await self._stub.ReplaceZoneConfig(
                    to_proto(snapshot), timeout=self._call_timeout
                )
            except grpc.aio.AioRpcError as err:
                if err.code() in _RETRYABLE:
                    self._log_retry(
                        attempt, f"Part 1 is unavailable ({err.code().name})"
                    )
                    await asyncio.sleep(self._retry_interval)
                    continue
                # INVALID_ARGUMENT: Part 1 keeps its old zones, and the
                # same config would be rejected again.
                logger.error(
                    "ReplaceZoneConfig version %d failed with %s: %s; "
                    "not retrying",
                    snapshot.version,
                    err.code().name,
                    err.details(),
                )
                return

            logger.info(
                "Sent %d zones and %d lines to Part 1 (version %d, "
                "Part 1 holds %d)",
                len(snapshot.zones),
                len(snapshot.lines),
                snapshot.version,
                response.applied_version,
            )
            return

    def _log_retry(self, attempt: int, reason: str) -> None:
        # One warning per send, so a long Part 1 outage does not fill
        # the log every 5 seconds.
        log = logger.warning if attempt == 1 else logger.debug
        log(
            "ReplaceZoneConfig: %s; retrying every %g s",
            reason,
            self._retry_interval,
        )
