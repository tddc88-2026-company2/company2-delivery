"""gRPC client for streaming on-demand MP4 clips from video-service."""

import logging
import os
from typing import Generator

import grpc
from part3_video_service import part3_video_pb2, part3_video_pb2_grpc

logger = logging.getLogger(__name__)


class VideoServiceClient:
    """Client for querying and streaming on-demand video clips."""

    def __init__(self, target: str | None = None) -> None:
        if not target:
            target = os.getenv("VIDEO_SERVICE_GRPC_ADDR", "localhost:50053")
        self.target = target
        self._channel: grpc.Channel | None = None
        self._stub: part3_video_pb2_grpc.Part3VideoServiceStub | None = None

    def _get_stub(self) -> part3_video_pb2_grpc.Part3VideoServiceStub:
        if self._stub is None:
            self._channel = grpc.insecure_channel(self.target)
            self._stub = part3_video_pb2_grpc.Part3VideoServiceStub(
                self._channel
            )
        return self._stub

    def get_clip_info(
        self,
        camera_id: str,
        start_time_ms: int,
        end_time_ms: int,
        anomaly_id: str = "",
    ) -> dict | None:
        """Query metadata and availability for a clip range."""
        stub = self._get_stub()
        req = part3_video_pb2.GetVideoClipInfoRequest(
            camera_id=camera_id,
            start_time_ms=start_time_ms,
            end_time_ms=end_time_ms,
            anomaly_id=anomaly_id,
        )
        try:
            resp = stub.GetVideoClipInfo(req, timeout=10.0)
            return {
                "camera_id": resp.camera_id or camera_id,
                "anomaly_id": resp.anomaly_id or anomaly_id,
                "available": resp.available,
                "file_size": resp.file_size,
                "duration_ms": resp.duration_ms,
                "content_type": resp.content_type or "video/mp4",
                "message": resp.message,
            }
        except grpc.RpcError as e:
            code = e.code() if hasattr(e, "code") else None
            if code == grpc.StatusCode.NOT_FOUND:
                details = e.details() if hasattr(e, "details") else ""
                logger.info(
                    "Video clip not configured/found for camera=%s "
                    "range=[%d,%d]: %s",
                    camera_id,
                    start_time_ms,
                    end_time_ms,
                    details,
                )
                return {
                    "camera_id": camera_id,
                    "anomaly_id": anomaly_id,
                    "available": False,
                    "file_size": 0,
                    "duration_ms": 0,
                    "content_type": "video/mp4",
                    "message": details or "Video clip unavailable",
                }
            logger.warning(
                "Failed to get clip info for camera=%s range=[%d,%d] (%s): %s",
                camera_id,
                start_time_ms,
                end_time_ms,
                code,
                e,
            )
            return None

    def stream_clip(
        self,
        camera_id: str,
        start_time_ms: int,
        end_time_ms: int,
        offset_bytes: int = 0,
        anomaly_id: str = "",
    ) -> Generator[bytes, None, None]:
        """Stream MP4 video chunks for a camera and timestamp range."""
        stub = self._get_stub()
        req = part3_video_pb2.StreamVideoClipRequest(
            camera_id=camera_id,
            start_time_ms=start_time_ms,
            end_time_ms=end_time_ms,
            offset_bytes=offset_bytes,
            anomaly_id=anomaly_id,
        )
        stream = None
        try:
            stream = stub.StreamVideoClip(req)
            for chunk in stream:
                if chunk.data:
                    yield chunk.data
        except grpc.RpcError as e:
            logger.warning(
                "Error streaming clip for camera=%s range=[%d,%d]: %s",
                camera_id,
                start_time_ms,
                end_time_ms,
                e,
            )
            raise
        finally:
            if stream is not None:
                try:
                    stream.cancel()
                except Exception:
                    pass

    def close(self) -> None:
        if self._channel is not None:
            self._channel.close()
            self._channel = None
            self._stub = None
