"""Replay camera messages with optional provenance."""

import asyncio
import hashlib
import json
import uuid
from datetime import datetime, timezone
from pathlib import Path


def read_frames(metadata_path):
    fixture = Path(metadata_path).read_bytes()
    messages = json.loads(fixture)
    frames = [m.get("params", {}).get("data", {}) for m in messages]
    frames = [frame for frame in frames if frame.get("timestamp")]
    if not frames:
        raise RuntimeError(f"No timestamped observations in {metadata_path}")
    times = [
        datetime.fromisoformat(f["timestamp"].replace("Z", "+00:00"))
        for f in frames
    ]
    return fixture, frames, times


def prepare_replay(metadata_path, now=None, id_prefix=None):
    fixture, frames, times = read_frames(metadata_path)
    original_start = min(times)
    replay_start = (now or datetime.now(timezone.utc)) - (
        max(times) - original_start
    )
    id_prefix = id_prefix or uuid.uuid4().hex
    track_ids: dict[str, str] = {}
    for frame, original_time in zip(frames, times):
        frame["timestamp"] = (
            (replay_start + (original_time - original_start))
            .isoformat()
            .replace("+00:00", "Z")
        )
        for entry in frame.get("detections", []) + frame.get(
            "track_events", []
        ):
            old_id = str(entry.get("object_track_id", "unknown"))
            entry["object_track_id"] = track_ids.setdefault(
                old_id, f"{id_prefix}-{old_id}"
            )
    report = {
        "run_id": id_prefix,
        "fixture_sha256": hashlib.sha256(fixture).hexdigest(),
        "original_start": original_start.isoformat(),
        "replay_start": replay_start.isoformat(),
        "track_ids": track_ids,
    }
    return frames, report


async def replay(
    metadata_path,
    grpc_client,
    parse,
    report_path=None,
    now=None,
    id_prefix=None,
):
    if report_path and str(report_path) != "-":
        Path(report_path).unlink(missing_ok=True)
    frames, report = prepare_replay(metadata_path, now, id_prefix)
    sent = 0
    for frame in frames:
        observation = parse({"params": {"data": frame}})
        if observation is not None:
            if not await asyncio.to_thread(grpc_client.send, observation):
                raise RuntimeError(
                    "Part 1 rejected demo observation at "
                    f"{observation.timestamp}"
                )
            sent += 1
    report["observations_sent"] = sent
    if str(report_path) == "-":
        print(json.dumps(report), flush=True)
    elif report_path:
        target = Path(report_path)
        temporary = target.with_suffix(target.suffix + ".tmp")
        temporary.write_text(json.dumps(report, indent=2) + "\n")
        temporary.replace(target)
    return report
