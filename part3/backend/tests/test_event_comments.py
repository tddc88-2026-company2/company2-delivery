"""Tests for notes on normal events, as anomalies have them."""

import asyncio
from datetime import datetime, timezone
from unittest.mock import AsyncMock
from uuid import uuid4

import pytest
from fastapi.testclient import TestClient

import main
from domain.models import AnomalyComment
from repositories.postgres_repo import PostgresRepo

EVENT_ID = uuid4()
COMMENT_ID = uuid4()
CREATED_AT = datetime(2026, 12, 3, 14, 30, tzinfo=timezone.utc)


def stored_comment(text="Checked the camera"):
    return AnomalyComment(
        comment_id=COMMENT_ID, text=text, created_at=CREATED_AT
    )


@pytest.fixture
def api(monkeypatch):
    repo = AsyncMock()
    repo.get_event_comments.return_value = []
    repo.add_event_comment.return_value = stored_comment()
    monkeypatch.setattr(main, "pg_repo", repo)
    return TestClient(main.app), repo


def url():
    return f"/events/{EVENT_ID}/comments"


def request(client, method):
    if method == "get":
        return client.get(url())
    return client.post(url(), json={"text": "Hello"})


def test_579_get_event_comments_oldest_first(api):
    client, repo = api
    second_id = uuid4()
    repo.get_event_comments.return_value = [
        stored_comment("First"),
        AnomalyComment(
            comment_id=second_id,
            text="Second",
            created_at=datetime(2026, 12, 3, 15, tzinfo=timezone.utc),
        ),
    ]

    response = client.get(url())

    assert response.status_code == 200
    assert [note["text"] for note in response.json()] == ["First", "Second"]
    repo.get_event_comments.assert_awaited_once_with(EVENT_ID)


def test_579_post_event_comment_returns_it_as_stored(api):
    client, repo = api

    response = client.post(url(), json={"text": "Checked the camera"})

    assert response.status_code == 201
    assert response.json() == {
        "comment_id": str(COMMENT_ID),
        "text": "Checked the camera",
        "created_at": "2026-12-03T14:30:00Z",
    }
    repo.add_event_comment.assert_awaited_once_with(
        EVENT_ID, "Checked the camera"
    )


@pytest.mark.parametrize("text", ["", "   ", "x" * 2001, "\x00"])
def test_579_post_event_comment_rejects_invalid_text(api, text):
    client, repo = api

    assert client.post(url(), json={"text": text}).status_code == 422
    repo.add_event_comment.assert_not_awaited()


@pytest.mark.parametrize("method", ["get", "post"])
@pytest.mark.parametrize(
    "result, status", [("unknown", 404), ("has_anomaly", 409)]
)
def test_579_event_comments_refused(api, method, result, status):
    """An unknown event is 404; an event with an anomaly is 409, as its
    notes are the anomaly's."""
    client, repo = api
    repo.get_event_comments.return_value = result
    repo.add_event_comment.return_value = result

    assert request(client, method).status_code == status


@pytest.mark.parametrize("method", ["get", "post"])
def test_579_event_comments_database_failure(api, method):
    client, repo = api
    repo.get_event_comments.side_effect = RuntimeError("database down")
    repo.add_event_comment.side_effect = RuntimeError("database down")

    assert request(client, method).status_code == 503


@pytest.mark.parametrize("method", ["get", "post"])
def test_579_event_comments_without_repository(monkeypatch, method):
    monkeypatch.setattr(main, "pg_repo", None)

    assert request(TestClient(main.app), method).status_code == 503


def test_579_repository_reads_a_normal_events_notes():
    async def check():
        pool = AsyncMock()
        repo = PostgresRepo(pool)
        pool.fetch.return_value = [
            {
                "has_anomaly": False,
                "comment_id": COMMENT_ID,
                "text": "Hello",
                "created_at": CREATED_AT,
            }
        ]

        [note] = await repo.get_event_comments(EVENT_ID)
        assert note == stored_comment("Hello")
        sql, supplied_id = pool.fetch.call_args.args
        assert supplied_id == EVENT_ID
        # Its own notes, and those of the anomalies it was marked as
        # normal from.
        assert "FROM event_comments" in sql
        assert "FROM anomaly_comments ac" in sql
        assert "LEFT JOIN notes c ON NOT t.has_anomaly" in sql
        assert "ORDER BY c.created_at ASC, c.comment_id ASC" in sql

    asyncio.run(check())


@pytest.mark.parametrize(
    "rows, result",
    [
        # The event exists without notes: one row without a note.
        (
            [
                {
                    "has_anomaly": False,
                    "comment_id": None,
                    "text": None,
                    "created_at": None,
                }
            ],
            [],
        ),
        ([], "unknown"),
        (
            [
                {
                    "has_anomaly": True,
                    "comment_id": None,
                    "text": None,
                    "created_at": None,
                }
            ],
            "has_anomaly",
        ),
    ],
)
def test_579_repository_event_comments_without_notes(rows, result):
    async def check():
        pool = AsyncMock()
        pool.fetch.return_value = rows

        assert await PostgresRepo(pool).get_event_comments(EVENT_ID) == result

    asyncio.run(check())


def test_579_repository_adds_a_note_to_a_normal_event():
    async def check():
        pool = AsyncMock()
        repo = PostgresRepo(pool)
        pool.fetchrow.return_value = {
            "has_anomaly": False,
            "comment_id": COMMENT_ID,
            "text": "Hello",
            "created_at": CREATED_AT,
        }

        assert await repo.add_event_comment(EVENT_ID, "Hello") == (
            stored_comment("Hello")
        )
        sql, supplied_id, text = pool.fetchrow.call_args.args
        assert (supplied_id, text) == (EVENT_ID, "Hello")
        assert "INSERT INTO event_comments" in sql
        # Only an event without an anomaly gets a note.
        assert "WHERE NOT has_anomaly" in sql

    asyncio.run(check())


@pytest.mark.parametrize(
    "row, result",
    [
        (None, "unknown"),
        (
            {
                "has_anomaly": True,
                "comment_id": None,
                "text": None,
                "created_at": None,
            },
            "has_anomaly",
        ),
    ],
)
def test_579_repository_adds_no_note_without_a_normal_event(row, result):
    async def check():
        pool = AsyncMock()
        pool.fetchrow.return_value = row

        assert (
            await PostgresRepo(pool).add_event_comment(EVENT_ID, "Hello")
            == result
        )

    asyncio.run(check())
