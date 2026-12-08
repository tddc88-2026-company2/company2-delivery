"""Tests for the anomaly WebSocket feed."""

import pytest
from fastapi import WebSocketDisconnect
from fastapi.testclient import TestClient

import main
from anomaly_feed import AnomalyFeed
from tests.test_main import make_anomaly


class SequenceRepo:
    """Returns the next list on each poll, then keeps the last one.

    An Exception in the sequence is raised instead of returned.
    """

    def __init__(self, *polls):
        self.polls = list(polls)
        self.limits = []

    async def get_anomalies(self, limit: int = 50, offset: int = 0):
        self.limits.append(limit)
        result = self.polls.pop(0) if len(self.polls) > 1 else self.polls[0]
        if isinstance(result, Exception):
            raise result
        return result


@pytest.mark.anyio
async def test_first_poll_only_records_existing_anomalies():
    """Anomalies that exist when the feed starts are not pushed."""
    feed = AnomalyFeed(lambda: SequenceRepo([make_anomaly()]))

    assert await feed.poll_once() == []


@pytest.mark.anyio
async def test_poll_returns_new_anomalies_oldest_first():
    """Later polls return only the new anomalies, oldest first."""
    old, newer, newest = make_anomaly(), make_anomaly(), make_anomaly()
    repo = SequenceRepo([old], [newest, newer, old])
    feed = AnomalyFeed(lambda: repo)

    await feed.poll_once()

    assert await feed.poll_once() == [newer, newest]
    assert await feed.poll_once() == []
    assert repo.limits == [50, 50, 50]


@pytest.mark.anyio
async def test_poll_without_repo_returns_nothing():
    """Before the lifespan creates the repository, nothing is pushed."""
    assert await AnomalyFeed(lambda: None).poll_once() == []


def connect(monkeypatch, repo, **kwargs):
    feed = AnomalyFeed(lambda: repo, poll_seconds=0.01)
    monkeypatch.setattr(main, "anomaly_feed", feed)
    client = TestClient(main.app)
    return feed, client.websocket_connect("/ws/anomalies", **kwargs)


def test_websocket_pushes_new_anomaly(monkeypatch):
    """A client receives an anomaly stored after it connected."""
    old, new = make_anomaly(), make_anomaly(explanation="New one")
    _, ws = connect(monkeypatch, SequenceRepo([old], [new, old]))

    with ws:
        message = ws.receive_json()

    assert message["type"] == "anomaly"
    assert message["anomaly"]["anomaly_id"] == str(new.anomaly_id)
    assert message["anomaly"]["explanation"] == "New one"
    assert message["anomaly"]["camera_id"] == str(new.camera_id)


def test_websocket_keeps_polling_after_database_error(monkeypatch):
    """A failed poll is logged and the next poll still pushes."""
    old, new = make_anomaly(), make_anomaly()
    repo = SequenceRepo([old], RuntimeError("db down"), [new, old])
    _, ws = connect(monkeypatch, repo)

    with ws:
        message = ws.receive_json()

    assert message["anomaly"]["anomaly_id"] == str(new.anomaly_id)


def test_websocket_stops_polling_when_last_client_leaves(monkeypatch):
    """Polling stops with the last client and restarts from scratch."""
    old, new = make_anomaly(), make_anomaly()
    repo = SequenceRepo([old], [new, old])
    feed, ws = connect(monkeypatch, repo)

    with ws:
        ws.receive_json()

    assert feed.client_count == 0
    assert feed._task is None
    # A new client must not get anomalies from before it connected.
    assert feed._seen is None


@pytest.mark.parametrize(
    "origin",
    [
        "https://evil.example",
        "https://testserver.evil.example",
        "null",
        "http://[",
    ],
)
def test_websocket_rejects_foreign_origin(monkeypatch, origin):
    """A page on another host is refused before it is accepted."""
    feed, ws = connect(
        monkeypatch, SequenceRepo([make_anomaly()]), headers={"origin": origin}
    )

    with pytest.raises(WebSocketDisconnect) as closed:
        with ws:
            pass

    assert closed.value.code == 1008
    assert feed.client_count == 0
    assert feed._task is None


@pytest.mark.parametrize(
    "origin",
    [
        "http://testserver",
        # nginx forwards $host, so Part 3 sees no port.
        "http://testserver:8080",
        "https://TESTSERVER",
    ],
)
def test_websocket_accepts_origin_on_same_host(monkeypatch, origin):
    """The dashboard connects, whichever port it is served on."""
    old, new = make_anomaly(), make_anomaly()
    _, ws = connect(
        monkeypatch,
        SequenceRepo([old], [new, old]),
        headers={"origin": origin},
    )

    with ws:
        message = ws.receive_json()

    assert message["anomaly"]["anomaly_id"] == str(new.anomaly_id)
