"""Verify and capture Axis JPEGs, and serve the latest frame by UUID."""

import asyncio
import logging
import os
import ssl

import aiohttp
from aiohttp import web
from yarl import URL

logger = logging.getLogger(__name__)

MAX_JPEG_BYTES = 15_000_000
CAPTURE_SECONDS = 30
FRESH_SECONDS = 75
SNAPSHOT_PORT = 8090
SNAPSHOT_ROUTE = "/internal/cameras/{camera_id}/snapshot"


def camera_context():
    path = os.getenv("CAMERA_CA_CERT")
    if not path:
        return ssl.create_default_context()
    try:
        return ssl.create_default_context(cafile=path)
    except OSError as exc:
        raise ValueError(f"Cannot load CAMERA_CA_CERT {path}: {exc}") from exc


def camera_tls(camera):
    if camera.verify_tls and os.getenv("CAMERA_CA_CERT"):
        return camera_context()
    return camera.verify_tls


def snapshot_allowed(camera):
    if camera.verify_tls:
        return True
    logger.warning(
        "Snapshots disabled for %s: enable camera TLS verification "
        "and configure CAMERA_CA_CERT if it uses a private CA",
        camera.host,
    )
    return False


def valid_jpeg(data):
    """Check JPEG framing and headers without decoding camera pixels."""
    if (
        len(data) > MAX_JPEG_BYTES
        or not data.startswith(b"\xff\xd8")
        or not data.endswith(b"\xff\xd9")
    ):
        return False

    # ISO/IEC 10918-1 start-of-frame markers, excluding table markers.
    frame_markers = {
        0xC0,
        0xC1,
        0xC2,
        0xC3,
        0xC5,
        0xC6,
        0xC7,
        0xC9,
        0xCA,
        0xCB,
        0xCD,
        0xCE,
        0xCF,
    }
    end = len(data) - 2
    offset = 2
    has_frame = False
    while offset + 4 <= end and data[offset] == 0xFF:
        offset += 1
        while offset < end and data[offset] == 0xFF:
            offset += 1
        if offset + 3 > end:
            return False
        marker = data[offset]
        offset += 1
        length = int.from_bytes(data[offset : offset + 2], "big")
        if length < 2 or offset + length > end:
            return False
        if marker in frame_markers:
            if length < 11 or not any(data[offset + 5 : offset + 7]):
                return False
            has_frame = True
        if marker == 0xDA:  # Start of scan
            return has_frame and length >= 8 and offset + length < end
        offset += length
    return False


async def fetch_snapshot(camera, session, context):
    address = URL(f"https://{camera.host}")
    if (
        address.user is not None
        or address.raw_path != "/"
        or address.query_string
        or address.fragment
    ):
        raise ValueError("Invalid camera address")
    async with session.get(
        address.with_path("/axis-cgi/jpg/image.cgi"),
        headers={
            "Authorization": aiohttp.encode_basic_auth(
                camera.username, camera.password
            )
        },
        ssl=context,
        timeout=aiohttp.ClientTimeout(total=5, ceil_threshold=6),
        allow_redirects=False,
        auto_decompress=False,
    ) as response:
        if response.status != 200 or response.content_type != "image/jpeg":
            raise ValueError(
                f"Expected camera JPEG, received HTTP {response.status}"
            )
        if (
            response.content_length
            and response.content_length > MAX_JPEG_BYTES
        ):
            raise ValueError("Oversized camera JPEG")
        data = bytearray()
        async for chunk in response.content.iter_chunked(65536):
            data.extend(chunk)
            if len(data) > MAX_JPEG_BYTES:
                raise ValueError("Oversized camera JPEG")
        if not valid_jpeg(data):
            raise ValueError("Invalid camera JPEG")
        return bytes(data)


async def capture_snapshots(camera, session, context, publish):
    loop = asyncio.get_running_loop()
    failed = False
    while True:
        started = loop.time()
        try:
            image = await fetch_snapshot(camera, session, context)
        except (aiohttp.ClientError, OSError, ValueError) as exc:
            if not failed:
                logger.warning(
                    "Snapshot fetch failed for %s: %s", camera.camera_id, exc
                )
            failed = True
        else:
            failed = False
            await publish(image)
        await asyncio.sleep(max(0, started + CAPTURE_SECONDS - loop.time()))


class Snapshots:
    def __init__(self, app):
        self.frames = {}
        app.router.add_get(SNAPSHOT_ROUTE, self.read)
        app.on_cleanup.append(self.cleanup)

    def put(self, camera_id, image):
        self.clear(camera_id)
        loop = asyncio.get_running_loop()
        expires = loop.time() + FRESH_SECONDS
        timer = loop.call_at(expires, self.clear, camera_id)
        self.frames[camera_id] = (image, expires, timer)

    def clear(self, camera_id):
        frame = self.frames.pop(camera_id, None)
        if frame:
            frame[2].cancel()

    async def read(self, request):
        frame = self.frames.get(request.match_info["camera_id"])
        if frame is None or frame[1] <= asyncio.get_running_loop().time():
            raise web.HTTPNotFound(headers={"Cache-Control": "no-store"})
        return web.Response(
            body=frame[0],
            content_type="image/jpeg",
            headers={"Cache-Control": "no-store"},
        )

    async def cleanup(self, app):
        for camera_id in list(self.frames):
            self.clear(camera_id)
