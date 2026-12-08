"""Tests for the Part 3 FastAPI application."""

from datetime import date, datetime, time, timezone
from uuid import UUID, uuid4

import pytest
from fastapi import HTTPException
from fastapi.testclient import TestClient

import main
from domain.baseline_selector import BaselineSelector
from domain.models import (
    AnomalyDetail,
    AnomalyHourlyCount,
    AnomalyRecord,
    BaselineRecord,
    BaselineStatistics,
    EventDetail,
    EventMetric,
    EventRecord,
    EventTrack,
    HourlyCount,
)


class FakePostgresRepo:
    """PostgreSQL repository replacement used by endpoint tests."""

    def __init__(
        self,
        anomaly=None,
        anomalies=None,
        baselines=None,
        event=None,
        events=None,
        error=None,
    ):
        self.anomaly = anomaly
        self.anomalies = anomalies or []
        self.baselines = baselines or []
        self.event = event
        self.events = events or []
        self.error = error
        self.limit = None
        self.offset = None
        self.filters = {}
        self.hourly_counts = []
        self.day = None
        self.total = 0
        self.counted = False

    async def count_anomalies(self, **filters):
        self.counted = True
        self.filters = filters
        if self.error:
            raise self.error
        return self.total

    async def get_hourly_counts(self, day, **filters):
        self.day = day
        self.filters = filters
        if self.error:
            raise self.error
        return self.hourly_counts

    async def get_anomaly(self, anomaly_id: UUID):
        if self.error:
            raise self.error
        return self.anomaly

    async def get_events(
        self,
        limit=50,
        offset=0,
        camera_id=None,
        location=None,
        event_type_id=None,
        anomaly_type=None,
        start_time=None,
        end_time=None,
        saved=None,
        start_time_of_day=None,
        end_time_of_day=None,
        zone_id=None,
        order="desc",
    ):
        self.limit = limit
        self.offset = offset
        self.order = order
        self.filters = {
            "camera_id": camera_id,
            "location": location,
            "event_type_id": event_type_id,
            "anomaly_type": anomaly_type,
            "start_time": start_time,
            "end_time": end_time,
            "saved": saved,
            "start_time_of_day": start_time_of_day,
            "end_time_of_day": end_time_of_day,
            "zone_id": zone_id,
        }
        if self.error:
            raise self.error
        return self.events

    async def count_events(self, **filters):
        self.counted = True
        self.filters = filters
        if self.error:
            raise self.error
        return self.total

    async def get_event_hourly_counts(self, day, **filters):
        self.day = day
        self.filters = filters
        if self.error:
            raise self.error
        return self.hourly_counts

    async def get_event(self, event_id: UUID):
        if self.error:
            raise self.error
        return self.event

    async def get_event_filter_options(self, **selected):
        return await self.get_anomaly_filter_options(**selected)

    async def get_anomalies(
        self,
        limit=50,
        offset=0,
        camera_id=None,
        location=None,
        event_type_id=None,
        anomaly_type=None,
        start_time=None,
        end_time=None,
        saved=None,
        start_time_of_day=None,
        end_time_of_day=None,
        zone_id=None,
        order="desc",
    ):
        self.limit = limit
        self.offset = offset
        self.order = order
        self.filters = {
            "camera_id": camera_id,
            "location": location,
            "event_type_id": event_type_id,
            "anomaly_type": anomaly_type,
            "start_time": start_time,
            "end_time": end_time,
            "saved": saved,
            "start_time_of_day": start_time_of_day,
            "end_time_of_day": end_time_of_day,
            "zone_id": zone_id,
        }
        if self.error:
            raise self.error
        return self.anomalies

    async def get_anomaly_filter_options(self, **selected):
        self.selected = selected
        if self.error:
            raise self.error
        return {
            "cameras": [],
            "zones": [],
            "locations": [],
            "event_types": [],
            "anomaly_types": [],
        }

    async def set_anomaly_saved(self, anomaly_id: UUID, saved: bool):
        self.saved_call = (anomaly_id, saved)
        if self.error:
            raise self.error
        return self.anomaly is not None

    # "done", "unknown" or "has_anomaly", as the repository answers.
    event_save_result = "done"

    async def set_event_saved(self, event_id: UUID, saved: bool):
        self.event_saved_call = (event_id, saved)
        if self.error:
            raise self.error
        return self.event_save_result

    # "done", "unknown" or "no_anomaly", as the repository answers.
    event_normal_result = "done"

    async def set_event_normal(self, event_id: UUID, normal: bool):
        self.event_normal_call = (event_id, normal)
        if self.error:
            raise self.error
        return self.event_normal_result

    async def get_baselines(
        self, selector=None, limit=50, offset=0, changed_only=False
    ):
        self.selector = selector
        self.limit = limit
        self.offset = offset
        self.changed_only = changed_only
        if self.error:
            raise self.error
        return self.baselines

    async def count_baselines(self, selector=None, changed_only=False):
        self.selector = selector
        self.changed_only = changed_only
        self.counted = True
        if self.error:
            raise self.error
        return self.total

    async def get_baseline_filter_options(self, **narrowing):
        self.filters = narrowing
        if self.error:
            raise self.error
        return {"cameras": [], "zones": [], "event_types": []}


def make_anomaly(**overrides) -> AnomalyRecord:
    """An anomaly in the shape the new schema produces."""
    fields = dict(
        anomaly_id=uuid4(),
        event_id=uuid4(),
        baseline_id=uuid4(),
        anomaly_type="unusual_stationary_vehicle",
        observed_value=82.00021,
        threshold_value=47.5601278,
        score=1.72,
        score_method="ratio",
        rule_version="v1",
        explanation="Stayed 82.0 s, normal is at most 47.6 s",
        detected_at=datetime(2026, 9, 20, 20, 9, 15, tzinfo=timezone.utc),
        saved=False,
        saved_at=None,
        camera_id=uuid4(),
        channel_id="1",
        object_type="unknown",
        track_id="815bcccc-5a94-4722-89ce-b317c08204cc",
    )
    fields.update(overrides)
    return AnomalyRecord(**fields)


def make_baseline(**overrides) -> BaselineRecord:
    """A baseline in the shape the new schema produces."""
    fields = dict(
        baseline_id=uuid4(),
        camera_id=uuid4(),
        channel_id="1",
        object_type="human",
        event_type_id=1,
        metric_name="stationary_duration",
        unit="seconds",
        weekday=1,
        time_slot=20,
        sample_count=240,
        statistics=BaselineStatistics(
            avg=7.5, p50=5.0, p95=20.0, p99=35.0, max=48.0
        ),
        training_start=datetime(2026, 9, 14, tzinfo=timezone.utc),
        training_end=datetime(2026, 10, 11, 23, 59, tzinfo=timezone.utc),
        computed_at=datetime(2026, 10, 12, 0, 5, tzinfo=timezone.utc),
        valid_from=datetime(2026, 10, 12, tzinfo=timezone.utc),
        valid_to=None,
    )
    fields.update(overrides)
    return BaselineRecord(**fields)


@pytest.mark.anyio
async def test_u3_02_02_get_existing_anomaly(monkeypatch):
    """An existing anomaly is returned."""
    expected = make_anomaly()
    monkeypatch.setattr(main, "pg_repo", FakePostgresRepo(expected))

    result = await main.get_anomaly(expected.anomaly_id)

    assert result == expected


@pytest.mark.anyio
async def test_get_nonexistent_anomaly(monkeypatch):
    """A nonexistent anomaly results in HTTP 404."""
    monkeypatch.setattr(main, "pg_repo", FakePostgresRepo(None))

    with pytest.raises(HTTPException) as exc_info:
        await main.get_anomaly(uuid4())

    assert exc_info.value.status_code == 404
    assert exc_info.value.detail == "Anomaly not found"


@pytest.mark.anyio
async def test_health_reports_ok():
    """The health check reports the service as ok."""
    result = await main.health()

    assert result.status == "ok"
    assert result.service == "part3"
    assert result.timestamp.tzinfo is not None


@pytest.mark.anyio
async def test_get_anomalies_returns_records_with_limit(monkeypatch):
    """Anomalies come from the repository, using the requested limit."""
    expected = [make_anomaly(), make_anomaly(object_type=None, track_id=None)]
    repo = FakePostgresRepo(anomalies=expected)
    monkeypatch.setattr(main, "pg_repo", repo)

    result = await main.get_anomalies(limit=10)

    assert result == expected
    assert repo.limit == 10


@pytest.mark.anyio
async def test_get_anomalies_passes_offset(monkeypatch):
    """The offset selects which page of anomalies is returned."""
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    await main.get_anomalies(limit=51, offset=50)

    assert repo.offset == 50


@pytest.mark.anyio
async def test_get_baselines_returns_records_with_limit(monkeypatch):
    """Baselines come from the repository, using the requested limit."""
    expected = [
        make_baseline(),
        # Other baseline kinds may store only some statistics keys.
        make_baseline(statistics=BaselineStatistics(p95=0.05)),
    ]
    repo = FakePostgresRepo(baselines=expected)
    monkeypatch.setattr(main, "pg_repo", repo)

    result = await main.get_baselines(
        selector=BaselineSelector(), limit=10, offset=0
    )

    assert result == expected
    assert result[1].statistics.avg is None
    assert repo.limit == 10


@pytest.mark.anyio
@pytest.mark.parametrize(
    "call",
    [
        lambda: main.get_anomalies(limit=50),
        lambda: main.get_anomaly(uuid4()),
        lambda: main.get_baselines(BaselineSelector(), limit=50),
        lambda: main.get_anomaly_hourly_counts(date(2026, 11, 9)),
        lambda: main.count_anomalies(),
    ],
    ids=["anomalies", "anomaly", "baselines", "hourly-counts", "count"],
)
async def test_endpoints_unavailable_before_repo_ready(monkeypatch, call):
    """Data endpoints return HTTP 503 until the repository is ready."""
    monkeypatch.setattr(main, "pg_repo", None)

    with pytest.raises(HTTPException) as exc_info:
        await call()

    assert exc_info.value.status_code == 503


# Without a `with` block, TestClient skips the lifespan,
# so it does not connect to PostgreSQL.
client = TestClient(main.app)


@pytest.mark.parametrize("path", ["/anomalies", "/baselines"])
def test_list_endpoints_default_limit_is_50(monkeypatch, path):
    """Without a limit, list endpoints ask the repository for 50."""
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(path)

    assert response.status_code == 200
    assert response.json() == []
    assert repo.limit == 50


@pytest.mark.parametrize("path", ["/anomalies", "/baselines"])
@pytest.mark.parametrize("limit", [1, 500])
def test_list_endpoints_accept_limit_bounds(monkeypatch, path, limit):
    """List endpoints accept a limit from 1 to 500."""
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(path, params={"limit": limit})

    assert response.status_code == 200
    assert repo.limit == limit


@pytest.mark.parametrize("path", ["/anomalies", "/baselines"])
@pytest.mark.parametrize("limit", [0, 501, "abc"])
def test_list_endpoints_reject_invalid_limit(monkeypatch, path, limit):
    """List endpoints reject a limit outside 1 to 500 with HTTP 422."""
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(path, params={"limit": limit})

    assert response.status_code == 422
    assert repo.limit is None


def test_get_anomalies_default_offset_is_0(monkeypatch):
    """Without an offset, the first page of anomalies is requested."""
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get("/anomalies")

    assert response.status_code == 200
    assert repo.offset == 0


@pytest.mark.parametrize(
    ("params", "expected"),
    [({"saved": "true"}, True), ({}, None)],
    ids=["saved_only", "no_filter"],
)
def test_u3_05_02_saved_filter_reaches_repository(
    monkeypatch, params, expected
):
    """saved=true asks for saved anomalies; no filter by default."""
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get("/anomalies", params=params)

    assert response.status_code == 200
    assert repo.filters["saved"] is expected


@pytest.mark.parametrize("order", ["asc", "desc"])
def test_u3_20_01_order_reaches_repository(monkeypatch, order):
    """order=asc asks for oldest first, order=desc for newest first."""
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get("/anomalies", params={"order": order})

    assert response.status_code == 200
    assert repo.order == order


def test_u3_20_01_order_defaults_to_newest_first(monkeypatch):
    """Without order, as the Event log sends it, newest first."""
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get("/anomalies")

    assert response.status_code == 200
    assert repo.order == "desc"


@pytest.mark.parametrize("order", ["ASC", "oldest", "asc; DROP TABLE x", ""])
def test_u3_20_01_invalid_order_returns_422(monkeypatch, order):
    """Only desc and asc pass; the repository is not called."""
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get("/anomalies", params={"order": order})

    assert response.status_code == 422
    assert repo.limit is None


def test_u3_01_03_no_anomalies_returns_empty_list(monkeypatch):
    """With no anomalies stored, the endpoint returns an empty list."""
    monkeypatch.setattr(main, "pg_repo", FakePostgresRepo())

    response = client.get("/anomalies")

    assert response.status_code == 200
    assert response.json() == []


@pytest.mark.parametrize(
    ("saved", "saved_at", "expected_saved_at"),
    [
        (
            True,
            datetime(2026, 10, 12, 9, 0, tzinfo=timezone.utc),
            "2026-10-12T09:00:00Z",
        ),
        (False, None, None),
    ],
)
def test_u3_05_04_anomalies_return_saved_state(
    monkeypatch, saved, saved_at, expected_saved_at
):
    """Each anomaly's JSON says if and when it was saved."""
    anomaly = make_anomaly(saved=saved, saved_at=saved_at)
    monkeypatch.setattr(main, "pg_repo", FakePostgresRepo(anomalies=[anomaly]))

    response = client.get("/anomalies")

    assert response.status_code == 200
    body = response.json()[0]
    assert body["saved"] is saved
    assert body["saved_at"] == expected_saved_at


@pytest.mark.parametrize(
    "path, detail",
    [
        ("/anomalies", "Could not load anomalies"),
        (f"/anomalies/{uuid4()}", "Could not load anomaly"),
        ("/baselines", "Could not load baselines"),
        (
            "/anomalies/hourly-counts?date=2026-11-09",
            "Could not load anomaly counts",
        ),
        ("/anomalies/count", "Could not count anomalies"),
    ],
)
def test_database_error_returns_503(monkeypatch, path, detail):
    """A failing database query is HTTP 503, not an empty result."""
    repo = FakePostgresRepo(error=RuntimeError("connection lost"))
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(path)

    assert response.status_code == 503
    assert response.json() == {"detail": detail}


def test_u3_05_01_put_saves_anomaly(monkeypatch):
    """PUT saves the anomaly, with no response body."""
    anomaly = make_anomaly()
    repo = FakePostgresRepo(anomaly)
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.put(f"/anomalies/{anomaly.anomaly_id}/saved")

    assert response.status_code == 204
    assert response.content == b""
    assert repo.saved_call == (anomaly.anomaly_id, True)


def test_u3_05_03_delete_unsaves_anomaly(monkeypatch):
    """DELETE unsaves the anomaly, with no response body."""
    anomaly = make_anomaly()
    repo = FakePostgresRepo(anomaly)
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.delete(f"/anomalies/{anomaly.anomaly_id}/saved")

    assert response.status_code == 204
    assert response.content == b""
    assert repo.saved_call == (anomaly.anomaly_id, False)


@pytest.mark.parametrize(
    "method, state", [("put", "saved"), ("delete", "unsaved")]
)
def test_saved_endpoint_logs_the_change(monkeypatch, caplog, method, state):
    caplog.set_level("INFO")
    anomaly = make_anomaly()
    monkeypatch.setattr(main, "pg_repo", FakePostgresRepo(anomaly))

    getattr(client, method)(f"/anomalies/{anomaly.anomaly_id}/saved")

    assert (
        f"Anomaly {anomaly.anomaly_id} saved status updated to {state}"
        in caplog.text
    )


@pytest.mark.parametrize("method", ["put", "delete"])
def test_saved_endpoint_does_not_log_unknown_anomaly(
    monkeypatch, caplog, method
):
    caplog.set_level("INFO")
    monkeypatch.setattr(main, "pg_repo", FakePostgresRepo())

    getattr(client, method)(f"/anomalies/{uuid4()}/saved")

    assert "saved status updated" not in caplog.text


@pytest.mark.parametrize("method", ["put", "delete"])
def test_saved_endpoint_unknown_anomaly_returns_404(monkeypatch, method):
    monkeypatch.setattr(main, "pg_repo", FakePostgresRepo(anomaly=None))

    response = getattr(client, method)(f"/anomalies/{uuid4()}/saved")

    assert response.status_code == 404


@pytest.mark.parametrize("method", ["put", "delete"])
def test_saved_endpoint_without_repository_returns_503(monkeypatch, method):
    monkeypatch.setattr(main, "pg_repo", None)

    response = getattr(client, method)(f"/anomalies/{uuid4()}/saved")

    assert response.status_code == 503


@pytest.mark.parametrize("method", ["put", "delete"])
def test_saved_endpoint_database_error_returns_503(monkeypatch, method):
    """A failing database write is HTTP 503, not a false 404."""
    repo = FakePostgresRepo(error=RuntimeError("connection lost"))
    monkeypatch.setattr(main, "pg_repo", repo)

    response = getattr(client, method)(f"/anomalies/{uuid4()}/saved")

    assert response.status_code == 503
    assert response.json() == {"detail": "Could not update anomaly"}


@pytest.mark.parametrize("method, saved", [("put", True), ("delete", False)])
def test_579_saved_event_endpoint_saves_and_unsaves(
    monkeypatch, method, saved
):
    """A normal event is saved and unsaved like an anomaly."""
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)
    event_id = uuid4()

    response = getattr(client, method)(f"/events/{event_id}/saved")

    assert response.status_code == 204
    assert response.content == b""
    assert repo.event_saved_call == (event_id, saved)


@pytest.mark.parametrize(
    "method, state", [("put", "saved"), ("delete", "unsaved")]
)
def test_579_saved_event_endpoint_logs_the_change(
    monkeypatch, caplog, method, state
):
    caplog.set_level("INFO")
    monkeypatch.setattr(main, "pg_repo", FakePostgresRepo())
    event_id = uuid4()

    getattr(client, method)(f"/events/{event_id}/saved")

    assert f"Event {event_id} saved status updated to {state}" in caplog.text


@pytest.mark.parametrize("method", ["put", "delete"])
@pytest.mark.parametrize(
    "result, status", [("unknown", 404), ("has_anomaly", 409)]
)
def test_579_saved_event_endpoint_refuses_without_a_change(
    monkeypatch, caplog, method, result, status
):
    """An unknown event is 404; an event with an anomaly is 409, as it
    is saved as its anomaly. Neither is logged as a change."""
    caplog.set_level("INFO")
    repo = FakePostgresRepo()
    repo.event_save_result = result
    monkeypatch.setattr(main, "pg_repo", repo)

    response = getattr(client, method)(f"/events/{uuid4()}/saved")

    assert response.status_code == status
    assert "saved status updated" not in caplog.text


@pytest.mark.parametrize("method", ["put", "delete"])
def test_579_saved_event_endpoint_without_repository_returns_503(
    monkeypatch, method
):
    monkeypatch.setattr(main, "pg_repo", None)

    response = getattr(client, method)(f"/events/{uuid4()}/saved")

    assert response.status_code == 503


@pytest.mark.parametrize("method", ["put", "delete"])
def test_579_saved_event_endpoint_database_error_returns_503(
    monkeypatch, method
):
    repo = FakePostgresRepo(error=RuntimeError("connection lost"))
    monkeypatch.setattr(main, "pg_repo", repo)

    response = getattr(client, method)(f"/events/{uuid4()}/saved")

    assert response.status_code == 503
    assert response.json() == {"detail": "Could not update event"}


@pytest.mark.parametrize("method, normal", [("put", True), ("delete", False)])
def test_normal_event_endpoint_marks_and_unmarks(
    monkeypatch, caplog, method, normal
):
    """An anomalous event is marked as normal, and as an anomaly
    again."""
    caplog.set_level("INFO")
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)
    event_id = uuid4()

    response = getattr(client, method)(f"/events/{event_id}/normal")

    assert response.status_code == 204
    assert response.content == b""
    assert repo.event_normal_call == (event_id, normal)
    state = "normal" if normal else "an anomaly again"
    assert f"Event {event_id} marked as {state}" in caplog.text


@pytest.mark.parametrize("method", ["put", "delete"])
@pytest.mark.parametrize(
    "result, status", [("unknown", 404), ("no_anomaly", 409)]
)
def test_normal_event_endpoint_refuses_without_a_change(
    monkeypatch, caplog, method, result, status
):
    """An unknown event is 404; an event without an anomaly row has
    nothing to mark (409). Neither is logged as a change."""
    caplog.set_level("INFO")
    repo = FakePostgresRepo()
    repo.event_normal_result = result
    monkeypatch.setattr(main, "pg_repo", repo)

    response = getattr(client, method)(f"/events/{uuid4()}/normal")

    assert response.status_code == status
    assert "marked as" not in caplog.text


@pytest.mark.parametrize("method", ["put", "delete"])
def test_normal_event_endpoint_without_repository_returns_503(
    monkeypatch, method
):
    monkeypatch.setattr(main, "pg_repo", None)

    response = getattr(client, method)(f"/events/{uuid4()}/normal")

    assert response.status_code == 503


@pytest.mark.parametrize("method", ["put", "delete"])
def test_normal_event_endpoint_database_error_returns_503(monkeypatch, method):
    repo = FakePostgresRepo(error=RuntimeError("connection lost"))
    monkeypatch.setattr(main, "pg_repo", repo)

    response = getattr(client, method)(f"/events/{uuid4()}/normal")

    assert response.status_code == 503
    assert response.json() == {"detail": "Could not update event"}


def test_cors_rejects_cross_origin_writes_from_unlisted_origins():
    response = client.options(
        f"/anomalies/{uuid4()}/saved",
        headers={
            "Origin": "https://evil.example",
            "Access-Control-Request-Method": "DELETE",
        },
    )

    assert "access-control-allow-origin" not in response.headers


@pytest.mark.parametrize(
    "origin",
    ["https://evil.example", "http://localhost:8080"],
    ids=["hostile-site", "formerly-allowed"],
)
def test_api_allows_no_cross_origin_reads(origin):
    """The dashboard uses same-origin /api, so no origin may read."""
    response = client.get("/health", headers={"Origin": origin})

    assert response.status_code == 200
    assert "access-control-allow-origin" not in response.headers


class TouchRecorder:
    """Stands in for a dependency and records every use of it."""

    def __init__(self, name, touched):
        self._name = name
        self._touched = touched

    def __getattr__(self, attribute):
        self._touched.append(f"{self._name}.{attribute}")
        return TouchRecorder(f"{self._name}.{attribute}", self._touched)

    def __call__(self, *args, **kwargs):
        return self


@pytest.fixture
def recorded_dependencies(monkeypatch):
    """Every dependency the body-less POST endpoints use, recorded."""
    touched = []
    for name in (
        "pg_repo",
        "camera_optics_link",
        "day_summarizer",
        "zone_suggester",
    ):
        monkeypatch.setattr(main, name, TouchRecorder(name, touched))
    monkeypatch.setattr(main.config, "camera_optics_enabled", True)
    return touched


CAMERA_ID = "00000000-0000-0000-0000-0000000000c2"


@pytest.mark.parametrize(
    "path",
    [
        "/day-summary?date=2026-12-01",
        f"/cameras/{CAMERA_ID}/zones/suggestions",
        f"/cameras/{CAMERA_ID}/optics/autofocus",
        f"/cameras/{CAMERA_ID}/optics/reset-focus",
        f"/cameras/{CAMERA_ID}/zones/checked",
    ],
    ids=[
        "day-summary",
        "zone-suggestions",
        "autofocus",
        "reset-focus",
        "zones-checked",
    ],
)
def test_body_less_post_from_another_site_is_refused(
    recorded_dependencies, path
):
    """A form on another site cannot use the AI, camera or check."""
    response = client.post(path, headers={"Origin": "https://evil.example"})

    assert response.status_code == 403
    assert recorded_dependencies == []


@pytest.mark.parametrize("method", ["post", "put", "patch", "delete"])
@pytest.mark.parametrize(
    "origin",
    [
        "https://evil.example",
        "https://testserver.evil.example",
        "http://evil.testserver",
        "null",
        "http://[",
    ],
)
def test_write_from_another_host_is_refused(monkeypatch, method, origin):
    """Every unsafe method gets the WebSockets' Origin check."""
    repo = FakePostgresRepo(make_anomaly())
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.request(
        method.upper(),
        f"/anomalies/{uuid4()}/saved",
        headers={"Origin": origin},
    )

    assert response.status_code == 403
    assert response.json() == {"detail": "Cross-site request"}
    assert not hasattr(repo, "saved_call")


@pytest.mark.parametrize(
    "headers",
    [
        {"Origin": "http://testserver"},
        # nginx forwards $host, so Part 3 sees no port.
        {"Origin": "http://testserver:8080"},
        {"Origin": "https://TESTSERVER"},
        # curl, scripts and tests send no Origin.
        {},
    ],
    ids=[
        "same-host",
        "same-host-other-port",
        "same-host-upper-case",
        "no-origin",
    ],
)
def test_write_from_the_dashboard_or_without_origin_is_accepted(
    monkeypatch, headers
):
    anomaly = make_anomaly()
    repo = FakePostgresRepo(anomaly)
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.put(
        f"/anomalies/{anomaly.anomaly_id}/saved", headers=headers
    )

    assert response.status_code == 204
    assert repo.saved_call == (anomaly.anomaly_id, True)


def test_read_from_another_host_is_not_refused(monkeypatch):
    """Only writes are refused; CORS hides the answer to a GET."""
    anomaly = make_anomaly()
    monkeypatch.setattr(main, "pg_repo", FakePostgresRepo(anomaly))

    response = client.get(
        f"/anomalies/{anomaly.anomaly_id}",
        headers={"Origin": "https://evil.example"},
    )

    assert response.status_code == 200
    assert "access-control-allow-origin" not in response.headers


@pytest.mark.parametrize("offset", [-1, "abc"])
def test_get_anomalies_rejects_invalid_offset(monkeypatch, offset):
    """An offset below 0 or not a number is rejected with HTTP 422."""
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get("/anomalies", params={"offset": offset})

    assert response.status_code == 422
    assert repo.offset is None


@pytest.mark.parametrize("anomaly_id", ["3", "not-a-uuid"])
def test_get_anomaly_rejects_id_that_is_not_a_uuid(monkeypatch, anomaly_id):
    """An anomaly ID that is not a UUID is rejected with HTTP 422."""
    monkeypatch.setattr(main, "pg_repo", FakePostgresRepo(make_anomaly()))

    response = client.get(f"/anomalies/{anomaly_id}")

    assert response.status_code == 422


def test_get_anomaly_serializes_ids_as_strings(monkeypatch):
    """UUIDs reach the frontend as plain strings in the JSON."""
    anomaly = make_anomaly()
    monkeypatch.setattr(main, "pg_repo", FakePostgresRepo(anomaly))

    response = client.get(f"/anomalies/{anomaly.anomaly_id}")

    assert response.status_code == 200
    assert response.json()["anomaly_id"] == str(anomaly.anomaly_id)


def test_unknown_anomaly_id_returns_404_over_http(monkeypatch):
    """The detail view relies on the HTTP status being 404, not 500."""
    monkeypatch.setattr(main, "pg_repo", FakePostgresRepo(None))

    response = client.get(f"/anomalies/{uuid4()}")

    assert response.status_code == 404
    assert response.json() == {"detail": "Anomaly not found"}


def test_u2_11_02_anomaly_record_accepts_null_baseline_id():
    """Boolean anomalies do not require a baseline."""
    anomaly = make_anomaly(baseline_id=None, anomaly_type="bag_handover")
    assert anomaly.baseline_id is None
    data = anomaly.model_dump(mode="json")
    assert data["baseline_id"] is None


def test_u3_02_03_detail_endpoint_returns_supporting_data(monkeypatch):
    """The detail view reads the supporting data from this response."""
    anomaly = AnomalyDetail(
        **make_anomaly(event_type="Stationary object").model_dump(),
        event_start=datetime(2026, 9, 20, 20, 8, tzinfo=timezone.utc),
        event_end=datetime(2026, 9, 20, 20, 9, 15, tzinfo=timezone.utc),
        metrics=[
            EventMetric(name="stationary_duration", value=82.0, unit="seconds")
        ],
        object_types=["human"],
        attributes={"position": {"x": 0.45, "y": 0.67}},
        tracks=[EventTrack(role="subject", object_type="human", track_id="t")],
    )
    monkeypatch.setattr(main, "pg_repo", FakePostgresRepo(anomaly))

    body = client.get(f"/anomalies/{anomaly.anomaly_id}").json()

    assert body["explanation"] == anomaly.explanation
    assert body["observed_value"] == anomaly.observed_value
    assert body["threshold_value"] == anomaly.threshold_value
    assert body["event_type"] == "Stationary object"
    assert body["metrics"] == [
        {"name": "stationary_duration", "value": 82.0, "unit": "seconds"}
    ]
    assert body["object_types"] == ["human"]
    assert body["attributes"] == {"position": {"x": 0.45, "y": 0.67}}
    assert body["tracks"] == [
        {"role": "subject", "object_type": "human", "track_id": "t"}
    ]


# --------------------------------------------------------------------
# U3-04-02 — Filter anomalies using optional query parameters
# --------------------------------------------------------------------


@pytest.mark.parametrize(
    "parameter,value,expected",
    [
        (
            "camera_id",
            str(UUID("00000000-0000-0000-0000-000000000001")),
            UUID("00000000-0000-0000-0000-000000000001"),
        ),
        ("location", "Main entrance", "Main entrance"),
        ("event_type_id", "2", 2),
        ("anomaly_type", "unusually_long_duration", "unusually_long_duration"),
        (
            "zone_id",
            str(UUID("00000000-0000-0000-0000-0000000000a1")),
            UUID("00000000-0000-0000-0000-0000000000a1"),
        ),
    ],
)
def test_u3_04_02_individual_filter_passed_to_repository(
    monkeypatch, parameter, value, expected
):
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get("/anomalies", params={parameter: value})

    assert response.status_code == 200
    assert repo.filters[parameter] == expected


def test_u3_04_02_multiple_filters_passed_together(monkeypatch):
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    camera_id = uuid4()

    response = client.get(
        "/anomalies",
        params={
            "camera_id": str(camera_id),
            "location": "Main entrance",
            "anomaly_type": "unusually_long_duration",
        },
    )

    assert response.status_code == 200
    assert repo.filters["camera_id"] == camera_id
    assert repo.filters["location"] == "Main entrance"
    assert repo.filters["anomaly_type"] == "unusually_long_duration"


def test_u3_04_02_time_range_crossing_midnight(monkeypatch):
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(
        "/anomalies",
        params={
            "start_time": "2026-11-04T23:00:00Z",
            "end_time": "2026-11-05T02:00:00Z",
        },
    )

    assert response.status_code == 200
    assert repo.filters["start_time"] == datetime(
        2026, 11, 4, 23, tzinfo=timezone.utc
    )
    assert repo.filters["end_time"] == datetime(
        2026, 11, 5, 2, tzinfo=timezone.utc
    )


def test_u3_04_02_reversed_time_range_returns_422(monkeypatch):
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(
        "/anomalies",
        params={
            "start_time": "2026-11-05T02:00:00Z",
            "end_time": "2026-11-04T23:00:00Z",
        },
    )

    assert response.status_code == 422
    assert repo.filters == {}


# --------------------------------------------------------------------
# U3-04-03 — Available filter options endpoint
# --------------------------------------------------------------------


def test_u3_04_03_filter_options_endpoint_returns_data(monkeypatch):
    monkeypatch.setattr(main, "pg_repo", FakePostgresRepo())

    response = client.get("/anomalies/filter-options")

    assert response.status_code == 200
    assert response.json() == {
        "cameras": [],
        "zones": [],
        "locations": [],
        "event_types": [],
        "anomaly_types": [],
    }


def test_u3_04_01_filter_options_take_the_selected_filters(monkeypatch):
    """The camera, zone and event type narrow the other options."""
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(
        "/anomalies/filter-options",
        params={
            "camera_id": "00000000-0000-0000-0000-0000000000c1",
            "zone_id": "00000000-0000-0000-0000-0000000000a1",
            "event_type_id": "1",
            "location": "Office",
        },
    )

    assert response.status_code == 200
    assert repo.selected == {
        "camera_id": UUID("00000000-0000-0000-0000-0000000000c1"),
        "zone_id": UUID("00000000-0000-0000-0000-0000000000a1"),
        "event_type_id": 1,
        "location": "Office",
        # The Event log asks for all anomalies' options, not saved only.
        "saved": False,
        "refresh": False,
    }


@pytest.mark.parametrize(
    "path", ["/anomalies/filter-options", "/events/filter-options"]
)
def test_u3_04_01_filter_options_pass_refresh(monkeypatch, path):
    """A link asks for options read again, not reused."""
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    assert client.get(path).status_code == 200
    assert repo.selected["refresh"] is False
    assert client.get(path, params={"refresh": "true"}).status_code == 200
    assert repo.selected["refresh"] is True


def test_u3_04_03_filter_options_database_error_returns_503(monkeypatch):
    repo = FakePostgresRepo(error=RuntimeError("database unavailable"))
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get("/anomalies/filter-options")

    assert response.status_code == 503
    assert response.json() == {
        "detail": "Could not load anomaly filter options"
    }


@pytest.mark.parametrize(
    "start,end", [("09:00", "17:00"), ("22:00", "06:00"), ("12:00", "12:00")]
)
def test_u3_04_02_daily_times_with_and_without_other_filters(
    monkeypatch, start, end
):
    from datetime import time

    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)
    for extra in (
        {},
        {
            "start_time": "2026-03-28T00:00:00Z",
            "end_time": "2026-03-30T23:59:59Z",
            "camera_id": "00000000-0000-0000-0000-0000000000c1",
            "location": "Entrance",
            "event_type_id": "2",
            "anomaly_type": "frequency",
            "saved": "true",
            "limit": "7",
            "offset": "14",
        },
    ):
        response = client.get(
            "/anomalies",
            params={
                "start_time_of_day": start,
                "end_time_of_day": end,
                **extra,
            },
        )
        assert response.status_code == 200
        assert repo.filters["start_time_of_day"] == time.fromisoformat(start)
        assert repo.filters["end_time_of_day"] == time.fromisoformat(end)
        if extra:
            assert repo.filters["location"] == "Entrance"
            assert repo.filters["event_type_id"] == 2
            assert repo.filters["saved"] is True
            assert repo.limit == 7
            assert repo.offset == 14


@pytest.mark.parametrize(
    "params",
    [
        {"start_time_of_day": "09:00"},
        {"end_time_of_day": "17:00"},
        *[
            {"start_time_of_day": value, "end_time_of_day": "17:00"}
            for value in (
                "",
                "9:00",
                "24:00",
                "12:60",
                "09:00:00",
                "09:00Z",
                "garbage",
            )
        ],
        {"start_time_of_day": "09:00", "end_time_of_day": "25:00"},
    ],
)
def test_u3_04_02_invalid_daily_times_rejected(monkeypatch, params):
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)
    assert client.get("/anomalies", params=params).status_code == 422
    assert repo.filters == {}


# --------------------------------------------------------------------
# T3-16 — Anomaly counts per hour
# --------------------------------------------------------------------

HOURLY = "/anomalies/hourly-counts"


def test_u3_16_01_hourly_counts_for_the_selected_date(monkeypatch):
    repo = FakePostgresRepo()
    repo.hourly_counts = [
        AnomalyHourlyCount(
            hour=hour,
            count=4 if hour == 14 else 0,
            high=1 if hour == 14 else 0,
            medium=2 if hour == 14 else 0,
            low=1 if hour == 14 else 0,
        )
        for hour in range(24)
    ]
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(HOURLY, params={"date": "2026-11-09"})

    assert response.status_code == 200
    assert repo.day == date(2026, 11, 9)
    # Each hour also gives its anomalies per severity.
    assert response.json()[14] == {
        "hour": 14,
        "count": 4,
        "high": 1,
        "medium": 2,
        "low": 1,
    }
    assert response.json()[13] == {
        "hour": 13,
        "count": 0,
        "high": 0,
        "medium": 0,
        "low": 0,
    }


def test_u3_16_03_hourly_counts_pass_all_active_filters(monkeypatch):
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(
        HOURLY,
        params={
            "date": "2026-11-09",
            "camera_id": "00000000-0000-0000-0000-0000000000c1",
            "location": "Entrance",
            "event_type_id": "2",
            "anomaly_type": "frequency",
            "start_time": "2026-11-01T00:00:00Z",
            "end_time": "2026-11-30T23:59:59Z",
            "start_time_of_day": "22:00",
            "end_time_of_day": "06:00",
            "zone_id": "00000000-0000-0000-0000-0000000000a1",
        },
    )

    assert response.status_code == 200
    assert repo.filters == {
        "camera_id": UUID("00000000-0000-0000-0000-0000000000c1"),
        "location": "Entrance",
        "event_type_id": 2,
        "anomaly_type": "frequency",
        "start_time": datetime(2026, 11, 1, tzinfo=timezone.utc),
        "end_time": datetime(2026, 11, 30, 23, 59, 59, tzinfo=timezone.utc),
        "start_time_of_day": time(22),
        "end_time_of_day": time(6),
        "zone_id": UUID("00000000-0000-0000-0000-0000000000a1"),
    }


@pytest.mark.parametrize(
    "params",
    [{}, {"date": ""}, {"date": "2026-13-01"}, {"date": "garbage"}],
    ids=["missing", "empty", "no-such-month", "garbage"],
)
def test_hourly_counts_missing_or_invalid_date_returns_422(
    monkeypatch, params
):
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    assert client.get(HOURLY, params=params).status_code == 422
    assert repo.day is None


@pytest.mark.parametrize(
    "params",
    [
        {"start_time_of_day": "09:00"},
        {"start_time_of_day": "24:00", "end_time_of_day": "17:00"},
        {
            "start_time": "2026-11-09T12:00:00Z",
            "end_time": "2026-11-09T11:00:00Z",
        },
    ],
    ids=["half-daily-range", "invalid-time-of-day", "reversed-range"],
)
def test_hourly_counts_reject_invalid_filters_like_anomalies(
    monkeypatch, params
):
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(HOURLY, params={"date": "2026-11-09", **params})

    assert response.status_code == 422
    assert repo.day is None


# --------------------------------------------------------------------
# T3-19 — Number of anomalies matching the filters
# --------------------------------------------------------------------

COUNT = "/anomalies/count"

NO_FILTERS = {
    "camera_id": None,
    "location": None,
    "event_type_id": None,
    "anomaly_type": None,
    "start_time": None,
    "end_time": None,
    "saved": None,
    "start_time_of_day": None,
    "end_time_of_day": None,
    "zone_id": None,
}


def test_u3_19_01_count_without_filters(monkeypatch):
    """Without filters, every anomaly is counted, not only one page."""
    repo = FakePostgresRepo()
    repo.total = 1234
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(COUNT)

    assert response.status_code == 200
    assert response.json() == {"total": 1234}
    assert repo.filters == NO_FILTERS


def test_u3_19_01_count_matches_active_filters(monkeypatch):
    """Every filter of GET /anomalies reaches the count."""
    repo = FakePostgresRepo()
    repo.total = 7
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(
        COUNT,
        params={
            "camera_id": "00000000-0000-0000-0000-0000000000c1",
            "location": "Entrance",
            "event_type_id": "2",
            "anomaly_type": "frequency",
            "start_time": "2026-11-01T00:00:00Z",
            "end_time": "2026-11-30T23:59:59Z",
            "start_time_of_day": "22:00",
            "end_time_of_day": "06:00",
            "zone_id": "00000000-0000-0000-0000-0000000000a1",
        },
    )

    assert response.status_code == 200
    assert response.json() == {"total": 7}
    assert repo.filters == {
        **NO_FILTERS,
        "camera_id": UUID("00000000-0000-0000-0000-0000000000c1"),
        "location": "Entrance",
        "event_type_id": 2,
        "anomaly_type": "frequency",
        "start_time": datetime(2026, 11, 1, tzinfo=timezone.utc),
        "end_time": datetime(2026, 11, 30, 23, 59, 59, tzinfo=timezone.utc),
        "start_time_of_day": time(22),
        "end_time_of_day": time(6),
        "zone_id": UUID("00000000-0000-0000-0000-0000000000a1"),
    }


@pytest.mark.parametrize(
    "params, expected",
    [
        (
            {"camera_id": "00000000-0000-0000-0000-0000000000c1"},
            {"camera_id": UUID("00000000-0000-0000-0000-0000000000c1")},
        ),
        ({"location": "Entrance"}, {"location": "Entrance"}),
        ({"event_type_id": "2"}, {"event_type_id": 2}),
        ({"anomaly_type": "frequency"}, {"anomaly_type": "frequency"}),
        (
            {"start_time": "2026-11-01T00:00:00Z"},
            {"start_time": datetime(2026, 11, 1, tzinfo=timezone.utc)},
        ),
        (
            {"end_time": "2026-11-30T00:00:00Z"},
            {"end_time": datetime(2026, 11, 30, tzinfo=timezone.utc)},
        ),
        (
            {"start_time_of_day": "08:00", "end_time_of_day": "17:00"},
            {"start_time_of_day": time(8), "end_time_of_day": time(17)},
        ),
        (
            {"zone_id": "00000000-0000-0000-0000-0000000000a1"},
            {"zone_id": UUID("00000000-0000-0000-0000-0000000000a1")},
        ),
    ],
    ids=[
        "camera",
        "location",
        "event-type",
        "anomaly-type",
        "start",
        "end",
        "time-of-day",
        "zone",
    ],
)
def test_u3_19_02_each_filter_reaches_the_count(monkeypatch, params, expected):
    """One filter at a time; the others stay unset."""
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(COUNT, params=params)

    assert response.status_code == 200
    assert repo.filters == {**NO_FILTERS, **expected}


@pytest.mark.parametrize(
    "params",
    [
        {},
        {
            "camera_id": "00000000-0000-0000-0000-0000000000c1",
            "anomaly_type": "frequency",
        },
    ],
    ids=["saved-only", "saved-with-filters"],
)
def test_u3_19_01_saved_counts_only_saved_anomalies(monkeypatch, params):
    """saved=true counts saved anomalies, also together with filters."""
    repo = FakePostgresRepo()
    repo.total = 3
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(COUNT, params={"saved": "true", **params})

    assert response.status_code == 200
    assert response.json() == {"total": 3}
    assert repo.filters["saved"] is True
    for name in params:
        assert repo.filters[name] is not None


def test_u3_19_01_no_matches_counts_zero(monkeypatch):
    """No matching anomalies is a total of 0, not an error."""
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(COUNT, params={"location": "Nowhere"})

    assert response.status_code == 200
    assert response.json() == {"total": 0}


@pytest.mark.parametrize(
    "params",
    [
        {"start_time_of_day": "09:00"},
        {"start_time_of_day": "24:00", "end_time_of_day": "17:00"},
        {
            "start_time": "2026-11-09T12:00:00Z",
            "end_time": "2026-11-09T11:00:00Z",
        },
        {"camera_id": "not-a-uuid"},
        {"event_type_id": "two"},
        {"saved": "maybe"},
    ],
    ids=[
        "half-daily-range",
        "invalid-time-of-day",
        "reversed-range",
        "camera-not-uuid",
        "event-type-not-int",
        "saved-not-bool",
    ],
)
def test_count_rejects_invalid_filters_like_anomalies(monkeypatch, params):
    """Invalid filters give 422 with the message of GET /anomalies."""
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(COUNT, params=params)
    anomalies_response = client.get("/anomalies", params=params)

    assert response.status_code == 422
    assert response.json() == anomalies_response.json()
    assert not repo.counted


def make_event(**overrides) -> EventRecord:
    """An evaluated event (normal by default) for T3-26 tests."""
    fields = dict(
        event_id=uuid4(),
        is_anomaly=False,
        occurred_at=datetime(2026, 9, 20, 20, 9, 15, tzinfo=timezone.utc),
        anomaly_id=None,
        baseline_id=None,
        anomaly_type=None,
        observed_value=None,
        threshold_value=None,
        score=None,
        score_method=None,
        rule_version=None,
        explanation=None,
        detected_at=None,
        saved=False,
        saved_at=None,
        camera_id=uuid4(),
        channel_id="1",
        event_type="Stationary object",
        object_type="human",
        track_id="axis-1002",
    )
    fields.update(overrides)
    return EventRecord(**fields)


def test_u3_26_01_get_events_returns_anomalies_and_normal_events(monkeypatch):
    """GET /events returns both anomalous and normal events."""
    anomaly_event = make_event(
        is_anomaly=True,
        anomaly_id=uuid4(),
        anomaly_type="unusually_long_duration",
        observed_value=45.0,
        score=0.97,
        score_method="percentile",
        rule_version="v1",
        explanation="Person stationary for 45 s",
        detected_at=datetime(2026, 9, 20, 20, 10, 0, tzinfo=timezone.utc),
    )
    normal_event = make_event()
    repo = FakePostgresRepo(events=[anomaly_event, normal_event])
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get("/events", params={"limit": 25, "offset": 5})

    assert response.status_code == 200
    body = response.json()
    assert len(body) == 2
    assert body[0]["is_anomaly"] is True
    assert body[0]["anomaly_id"] == str(anomaly_event.anomaly_id)
    assert body[1]["is_anomaly"] is False
    assert body[1]["anomaly_id"] is None
    assert body[1]["score"] is None
    assert repo.limit == 25
    assert repo.offset == 5


def test_u3_26_01_get_event_normal_and_not_found(monkeypatch):
    """GET /events/{id} returns normal details and 404 on miss."""
    event = EventDetail(
        **make_event(
            event_id=UUID("00000000-0000-0000-0000-000000000202")
        ).model_dump(),
        event_start=datetime(2026, 9, 20, 20, 9, 0, tzinfo=timezone.utc),
        event_end=datetime(2026, 9, 20, 20, 9, 15, tzinfo=timezone.utc),
        metrics=[EventMetric(name="top_speed", value=1.2, unit="units_per_s")],
        object_types=["human"],
        attributes={"position": {"x": 0.4, "y": 0.6}},
        tracks=[
            EventTrack(role="subject", object_type="human", track_id="t1")
        ],
    )
    repo = FakePostgresRepo(event=event)
    monkeypatch.setattr(main, "pg_repo", repo)

    ok = client.get(f"/events/{event.event_id}")
    assert ok.status_code == 200
    assert ok.json()["event_id"] == str(event.event_id)
    assert ok.json()["anomaly_id"] is None
    assert ok.json()["metrics"][0]["name"] == "top_speed"

    repo.event = None
    missing = client.get(f"/events/{uuid4()}")
    assert missing.status_code == 404
    assert missing.json()["detail"] == "Event not found"


def test_u3_26_01_event_count_hourly_counts_and_filter_options(monkeypatch):
    """Count, hourly counts, options, and 503 readiness for /events."""
    repo = FakePostgresRepo()
    repo.total = 7
    repo.hourly_counts = [HourlyCount(hour=9, count=4)]
    monkeypatch.setattr(main, "pg_repo", repo)

    count_res = client.get("/events/count", params={"channel": "1"})
    hourly_res = client.get(
        "/events/hourly-counts", params={"date": "2026-11-20"}
    )
    options_res = client.get("/events/filter-options")

    assert count_res.status_code == 200
    assert count_res.json() == {"total": 7}
    assert hourly_res.status_code == 200
    assert hourly_res.json() == [{"hour": 9, "count": 4}]
    assert options_res.status_code == 200
    assert set(options_res.json()) == {
        "cameras",
        "zones",
        "locations",
        "event_types",
        "anomaly_types",
    }

    monkeypatch.setattr(main, "pg_repo", None)
    for path in (
        "/events",
        "/events/count",
        "/events/hourly-counts?date=2026-11-20",
        "/events/filter-options",
        f"/events/{uuid4()}",
    ):
        assert client.get(path).status_code == 503


# --------------------------------------------------------------------
# A time range with and without a time zone is 422, not 500
# --------------------------------------------------------------------

TIME_RANGE_PATHS = [
    "/anomalies",
    "/anomalies/count",
    "/anomalies/hourly-counts",
    "/events",
    "/events/count",
    "/events/hourly-counts",
]


def time_range(start, end):
    # The hourly counts need a date; the other paths ignore it.
    return {"date": "2026-12-01", "start_time": start, "end_time": end}


@pytest.mark.parametrize("path", TIME_RANGE_PATHS)
@pytest.mark.parametrize(
    "start, end",
    [
        ("2026-12-01T10:00:00Z", "2026-12-01T12:00:00"),
        ("2026-12-01T10:00:00", "2026-12-01T12:00:00+01:00"),
    ],
)
def test_a_time_range_with_and_without_a_time_zone_returns_422(
    monkeypatch, path, start, end
):
    # Arrange
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    # Act
    response = client.get(path, params=time_range(start, end))

    # Assert
    assert response.status_code == 422
    assert response.json()["detail"] == (
        "start_time and end_time must both have a time zone or both have none"
    )
    assert repo.filters == {}


@pytest.mark.parametrize("path", TIME_RANGE_PATHS)
@pytest.mark.parametrize(
    "start, end",
    [
        ("2026-12-01T10:00:00", "2026-12-01T12:00:00"),
        ("2026-12-01T10:00:00Z", "2026-12-01T12:00:00+01:00"),
    ],
)
def test_a_time_range_both_with_or_both_without_a_time_zone_is_accepted(
    monkeypatch, path, start, end
):
    # Arrange
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    # Act
    response = client.get(path, params=time_range(start, end))

    # Assert
    assert response.status_code == 200
    assert repo.filters["start_time"] == datetime.fromisoformat(
        start.replace("Z", "+00:00")
    )


# --------------------------------------------------------------------
# An event_type_id that does not fit a smallint is 422, not 503
# --------------------------------------------------------------------

EVENT_TYPE_PATHS = TIME_RANGE_PATHS + [
    "/anomalies/filter-options",
    "/events/filter-options",
]


@pytest.mark.parametrize("path", EVENT_TYPE_PATHS)
@pytest.mark.parametrize("event_type_id", [-1, 32768, 40000])
def test_an_event_type_id_outside_0_to_32767_returns_422(
    monkeypatch, path, event_type_id
):
    # Arrange
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    # Act
    response = client.get(
        path, params={"date": "2026-12-01", "event_type_id": event_type_id}
    )

    # Assert
    assert response.status_code == 422
    assert response.json()["detail"][0]["loc"] == ["query", "event_type_id"]
    assert repo.filters == {} and not hasattr(repo, "selected")


@pytest.mark.parametrize("path", EVENT_TYPE_PATHS)
@pytest.mark.parametrize("event_type_id", [0, 32767])
def test_an_event_type_id_from_0_to_32767_is_accepted(
    monkeypatch, path, event_type_id
):
    # Arrange
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    # Act
    response = client.get(
        path, params={"date": "2026-12-01", "event_type_id": event_type_id}
    )

    # Assert
    assert response.status_code == 200
    passed = repo.filters if "filter-options" not in path else repo.selected
    assert passed["event_type_id"] == event_type_id
