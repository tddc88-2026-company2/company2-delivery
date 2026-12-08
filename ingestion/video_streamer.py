"""Video streaming module for edge ingestion.

Captures RTSP video from Axis cameras (or demo files) and streams
encoded video chunks to Part 1 via gRPC.
"""

from collections.abc import Callable, Generator, Iterable
import logging
import re
import time
from typing import Any, BinaryIO, Optional
from urllib.parse import urlsplit, urlunsplit

from domain import VideoChunk
from grpc_client import GrpcClient

logger = logging.getLogger(__name__)

DEFAULT_CHUNK_SIZE = 64 * 1024  # 64 KB
RTSP_OPEN_TIMEOUT_SEC = 10.0
RTSP_READ_TIMEOUT_SEC = 10.0
RTCP_PREROLL_MAX_PACKETS = 150
RTCP_PREROLL_MAX_SECONDS = 3.0
_RTSP_CRED_RE = re.compile(r"(rtsps?://)[^\s'\"/@]+@", re.IGNORECASE)


def redact_url_credentials(text: str, raw_url: str = "") -> str:
    """Mask embedded credentials in RTSP URLs for safe logging."""
    if raw_url:
        parsed = urlsplit(raw_url)
        if "@" in parsed.netloc:
            host_port = parsed.netloc.rsplit("@", 1)[1]
            redacted = urlunsplit(
                (
                    parsed.scheme,
                    f"***@{host_port}",
                    parsed.path,
                    parsed.query,
                    parsed.fragment,
                )
            )
            text = text.replace(raw_url, redacted)
    return _RTSP_CRED_RE.sub(r"\1***@", text)


class RedactCredentialsFilter(logging.Filter):
    """Mask RTSP credentials in every record a log handler writes.

    A backstop for messages and tracebacks from code that does not
    redact them itself, such as gRPC's and PyAV's own logging.
    """

    def filter(self, record: logging.LogRecord) -> bool:
        try:
            message = record.getMessage()
        except Exception:
            return True  # let the handler report the broken format
        record.msg = redact_url_credentials(message)
        record.args = None
        if record.exc_info and not record.exc_text:
            record.exc_text = logging.Formatter().formatException(
                record.exc_info
            )
        if record.exc_text:
            record.exc_text = redact_url_credentials(record.exc_text)
        if record.stack_info:
            record.stack_info = redact_url_credentials(record.stack_info)
        return True


def _load_pyav() -> Any:
    """Import PyAV lazily so non-RTSP tooling does not hard-fail."""
    import av  # type: ignore[import-not-found]

    return av


def _packet_rel_us(packet: Any, stream: Any) -> Optional[int]:
    """Return packet decode/presentation offset in microseconds.

    Prefer DTS over PTS because B-frame PTS can reorder backwards while
    downstream deduplication requires monotonic chunk timestamps.
    """
    dts = getattr(packet, "dts", None)
    pts = getattr(packet, "pts", None)
    ticks = dts if dts is not None else pts
    if ticks is None:
        return None
    tb = getattr(packet, "time_base", None) or getattr(
        stream, "time_base", None
    )
    if tb is None:
        return None
    return int(ticks * tb * 1_000_000)


def _packet_to_payloads(packet: Any, bsf: Any) -> list[bytes]:
    """Convert a demuxed packet to Annex-B payloads via optional BSF."""
    filtered = bsf.filter(packet) if bsf is not None else [packet]
    return [data for pkt in filtered if (data := bytes(pkt))]


def _compute_fallback_anchor_us(
    pending: list[tuple[bytes, Optional[int], float]],
    now_sec: float,
) -> int:
    """Anchor clock to local wall time minus first relative PTS."""
    for _, rel_us, seen_sec in pending:
        if rel_us is not None:
            return int(seen_sec * 1_000_000) - rel_us
    return int(now_sec * 1_000_000)


def chunk_stream(
    camera_id: str,
    stream: BinaryIO,
    chunk_size: int = DEFAULT_CHUNK_SIZE,
    codec: str = "h264",
) -> Generator[VideoChunk, None, None]:
    """Read raw bytes and yield VideoChunk objects.

    Chunks carry monotonically increasing sequence numbers and
    millisecond timestamps.
    """
    seq = 0
    while True:
        data = stream.read(chunk_size)
        if not data:
            break
        seq += 1
        yield VideoChunk(
            camera_id=camera_id,
            timestamp_ms=int(time.time() * 1000),
            payload=data,
            sequence_number=seq,
            codec=codec,
        )


def iter_rtsp_chunks(
    camera_id: str,
    container: Any,
    video_stream: Any,
    chunk_size: int = DEFAULT_CHUNK_SIZE,
    codec: str = "h264",
    bsf: Any = None,
    clock_fn: Callable[[], float] = time.time,
    preroll_max_packets: int = RTCP_PREROLL_MAX_PACKETS,
    preroll_max_seconds: float = RTCP_PREROLL_MAX_SECONDS,
) -> Generator[VideoChunk, None, None]:
    """Demux RTSP packets into VideoChunks stamped by camera RTCP time.

    Buffers early packets briefly until FFmpeg populates
    ``container.start_time_realtime`` from the camera RTCP Sender
    Report, then computes ``start_time_realtime + dts_or_pts_us``.
    Falls back to local wall-clock anchoring if RTCP SR does not
    arrive within the pre-roll window.
    """
    start_wall = clock_fn()
    seq = 0
    last_ts_ms = 0
    anchor_us: Optional[int] = None
    pending: list[tuple[bytes, Optional[int], float]] = []

    def emit_item(
        payload: bytes, rel_us: Optional[int], seen_sec: float
    ) -> Generator[VideoChunk, None, None]:
        nonlocal seq, last_ts_ms
        if anchor_us is not None and rel_us is not None:
            ts_ms = (anchor_us + rel_us) // 1000
        else:
            ts_ms = int(seen_sec * 1000)
        if ts_ms < last_ts_ms:
            ts_ms = last_ts_ms
        last_ts_ms = ts_ms

        for offset in range(0, len(payload), chunk_size):
            seq += 1
            yield VideoChunk(
                camera_id=camera_id,
                timestamp_ms=ts_ms,
                payload=payload[offset : offset + chunk_size],
                sequence_number=seq,
                codec=codec,
            )

    def resolve_and_flush(now_sec: float) -> Generator[VideoChunk, None, None]:
        nonlocal anchor_us
        rt_us = getattr(container, "start_time_realtime", None)
        if rt_us is not None and rt_us > 0:
            anchor_us = int(rt_us)
            logger.info(
                "Anchored RTSP stream %s to camera RTCP time", camera_id
            )
        else:
            anchor_us = _compute_fallback_anchor_us(pending, now_sec)
            logger.warning(
                "RTCP Sender Report unavailable for %s after pre-roll; "
                "using local wall-clock fallback",
                camera_id,
            )
        for p_bytes, p_rel_us, p_seen in pending:
            yield from emit_item(p_bytes, p_rel_us, p_seen)
        pending.clear()

    def handle_packet(packet: Any) -> Generator[VideoChunk, None, None]:
        nonlocal anchor_us
        rel_us = _packet_rel_us(packet, video_stream)
        payloads = _packet_to_payloads(packet, bsf)
        if not payloads:
            return
        now_sec = clock_fn()

        if anchor_us is None:
            rt_us = getattr(container, "start_time_realtime", None)
            if rt_us is not None and rt_us > 0:
                for payload in payloads:
                    pending.append((payload, rel_us, now_sec))
                yield from resolve_and_flush(now_sec)
                return

            for payload in payloads:
                pending.append((payload, rel_us, now_sec))
            if (
                len(pending) >= preroll_max_packets
                or (now_sec - start_wall) >= preroll_max_seconds
            ):
                yield from resolve_and_flush(now_sec)
            return

        for payload in payloads:
            yield from emit_item(payload, rel_us, now_sec)

    for packet in container.demux(video_stream):
        yield from handle_packet(packet)

    if bsf is not None:
        for tail_pkt in bsf.filter(None):
            tail_data = bytes(tail_pkt)
            if not tail_data:
                continue
            rel_us = _packet_rel_us(tail_pkt, video_stream)
            now_sec = clock_fn()
            if anchor_us is None:
                pending.append((tail_data, rel_us, now_sec))
            else:
                yield from emit_item(tail_data, rel_us, now_sec)

    if pending:
        yield from resolve_and_flush(clock_fn())


def stream_video_file(
    camera_id: str,
    file_path: str,
    grpc_client: GrpcClient,
    chunk_size: int = DEFAULT_CHUNK_SIZE,
) -> Optional[int]:
    """Stream a local video file to Part 1 for demo/test replay.

    Returns total number of chunks sent, or None on error.
    """
    logger.info("Streaming video file %s for camera %s", file_path, camera_id)
    try:
        with open(file_path, "rb") as f:
            chunks = chunk_stream(camera_id, f, chunk_size=chunk_size)
            response = grpc_client.stream_video(chunks)
            if response and response.success:
                logger.info(
                    "Completed streaming %d chunks for %s",
                    response.chunks_received,
                    camera_id,
                )
                return response.chunks_received
            return None
    except Exception as exc:
        logger.error(
            "Error streaming video file %s: %s",
            file_path,
            exc,
            exc_info=True,
        )
        return None


def _end_on_source_error(
    chunks: Iterable[VideoChunk], errors: list[Exception]
) -> Generator[VideoChunk, None, None]:
    """Yield the chunks, but end quietly where reading them fails.

    GrpcClient reads the chunks in gRPC's own thread, which logs any
    exception with its traceback. A PyAV error names the RTSP URL with
    the camera's password, so the error is kept in `errors` for
    stream_rtsp to log redacted instead.
    """
    try:
        yield from chunks
    except Exception as exc:
        errors.append(exc)


def stream_rtsp(
    camera_id: str,
    rtsp_url: str,
    grpc_client: GrpcClient,
    chunk_size: int = DEFAULT_CHUNK_SIZE,
) -> None:
    """Capture RTSP stream via PyAV demux and stream to Part 1."""
    try:
        av_mod = _load_pyav()
    except ImportError:
        logger.warning("PyAV (av) is not installed, RTSP streaming skipped")
        return

    logger.info("Starting RTSP capture for camera %s", camera_id)
    container = None
    try:
        container = av_mod.open(
            rtsp_url,
            options={"rtsp_transport": "tcp"},
            timeout=(RTSP_OPEN_TIMEOUT_SEC, RTSP_READ_TIMEOUT_SEC),
        )
        video_streams = getattr(container.streams, "video", ())
        if not video_streams:
            logger.error(
                "No video stream in RTSP source for camera %s", camera_id
            )
            return

        video_stream = video_streams[0]
        codec_ctx = getattr(video_stream, "codec_context", None)
        codec_name = getattr(codec_ctx, "name", None) or "h264"
        bsf = None
        if codec_name == "h264":
            bsf = av_mod.BitStreamFilterContext(
                "h264_mp4toannexb,dump_extra",
                in_stream=video_stream,
            )

        chunks = iter_rtsp_chunks(
            camera_id,
            container,
            video_stream,
            chunk_size=chunk_size,
            codec=codec_name,
            bsf=bsf,
        )
        source_errors: list[Exception] = []
        grpc_client.stream_video(_end_on_source_error(chunks, source_errors))
        if source_errors:
            raise source_errors[0]
    except Exception as exc:
        logger.error(
            "Error streaming RTSP for camera %s: %s",
            camera_id,
            redact_url_credentials(str(exc), rtsp_url),
        )
    finally:
        if container is not None:
            try:
                container.close()
            except Exception:
                pass
