"""Generate camera messages from editable scenarios."""

import argparse
import json
from datetime import datetime, timedelta
from pathlib import Path

ROOT = Path(__file__).resolve().parent


def track_offsets(track, step):
    begin, end = track["start"], track["end"]
    keys = track["keyframes"]
    if (
        step <= 0
        or end <= begin
        or keys[0][0] != begin
        or keys[-1][0] != end
        or any(a[0] >= b[0] for a, b in zip(keys, keys[1:]))
    ):
        raise ValueError(f"invalid timeline: {track['id']}")
    offsets = [begin + i * step for i in range(int((end - begin) / step) + 1)]
    if offsets[-1] != end:
        offsets.append(end)
    return offsets


def interpolate_box(track, offset):
    keys = track["keyframes"]
    left, right = next(
        (a, b) for a, b in zip(keys, keys[1:]) if a[0] <= offset <= b[0]
    )
    fraction = (offset - left[0]) / (right[0] - left[0])
    dx, dy = [a + fraction * (b - a) for a, b in zip(left[1:], right[1:])]
    box = {
        k: round(v + (dx if k in ("left", "right") else dy), 9)
        for k, v in track["box"].items()
    }
    if not all(0 <= v <= 1 for v in box.values()):
        raise ValueError(f"box outside image: {track['id']}")
    return box


def generate(scenarios):
    start = datetime.fromisoformat(scenarios["start"].replace("Z", "+00:00"))
    step = scenarios["frame_seconds"]
    frames = {}
    ids = set()
    for track in scenarios["tracks"]:
        identity = track["id"]
        if identity in ids:
            raise ValueError(f"duplicate track ID: {identity}")
        ids.add(identity)
        for offset in track_offsets(track, step):
            frame = frames.setdefault(
                (offset, track["channel"]),
                {
                    "channel_id": track["channel"],
                    "timestamp": (start + timedelta(seconds=offset))
                    .isoformat()
                    .replace("+00:00", "Z"),
                    "detections": [],
                    "track_events": [],
                },
            )
            box = interpolate_box(track, offset)
            classification = {"type": track["object_type"], "score": 0.9}
            if "carries_bag" in track:
                classification["carries_bag"] = any(
                    begin <= offset < end
                    for begin, end in track["carries_bag"]
                )
            frame["detections"].append(
                {
                    "object_track_id": identity,
                    "class": classification,
                    "bounding_box": box,
                }
            )
            if offset == track["end"]:
                frame["track_events"].append(
                    {"object_track_id": identity, "type": "TrackEnded"}
                )
    return [
        {
            "jsonrpc": "2.0",
            "method": "data-hub_v1:notification",
            "params": {"data": frames[key]},
        }
        for key in sorted(frames)
    ]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true")
    args = parser.parse_args()
    data = (
        json.dumps(
            generate(json.loads((ROOT / "scenarios.json").read_text())),
            separators=(",", ":"),
        )
        + "\n"
    )
    if len(data.encode()) >= 1_000_000:
        raise SystemExit("fixture exceeds ConfigMap budget")
    target = ROOT / "metadata.json"
    if args.check:
        if target.read_text() != data:
            raise SystemExit("stale metadata: run python3 demo/generate.py")
    else:
        target.write_text(data)


if __name__ == "__main__":
    main()
