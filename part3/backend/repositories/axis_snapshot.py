"""Fetch and cache JPEG snapshots from configured Axis cameras."""

import asyncio
import base64
import logging
import os
import ssl
import time
from urllib.error import HTTPError, URLError
from urllib.request import (
    HTTPRedirectHandler,
    HTTPSHandler,
    ProxyHandler,
    Request,
    build_opener,
)

from repositories.camera_config import configured_cameras

logger = logging.getLogger(__name__)

# Allow for camera fetch latency before the 30-second browser poll.
_CACHE_SECONDS = 20
_cache = {}
_locks = {}
# Camera UUIDs whose last snapshot availability check raised.
_failing = set()


class NoRedirectHandler(HTTPRedirectHandler):
    """Prevent snapshot requests from following HTTP redirects."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def _fetch_snapshot(host):
    username = os.environ["CAMERA_USERNAME"]
    password = os.environ["CAMERA_PASSWORD"]
    credentials = base64.b64encode(f"{username}:{password}".encode()).decode()

    request = Request(
        f"https://{host}/axis-cgi/jpg/image.cgi",
        headers={"Authorization": f"Basic {credentials}"},
    )

    context = ssl.create_default_context(
        cafile=os.getenv("CAMERA_CA_CERT") or None
    )

    opener = build_opener(
        HTTPSHandler(context=context),
        NoRedirectHandler(),
    )

    with opener.open(request, timeout=5) as response:
        if response.headers.get_content_type() != "image/jpeg":
            raise ValueError("Camera did not return a JPEG")

        data = response.read(15_000_001)
        if not data.startswith(b"\xff\xd8") or len(data) > 15_000_000:
            raise ValueError("Invalid or oversized camera JPEG")

        return data


def snapshot_upstream():
    return os.getenv("CAMERA_SNAPSHOT_UPSTREAM", "").rstrip("/")


def snapshot_configured(camera):
    if snapshot_upstream():
        return bool(camera.get("camera_id"))
    return (
        bool(camera["host"])
        and os.getenv("CAMERA_VERIFY_TLS", "true").lower() == "true"
    )


def _fetch_upstream(base, camera_uuid, *, head=False):
    opener = build_opener(ProxyHandler({}), NoRedirectHandler())
    try:
        request = Request(
            f"{base}/internal/cameras/{camera_uuid}/snapshot",
            method="HEAD" if head else "GET",
        )
        with opener.open(request, timeout=2 if head else 5) as response:
            if head:
                return response.headers.get_content_type() == "image/jpeg"
            image = response.read(15_000_001)
            if (
                response.headers.get_content_type() != "image/jpeg"
                or not image.startswith(b"\xff\xd8")
                or len(image) > 15_000_000
            ):
                raise ValueError("Invalid snapshot upstream response")
            return image
    except HTTPError as exc:
        with exc:
            if exc.code == 404:
                return None
            raise
    except (URLError, ConnectionError, TimeoutError) as exc:
        logger.debug(
            "Snapshot upstream unavailable for %s: %s", camera_uuid, exc
        )
        return None


async def upstream_has_snapshot(base, camera_uuid):
    """Return whether the upstream has a fresh snapshot for the camera.

    Any failure means "no snapshot", so that one bad upstream answer
    cannot break the camera list. The first failure in a streak is
    logged as a warning and the rest at debug level, since the
    dashboard polls often.
    """
    try:
        available = await asyncio.to_thread(
            _fetch_upstream, base, camera_uuid, head=True
        )
    except Exception as exc:
        log = logger.debug if camera_uuid in _failing else logger.warning
        _failing.add(camera_uuid)
        log("Snapshot availability check failed for %s: %r", camera_uuid, exc)
        return False
    _failing.discard(camera_uuid)
    return available


async def get_snapshot(camera_id):
    camera = next(
        (c for c in configured_cameras() if c["id"] == camera_id), None
    )

    if camera is None or not snapshot_configured(camera):
        raise KeyError(camera_id)

    upstream = snapshot_upstream()
    if upstream:
        return await asyncio.to_thread(
            _fetch_upstream, upstream, camera["camera_id"]
        )

    lock = _locks.setdefault(camera_id, asyncio.Lock())

    async with lock:
        cached = _cache.get(camera_id)

        if (
            cached
            and cached[0] > time.monotonic()
            and cached[1] == camera["host"]
        ):
            return cached[2]

        image = await asyncio.to_thread(_fetch_snapshot, camera["host"])

        _cache[camera_id] = (
            time.monotonic() + _CACHE_SECONDS,
            camera["host"],
            image,
        )

        return image
