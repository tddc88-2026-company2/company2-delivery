"""Read the stored boxes of tracks from InfluxDB (T3-34, AD-17).

Part 1 writes the track_positions measurement; Part 3 only queries it.
"""

import asyncio
import csv
import io
import json
import logging
from datetime import datetime, timezone
from typing import Dict, List, Sequence
from urllib.error import URLError
from urllib.parse import urlencode
from urllib.request import (
    HTTPDefaultErrorHandler,
    HTTPErrorProcessor,
    HTTPHandler,
    HTTPRedirectHandler,
    HTTPSHandler,
    OpenerDirector,
    ProxyHandler,
    Request,
    UnknownHandler,
    getproxies,
)

from config import InfluxSettings

logger = logging.getLogger(__name__)

# urlopen also opens file:, ftp: and data: URLs, so a mistyped or
# changed INFLUXDB_URL could read local files. Requests go over HTTP or
# HTTPS only: _open refuses other schemes before sending anything, and
# the opener has only urlopen's HTTP handlers (redirects, errors as
# status exceptions) and only the http and https proxies, so an
# ftp_proxy or file_proxy in the environment cannot carry a request or
# a redirect elsewhere (bandit B310).
_SCHEMES = ("http", "https")


def _build_opener() -> OpenerDirector:
    """An opener for HTTP and HTTPS only, from the current proxy
    settings."""
    proxies = {
        scheme: url
        for scheme, url in getproxies().items()
        if scheme in _SCHEMES
    }
    opener = OpenerDirector()
    for handler in (
        ProxyHandler(proxies),
        HTTPHandler(),
        HTTPSHandler(),
        HTTPDefaultErrorHandler(),
        HTTPRedirectHandler(),
        HTTPErrorProcessor(),
        UnknownHandler(),
    ):
        opener.add_handler(handler)
    return opener


_OPENER = _build_opener()


def _open(request: Request, timeout: float):
    """Send request over HTTP or HTTPS only."""
    if request.type not in _SCHEMES:
        raise URLError(f"unknown url type: {request.type}")
    return _OPENER.open(request, timeout=timeout)


# One stored box: [ms since the epoch, left, top, right, bottom], the
# edges in normalised image coordinates.
Box = List[float]

_TIMEOUT_SECONDS = 5
_EDGES = ("left", "top", "right", "bottom")


def _flux_time(time_ms: int) -> str:
    moment = datetime.fromtimestamp(time_ms / 1000, tz=timezone.utc)
    return moment.strftime("%Y-%m-%dT%H:%M:%S.%f")[:-3] + "Z"


def positions_query(
    bucket: str,
    camera_id: str,
    channel_id: str,
    track_ids: Sequence[str],
    start_ms: int,
    end_ms: int,
) -> str:
    """The Flux query for the boxes of track_ids between the two times.

    json.dumps writes each value as a quoted Flux string, so a value
    cannot end the string it is in. Points without a camera_id tag are
    kept: they come from a sender that set none.
    """
    tracks = ", ".join(json.dumps(track_id) for track_id in track_ids)
    return f"""
from(bucket: {json.dumps(bucket)})
  |> range(start: {_flux_time(start_ms)}, stop: {_flux_time(end_ms)})
  |> filter(fn: (r) => r._measurement == "track_positions")
  |> filter(fn: (r) => r.channel_id == {json.dumps(channel_id)})
  |> filter(fn: (r) => contains(value: r.track_id, set: [{tracks}]))
  |> filter(fn: (r) =>
      not exists r.camera_id or r.camera_id == {json.dumps(camera_id)})
  |> filter(fn: (r) => contains(value: r._field,
      set: ["left", "top", "right", "bottom"]))
  |> pivot(rowKey: ["_time"], columnKey: ["_field"], valueColumn: "_value")
  |> map(fn: (r) => ({{r with time_ms: int(v: r._time) / 1000000}}))
  |> group()
  |> sort(columns: ["time_ms"])
  |> keep(columns: ["time_ms", "track_id", "left", "top", "right", "bottom"])
"""


def parse_positions(text: str) -> Dict[str, List[Box]]:
    """Boxes per track ID from InfluxDB's CSV answer, oldest first.

    The answer can hold several tables, each after a blank line and with
    its own header row. A row without all four edges is skipped.
    """
    boxes: Dict[str, List[Box]] = {}
    header = None
    for row in csv.reader(io.StringIO(text)):
        if not any(cell.strip() for cell in row):
            header = None
            continue
        if header is None:
            header = row
            continue
        values = dict(zip(header, row))
        try:
            box = [float(values["time_ms"])]
            box.extend(float(values[edge]) for edge in _EDGES)
        except (KeyError, ValueError):
            continue
        boxes.setdefault(values.get("track_id", ""), []).append(box)
    for track_boxes in boxes.values():
        track_boxes.sort(key=lambda box: box[0])
    return boxes


class TrackPositionsRepo:
    """Queries InfluxDB for stored boxes. Never writes."""

    def __init__(self, settings: InfluxSettings):
        self._settings = settings

    def _query(self, flux: str) -> str:
        settings = self._settings
        request = Request(
            f"{settings.url.rstrip('/')}/api/v2/query?"
            + urlencode({"org": settings.org}),
            data=flux.encode(),
            headers={
                "Authorization": f"Token {settings.token}",
                "Content-Type": "application/vnd.flux",
                "Accept": "application/csv",
            },
            method="POST",
        )
        with _open(request, timeout=_TIMEOUT_SECONDS) as response:
            return response.read().decode()

    async def boxes(
        self,
        camera_id: str,
        channel_id: str,
        track_ids: Sequence[str],
        start_ms: int,
        end_ms: int,
    ) -> Dict[str, List[Box]]:
        """The stored boxes of each track between the two times.

        A track without stored boxes is left out. Errors are raised.
        """
        if not track_ids:
            return {}
        flux = positions_query(
            self._settings.bucket,
            camera_id,
            channel_id,
            track_ids,
            start_ms,
            end_ms,
        )
        return parse_positions(await asyncio.to_thread(self._query, flux))
