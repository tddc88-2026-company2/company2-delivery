"""Tests for Part 3 live video streaming."""

import asyncio
import subprocess
import sys
import time
from types import SimpleNamespace
from unittest.mock import AsyncMock, MagicMock, patch

import pytest
from fastapi import WebSocketDisconnect
from fastapi.testclient import TestClient

import main
import transmuxer
from transmuxer import OUTPUT_QUEUE_SIZE, StreamTransmuxer
from video_client import VideoClient

client = TestClient(main.app)


class TestVideoClient:
    """Tests for the VideoClient gRPC client."""

    @pytest.fixture
    def mock_stub(self):
        """Create a mock gRPC stub."""
        return MagicMock()

    @pytest.fixture
    def video_client(self, mock_stub):
        """Create a VideoClient with mocked gRPC."""
        client = VideoClient("localhost", 50051)
        client._stub = mock_stub
        client._channel = MagicMock()
        return client

    @pytest.mark.anyio(backends=["asyncio"])
    async def test_connect_creates_channel_and_stub(self):
        """connect() creates gRPC channel and VideoService stub."""
        with patch("video_client.grpc.aio.insecure_channel") as mock_channel:
            mock_channel_instance = AsyncMock()
            mock_channel.return_value = mock_channel_instance

            with patch(
                "video_client.pb2_grpc.VideoServiceStub"
            ) as mock_stub_class:
                mock_stub = MagicMock()
                mock_stub_class.return_value = mock_stub

                client = VideoClient("localhost", 50051)
                await client.connect()

                mock_channel.assert_called_once_with("localhost:50051")
                mock_stub_class.assert_called_once_with(mock_channel_instance)
                assert client._stub == mock_stub

    @pytest.mark.anyio(backends=["asyncio"])
    async def test_subscribe_video_stream_yields_chunks(self, video_client):
        """subscribe_video_stream yields VideoChunk objects."""
        # Create mock chunks
        mock_chunk1 = MagicMock()
        mock_chunk1.payload = b"chunk1"
        mock_chunk1.camera_id = "camera1"
        mock_chunk1.sequence_number = 1

        mock_chunk2 = MagicMock()
        mock_chunk2.payload = b"chunk2"
        mock_chunk2.camera_id = "camera1"
        mock_chunk2.sequence_number = 2

        # Mock as async generator
        async def mock_subscribe(camera_id):
            yield mock_chunk1
            yield mock_chunk2

        video_client._stub.SubscribeVideoStream = mock_subscribe

        chunks = []
        async for chunk in video_client.subscribe_video_stream("camera1"):
            chunks.append(chunk)

        assert len(chunks) == 2
        assert chunks[0] == mock_chunk1
        assert chunks[1] == mock_chunk2

    @pytest.mark.anyio(backends=["asyncio"])
    async def test_subscribe_video_stream_without_stub_returns_early(
        self, video_client
    ):
        """Returns early if stub not initialized."""
        client = VideoClient("localhost", 50051)
        client._stub = None

        chunks = []
        async for chunk in client.subscribe_video_stream("camera1"):
            chunks.append(chunk)

        assert len(chunks) == 0

    @pytest.mark.anyio(backends=["asyncio"])
    async def test_close_closes_channel(self, video_client):
        """close() closes the gRPC channel."""
        video_client._channel.close = AsyncMock()
        await video_client.close()
        video_client._channel.close.assert_awaited_once()


class FakePipe:
    """ffmpeg's stdout: the given pieces and then the end, or, without
    pieces, a piece every time it is read."""

    def __init__(self, pieces=None):
        self.pieces = pieces
        self.reads = 0

    async def read(self, _size):
        await asyncio.sleep(0)
        self.reads += 1
        if self.pieces is None:
            return b"piece"
        return self.pieces.pop(0) if self.pieces else b""


class FakeProcess:
    """An ffmpeg process that the test controls."""

    def __init__(self, pieces=None):
        self.returncode = None
        self.killed = False
        self.written = []
        self.stdout = FakePipe(pieces)
        self.stdin = SimpleNamespace(
            write=self.written.append, drain=AsyncMock(), close=lambda: None
        )
        self.stderr = None

    def kill(self):
        self.killed = True
        self.returncode = -9

    async def communicate(self):
        return b"", b""


# A process that writes what it reads, as ffmpeg does with "-c copy".
COPY = """
import sys
while data := sys.stdin.buffer.read1(65536):
    sys.stdout.buffer.write(data)
    sys.stdout.buffer.flush()
"""


async def settle():
    """Let the transmuxer's background tasks run until they wait."""
    for _ in range(OUTPUT_QUEUE_SIZE * 4):
        await asyncio.sleep(0)


class TestStreamTransmuxer:
    """Tests for the StreamTransmuxer class, with ffmpeg replaced."""

    @pytest.fixture
    def anyio_backend(self):
        return "asyncio"

    @pytest.fixture
    def start(self, monkeypatch):
        """Starts a transmuxer on a FakeProcess; returns both."""

        async def start(pieces=None):
            process = FakeProcess(pieces)
            monkeypatch.setattr(transmuxer, "_ffmpeg_path", "/bin/ffmpeg")
            monkeypatch.setattr(
                transmuxer.asyncio,
                "create_subprocess_exec",
                AsyncMock(return_value=process),
            )
            stream = StreamTransmuxer()
            await stream.start()
            return stream, process

        return start

    @pytest.mark.anyio
    async def test_segments_are_ffmpegs_output_until_it_ends(self, start):
        """segments() yields what ffmpeg writes, in order, then ends."""
        stream, _ = await start([b"init", b"fragment"])

        assert [s async for s in stream.segments()] == [b"init", b"fragment"]
        await stream.close()

    @pytest.mark.anyio
    async def test_feed_writes_to_ffmpeg(self, start):
        """feed() passes the H.264 on to ffmpeg's stdin."""
        stream, process = await start()

        await stream.feed(b"h264")

        assert process.written == [b"h264"]
        process.stdin.drain.assert_awaited_once()
        await stream.close()

    @pytest.mark.anyio
    async def test_slow_reader_stops_the_reading_from_ffmpeg(self, start):
        """Output nobody reads is not collected without limit.

        With the queue full, ffmpeg's output stays in ffmpeg, which
        slows the stream down to its source.
        """
        stream, process = await start()

        await settle()
        # The queue is full and one more piece waits for room.
        assert process.stdout.reads == OUTPUT_QUEUE_SIZE + 1

        segments = stream.segments()
        assert await anext(segments) == b"piece"
        await settle()
        assert process.stdout.reads == OUTPUT_QUEUE_SIZE + 2
        await stream.close()

    @pytest.mark.anyio
    async def test_close_ends_ffmpeg_also_with_a_full_queue(self, start):
        """close() does not wait for room in a queue nobody reads."""
        stream, process = await start()
        await settle()

        await asyncio.wait_for(stream.close(), timeout=2)

        assert process.killed
        reads = process.stdout.reads
        await settle()
        assert process.stdout.reads == reads

    @pytest.mark.anyio
    async def test_close_leaves_an_ended_ffmpeg_alone(self, start):
        """An ffmpeg that already ended is not killed."""
        stream, process = await start([])
        process.returncode = 0

        await stream.close()

        assert not process.killed

    @pytest.mark.anyio
    async def test_start_fails_without_ffmpeg(self, monkeypatch):
        """Without ffmpeg there is nothing to start."""
        monkeypatch.setattr(transmuxer, "_ffmpeg_path", None)
        stream = StreamTransmuxer()

        assert stream.available is False
        with pytest.raises(RuntimeError):
            await stream.start()

    @pytest.fixture
    def copying(self, monkeypatch):
        """A real process that copies its input, for ffmpeg."""
        monkeypatch.setattr(transmuxer, "_ffmpeg_path", sys.executable)
        monkeypatch.setattr(
            StreamTransmuxer,
            "_command",
            lambda self: [sys.executable, "-c", COPY],
        )

    @pytest.mark.anyio
    async def test_what_is_fed_comes_out_of_the_process(self, copying):
        """The pipes to and from a real process work."""
        stream = StreamTransmuxer()
        await stream.start()

        await stream.feed(b"h264")

        segments = stream.segments()
        assert await asyncio.wait_for(anext(segments), 10) == b"h264"
        await asyncio.wait_for(stream.close(), 10)

    @pytest.mark.anyio
    async def test_close_ends_a_process_nobody_reads_from(self, copying):
        """A browser that stopped reading holds up neither memory nor
        the end of the stream.

        The process then waits to write and its output pipe is not
        read, which must not keep close() waiting for the pipe.
        """
        stream = StreamTransmuxer()
        await stream.start()
        process = stream._process
        fed = 0

        async def feed_until_it_waits():
            nonlocal fed
            while True:
                await stream.feed(bytes(65536))
                fed += 65536

        with pytest.raises(asyncio.TimeoutError):
            await asyncio.wait_for(feed_until_it_waits(), 1)
        # The queue holds 2 MiB and the pipes a little more.
        assert fed < 16 * 1024 * 1024

        await asyncio.wait_for(stream.close(), 10)

        assert process.returncode is not None

    @pytest.mark.anyio
    @pytest.mark.skipif(
        not transmuxer.ffmpeg_available(), reason="needs ffmpeg"
    )
    async def test_ffmpeg_makes_fragmented_mp4_from_h264(self):
        """The real ffmpeg turns Annex B H.264 into fMP4 for MSE."""
        encoded = subprocess.run(
            [
                transmuxer._ffmpeg_path,
                "-loglevel",
                "error",
                "-f",
                "lavfi",
                "-i",
                "testsrc=size=320x240:rate=25",
                "-t",
                "4",
                "-c:v",
                "libx264",
                "-g",
                "25",
                "-bsf:v",
                "dump_extra",
                "-f",
                "h264",
                "pipe:1",
            ],
            capture_output=True,
        )
        if encoded.returncode != 0 or not encoded.stdout:
            pytest.skip("this ffmpeg cannot encode H.264 test video")
        stream = StreamTransmuxer()
        await stream.start()

        async def read_until_fragment():
            output = b""
            async for segment in stream.segments():
                output += segment
                if b"moof" in output:
                    return output
            return output

        try:
            await stream.feed(encoded.stdout)
            output = await asyncio.wait_for(read_until_fragment(), 20)
        finally:
            await stream.close()

        # An init segment (ftyp and an empty moov), then fragments.
        assert output[4:8] == b"ftyp"
        assert output.index(b"moov") < output.index(b"moof")


CAMERA_UUID = "00000000-0000-0000-0000-0000000000c1"


class FakeTransmuxer:
    """Stands in for ffmpeg: what is fed comes out unchanged."""

    available = True

    def __init__(self):
        self.closed = False
        self._queue = asyncio.Queue()

    async def start(self):
        pass

    async def feed(self, data):
        await self._queue.put(data)

    async def segments(self):
        while True:
            yield await self._queue.get()

    async def close(self):
        self.closed = True


class FakeVideoClient:
    """Part 1's video of one camera.

    Yields the given payloads and then, like a camera that sends
    nothing, waits until the subscription is cancelled; with ends=True
    the stream ends instead, as when Part 1 stops.
    """

    def __init__(self, *payloads, ends=False):
        self.payloads = payloads
        self.ends = ends
        self.requested = []
        self.open = 0

    async def subscribe_video_stream(self, camera_id):
        self.requested.append(camera_id)
        self.open += 1
        try:
            for payload in self.payloads:
                yield SimpleNamespace(payload=payload)
            if not self.ends:
                await asyncio.Event().wait()
        finally:
            self.open -= 1


def wait_until(condition, seconds=3.0):
    """True once condition() holds; False if it does not in time."""
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        if condition():
            return True
        time.sleep(0.01)
    return condition()


class TestVideoWebSocketEndpoint:
    """Tests for the /ws/video/{camera_id} WebSocket endpoint."""

    @pytest.fixture
    def transmuxers(self, monkeypatch):
        """Replaces ffmpeg; lists the transmuxers the endpoint made."""
        made = []

        def make():
            made.append(FakeTransmuxer())
            return made[-1]

        monkeypatch.setattr(main, "StreamTransmuxer", make)
        return made

    @pytest.fixture(autouse=True)
    def cameras(self, monkeypatch):
        monkeypatch.setattr(
            main,
            "configured_cameras",
            lambda: [
                {"id": "camera1", "camera_id": CAMERA_UUID},
                {"id": "no-uuid", "camera_id": None},
            ],
        )

    def use(self, monkeypatch, video_client):
        monkeypatch.setattr(main, "video_client", video_client)
        return video_client

    def test_streams_the_cameras_video(self, monkeypatch, transmuxers):
        """The browser gets the camera's video in order."""
        video = self.use(monkeypatch, FakeVideoClient(b"one", b"two"))

        with client.websocket_connect("/ws/video/camera1") as ws:
            assert ws.receive_bytes() == b"one"
            assert ws.receive_bytes() == b"two"

        # Part 1 has the video under the camera's UUID.
        assert video.requested == [CAMERA_UUID]

    def test_camera_without_uuid_uses_its_dashboard_id(
        self, monkeypatch, transmuxers
    ):
        video = self.use(monkeypatch, FakeVideoClient(b"one"))

        with client.websocket_connect("/ws/video/no-uuid") as ws:
            assert ws.receive_bytes() == b"one"

        assert video.requested == ["no-uuid"]

    def test_closed_tab_ends_a_silent_cameras_stream(
        self, monkeypatch, transmuxers
    ):
        """A browser that leaves frees the subscription and ffmpeg.

        The camera sends nothing, so there is nothing to send whose
        failure would show that the browser left.
        """
        video = self.use(monkeypatch, FakeVideoClient())

        with client.websocket_connect("/ws/video/camera1") as ws:
            assert wait_until(lambda: video.open == 1)
            ws.close()
            # Before the test client ends the connection handler.
            assert wait_until(
                lambda: video.open == 0 and transmuxers[0].closed
            )

    def test_stream_that_part1_ends_is_closed(self, monkeypatch, transmuxers):
        """When Part 1 ends the video, the browser is told."""
        video = self.use(monkeypatch, FakeVideoClient(ends=True))

        with client.websocket_connect("/ws/video/camera1") as ws:
            with pytest.raises(WebSocketDisconnect) as closed:
                ws.receive_bytes()

        assert closed.value.code == 1011
        assert video.open == 0
        assert transmuxers[0].closed

    def test_unknown_camera_is_refused(self, monkeypatch, transmuxers):
        """A camera that is not configured gets no subscription."""
        video = self.use(monkeypatch, FakeVideoClient(b"one"))

        with client.websocket_connect("/ws/video/camera9") as ws:
            with pytest.raises(WebSocketDisconnect) as closed:
                ws.receive_bytes()

        assert closed.value.code == 1008
        assert video.requested == []
        assert transmuxers == []

    def test_closes_when_video_client_not_ready(self, monkeypatch):
        """WebSocket closes with 1011 when video_client is None."""
        self.use(monkeypatch, None)

        with client.websocket_connect("/ws/video/camera1") as ws:
            with pytest.raises(WebSocketDisconnect) as closed:
                ws.receive_bytes()

        assert closed.value.code == 1011

    def test_closes_without_ffmpeg(self, monkeypatch):
        """Without ffmpeg there is no video a browser can play."""
        video = self.use(monkeypatch, FakeVideoClient(b"one"))
        monkeypatch.setattr(transmuxer, "_ffmpeg_path", None)

        with client.websocket_connect("/ws/video/camera1") as ws:
            with pytest.raises(WebSocketDisconnect) as closed:
                ws.receive_bytes()

        assert closed.value.code == 1011
        assert video.requested == []

    def test_page_on_another_host_is_refused(self, monkeypatch, transmuxers):
        """As /ws/anomalies: only the dashboard's own pages connect."""
        video = self.use(monkeypatch, FakeVideoClient(b"one"))

        with pytest.raises(WebSocketDisconnect) as closed:
            with client.websocket_connect(
                "/ws/video/camera1", headers={"origin": "https://evil.example"}
            ):
                pass

        assert closed.value.code == 1008
        assert video.requested == []
