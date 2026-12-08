"""Give the demo camera the contract's zones before a replay.

Part 2 measures dwell only inside configured zones (U2-05-07), so
the replay checks need the demo's zone. The camera and its channel must
already be registered (scripts/demo-camera.sql); Part 3's login is
enough.

A zone the camera already has is reused unchanged. A missing one is
added, with a first version that starts before the replay, in one
transaction under Part 3's per-camera zone lock: a failed run leaves
nothing behind, and a zone an operator saves at the same time is kept.

Part 3 sends zones to Part 1 when it starts. Run this before Part 3
starts, or restart Part 3 after it, also when created_zones in the
output is empty: an earlier run may have failed before Part 1 got the
zone.
"""

import argparse
import asyncio
import json
import os
import uuid
from datetime import datetime, timedelta, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
# A replay ends now and starts a few minutes earlier
# (ingestion/replay.py), so a new zone's first version starts this long
# ago.
REPLAY_MARGIN = timedelta(hours=1)
EPOCH = datetime(1970, 1, 1, tzinfo=timezone.utc)

# The same lock Part 3 takes to save a camera's zones
# (part3/backend/repositories/postgres_repo.py, _save_statements).
LOCK = "SELECT pg_advisory_xact_lock(hashtextextended('zones:' || $1, 0))"
CAMERA_EXISTS = "SELECT EXISTS (SELECT 1 FROM cameras WHERE camera_id = $1)"
ACTIVE_ZONES = """
    SELECT z.name, z.channel_id, zv.polygon
    FROM zones z
    JOIN zone_versions zv ON zv.zone_id = z.zone_id
    WHERE z.camera_id = $1
      AND zv.valid_from <= now()
      AND (zv.valid_to IS NULL OR zv.valid_to > now())
"""
INSERT_ZONE = """
    INSERT INTO zones (camera_id, channel_id, name)
    VALUES ($1, $2, $3)
    RETURNING zone_id
"""
# As Part 3 saves a drawn zone, except for the start of its validity.
INSERT_VERSION = """
    INSERT INTO zone_versions (
        zone_id, version_number, polygon, origin, confirmed_at, valid_from
    )
    VALUES ($1, 1, $2::jsonb, 'manual', now(), $3)
"""


def polygon(zone):
    """A contract zone's polygon as Part 3 stores it."""
    return [{"x": x, "y": y} for x, y in zone["polygon"]]


def missing(active, wanted):
    """The contract zones the camera does not have yet.

    active holds the camera's zones as dicts with name, channel_id and
    polygon. Raises ValueError for a zone of the same name that
    differs, since a redrawn demo zone would not give the contract's
    results.
    """
    by_name = {(z["channel_id"], z["name"]): z for z in active}
    result = []
    for zone in wanted:
        found = by_name.get((zone["channel_id"], zone["name"]))
        if found is None:
            result.append(zone)
        elif found["polygon"] != polygon(zone):
            raise ValueError(
                f"Zone {zone['name']!r} differs from "
                "demo/expectations.json; restore its polygon or "
                "remove it before a replay"
            )
    return result


async def add_zones(connection, camera_id, wanted, valid_from):
    """Add the missing contract zones to the camera in one transaction.
    Returns the IDs of the zones it created.
    """
    async with connection.transaction():
        await connection.execute(LOCK, camera_id)
        if not await connection.fetchval(CAMERA_EXISTS, camera_id):
            raise LookupError(
                f"Camera {camera_id} is not registered; run "
                "scripts/demo-camera.sql first"
            )
        active = [
            {**row, "polygon": json.loads(row["polygon"])}
            for row in await connection.fetch(ACTIVE_ZONES, camera_id)
        ]
        created = []
        for zone in missing(active, wanted):
            zone_id = await connection.fetchval(
                INSERT_ZONE, camera_id, zone["channel_id"], zone["name"]
            )
            await connection.execute(
                INSERT_VERSION,
                zone_id,
                json.dumps(polygon(zone)),
                valid_from,
            )
            created.append(str(zone_id))
        return created


async def prepare(database_url, camera_id, wanted, valid_from):
    import asyncpg

    connection = await asyncpg.connect(
        database_url, timeout=5, command_timeout=10
    )
    try:
        return await add_zones(connection, camera_id, wanted, valid_from)
    finally:
        await connection.close()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    # From the environment, so Kubernetes Jobs keep the password out of
    # their arguments.
    parser.add_argument("--database-url", default=os.getenv("DATABASE_URL"))
    parser.add_argument(
        "--expectations", type=Path, default=ROOT / "demo/expectations.json"
    )
    parser.add_argument(
        "--camera-id", help="default: the contract's demo camera"
    )
    parser.add_argument(
        "--since-epoch",
        action="store_true",
        help="disposable CI only: a new zone is valid from 1970, so "
        "planted week-old history falls inside it",
    )
    args = parser.parse_args()
    if not args.database_url:
        parser.error("set DATABASE_URL or pass --database-url")
    expected = json.loads(args.expectations.read_text())
    # The text form Part 3 uses for its lock key.
    camera_id = str(
        uuid.UUID(args.camera_id or expected["baseline"]["camera_id"])
    )
    valid_from = (
        EPOCH
        if args.since_epoch
        else datetime.now(timezone.utc) - REPLAY_MARGIN
    )
    created = asyncio.run(
        prepare(args.database_url, camera_id, expected["zones"], valid_from)
    )
    print(json.dumps({"camera_id": camera_id, "created_zones": created}))


if __name__ == "__main__":
    main()
