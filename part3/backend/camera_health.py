"""Camera image health from Part 1 (story T1-19).

CameraHealthMonitor subscribes to Part 1's CameraHealthService and keeps
the current state of every camera in memory; it is not stored. Each
state is also applied to PostgreSQL, where a period is opened when a
type becomes active and closed when it stops, at the camera's times.

Part 1 first sends the state of every camera it knows, so after a
restart of Part 3 or Part 1 the periods are brought in line again. Every
state is stored once, in the order it came: one whose write failed stays
queued, with the states after it, and every MAINTENANCE_SECONDS the
monitor tries again and deletes periods that ended more than RETENTION
ago.
"""

import asyncio
import logging
from collections import deque
from datetime import datetime, timedelta, timezone
from typing import Callable, Deque, Dict, Optional
from uuid import UUID

import grpc

from domain.models import HEALTH_TYPES, CameraHealth, HealthCondition
from part1_part3 import part1_part3_pb2 as pb
from part1_part3 import part1_part3_pb2_grpc as pb_grpc

logger = logging.getLogger(__name__)

RETRY_INTERVAL_SECONDS = 5.0
MAINTENANCE_SECONDS = 60.0
RETENTION = timedelta(days=30)
# States of one camera kept while PostgreSQL cannot be written. Part 1
# only sends a camera when its state changes.
MAX_PENDING_STATES = 1000

# Returns the repository, or None while PostgreSQL is not connected.
GetRepo = Callable[[], Optional[object]]


def from_proto(message: pb.CameraHealth) -> Optional[CameraHealth]:
    """The state in a message from Part 1, or None if it is unusable."""
    try:
        camera_id = UUID(message.camera_id)
        conditions = [
            HealthCondition(
                type=c.type,
                active=c.active,
                changed_at=datetime.fromisoformat(c.changed_at),
            )
            for c in message.conditions
            if c.type in HEALTH_TYPES
        ]
    except ValueError:
        logger.warning("Ignoring invalid camera health: %s", message)
        return None
    if not message.available:
        conditions = []
    return CameraHealth(
        camera_id=camera_id,
        available=message.available,
        conditions=conditions,
    )


class CameraHealthMonitor:
    """Follows Part 1's camera health stream and stores the periods."""

    def __init__(
        self,
        get_repo: GetRepo,
        stub,
        retry_interval: float = RETRY_INTERVAL_SECONDS,
        maintenance_interval: float = MAINTENANCE_SECONDS,
    ) -> None:
        self._get_repo = get_repo
        self._stub = stub
        self._retry_interval = retry_interval
        self._maintenance_interval = maintenance_interval
        self._states: Dict[UUID, CameraHealth] = {}
        # Available states not stored yet, oldest first, per camera.
        self._pending: Dict[UUID, Deque[CameraHealth]] = {}
        self._connected = False
        self._channel: Optional[grpc.aio.Channel] = None
        self._tasks: list[asyncio.Task] = []
        # One writer at a time, so maintenance and the stream cannot
        # write a camera's states out of order.
        self._store_lock = asyncio.Lock()

    @classmethod
    def connect(cls, get_repo: GetRepo, target: str) -> "CameraHealthMonitor":
        """A monitor for Part 1's gRPC server at target (host:port)."""
        backoff_ms = int(RETRY_INTERVAL_SECONDS * 1000)
        channel = grpc.aio.insecure_channel(
            target,
            options=[
                ("grpc.initial_reconnect_backoff_ms", 1000),
                ("grpc.max_reconnect_backoff_ms", backoff_ms),
            ],
        )
        monitor = cls(get_repo, pb_grpc.CameraHealthServiceStub(channel))
        monitor._channel = channel
        return monitor

    @property
    def connected(self) -> bool:
        """True while the stream from Part 1 is open."""
        return self._connected

    def states(self) -> list[CameraHealth]:
        """The current state of every camera, sorted by camera ID."""
        return [self._states[k] for k in sorted(self._states, key=str)]

    def start(self) -> None:
        self._tasks = [
            asyncio.create_task(self._follow()),
            asyncio.create_task(self._maintain()),
        ]

    async def close(self) -> None:
        for task in self._tasks:
            task.cancel()
        await asyncio.gather(*self._tasks, return_exceptions=True)
        if self._channel is not None:
            await self._channel.close()

    async def apply(self, state: CameraHealth) -> None:
        """Keep state as the camera's current one; store its periods."""
        self._states[state.camera_id] = state
        if state.available:
            queue = self._pending.setdefault(
                state.camera_id, deque(maxlen=MAX_PENDING_STATES)
            )
            if len(queue) == queue.maxlen:
                logger.warning(
                    "Dropping the oldest unstored camera health of %s",
                    state.camera_id,
                )
            queue.append(state)
        await self._store(state.camera_id)

    async def _store(self, camera_id: UUID) -> None:
        """Store the camera's queued states, oldest first.

        A state that cannot be stored stays queued, with the ones after
        it, so a period that started and stopped meanwhile is not lost.
        """
        async with self._store_lock:
            queue = self._pending.get(camera_id)
            if not queue:
                return
            repo = self._get_repo()
            if repo is None:
                return
            while queue:
                try:
                    await repo.reconcile_camera_health(
                        camera_id, queue[0].conditions
                    )
                except Exception:
                    # Tried again by _maintain.
                    logger.exception(
                        "Could not store camera health of %s", camera_id
                    )
                    return
                queue.popleft()
            del self._pending[camera_id]

    async def follow_once(self) -> None:
        """Read one stream from Part 1 until it ends or breaks."""
        call = self._stub.SubscribeCameraHealth(pb.CameraHealthRequest())
        try:
            await call.wait_for_connection()
            self._connected = True
            logger.info("Following camera health from Part 1")
            async for message in call:
                state = from_proto(message)
                if state is not None:
                    await self.apply(state)
        finally:
            call.cancel()
            # Without the stream nothing is known about any camera.
            self._connected = False
            self._states.clear()

    async def _follow(self) -> None:
        while True:
            try:
                await self.follow_once()
            except asyncio.CancelledError:
                raise
            except grpc.aio.AioRpcError as err:
                logger.warning(
                    "Camera health stream from Part 1: %s; retrying in %g s",
                    err.code().name,
                    self._retry_interval,
                )
            except Exception:
                logger.exception("Camera health stream failed")
            await asyncio.sleep(self._retry_interval)

    async def maintain_once(self, now: Optional[datetime] = None) -> None:
        """Store the states whose write failed; delete old periods."""
        for camera_id in list(self._pending):
            await self._store(camera_id)
        repo = self._get_repo()
        if repo is None:
            return
        cutoff = (now or datetime.now(timezone.utc)) - RETENTION
        try:
            deleted = await repo.delete_camera_health_periods_ended_before(
                cutoff
            )
        except Exception:
            logger.exception("Could not delete old camera health periods")
            return
        if deleted:
            logger.info("Deleted %d camera health periods", deleted)

    async def _maintain(self) -> None:
        while True:
            await asyncio.sleep(self._maintenance_interval)
            await self.maintain_once()
