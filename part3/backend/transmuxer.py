"""Video transmuxer for converting H.264 Annex B to fMP4.

Uses ffmpeg to transmux raw H.264 streams into fragmented MP4
segments for browser Media Source Extensions (MSE) playback.

Each StreamTransmuxer instance manages its own ffmpeg subprocess,
so concurrent camera streams do not corrupt each other.
"""

import asyncio
import logging
import shutil
from typing import AsyncGenerator, Optional

logger = logging.getLogger(__name__)

_ffmpeg_path: Optional[str] = shutil.which("ffmpeg")

# ffmpeg's output is read in pieces of at most this many bytes.
READ_SIZE = 64 * 1024
# How many pieces may wait for the browser: 2 MiB, a few seconds of
# video. A browser that reads slower than the camera sends fills the
# queue; then Part 3 stops reading from ffmpeg, ffmpeg from Part 3 and
# Part 3 from Part 1, whose videohub drops chunks for this viewer. So a
# slow browser costs Part 3 a bounded amount of memory, not all of it.
OUTPUT_QUEUE_SIZE = 32


def ffmpeg_available() -> bool:
    """Check if ffmpeg is available on the system."""
    return _ffmpeg_path is not None


class StreamTransmuxer:
    """Per-stream ffmpeg transmuxer that converts H.264 Annex B to fMP4.

    Each instance owns a dedicated ffmpeg subprocess.  A reader task
    continuously drains stdout into an asyncio.Queue so that the
    caller can feed data and read output concurrently.
    """

    def __init__(self) -> None:
        self._process: Optional[asyncio.subprocess.Process] = None
        self._output_queue: asyncio.Queue[Optional[bytes]] = asyncio.Queue(
            maxsize=OUTPUT_QUEUE_SIZE
        )
        self._reader_task: Optional[asyncio.Task] = None
        self._stderr_task: Optional[asyncio.Task] = None

    @property
    def available(self) -> bool:
        return ffmpeg_available()

    def _command(self) -> list[str]:
        # ffmpeg command:
        # -f h264         : input is raw H.264 Annex B
        # -i pipe:0       : read from stdin
        # -c copy         : copy codec (no re-encoding)
        # -f mp4          : output fragmented MP4
        # -movflags …     : frag_keyframe → fragment at each keyframe
        #                   empty_moov → write moov with no samples
        #                   default_base_moof → MSE compatibility
        # pipe:1          : write to stdout
        return [
            _ffmpeg_path,
            "-hide_banner",
            "-loglevel",
            "error",
            "-f",
            "h264",
            "-i",
            "pipe:0",
            "-c",
            "copy",
            "-f",
            "mp4",
            "-movflags",
            "frag_keyframe+empty_moov+default_base_moof",
            "pipe:1",
        ]

    async def start(self) -> None:
        """Start the ffmpeg transmuxer subprocess."""
        if not self.available:
            raise RuntimeError("ffmpeg is not installed")

        cmd = self._command()
        logger.info("Starting ffmpeg transmuxer: %s", " ".join(cmd))
        self._process = await asyncio.create_subprocess_exec(
            *cmd,
            stdin=asyncio.subprocess.PIPE,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
        )

        self._reader_task = asyncio.create_task(self._read_stdout())
        self._stderr_task = asyncio.create_task(self._log_stderr())

    # -----------------------
    # Background tasks
    # -----------------------

    async def _read_stdout(self) -> None:
        """Move ffmpeg's output to the queue; wait while it is full."""
        stdout = self._process.stdout
        try:
            while chunk := await stdout.read(READ_SIZE):
                await self._output_queue.put(chunk)
        except Exception:
            logger.exception("Error reading ffmpeg stdout")
        # ffmpeg ended: signal EOF so consumers stop iterating. Not
        # reached when close() cancels this task, as nobody reads then
        # and the queue may be full.
        await self._output_queue.put(None)

    async def _log_stderr(self) -> None:
        """Log ffmpeg stderr output."""
        if self._process and self._process.stderr:
            async for line in self._process.stderr:
                logger.warning(
                    "ffmpeg: %s", line.decode(errors="replace").strip()
                )

    # -----------------------
    # Public API
    # -----------------------

    async def feed(self, h264_data: bytes) -> None:
        """Write raw H.264 Annex B data to ffmpeg stdin.

        Waits while ffmpeg does not read, which is how a full output
        queue slows down the caller.
        """
        if self._process is None or self._process.stdin is None:
            return
        try:
            self._process.stdin.write(h264_data)
            await self._process.stdin.drain()
        except (BrokenPipeError, ConnectionResetError) as exc:
            logger.warning("ffmpeg stdin pipe broken: %s", exc)

    async def segments(self) -> AsyncGenerator[bytes, None]:
        """Yield fMP4 segments as they become available from ffmpeg."""
        while True:
            segment = await self._output_queue.get()
            if segment is None:
                break
            yield segment

    async def close(self) -> None:
        """Stop the ffmpeg process and the background tasks.

        The stream is live and nobody reads the rest of it, so ffmpeg
        is killed rather than asked to finish: an ffmpeg that waits to
        write to a full pipe would not notice that its input closed.
        """
        process, self._process = self._process, None
        if process and process.returncode is None:
            try:
                process.kill()
            except ProcessLookupError:
                pass  # It ended by itself just now.

        tasks = [t for t in (self._reader_task, self._stderr_task) if t]
        self._reader_task = self._stderr_task = None
        for task in tasks:
            task.cancel()
        if tasks:
            await asyncio.wait(tasks)

        if process:
            if process.stdin:
                process.stdin.close()
            # Reads what is left of ffmpeg's output and then waits for
            # ffmpeg. Only waiting is not enough: asyncio's wait()
            # returns when the pipes have closed, and a pipe that was
            # not read, because the queue was full, never notices that
            # ffmpeg is gone.
            await process.communicate()
