"""Unit tests for video streaming from edge ingestion."""

import asyncio
from fractions import Fraction
import io
import logging
import os
from pathlib import Path
import subprocess
import sys
from unittest.mock import MagicMock, patch

import pytest
from config import CameraConfig
from domain import VideoChunk
from grpc_client import GrpcClient
from main import stream_camera_video
from video_streamer import (
    RedactCredentialsFilter,
    chunk_stream,
    iter_rtsp_chunks,
    redact_url_credentials,
    stream_rtsp,
    stream_video_file,
)


def test_chunk_stream_splits_bytes_correctly():
    data = b"0123456789" * 10  # 100 bytes
    stream = io.BytesIO(data)

    chunks = list(chunk_stream("camera-1", stream, chunk_size=30))

    assert len(chunks) == 4
    assert chunks[0].sequence_number == 1
    assert chunks[0].payload == data[:30]
    assert chunks[0].camera_id == "camera-1"
    assert chunks[0].codec == "h264"
    assert chunks[0].timestamp_ms > 0

    assert chunks[1].sequence_number == 2
    assert chunks[1].payload == data[30:60]

    assert chunks[3].sequence_number == 4
    assert chunks[3].payload == data[90:100]


def test_chunk_stream_empty_input():
    stream = io.BytesIO(b"")
    chunks = list(chunk_stream("camera-1", stream, chunk_size=10))
    assert chunks == []


def test_stream_video_file_success(tmp_path):
    video_file = tmp_path / "test.h264"
    video_file.write_bytes(b"dummy h264 bytes for testing")

    mock_client = MagicMock(spec=GrpcClient)
    mock_response = MagicMock()
    mock_response.success = True
    mock_response.chunks_received = 1
    mock_client.stream_video.return_value = mock_response

    result = stream_video_file(
        "camera-1", str(video_file), mock_client, chunk_size=1024
    )

    assert result == 1
    mock_client.stream_video.assert_called_once()


def test_stream_video_file_missing_file():
    mock_client = MagicMock(spec=GrpcClient)
    result = stream_video_file(
        "camera-1", "non_existent_file.h264", mock_client
    )
    assert result is None
    mock_client.stream_video.assert_not_called()


def test_stream_rtsp_missing_pyav():
    mock_client = MagicMock(spec=GrpcClient)
    with patch("video_streamer._load_pyav", side_effect=ImportError):
        # Should not raise exception
        stream_rtsp("camera-1", "rtsp://localhost/test", mock_client)
    mock_client.stream_video.assert_not_called()


class _FakePacket:
    def __init__(self, payload, dts, pts=None, tb=Fraction(1, 90000)):
        self._payload = payload
        self.dts = dts
        self.pts = dts if pts is None else pts
        self.time_base = tb

    def __bytes__(self):
        return self._payload


def test_stream_rtsp_opens_with_tcp_bsf_and_closes():
    mock_client = MagicMock(spec=GrpcClient)
    mock_stream = MagicMock()
    mock_stream.codec_context.name = "h264"
    mock_stream.time_base = Fraction(1, 90000)

    mock_pkt = _FakePacket(b"\x00\x00\x00\x01nal", dts=0)

    mock_container = MagicMock()
    mock_container.start_time_realtime = 1_700_000_000_000_000
    mock_container.streams.video = [mock_stream]
    mock_container.demux.return_value = [mock_pkt]

    mock_bsf = MagicMock()
    mock_bsf.filter.side_effect = lambda pkt: [pkt] if pkt is not None else []

    mock_av = MagicMock()
    mock_av.open.return_value = mock_container
    mock_av.BitStreamFilterContext.return_value = mock_bsf

    def consume(chunks):
        consumed = list(chunks)
        assert len(consumed) == 1
        assert consumed[0].timestamp_ms == 1_700_000_000_000
        assert consumed[0].payload == b"\x00\x00\x00\x01nal"

    mock_client.stream_video.side_effect = consume

    with patch("video_streamer._load_pyav", return_value=mock_av):
        stream_rtsp("camera-1", "rtsp://localhost/test", mock_client)

    mock_av.open.assert_called_once_with(
        "rtsp://localhost/test",
        options={"rtsp_transport": "tcp"},
        timeout=(10.0, 10.0),
    )
    mock_av.BitStreamFilterContext.assert_called_once_with(
        "h264_mp4toannexb,dump_extra",
        in_stream=mock_stream,
    )
    mock_client.stream_video.assert_called_once()
    mock_container.close.assert_called_once()


def _make_fake_packet(payload, dts, pts=None, tb=Fraction(1, 90000)):
    return _FakePacket(payload, dts, pts=pts, tb=tb)


def test_iter_rtsp_chunks_uses_rtcp_start_time_realtime():
    tb = Fraction(1, 90000)
    stream = MagicMock(time_base=tb)
    pkts = [
        _make_fake_packet(b"f1", dts=0, tb=tb),
        _make_fake_packet(b"f2", dts=90000, tb=tb),
        _make_fake_packet(b"f3", dts=225000, tb=tb),
    ]
    container = MagicMock()
    # Camera clock differs from local clock; must track camera time.
    container.start_time_realtime = 1_900_000_000_000_000
    container.demux.return_value = pkts

    chunks = list(
        iter_rtsp_chunks(
            "cam-1",
            container,
            stream,
            clock_fn=lambda: 1_600_000_000.0,
        )
    )

    assert [c.timestamp_ms for c in chunks] == [
        1_900_000_000_000,
        1_900_000_001_000,
        1_900_000_002_500,
    ]
    assert [c.sequence_number for c in chunks] == [1, 2, 3]


def test_iter_rtsp_chunks_prerolls_until_rtcp_arrives():
    tb = Fraction(1, 90000)
    stream = MagicMock(time_base=tb)
    pkts = [
        _make_fake_packet(b"f1", dts=0, tb=tb),
        _make_fake_packet(b"f2", dts=45000, tb=tb),
        _make_fake_packet(b"f3", dts=90000, tb=tb),
    ]
    container = MagicMock()
    container.start_time_realtime = None

    def demux_with_late_rtcp(_):
        yield pkts[0]
        yield pkts[1]
        # RTCP SR arrives on the 3rd packet.
        container.start_time_realtime = 1_800_000_000_000_000
        yield pkts[2]

    container.demux.side_effect = demux_with_late_rtcp

    chunks = list(
        iter_rtsp_chunks(
            "cam-1",
            container,
            stream,
            clock_fn=lambda: 1_700_000_000.0,
        )
    )

    # All buffered pre-roll packets must receive camera RTCP timestamps.
    assert [c.timestamp_ms for c in chunks] == [
        1_800_000_000_000,
        1_800_000_000_500,
        1_800_000_001_000,
    ]


def test_iter_rtsp_chunks_bframe_pts_reorder_stays_monotonic():
    tb = Fraction(1, 1000)
    stream = MagicMock(time_base=tb)
    pkts = [
        _make_fake_packet(b"I", dts=-200, pts=0, tb=tb),
        _make_fake_packet(b"P", dts=-100, pts=400, tb=tb),
        _make_fake_packet(b"B1", dts=0, pts=200, tb=tb),
        _make_fake_packet(b"B2", dts=100, pts=100, tb=tb),
        _make_fake_packet(b"B3", dts=200, pts=300, tb=tb),
    ]
    container = MagicMock()
    container.start_time_realtime = 1_700_000_001_000_000
    container.demux.return_value = pkts

    chunks = list(iter_rtsp_chunks("cam-1", container, stream))
    timestamps = [c.timestamp_ms for c in chunks]
    assert timestamps == [
        1_700_000_000_800,
        1_700_000_000_900,
        1_700_000_001_000,
        1_700_000_001_100,
        1_700_000_001_200,
    ]


def test_iter_rtsp_chunks_falls_back_when_rtcp_unavailable():
    tb = Fraction(1, 1000)
    stream = MagicMock(time_base=tb)
    pkts = [
        _make_fake_packet(b"f1", dts=0, tb=tb),
        _make_fake_packet(b"f2", dts=500, tb=tb),
        _make_fake_packet(b"f3", dts=1000, tb=tb),
    ]
    container = MagicMock()
    container.start_time_realtime = None
    container.demux.return_value = pkts

    now_vals = iter([1000.0, 1000.1, 1000.6, 1001.1])
    chunks = list(
        iter_rtsp_chunks(
            "cam-1",
            container,
            stream,
            clock_fn=lambda: next(now_vals),
            preroll_max_packets=2,
        )
    )

    assert [c.timestamp_ms for c in chunks] == [
        1_000_100,
        1_000_600,
        1_001_100,
    ]


def test_iter_rtsp_chunks_splits_large_packet_preserving_ts():
    tb = Fraction(1, 1000)
    stream = MagicMock(time_base=tb)
    pkt = _make_fake_packet(b"A" * 25, dts=500, tb=tb)
    container = MagicMock()
    container.start_time_realtime = 1_700_000_000_000_000
    container.demux.return_value = [pkt]

    chunks = list(iter_rtsp_chunks("cam-1", container, stream, chunk_size=10))

    assert len(chunks) == 3
    assert [c.payload for c in chunks] == [b"A" * 10, b"A" * 10, b"A" * 5]
    assert [c.timestamp_ms for c in chunks] == [
        1_700_000_000_500,
        1_700_000_000_500,
        1_700_000_000_500,
    ]
    assert [c.sequence_number for c in chunks] == [1, 2, 3]


def test_stream_camera_video_url_encoding():
    from main import stream_camera_video

    camera = CameraConfig(
        host="192.168.0.90",
        username="user@domain",
        password="p@ssword/with#special",
        verify_tls=False,
        channel_id=1,
        topic="topic",
    )
    mock_client = MagicMock(spec=GrpcClient)
    captured_urls = []

    def mock_stream_rtsp(cam_id, url, client):
        captured_urls.append(url)
        raise asyncio.CancelledError()

    with patch("main.stream_rtsp", side_effect=mock_stream_rtsp):
        with pytest.raises(asyncio.CancelledError):
            asyncio.run(stream_camera_video(camera, mock_client))

    assert len(captured_urls) == 1
    assert "user%40domain" in captured_urls[0]
    assert "p%40ssword%2Fwith%23special" in captured_urls[0]

    # When explicit rtsp_url is provided, it is used directly
    camera.rtsp_url = "rtsp://custom-proxy:8554/feed"
    captured_urls.clear()
    with patch("main.stream_rtsp", side_effect=mock_stream_rtsp):
        with pytest.raises(asyncio.CancelledError):
            asyncio.run(stream_camera_video(camera, mock_client))

    assert captured_urls == ["rtsp://custom-proxy:8554/feed"]


def test_grpc_client_stream_video_stub_called():
    client = GrpcClient("localhost:50051")
    mock_stub = MagicMock()
    mock_response = MagicMock()
    mock_response.success = True
    mock_response.chunks_received = 2
    mock_stub.StreamVideo.return_value = mock_response
    client._stub = mock_stub

    chunks = [
        VideoChunk("cam1", 1000, b"chunk1", 1),
        VideoChunk("cam1", 1001, b"chunk2", 2),
    ]

    res = client.stream_video(chunks)
    assert res is not None
    assert res.success is True
    assert res.chunks_received == 2
    mock_stub.StreamVideo.assert_called_once()


def test_stream_camera_video_reconnects_after_interruption():
    camera = CameraConfig(
        host="localhost",
        username="u",
        password="p",
        verify_tls=False,
        channel_id=1,
        topic="topic",
    )
    mock_client = MagicMock(spec=GrpcClient)
    call_count = 0

    def mock_stream_rtsp(*args, **kwargs):
        nonlocal call_count
        call_count += 1
        if call_count >= 2:
            raise asyncio.CancelledError()
        return

    with patch("main.stream_rtsp", side_effect=mock_stream_rtsp):
        with patch("asyncio.sleep", return_value=None):
            with pytest.raises(asyncio.CancelledError):
                asyncio.run(stream_camera_video(camera, mock_client))

    assert call_count == 2


def test_video_streaming_does_not_starve_metadata_delivery():
    """Verify video streaming in dedicated executor
    does not starve metadata sends."""
    import threading
    import time
    from concurrent.futures import ThreadPoolExecutor

    camera = CameraConfig(
        host="localhost",
        username="u",
        password="p",
        verify_tls=False,
        channel_id=1,
        topic="topic",
    )
    mock_client = MagicMock(spec=GrpcClient)
    video_started = threading.Event()
    stop_video = threading.Event()

    def mock_stream_rtsp(*args, **kwargs):
        video_started.set()
        while not stop_video.is_set():
            time.sleep(0.01)
        raise asyncio.CancelledError()

    async def run_concurrent():
        loop = asyncio.get_running_loop()
        # Constrain default executor to 1 worker to simulate heavy load
        small_default_executor = ThreadPoolExecutor(max_workers=1)
        loop.set_default_executor(small_default_executor)
        try:
            video_task = asyncio.create_task(
                stream_camera_video(camera, mock_client)
            )
            while not video_started.is_set():
                await asyncio.sleep(0.01)

            metadata_sent = False

            def send_metadata():
                nonlocal metadata_sent
                metadata_sent = True

            # If video occupied default executor, this call would starve
            await asyncio.wait_for(
                asyncio.to_thread(send_metadata), timeout=1.0
            )
            assert metadata_sent is True

            stop_video.set()
            with pytest.raises(asyncio.CancelledError):
                await video_task
        finally:
            stop_video.set()
            small_default_executor.shutdown(wait=False)

    with patch("main.stream_rtsp", side_effect=mock_stream_rtsp):
        asyncio.run(run_concurrent())


def test_iter_rtsp_chunks_real_pyav_h264_annexb_roundtrip():
    av = pytest.importorskip("av")

    buf = io.BytesIO()
    out = av.open(buf, mode="w", format="mp4")
    enc_stream = out.add_stream("libx264", rate=10)
    enc_stream.width = 64
    enc_stream.height = 64
    for _ in range(6):
        frame = av.VideoFrame(64, 64, "yuv420p")
        for pkt in enc_stream.encode(frame):
            out.mux(pkt)
    for pkt in enc_stream.encode(None):
        out.mux(pkt)
    out.close()

    buf.seek(0)
    inp = av.open(buf)
    try:
        vs = inp.streams.video[0]
        bsf = av.BitStreamFilterContext(
            "h264_mp4toannexb,dump_extra",
            in_stream=vs,
        )
        chunks = list(
            iter_rtsp_chunks(
                "cam-1",
                inp,
                vs,
                bsf=bsf,
                preroll_max_packets=2,
            )
        )
    finally:
        inp.close()

    assert len(chunks) == 6
    assert chunks[0].payload.startswith(b"\x00\x00\x00\x01")
    timestamps = [c.timestamp_ms for c in chunks]
    assert timestamps == sorted(timestamps)
    assert timestamps[-1] - timestamps[0] >= 400


def test_stream_rtsp_redacts_credentials_from_error_logs(caplog):
    fixture_user, fixture_password = "student", "s3cret"
    rtsp_url = f"rtsp://{fixture_user}:{fixture_password}@127.0.0.1:1/axis-media/media.amp"
    err = OSError(f"[Errno 61] Connection refused: '{rtsp_url}'")
    mock_av = MagicMock()
    mock_av.open.side_effect = err
    mock_client = MagicMock(spec=GrpcClient)

    with caplog.at_level("ERROR"):
        with patch("video_streamer._load_pyav", return_value=mock_av):
            stream_rtsp("cam-1", rtsp_url, mock_client)

    assert "s3cret" not in caplog.text
    assert "student:" not in caplog.text
    assert "rtsp://***@127.0.0.1:1/axis-media/media.amp" in caplog.text


def test_redact_url_credentials_handles_encoded_and_extra_urls():
    encoded_user, encoded_password = "user%2Fname", "p%40ss%23word"
    other_user, other_password = "admin", "topsecret"
    msg = (
        f"failed rtsp://{encoded_user}:{encoded_password}@10.0.0.5:554/stream "
        f"and rtsps://{other_user}:{other_password}@cam.local/live"
    )
    redacted = redact_url_credentials(msg)
    assert "user%2Fname" not in redacted
    assert "p%40ss%23word" not in redacted
    assert "topsecret" not in redacted
    assert "rtsp://***@10.0.0.5:554/stream" in redacted
    assert "rtsps://***@cam.local/live" in redacted


def test_stream_rtsp_keeps_password_out_of_logs_when_demux_fails(caplog):
    fixture_user, fixture_password = "student", "s3cret-fixture"
    rtsp_url = (
        f"rtsp://{fixture_user}:{fixture_password}@127.0.0.1:554"
        "/axis-media/media.amp?videocodec=h264"
    )
    mock_stream = MagicMock()
    mock_stream.codec_context.name = "hevc"
    mock_container = MagicMock()
    mock_container.streams.video = [mock_stream]
    # PyAV's error when the camera drops the stream names the URL.
    mock_container.demux.side_effect = OSError(
        9, "Bad file descriptor", rtsp_url
    )
    mock_av = MagicMock()
    mock_av.open.return_value = mock_container

    def consume_like_grpc(chunks):
        # gRPC reads the chunks in its own thread and logs what they
        # raise with the traceback before it cancels the call.
        try:
            list(chunks)
        except Exception:
            logging.getLogger("grpc._channel").exception(
                "Exception iterating requests!"
            )

    mock_client = MagicMock(spec=GrpcClient)
    mock_client.stream_video.side_effect = consume_like_grpc

    with caplog.at_level(logging.DEBUG):
        with patch("video_streamer._load_pyav", return_value=mock_av):
            stream_rtsp("cam-1", rtsp_url, mock_client)

    assert fixture_password not in caplog.text
    for record in caplog.records:
        assert fixture_password not in record.getMessage()
    assert "rtsp://***@127.0.0.1:554/axis-media/media.amp" in caplog.text
    mock_container.close.assert_called_once()


def test_redact_credentials_filter_masks_message_and_traceback():
    fixture_password = "s3cret-fixture"
    rtsp_url = f"rtsp://student:{fixture_password}@127.0.0.1:554/axis-media"
    output = io.StringIO()
    handler = logging.StreamHandler(output)
    handler.addFilter(RedactCredentialsFilter())
    third_party = logging.getLogger("test_redact_credentials_filter")
    third_party.addHandler(handler)
    third_party.propagate = False

    try:
        try:
            raise OSError(9, "Bad file descriptor", rtsp_url)
        except OSError:
            third_party.exception("Opening %s failed", rtsp_url)
    finally:
        third_party.removeHandler(handler)

    logged = output.getvalue()
    assert fixture_password not in logged
    assert "Opening rtsp://***@127.0.0.1:554/axis-media failed" in logged
    assert "Bad file descriptor: 'rtsp://***@127.0.0.1:554" in logged


def test_redact_url_credentials_ignores_scheme_case():
    fixture_password = "s3cret-fixture"
    msg = f"failed RTSP://student:{fixture_password}@cam.local/live"

    redacted = redact_url_credentials(msg)

    assert fixture_password not in redacted
    assert "RTSP://***@cam.local/live" in redacted


def test_main_logging_redacts_rtsp_credentials(tmp_path):
    fixture_password = "s3cret-fixture"
    # A fresh process sets up logging the way the service does when it
    # starts, so the test fails if main's handler loses the filter.
    code = (
        "import logging, main\n"
        "logging.getLogger('grpc._channel').error(\n"
        f"    'Opening rtsp://student:{fixture_password}@cam.local/live'\n"
        ")\n"
    )
    env = {**os.environ, "PYTHONPATH": str(Path(__file__).parents[1])}

    result = subprocess.run(
        [sys.executable, "-c", code],
        cwd=tmp_path,
        env=env,
        capture_output=True,
        text=True,
        timeout=60,
        check=True,
    )

    assert fixture_password not in result.stdout + result.stderr
    assert "Opening rtsp://***@cam.local/live" in result.stdout
