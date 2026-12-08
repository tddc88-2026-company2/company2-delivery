import { afterEach, mock, test } from "node:test";
import assert from "node:assert/strict";
import {
  connectAnomalyFeed,
  feedUrl,
  HIGHLIGHT_MS,
  highlight,
} from "../js/live-anomalies.js";

const anomaly = {
  anomaly_id: "00000000-0000-0000-0000-000000000401",
  anomaly_type: "unusually_long_duration",
  score_method: "percentile",
  object_type: "vehicle",
  observed_value: 121,
  score: 0.82,
  detected_at: "2026-09-20T20:09:15Z",
  camera_name: "Entrance camera",
  location: "Main entrance",
};

// A card with just the class list highlight() uses.
function fakeCard() {
  const classes = new Set();
  return {
    classList: {
      add: (c) => classes.add(c),
      remove: (c) => classes.delete(c),
      contains: (c) => classes.has(c),
    },
  };
}

afterEach(() => mock.timers.reset());

test("A new card is highlighted for 3 seconds", () => {
  mock.timers.enable({ apis: ["setTimeout"] });
  const card = fakeCard();

  highlight(card);
  assert.equal(HIGHLIGHT_MS, 3000);
  assert.equal(card.classList.contains("new"), true);

  mock.timers.tick(2999);
  assert.equal(card.classList.contains("new"), true);
  mock.timers.tick(1);
  assert.equal(card.classList.contains("new"), false);
});

test("The feed uses wss on https and ws on http", () => {
  assert.equal(
    feedUrl({ protocol: "https:", host: "example.org" }),
    "wss://example.org/api/ws/anomalies",
  );
  assert.equal(
    feedUrl({ protocol: "http:", host: "localhost:8080" }),
    "ws://localhost:8080/api/ws/anomalies",
  );
});

// Records every socket the feed opens.
function fakeSockets() {
  const sockets = [];
  class FakeWebSocket {
    constructor(url) {
      this.url = url;
      this.listeners = {};
      sockets.push(this);
    }
    addEventListener(type, listener) {
      this.listeners[type] = listener;
    }
    emit(type, event = {}) {
      this.listeners[type](event);
    }
  }
  return { sockets, WebSocket: FakeWebSocket };
}

test("Pushed anomalies are passed on; other messages are ignored", () => {
  globalThis.location = { protocol: "http:", host: "localhost:8080" };
  const { sockets, WebSocket } = fakeSockets();
  const received = [];

  connectAnomalyFeed(
    (a) => received.push(a),
    () => {},
    { WebSocket },
  );
  sockets[0].emit("open");
  sockets[0].emit("message", {
    data: JSON.stringify({ type: "anomaly", anomaly }),
  });
  sockets[0].emit("message", { data: JSON.stringify({ type: "other" }) });
  sockets[0].emit("message", { data: "not json" });

  assert.equal(sockets[0].url, "ws://localhost:8080/api/ws/anomalies");
  assert.deepEqual(received, [anomaly]);
  delete globalThis.location;
});

test("The feed reconnects after a drop and reloads the list", () => {
  globalThis.location = { protocol: "http:", host: "localhost:8080" };
  const { sockets, WebSocket } = fakeSockets();
  const timers = [];
  let reloads = 0;

  connectAnomalyFeed(
    () => {},
    () => reloads++,
    { WebSocket, setTimer: (fn) => timers.push(fn) },
  );
  sockets[0].emit("open");
  assert.equal(reloads, 0);

  sockets[0].emit("close");
  timers.shift()();
  sockets[1].emit("open");

  assert.equal(sockets.length, 2);
  assert.equal(reloads, 1);
  delete globalThis.location;
});
