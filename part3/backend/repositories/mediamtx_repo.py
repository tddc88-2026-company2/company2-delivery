"""Read stream availability from the MediaMTX management API."""

import asyncio
import json
import os
from urllib.request import (
    HTTPBasicAuthHandler,
    HTTPPasswordMgrWithDefaultRealm,
    build_opener,
)


def _fetch_paths(base_url):
    url = f"{base_url.rstrip('/')}/v3/paths/list"

    username = os.getenv("MEDIAMTX_API_USER", "")
    password = os.getenv("MEDIAMTX_API_PASSWORD", "")

    password_mgr = HTTPPasswordMgrWithDefaultRealm()
    password_mgr.add_password(None, base_url, username, password)
    opener = build_opener(HTTPBasicAuthHandler(password_mgr))

    with opener.open(url, timeout=3) as response:
        return json.load(response)["items"]


async def get_camera_paths():
    """Return MediaMTX paths without blocking FastAPI's event loop.

    None without MEDIAMTX_API_URL: there is then no MediaMTX to ask, as
    on staging, and the stream status is unknown.
    """
    base_url = os.getenv("MEDIAMTX_API_URL", "").strip()
    if not base_url:
        return None
    return await asyncio.to_thread(_fetch_paths, base_url)
