"""Tests for anomaly comment endpoints and repository behaviour."""

import asyncio
from datetime import datetime, timezone
from unittest.mock import AsyncMock
from uuid import uuid4

import pytest
from fastapi.testclient import TestClient

import main
from domain.models import AnomalyComment
from repositories.postgres_repo import PostgresRepo


ANOMALY_ID = uuid4()
COMMENT_ID = uuid4()
CREATED_AT = datetime(2026, 11, 10, 14, 30, tzinfo=timezone.utc)


def stored_comment(text="A useful note"):
    return AnomalyComment(
        comment_id=COMMENT_ID, text=text, created_at=CREATED_AT
    )


@pytest.fixture
def api(monkeypatch):
    repo = AsyncMock()
    repo.get_comments.return_value = []
    repo.add_comment.return_value = stored_comment()
    monkeypatch.setattr(main, "pg_repo", repo)
    return TestClient(main.app), repo


def url():
    return f"/anomalies/{ANOMALY_ID}/comments"


def test_u3_07_04_get_comments_empty(api):
    client, repo = api
    response = client.get(url())
    assert response.status_code == 200
    assert response.json() == []
    repo.get_comments.assert_awaited_once_with(ANOMALY_ID)


def test_u3_07_04_get_comments_ordered_response(api):
    client, repo = api

    second_id = uuid4()
    second_created_at = datetime(2026, 11, 10, 15, 45, tzinfo=timezone.utc)

    repo.get_comments.return_value = [
        stored_comment("First"),
        AnomalyComment(
            comment_id=second_id,
            text="Second",
            created_at=second_created_at,
        ),
    ]

    response = client.get(url())

    assert response.status_code == 200

    notes = response.json()
    assert len(notes) == 2
    assert [note["text"] for note in notes] == ["First", "Second"]
    assert [note["comment_id"] for note in notes] == [
        str(COMMENT_ID),
        str(second_id),
    ]
    assert [note["created_at"] for note in notes] == [
        CREATED_AT.isoformat().replace("+00:00", "Z"),
        second_created_at.isoformat().replace("+00:00", "Z"),
    ]

    repo.get_comments.assert_awaited_once_with(ANOMALY_ID)


def test_u3_07_01_post_comment_created(api):
    client, repo = api
    response = client.post(url(), json={"text": "A useful note"})

    assert response.status_code == 201
    assert response.json()["text"] == "A useful note"
    assert response.json()["comment_id"] == str(COMMENT_ID)
    repo.add_comment.assert_awaited_once_with(ANOMALY_ID, "A useful note")


def test_u3_07_02_post_comment_returns_creation_timestamp(api):
    client, repo = api
    response = client.post(url(), json={"text": "A useful note"})

    assert response.status_code == 201
    assert response.json()["created_at"] == CREATED_AT.isoformat().replace(
        "+00:00", "Z"
    )
    repo.add_comment.assert_awaited_once_with(ANOMALY_ID, "A useful note")


@pytest.mark.parametrize("text", ["", "   ", "\n\t", "x" * 2001, "\x00"])
def test_post_rejects_invalid_text(api, text):
    client, repo = api
    assert client.post(url(), json={"text": text}).status_code == 422
    repo.add_comment.assert_not_awaited()


def test_post_rejects_missing_text(api):
    client, _ = api
    assert client.post(url(), json={}).status_code == 422


@pytest.mark.parametrize("method", ["get", "post"])
def test_unknown_anomaly(api, method):
    client, repo = api
    repo.get_comments.return_value = None
    repo.add_comment.return_value = None
    response = (
        client.get(url())
        if method == "get"
        else client.post(url(), json={"text": "Hello"})
    )
    assert response.status_code == 404


@pytest.mark.parametrize("method", ["get", "post"])
def test_database_failure(api, method):
    client, repo = api
    repo.get_comments.side_effect = RuntimeError("database unavailable")
    repo.add_comment.side_effect = RuntimeError("database unavailable")
    response = (
        client.get(url())
        if method == "get"
        else client.post(url(), json={"text": "Hello"})
    )
    assert response.status_code == 503


@pytest.mark.parametrize("method", ["get", "post"])
def test_repository_not_ready(monkeypatch, method):
    monkeypatch.setattr(main, "pg_repo", None)
    client = TestClient(main.app)
    response = (
        client.get(url())
        if method == "get"
        else client.post(url(), json={"text": "Hello"})
    )
    assert response.status_code == 503


def test_repository_get_comments_empty_and_unknown():
    async def check():
        pool = AsyncMock()
        repo = PostgresRepo(pool)
        pool.fetchrow.return_value = {"anomaly_id": ANOMALY_ID}
        pool.fetch.return_value = []

        assert await repo.get_comments(ANOMALY_ID) == []
        sql, supplied_id = pool.fetch.call_args.args
        assert "ORDER BY created_at ASC, comment_id ASC" in sql
        assert supplied_id == ANOMALY_ID

        pool.fetchrow.return_value = None
        pool.fetch.reset_mock()
        assert await repo.get_comments(ANOMALY_ID) is None
        pool.fetch.assert_not_awaited()

    asyncio.run(check())


def test_repository_add_comment_and_unknown():
    async def check():
        pool = AsyncMock()
        repo = PostgresRepo(pool)
        pool.fetchrow.return_value = {
            "comment_id": COMMENT_ID,
            "text": "Hello",
            "created_at": CREATED_AT,
        }

        result = await repo.add_comment(ANOMALY_ID, "Hello")
        assert result.text == "Hello"
        assert result.created_at == CREATED_AT

        sql, anomaly_id, text = pool.fetchrow.call_args.args
        assert "INSERT INTO anomaly_comments" in sql
        assert "RETURNING comment_id" in sql
        assert anomaly_id == ANOMALY_ID
        assert text == "Hello"

        pool.fetchrow.return_value = None
        assert await repo.add_comment(ANOMALY_ID, "Hello") is None

    asyncio.run(check())
