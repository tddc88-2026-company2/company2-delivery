"""Replay provenance and wire-path regression tests."""

import asyncio
import hashlib
import json
from datetime import datetime, timezone
from pathlib import Path
from unittest.mock import Mock

import pytest

from main import parse_camera_message
from replay import replay


def fixture(tmp_path):
    messages = []
    for second in (0, 1):
        messages.append(
            {
                "params": {
                    "data": {
                        "channel_id": "1",
                        "timestamp": f"2026-01-01T00:00:0{second}Z",
                        "detections": [
                            {
                                "object_track_id": "a",
                                "bounding_box": {
                                    "top": 0.1,
                                    "bottom": 0.9,
                                    "left": 0.2,
                                    "right": 0.4,
                                },
                                "class": {"type": "Human", "score": 0.9},
                            }
                        ],
                        "track_events": (
                            [{"object_track_id": "a", "type": "TrackEnded"}]
                            if second
                            else []
                        ),
                    }
                }
            }
        )
    path = tmp_path / "metadata.json"
    path.write_text(json.dumps(messages))
    return path


def test_mapping_timing_and_report(tmp_path):
    path = fixture(tmp_path)
    report_path = tmp_path / "report.json"
    client = Mock()
    client.send.return_value = True
    now = datetime(2026, 10, 15, tzinfo=timezone.utc)
    report = asyncio.run(
        replay(path, client, parse_camera_message, report_path, now, "prefix")
    )
    first, last = [call.args[0] for call in client.send.call_args_list]
    assert first.detections[0].object_track_id == "prefix-a"
    assert first.detections[0].class_type == "Human"
    assert first.detections[0].class_score == 0.9
    assert last.track_events[0].object_track_id == "prefix-a"
    assert (
        datetime.fromisoformat(last.timestamp.replace("Z", "+00:00"))
        - datetime.fromisoformat(first.timestamp.replace("Z", "+00:00"))
    ).total_seconds() == 1
    assert datetime.fromisoformat(last.timestamp.replace("Z", "+00:00")) == now
    assert (
        report["fixture_sha256"]
        == hashlib.sha256(path.read_bytes()).hexdigest()
    )
    assert json.loads(report_path.read_text()) == report
    assert report["observations_sent"] == 2


def test_optional_report(tmp_path):
    client = Mock()
    client.send.return_value = True
    asyncio.run(replay(fixture(tmp_path), client, parse_camera_message))
    assert sorted(p.name for p in tmp_path.iterdir()) == ["metadata.json"]


def test_rejected_send_has_no_success_report(tmp_path):
    client = Mock()
    client.send.return_value = False
    report_path = tmp_path / "report.json"
    report_path.write_text('{"previous_run": true}')
    with pytest.raises(RuntimeError, match="rejected"):
        asyncio.run(
            replay(
                fixture(tmp_path), client, parse_camera_message, report_path
            )
        )
    assert not report_path.exists()


def test_no_timestamped_frames(tmp_path):
    path = tmp_path / "empty.json"
    path.write_text("[]")
    with pytest.raises(RuntimeError, match="No timestamped"):
        asyncio.run(replay(path, Mock(), parse_camera_message))


def test_report_write_failure_propagates(tmp_path):
    client = Mock()
    client.send.return_value = True
    with pytest.raises(OSError):
        asyncio.run(
            replay(
                fixture(tmp_path),
                client,
                parse_camera_message,
                Path(tmp_path / "absent/report.json"),
            )
        )


def test_stdout_report_preserves_literal_dash_file(
    tmp_path, monkeypatch, capsys
):
    monkeypatch.chdir(tmp_path)
    Path("-").write_text("keep me")
    client = Mock()
    client.send.return_value = True
    report = asyncio.run(
        replay(fixture(tmp_path), client, parse_camera_message, "-")
    )
    assert json.loads(capsys.readouterr().out) == report
    assert Path("-").read_text() == "keep me"


def test_rejected_send_does_not_emit_stdout_report(tmp_path, capsys):
    client = Mock()
    client.send.return_value = False
    with pytest.raises(RuntimeError, match="rejected"):
        asyncio.run(
            replay(fixture(tmp_path), client, parse_camera_message, "-")
        )
    assert capsys.readouterr().out == ""


def test_stdout_identity_and_retry(tmp_path, capsys):
    client = Mock()
    client.send.return_value = True
    path = fixture(tmp_path)
    first = asyncio.run(replay(path, client, parse_camera_message, "-"))
    assert json.loads(capsys.readouterr().out) == first
    second = asyncio.run(replay(path, client, parse_camera_message, "-"))
    assert first["run_id"] != second["run_id"]
    assert json.loads(capsys.readouterr().out) == second
    supplied = asyncio.run(
        replay(path, client, parse_camera_message, "-", id_prefix="supplied")
    )
    assert supplied["run_id"] == "supplied"
    assert supplied["track_ids"] == {"a": "supplied-a"}
    capsys.readouterr()
    client.send.side_effect = [True, False]
    with pytest.raises(RuntimeError):
        asyncio.run(replay(path, client, parse_camera_message, "-"))
    assert capsys.readouterr().out == ""
