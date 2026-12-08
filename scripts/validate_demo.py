"""Validate controlled replay using independent expectations."""

import argparse
import csv
import hashlib
import io
import json
import math
import os
import time
from collections import Counter
from datetime import datetime, timedelta
from http.client import HTTPConnection, HTTPSConnection
from pathlib import Path
from urllib.parse import urlencode, urlsplit, urlunsplit
from zoneinfo import ZoneInfo

ROOT = Path(__file__).resolve().parents[1]
CHECKS = ("events", "features", "anomalies", "baselines", "totals")
CONTEXT = ("channel_id", "object_type", "weekday", "time_slot")
BASELINE_IDENTITY = (*CONTEXT, "event_type_id", "metric_name", "zone_name")
ANOMALY_METRICS = {
    # Dwell is measured only inside configured zones (U2-05-07).
    "significant_dwell_time": "zone_dwell_duration",
    "unusual_stationary_vehicle": "zone_dwell_duration",
    "fast_movement": "top_speed",
    "suspected_collision": "braking_magnitude",
    "sudden_movement": "positive_acceleration",
    "sudden_direction_change": "lateral_jerk",
}
EVENT_FILTERS = ("positive_only", "collision_braking_only")
INFLUX_IDENTITY = (
    "_measurement",
    "track_id",
    "channel_id",
    "object_type",
    "event_type",
    "track_id_2",
    "object_type_2",
    "_time",
)


def timestamp(value):
    return datetime.fromisoformat(value.replace("Z", "+00:00"))


def validate_settings(expectations):
    if expectations["version"] != 1:
        raise ValueError("unsupported expectations version")
    enabled = expectations["checks"]
    if (
        not isinstance(enabled, list)
        or not enabled
        or any(c not in CHECKS for c in enabled)
        or len(enabled) != len(set(enabled))
    ):
        raise ValueError(f"unknown or malformed enabled checks: {enabled}")
    for tolerance in ("timestamp", "float", "statistics"):
        value = expectations["tolerances"][tolerance]
        if not isinstance(value, (int, float)) or not 0 <= value < 0.01:
            raise ValueError(f"invalid tolerance: {tolerance}")


def validate_track(track):
    required = {"channel_id", "object_type", "events", "feature", "anomalies"}
    missing = required - track.keys()
    if missing:
        raise ValueError(f"missing track fields: {sorted(missing)}")
    if "offset" not in track["feature"]:
        raise ValueError("feature needs relative offset")
    for kind, type_key in (
        ("events", "event_type"),
        ("anomalies", "anomaly_type"),
    ):
        if not isinstance(track[kind], list):
            raise ValueError(f"{kind} must be an explicit list")
        for item in track[kind]:
            if (
                not isinstance(item, dict)
                or "offset" not in item
                or not isinstance(item.get(type_key), str)
                or not item[type_key]
            ):
                raise ValueError(f"malformed {kind} expectation: {item}")


def load_contract(expectations, report):
    validate_settings(expectations)
    tracks = expectations["tracks"]
    ids = [t["id"] for t in tracks]
    if not tracks or len(set(ids)) != len(ids):
        raise ValueError("tracks must contain unique IDs")
    if set(ids) != set(report["track_ids"]):
        raise ValueError("replay ID mapping does not match expectations")
    if len(set(report["track_ids"].values())) != len(ids):
        raise ValueError("replay IDs are not unique")
    timestamp(report["original_start"])
    timestamp(report["replay_start"])
    for track in tracks:
        validate_track(track)
    return expectations, report


def csv_rows(data):
    """Decode annotated Flux tables, including repeated headers."""
    header = None
    for row in csv.reader(io.StringIO(data)):
        if not row or row[0].startswith("#"):
            continue
        if "_field" in row and "_value" in row:
            header = row
        elif header is None:
            raise ValueError("InfluxDB CSV has no header")
        else:
            yield dict(zip(header, row))


def reconstruct_csv(data):
    """Handle annotated Flux CSV, including repeated table headers."""
    records = {}
    for item in csv_rows(data):
        identity = {k: item[k] for k in INFLUX_IDENTITY if k in item}
        key = tuple(identity.get(k, "") for k in INFLUX_IDENTITY)
        record = records.setdefault(key, identity)
        field = item["_field"]
        if field in record:
            raise ValueError(f"duplicate InfluxDB field: {key} {field}")
        value = item["_value"]
        if field not in ("event_id", "detachment_time"):
            value = float(value)
        record[field] = value
    return list(records.values())


def http_request(url, data=None, headers=None):
    """Read HTTP(S) directly, rejecting other schemes and redirects."""
    parts = urlsplit(url)
    connections = {"http": HTTPConnection, "https": HTTPSConnection}
    if parts.scheme not in connections or not parts.hostname:
        raise ValueError("validator URLs require HTTP(S) and a hostname")
    connection = connections[parts.scheme](
        parts.hostname, parts.port, timeout=5
    )
    target = urlunsplit(("", "", parts.path or "/", parts.query, ""))
    try:
        method = "GET" if data is None else "POST"
        connection.request(method, target, body=data, headers=headers or {})
        response = connection.getresponse()
        if not 200 <= response.status < 300:
            raise RuntimeError(
                f"HTTP {response.status} from validator endpoint"
            )
        return response.read()
    finally:
        connection.close()


def http_json(url):
    return json.loads(http_request(url))


def snapshot(phase, report):
    bucket = json.dumps(os.environ["INFLUXDB_BUCKET"])
    start = timestamp(report["replay_start"]) - timedelta(seconds=1)
    query = (
        f"from(bucket: {bucket}) "
        f'|> range(start: time(v: "{start.isoformat()}")) '
        '|> filter(fn: (r) => r._measurement == "track_events" or '
        'r._measurement == "track_features")'
    )
    data = http_request(
        os.environ["INFLUXDB_URL"].rstrip("/")
        + "/api/v2/query?"
        + urlencode({"org": os.environ["INFLUXDB_ORG"]}),
        data=query.encode(),
        headers={
            "Authorization": "Token " + os.environ["INFLUXDB_TOKEN"],
            "Accept": "application/csv",
            "Content-Type": "application/vnd.flux",
        },
    )
    records = reconstruct_csv(data.decode())
    result = {
        "events": [r for r in records if r["_measurement"] == "track_events"],
        "features": [
            r for r in records if r["_measurement"] == "track_features"
        ],
    }
    if phase == "complete":
        api = os.getenv("API_URL", "http://localhost:8000").rstrip("/")
        for route in ("baselines", "anomalies"):
            result[route] = http_json(f"{api}/{route}?limit=500")
            if len(result[route]) >= 500:
                raise ValueError(f"{route} reached API limit; use clean DBs")
    return result


def differences(label, want, actual, tolerances):
    """Compare specified fields; ignore server-generated fields."""
    errors = []
    for key, value in want.items():
        found = actual.get(key)
        path = f"{label}.{key}"
        if isinstance(value, dict) and isinstance(found, dict):
            errors.extend(differences(path, value, found, tolerances))
            continue
        try:
            if key in ("_time", "detected_at", "detachment_time"):
                delta = timestamp(found) - timestamp(value)
                equal = abs(delta.total_seconds()) <= tolerances["timestamp"]
            elif isinstance(value, (int, float)):
                tolerance = tolerances[
                    "statistics" if label.endswith(".statistics") else "float"
                ]
                equal = math.isclose(
                    float(found), value, rel_tol=0, abs_tol=tolerance
                )
            else:
                equal = found == value
        except (TypeError, ValueError, AttributeError):
            equal = False
        if not equal:
            errors.append({"path": path, "expected": value, "observed": found})
    return errors


def match_records(kind, wanted, observed, identity, tolerances):
    """Match each row once, including out-of-order repeated events."""
    remaining = list(observed)
    errors, pairs = [], []
    for want in wanted:
        label = f"{kind}:{tuple(want[k] for k in identity)}"
        candidates = [
            r for r in remaining if all(r.get(k) == want[k] for k in identity)
        ]
        if not candidates:
            errors.append({"path": label, "missing": want})
            continue
        # Prefer an exact match using the same field comparator.
        actual = min(
            candidates,
            key=lambda r: len(differences(label, want, r, tolerances)),
        )
        errors.extend(differences(label, want, actual, tolerances))
        remaining.remove(actual)
        pairs.append((want, actual))
    if remaining:
        errors.append({"path": kind, "unexpected_or_duplicate": remaining})
    return errors, pairs


def zone_of(item, zones):
    """The contract zone that holds an event's ground point, or None.

    Part 2 places an observation by the bottom centre of its bounding
    box, or by its reported position without one.
    """
    if "bounding_box_bottom" in item:
        x = (item["bounding_box_left"] + item["bounding_box_right"]) / 2
        y = item["bounding_box_bottom"]
    elif "position_1_x" in item:
        x, y = item["position_1_x"], item["position_1_y"]
    else:
        return None
    for zone in zones:
        inside = False
        corners = zone["polygon"]
        for (x1, y1), (x2, y2) in zip(corners, corners[1:] + corners[:1]):
            if (y1 > y) != (y2 > y):
                if x < x1 + (y - y1) * (x2 - x1) / (y2 - y1):
                    inside = not inside
        if inside:
            return zone["name"]
    return None


def baseline_context(record, instant):
    local = instant.astimezone(ZoneInfo("Europe/Stockholm"))
    return {
        "channel_id": record["channel_id"],
        "object_type": record["object_type"].lower(),
        "weekday": local.isoweekday(),
        "time_slot": local.hour * 2 + local.minute // 30,
    }


def expected_records(expected, report):
    start = timestamp(report["replay_start"])
    wanted = {"events": [], "features": [], "anomalies": []}
    baselines = {}
    for track in expected["tracks"]:
        common = {
            "track_id": report["track_ids"][track["id"]],
            "channel_id": track["channel_id"],
            "object_type": track["object_type"],
        }
        for kind, items in (
            ("events", track["events"]),
            ("features", [track["feature"]]),
            ("anomalies", track["anomalies"]),
        ):
            for item in items:
                record = {**common, **item}
                instant = start + timedelta(seconds=record.pop("offset"))
                time_key = "detected_at" if kind == "anomalies" else "_time"
                record[time_key] = instant.isoformat()
                if "detachment_offset" in record:
                    detachment = record.pop("detachment_offset")
                    record["detachment_time"] = (
                        start + timedelta(seconds=detachment)
                    ).isoformat()
                if kind == "anomalies":
                    record["object_type"] = record["object_type"].lower()
                wanted[kind].append(record)
        # Part 2 ignores classes such as Head (T2-29): no baseline.
        if track.get("baselines") is False:
            continue
        # Part 2 writes a braking stub only for a track in a collision.
        collided = any(
            a["anomaly_type"] == "suspected_collision"
            for a in track["anomalies"]
        )
        # A track that visits the demo zone gets a zone dwell baseline
        # in the context of its observation, at the track's end.
        sources = []
        if "zone_dwell" in track:
            sources.append((track["zone_dwell"], expected["baseline"]))
        sources += [
            (event, spec)
            for event in track["events"]
            for spec in expected.get("event_baselines", {}).get(
                event["event_type"], []
            )
            if not spec.get("positive_only") or event["acceleration"] > 0
            if not spec.get("collision_braking_only")
            or (collided and event["acceleration"] < 0)
        ]
        for item, spec in sources:
            context = baseline_context(
                track, start + timedelta(seconds=item["offset"])
            )
            baseline = {
                **{k: v for k, v in spec.items() if k not in EVENT_FILTERS},
                **context,
                "zone_name": item.get("zone_name")
                or zone_of(item, expected.get("zones", [])),
                "statistics": spec["statistics"][context["object_type"]],
            }
            key = tuple(baseline[k] for k in BASELINE_IDENTITY)
            baselines[key] = baseline
    # Camera-level events, such as the demo zone's object counts, belong
    # to no track.
    for item in expected.get("camera_events", []):
        record = {"track_id": None, **item}
        instant = start + timedelta(seconds=record.pop("offset"))
        record["_time"] = instant.isoformat()
        wanted["events"].append(record)
    wanted["baselines"] = list(baselines.values())

    return wanted, baselines


def validate_links(kind, pairs, baselines, observed, tolerances):
    errors = []
    for want, actual in pairs:
        label = f"{kind}:{want.get('track_id')}"
        if kind == "events" and not actual.get("event_id"):
            errors.append({"path": label, "missing": "event_id"})
        if kind != "anomalies":
            continue
        if "baseline_id" in want and want["baseline_id"] is None:
            # Boolean bag events have no statistical baseline.
            continue
        linked = [
            b
            for b in observed.get("baselines", [])
            if b.get("baseline_id") == actual.get("baseline_id")
        ]
        if len(linked) != 1:
            errors.append(
                {
                    "path": label,
                    "invalid_baseline_link": actual.get("baseline_id"),
                }
            )
            continue
        context = baseline_context(want, timestamp(want["detected_at"]))
        metric = ANOMALY_METRICS[want["anomaly_type"]]
        baseline = next(
            (
                b
                for b in baselines.values()
                if b["metric_name"] == metric
                and all(b[k] == context[k] for k in CONTEXT)
                and b["zone_name"] == want.get("zone_name")
            ),
            None,
        )
        if baseline is None:
            errors.append(
                {
                    "path": label + ".baseline",
                    "missing_baseline": {**context, "metric_name": metric},
                }
            )
            continue
        errors.extend(
            differences(label + ".baseline", baseline, linked[0], tolerances)
        )
    return errors


def validate_totals(expected, observed, phase):
    totals = dict(Counter(r["event_type"] for r in observed.get("events", [])))
    totals["features"] = len(observed.get("features", []))
    if phase == "complete":
        totals["anomalies"] = len(observed.get("anomalies", []))
    expected_totals = {
        k: v
        for k, v in expected["totals"].items()
        if phase == "complete" or k != "anomalies"
    }
    return differences(
        "totals",
        expected_totals,
        {k: totals.get(k, 0) for k in expected_totals},
        expected["tolerances"],
    )


def validate(expected, report, observed, phase="complete"):
    errors = []
    enabled = set(expected["checks"])
    if phase == "storage":
        enabled &= {"events", "features", "totals"}
    tolerances = expected["tolerances"]
    wanted, baselines = expected_records(expected, report)
    for kind, identity in (
        ("events", ("track_id", "channel_id", "event_type")),
        ("features", ("track_id", "channel_id")),
        ("anomalies", ("track_id", "channel_id", "anomaly_type")),
        ("baselines", BASELINE_IDENTITY),
    ):
        if kind not in enabled:
            continue
        rows = observed.get(kind, [])
        if kind == "baselines":
            # Only compare baselines for the metrics in this fixture.
            metrics = {b["metric_name"] for b in wanted["baselines"]}
            rows = [r for r in rows if r.get("metric_name") in metrics]
        mismatches, pairs = match_records(
            kind, wanted[kind], rows, identity, tolerances
        )
        errors.extend(mismatches)
        errors.extend(
            validate_links(kind, pairs, baselines, observed, tolerances)
        )
    if "totals" in enabled:
        errors.extend(validate_totals(expected, observed, phase))
    return errors


def validate_anomaly_snapshot(expected, report, rows):
    if not isinstance(rows, list) or not all(
        isinstance(row, dict) for row in rows
    ):
        raise ValueError("anomaly response must be a JSON array of records")
    if len(rows) >= 500:
        raise ValueError(
            "anomaly response reached the API limit; narrow the query"
        )
    replay_ids = set(report["track_ids"].values())
    observed = [row for row in rows if row.get("track_id") in replay_ids]
    wanted, _ = expected_records(expected, report)
    errors, _ = match_records(
        "anomalies",
        wanted["anomalies"],
        observed,
        ("track_id", "channel_id", "anomaly_type"),
        expected["tolerances"],
    )
    return errors, len(observed)


def poll(
    collect,
    check,
    output,
    timeout=180,
    interval=2,
    monotonic=time.monotonic,
    sleep=time.sleep,
):
    deadline = monotonic() + timeout
    consecutive = 0
    while True:
        try:
            observed = collect()
            errors = check(observed)
        except Exception as exc:
            observed = {}
            errors = [{"error": f"{type(exc).__name__}: {exc}"}]
        (output / "snapshot.json").write_text(json.dumps(observed, indent=2))
        consecutive = consecutive + 1 if not errors else 0
        passed = consecutive >= 2
        (output / "mismatches.json").write_text(
            json.dumps(
                {
                    "passed": passed,
                    "consecutive_matches": consecutive,
                    "mismatches": errors,
                },
                indent=2,
            )
        )
        if passed:
            return True
        if monotonic() >= deadline:
            return False
        sleep(min(interval, max(0, deadline - monotonic())))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--expectations", type=Path, default=ROOT / "demo/expectations.json"
    )
    parser.add_argument(
        "--metadata", type=Path, default=ROOT / "demo/metadata.json"
    )
    parser.add_argument("--report", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument(
        "--phase", choices=["storage", "complete"], default="complete"
    )
    parser.add_argument("--timeout", type=float, default=180)
    parser.add_argument(
        "--anomalies-json",
        type=Path,
        help="Compare a saved dashboard anomaly response",
    )
    parser.add_argument(
        "--anomalies-url",
        help="Poll this anomaly API URL until it matches the replay, and "
        "print the result as one DEMO_CHECK= JSON line",
    )
    args = parser.parse_args()
    args.output.mkdir(parents=True, exist_ok=True)
    try:
        expected, report = load_contract(
            json.loads(args.expectations.read_text()),
            json.loads(args.report.read_text()),
        )
        if (
            hashlib.sha256(args.metadata.read_bytes()).hexdigest()
            != report["fixture_sha256"]
        ):
            raise ValueError("replay fixture hash mismatch")
        if args.anomalies_json:
            errors, count = validate_anomaly_snapshot(
                expected, report, json.loads(args.anomalies_json.read_text())
            )
            result = args.output / "mismatches.json"
            result.write_text(
                json.dumps(
                    {"passed": not errors, "mismatches": errors}, indent=2
                )
            )
            if errors:
                raise SystemExit(f"Replay anomalies differ; see {result}")
            print(f"PASS: {count} dashboard anomalies match this replay.")
            return
        if args.anomalies_url:
            passed = poll(
                lambda: http_json(args.anomalies_url),
                lambda rows: validate_anomaly_snapshot(expected, report, rows)[
                    0
                ],
                args.output,
                args.timeout,
            )
            # For customer setup, which reads it from a Job's log.
            result = json.loads((args.output / "mismatches.json").read_text())
            print("DEMO_CHECK=" + json.dumps(result), flush=True)
            raise SystemExit(0 if passed else "replay anomalies differ")
        passed = poll(
            lambda: snapshot(args.phase, report),
            lambda data: validate(expected, report, data, args.phase),
            args.output,
            args.timeout,
        )
    except Exception as exc:
        (args.output / "mismatches.json").write_text(
            json.dumps(
                {"passed": False, "mismatches": [{"error": str(exc)}]},
                indent=2,
            )
        )
        raise SystemExit(str(exc)) from exc
    raise SystemExit(0 if passed else "demo validation timed out; see reports")


if __name__ == "__main__":
    main()
