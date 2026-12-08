"""Unit tests for the ingestion gRPC client."""

from unittest.mock import MagicMock

import grpc
import grpc_client
from domain import Detection, TrackEvent, TrackObservation
from grpc_client import GrpcClient


# ============== Sending without connection ========================
def test_send_without_connection_returns_false():
    client = GrpcClient("localhost:50051")
    observation = TrackObservation(
        channel_id="1",
        timestamp="2026-10-14T10:00:00Z",
    )

    result = client.send(observation)

    assert result is False


# ============== Establish connection ========================


def test_connect_creates_grpc_channel(monkeypatch):
    fake_channel = MagicMock()
    fake_stub = MagicMock()

    mock_channel_factory = MagicMock(return_value=fake_channel)
    mock_stub_factory = MagicMock(return_value=fake_stub)

    monkeypatch.setattr(grpc, "insecure_channel", mock_channel_factory)
    monkeypatch.setattr(
        grpc_client,
        "pb2_grpc",
        MagicMock(IngestionServiceStub=mock_stub_factory),
    )

    client = GrpcClient("localhost:50051")

    client.connect()

    mock_channel_factory.assert_called_once_with("localhost:50051")
    mock_stub_factory.assert_called_once_with(fake_channel)
    assert client._stub is fake_stub


# ============== Closing connection ========================
def test_close_closes_grpc_channel():
    client = GrpcClient("localhost:50051")
    fake_channel = MagicMock()
    client._channel = fake_channel

    client.close()

    fake_channel.close.assert_called_once()


# ============== Successful send ========================v
def test_send_success_returns_true(monkeypatch):
    client = GrpcClient("localhost:50051")
    fake_stub = MagicMock()
    fake_stub.SendTrackObservation.return_value.success = True
    client._stub = fake_stub

    fake_pb2 = MagicMock()
    monkeypatch.setattr(grpc_client, "pb2", fake_pb2)

    observation = TrackObservation(
        channel_id="1",
        timestamp="2026-10-14T10:00:00Z",
    )

    result = client.send(observation)

    assert result is True
    fake_stub.SendTrackObservation.assert_called_once()

    args, kwargs = fake_stub.SendTrackObservation.call_args
    assert kwargs["timeout"] == 5.0
    fake_pb2.TrackObservation.assert_called_once_with(
        channel_id="1",
        timestamp="2026-10-14T10:00:00Z",
        detections=[],
        track_events=[],
        camera_id="",
    )


# ============== Rejected observation ========================
def test_send_rejected_observation_returns_false(monkeypatch):
    client = GrpcClient("localhost:50051")
    fake_stub = MagicMock()
    fake_stub.SendTrackObservation.return_value.success = False
    fake_stub.SendTrackObservation.return_value.message = "Rejected"
    client._stub = fake_stub

    monkeypatch.setattr(grpc_client, "pb2", MagicMock())

    observation = TrackObservation(
        channel_id="1",
        timestamp="2026-10-14T10:00:00Z",
    )

    result = client.send(observation)

    assert result is False
    fake_stub.SendTrackObservation.assert_called_once()


# ============== Check conversion (protobuf) ========================
def test_send_converts_detection_and_track_event(monkeypatch):
    client = GrpcClient("localhost:50051")
    fake_stub = MagicMock()
    fake_stub.SendTrackObservation.return_value.success = True
    client._stub = fake_stub

    fake_pb2 = MagicMock()
    monkeypatch.setattr(grpc_client, "pb2", fake_pb2)

    observation = TrackObservation(
        channel_id="2",
        timestamp="2026-10-14T10:00:00Z",
        detections=[
            Detection(
                object_track_id="track-1",
                class_type="Human",
                class_score=0.98,
                bounding_box_top=0.1,
                bounding_box_bottom=0.8,
                bounding_box_left=0.2,
                bounding_box_right=0.6,
                carries_bag=True,
            )
        ],
        track_events=[
            TrackEvent(object_track_id="track-1", event_type="start")
        ],
        camera_id="00000000-0000-0000-0000-0000000000c2",
    )

    result = client.send(observation)

    assert result is True

    fake_pb2.Detection.assert_called_once_with(
        object_track_id="track-1",
        class_type="Human",
        class_score=0.98,
        bounding_box_top=0.1,
        bounding_box_bottom=0.8,
        bounding_box_left=0.2,
        bounding_box_right=0.6,
        carries_bag=True,
    )

    fake_pb2.TrackEvent.assert_called_once_with(
        object_track_id="track-1",
        event_type="start",
    )

    fake_pb2.TrackObservation.assert_called_once_with(
        channel_id="2",
        timestamp="2026-10-14T10:00:00Z",
        detections=[fake_pb2.Detection.return_value],
        track_events=[fake_pb2.TrackEvent.return_value],
        camera_id="00000000-0000-0000-0000-0000000000c2",
    )

    fake_stub.SendTrackObservation.assert_called_once()


# ============== Server failure ========================
def test_send_handles_grpc_error():
    client = GrpcClient("localhost:50051")
    fake_stub = MagicMock()

    fake_stub.SendTrackObservation.side_effect = grpc.RpcError(
        "Server unavailable"
    )
    client._stub = fake_stub

    observation = TrackObservation(
        channel_id="1",
        timestamp="2026-10-14T10:00:00Z",
    )

    result = client.send(observation)

    assert result is False
    fake_stub.SendTrackObservation.assert_called_once()
