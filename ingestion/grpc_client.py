"""gRPC client for Part 1 IngestionService.

Converts TrackObservation objects to protobuf messages and sends them
to the Part 1 gRPC server.

The generated protobuf stubs in ingestion/ingestion/ are committed to
source control. After changing proto/, regenerate them by running:
    just proto
from the project root.
"""

import logging
from typing import Any, Iterable, Optional

import grpc

# The stubs are committed; `just proto` regenerates them after a
# change to proto/.
try:
    from ingestion import ingestion_pb2 as pb2  # type: ignore
    from ingestion import ingestion_pb2_grpc as pb2_grpc  # type: ignore
except ImportError as e:
    pb2 = None  # type: ignore
    pb2_grpc = None  # type: ignore
    logging.getLogger(__name__).warning("protobuf stubs not found — %s", e)

from domain import (
    CameraHealth,
    CameraOptics,
    SendResult,
    SoundLevel,
    TrackObservation,
    VideoChunk,
)

logger = logging.getLogger(__name__)


class GrpcClient:
    """Manages a gRPC channel to Part 1 and sends TrackObservations."""

    def __init__(self, target: str) -> None:
        self._target = target
        self._channel: Optional[grpc.Channel] = None
        self._stub = None

    def connect(self) -> None:
        """Open the gRPC channel. Call once at startup."""
        logger.info("Connecting to Part 1 gRPC at %s", self._target)
        self._channel = grpc.insecure_channel(self._target)
        if pb2_grpc:
            self._stub = pb2_grpc.IngestionServiceStub(self._channel)
        logger.info("gRPC channel established")

    def send(self, observation: TrackObservation) -> bool:
        """Send a TrackObservation to Part 1.

        Returns True on success, False on failure.
        Failures are logged without stopping the MQTT loop.
        """
        if self._stub is None or pb2 is None:
            logger.error(
                "gRPC stub not initialised — call connect() and generate proto"
            )
            return False

        try:
            proto_detections = [
                pb2.Detection(
                    object_track_id=d.object_track_id,
                    class_type=d.class_type,
                    class_score=d.class_score,
                    bounding_box_top=d.bounding_box_top,
                    bounding_box_bottom=d.bounding_box_bottom,
                    bounding_box_left=d.bounding_box_left,
                    bounding_box_right=d.bounding_box_right,
                    carries_bag=d.carries_bag,
                )
                for d in observation.detections
            ]
            proto_events = [
                pb2.TrackEvent(
                    object_track_id=e.object_track_id,
                    event_type=e.event_type,
                )
                for e in observation.track_events
            ]
            request = pb2.TrackObservation(
                channel_id=observation.channel_id,
                timestamp=observation.timestamp,
                detections=proto_detections,
                track_events=proto_events,
                camera_id=observation.camera_id,
            )
            response = self._stub.SendTrackObservation(request, timeout=5.0)
            if response.success:
                logger.debug(
                    "Sent observation camera=%s channel=%s ts=%s "
                    "detections=%d",
                    observation.camera_id,
                    observation.channel_id,
                    observation.timestamp,
                    len(observation.detections),
                )
            else:
                logger.warning(
                    "Part 1 rejected observation: %s", response.message
                )
            return response.success

        except grpc.RpcError as exc:
            logger.error("gRPC RpcError sending observation: %s", exc)
            return False

    def send_camera_health(self, health: CameraHealth) -> bool:
        """Send a camera's full image health state to Part 1.

        Returns True on success, False on failure.
        """
        if self._stub is None or pb2 is None:
            logger.error(
                "gRPC stub not initialised — call connect() and generate proto"
            )
            return False
        request = pb2.CameraHealth(
            camera_id=health.camera_id,
            available=health.available,
            conditions=[
                pb2.HealthCondition(
                    type=c.type, active=c.active, changed_at=c.changed_at
                )
                for c in health.conditions
            ],
        )
        try:
            response = self._stub.SendCameraHealth(request, timeout=5.0)
        except grpc.RpcError as exc:
            logger.error("gRPC RpcError sending camera health: %s", exc)
            return False
        return response.success

    def send_sound_level(self, sound: SoundLevel) -> SendResult:
        """Send one finished sound of a camera to Part 1.

        Returns REJECTED when Part 1 answers INVALID_ARGUMENT, which
        sending it again cannot change, and RETRY on any other failure.
        """
        if self._stub is None or pb2 is None:
            logger.error(
                "gRPC stub not initialised — call connect() and generate proto"
            )
            return SendResult.RETRY
        request = pb2.SoundLevel(
            camera_id=sound.camera_id,
            audio_source=sound.audio_source,
            started_at=sound.started_at,
            duration_seconds=sound.duration_seconds,
            reached_max_length=sound.reached_max_length,
        )
        # Unset rather than 0 when the camera reported no level.
        if sound.max_level_dba is not None:
            request.max_level_dba = sound.max_level_dba
        try:
            response = self._stub.SendSoundLevel(request, timeout=5.0)
        except grpc.RpcError as exc:
            if exc.code() == grpc.StatusCode.INVALID_ARGUMENT:
                logger.warning(
                    "Part 1 rejected sound level %s: %s", sound, exc.details()
                )
                return SendResult.REJECTED
            logger.error("gRPC RpcError sending sound level: %s", exc)
            return SendResult.RETRY
        return SendResult.SENT if response.success else SendResult.RETRY

    def send_camera_optics(self, optics: CameraOptics) -> bool:
        """Send the actual zoom and focus of a camera to Part 1 (T1-21).

        Returns True on success, False on failure.
        """
        if self._stub is None or pb2 is None:
            logger.error(
                "gRPC stub not initialised — call connect() and generate proto"
            )
            return False
        request = pb2.CameraOptics(
            camera_id=optics.camera_id,
            available=optics.available,
            zoom_supported=optics.zoom_supported,
            zoom_moving=optics.zoom_moving,
            focus_moving=optics.focus_moving,
            applied_version=optics.applied_version,
            done_focus_request_id=optics.done_focus_request_id,
            error=optics.error,
            observed_at=optics.observed_at,
        )
        # Unset rather than 0 while the camera's values are not known.
        for name in ("magnification", "max_magnification", "focus_position"):
            value = getattr(optics, name)
            if value is not None:
                setattr(request, name, value)
        try:
            response = self._stub.SendCameraOptics(request, timeout=5.0)
        except grpc.RpcError as exc:
            logger.error("gRPC RpcError sending camera optics: %s", exc)
            return False
        return response.success

    def watch_camera_optics(self, camera_ids: list[str]) -> Optional[Any]:
        """Open Part 1's stream of the desired zoom and focus of these
        cameras (T1-21). The returned call is iterated for
        DesiredCameraOptics messages and can be cancelled."""
        if self._stub is None or pb2 is None:
            return None
        return self._stub.WatchCameraOptics(
            pb2.WatchCameraOpticsRequest(camera_ids=camera_ids)
        )

    def stream_video(self, chunks: Iterable[VideoChunk]) -> Optional[Any]:
        """Stream VideoChunk objects to Part 1.

        Returns StreamVideoResponse on success, or None on failure.
        """
        if self._stub is None or pb2 is None:
            logger.error(
                "gRPC stub not initialised — call connect() and generate proto"
            )
            return None

        def proto_generator():
            for c in chunks:
                yield pb2.VideoChunk(
                    camera_id=c.camera_id,
                    timestamp_ms=c.timestamp_ms,
                    payload=c.payload,
                    sequence_number=c.sequence_number,
                    codec=c.codec,
                )

        try:
            return self._stub.StreamVideo(proto_generator())
        except grpc.RpcError as exc:
            logger.error("gRPC RpcError streaming video: %s", exc)
            return None

    def close(self) -> None:
        """Close the gRPC channel gracefully."""
        if self._channel:
            self._channel.close()
            logger.info("gRPC channel closed")
