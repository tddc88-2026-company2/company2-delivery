"""Pushes new anomalies to the start page over a WebSocket.

Part 2 writes anomalies to PostgreSQL and Part 3 only reads, so the
feed polls the newest anomalies and sends the ones it has not seen.
It polls only while at least one client is connected.
"""

import asyncio
import logging
from typing import Callable, List, Mapping, Optional
from urllib.parse import urlsplit

from fastapi import WebSocket, WebSocketDisconnect
from starlette.status import WS_1008_POLICY_VIOLATION

from domain.models import AnomalyRecord

logger = logging.getLogger(__name__)

POLL_SECONDS = 2.0
# More new anomalies than this between two polls are not all pushed;
# the start page shows fewer than this anyway.
POLL_WINDOW = 50


def origin_allowed(headers: Mapping[str, str]) -> bool:
    """Return False if a web page on another host sent the request.

    Browsers do not apply CORS to WebSockets, so a hostile page could
    otherwise read the feed with a visitor's saved staging login. A
    POST without a body also goes without a CORS preflight, with the
    saved login, so main.py refuses such writes with this check.
    Clients other than browsers send no Origin and are let through.
    Ports are not compared, because nginx forwards $host, without one.
    """
    origin = headers.get("origin")
    if origin is None:
        return True
    host = headers.get("host", "")
    try:
        origin_host = urlsplit(origin).hostname
        request_host = urlsplit(f"//{host}").hostname
    except ValueError:
        return False
    return origin_host is not None and origin_host == request_host


class AnomalyFeed:
    def __init__(
        self, get_repo: Callable, poll_seconds: float = POLL_SECONDS
    ) -> None:
        # A callable, because the repository is created in the lifespan.
        self._get_repo = get_repo
        self._poll_seconds = poll_seconds
        self._clients: set[WebSocket] = set()
        self._seen: Optional[set] = None
        self._task: Optional[asyncio.Task] = None

    @property
    def client_count(self) -> int:
        return len(self._clients)

    async def poll_once(self) -> List[AnomalyRecord]:
        """Return anomalies stored since the last poll, oldest first.

        The first poll only records what already exists, because the
        page loads those over GET /anomalies.
        """
        repo = self._get_repo()
        if repo is None:
            return []
        latest = await repo.get_anomalies(limit=POLL_WINDOW)
        seen, self._seen = self._seen, {a.anomaly_id for a in latest}
        if seen is None:
            return []
        return [a for a in reversed(latest) if a.anomaly_id not in seen]

    async def _broadcast(self, anomaly: AnomalyRecord) -> None:
        message = {
            "type": "anomaly",
            "anomaly": anomaly.model_dump(mode="json"),
        }
        for client in list(self._clients):
            try:
                await client.send_json(message)
            except Exception:
                # The client went away; serve() cleans up after it.
                self._clients.discard(client)

    async def _run(self) -> None:
        while True:
            try:
                for anomaly in await self.poll_once():
                    await self._broadcast(anomaly)
            except Exception:
                logger.exception("Could not poll for new anomalies")
            await asyncio.sleep(self._poll_seconds)

    async def serve(self, websocket: WebSocket) -> None:
        """Keep one client connected until it disconnects."""
        if not origin_allowed(websocket.headers):
            await websocket.close(code=WS_1008_POLICY_VIOLATION)
            return
        await websocket.accept()
        self._clients.add(websocket)
        if self._task is None:
            self._task = asyncio.create_task(self._run())
        try:
            # Clients send nothing; receiving notices the disconnect.
            while True:
                await websocket.receive_text()
        except WebSocketDisconnect:
            pass
        finally:
            self._clients.discard(websocket)
            if not self._clients and self._task is not None:
                self._task.cancel()
                self._task = None
                # The next client starts from what exists then.
                self._seen = None
