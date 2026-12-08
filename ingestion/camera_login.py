"""Logging in to a camera for its WebSocket APIs.

The metadata stream, image health and sound level all log in with
camera_session_token, so a time limit or other change to the login
reaches every stream.
"""

import asyncio

import aiohttp

from camera_snapshot import camera_tls
from config import CameraConfig

# The whole camera login, so a camera that accepts the connection and
# then stops answering ends the attempt instead of blocking it.
CAMERA_LOGIN_TIMEOUT_SEC = 15


async def camera_session_token(
    camera: CameraConfig, session: aiohttp.ClientSession
) -> str:
    """Log in to the camera and return a short-lived session token for
    its WebSocket APIs. Raises aiohttp.ClientError or OSError when the
    camera cannot be reached or refuses the login, and
    asyncio.TimeoutError after CAMERA_LOGIN_TIMEOUT_SEC."""
    token_url = f"https://{camera.host}/axis-cgi/wssession.cgi"
    headers = {
        "Authorization": aiohttp.encode_basic_auth(
            camera.username, camera.password
        )
    }

    async def login() -> str:
        async with session.get(
            token_url, headers=headers, ssl=camera_tls(camera)
        ) as response:
            response.raise_for_status()
            return (await response.text()).strip()

    return await asyncio.wait_for(login(), CAMERA_LOGIN_TIMEOUT_SEC)
