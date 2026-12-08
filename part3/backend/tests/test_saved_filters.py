"""Tests for the Saved page's filter options (T3-20, U3-20-06)."""

from uuid import UUID

import pytest
from fastapi.testclient import TestClient

import main
from repositories.postgres_repo import (
    _FILTER_ZONES,
    _SAVED_FILTER_ZONES,
    PostgresRepo,
)
from tests.test_main import FakePostgresRepo
from tests.test_postgres_repo import FakePool

CAMERA_ID = UUID("00000000-0000-0000-0000-0000000000c1")

client = TestClient(main.app)


class FakeFilterPool(FakePool):
    """FakePool that keeps every query it is asked."""

    def __init__(self, rows=None, zones=None):
        super().__init__(rows)
        self.queries = []

    async def fetch(self, query, *args):
        self.queries.append(query)
        return await super().fetch(query, *args)


def test_u3_20_06_saved_filter_options_are_asked_for_saved(monkeypatch):
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    response = client.get(
        "/anomalies/filter-options",
        params={"saved": "true", "camera_id": str(CAMERA_ID)},
    )

    assert response.status_code == 200
    assert repo.selected["saved"] is True
    assert repo.selected["camera_id"] == CAMERA_ID


def test_the_event_log_still_gets_every_option(monkeypatch):
    repo = FakePostgresRepo()
    monkeypatch.setattr(main, "pg_repo", repo)

    client.get("/anomalies/filter-options")

    assert repo.selected["saved"] is False


@pytest.mark.anyio
async def test_u3_20_06_saved_options_come_from_saved_anomalies_only():
    pool = FakeFilterPool(rows=[], zones=[])
    await PostgresRepo(pool).get_anomaly_filter_options(saved=True)

    options_query, zones_query = pool.queries
    assert "JOIN saved_anomalies s ON s.anomaly_id = a.anomaly_id" in (
        options_query
    )
    assert zones_query == _SAVED_FILTER_ZONES
    assert "JOIN saved_anomalies s" in _SAVED_FILTER_ZONES


@pytest.mark.anyio
async def test_579_saved_options_include_saved_normal_events():
    """A saved normal event offers its camera, zone and event type, and
    no anomaly type, as it has none."""
    pool = FakeFilterPool(rows=[], zones=[])
    await PostgresRepo(pool).get_anomaly_filter_options(saved=True)

    options_query, _ = pool.queries
    assert "FROM saved_events se" in options_query
    assert "SELECT se.event_id, NULL::text" in options_query
    assert "JOIN saved_events se ON se.event_id = e.event_id" in (
        _SAVED_FILTER_ZONES
    )


@pytest.mark.anyio
async def test_the_event_log_options_are_not_limited_to_saved():
    pool = FakeFilterPool(rows=[], zones=[])
    await PostgresRepo(pool).get_anomaly_filter_options()

    options_query, zones_query = pool.queries
    assert "saved_anomalies" not in options_query
    assert zones_query == _FILTER_ZONES
