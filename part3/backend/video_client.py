"""gRPC client for Part 1 VideoService.

Connects to Part 1's VideoService to subscribe to video streams.
"""

from __future__ import annotations

import logging
from typing import AsyncGenerator, Optional

import grpc

# The stubs are committed; `just proto` regenerates them after a
# change to proto/.
try:
    from part1_part3 import part1_part3_pb2 as pb2  # type: ignore
    from part1_part3 import part1_part3_pb2_grpc as pb2_grpc  # type: ignore
except ImportError as e:
    pb2 = None  # type: ignore
    pb2_grpc = None  # type: ignore
    logging.getLogger(__name__).warning("protobuf stubs not found — %s", e)

logger = logging.getLogger(__name__)


class VideoClient:
    """Manages gRPC channel to Part 1 VideoService and streams."""

    def __init__(self, host: str, port: int) -> None:
        self._target = f"{host}:{port}"
        self._channel: Optional[grpc.aio.Channel] = None
        self._stub = None

    async def connect(self) -> None:
        """Open the gRPC channel. Call once at startup."""
        logger.info(
            "Connecting to Part 1 VideoService gRPC at %s", self._target
        )
        self._channel = grpc.aio.insecure_channel(self._target)
        if pb2_grpc:
            self._stub = pb2_grpc.VideoServiceStub(self._channel)
        logger.info("gRPC channel to VideoService established")

    async def subscribe_video_stream(
        self, camera_id: str
    ) -> AsyncGenerator[pb2.VideoChunk, None]:
        """Subscribe to a video stream for a given camera from Part 1.

        Yields VideoChunk objects as they arrive.
        """
        if self._stub is None or pb2 is None:
            logger.error(
                "gRPC stub not initialised — call connect() and generate proto"
            )
            return

        request = pb2.VideoStreamRequest(camera_id=camera_id)
        try:
            async for chunk in self._stub.SubscribeVideoStream(request):
                yield chunk
        except grpc.RpcError as exc:
            logger.error("gRPC RpcError subscribing to video stream: %s", exc)
            raise

    async def close(self) -> None:
        """Close the gRPC channel gracefully."""
        if self._channel:
            await self._channel.close()
            logger.info("gRPC channel to VideoService closed")
