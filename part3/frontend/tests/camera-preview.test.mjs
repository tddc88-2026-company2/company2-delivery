import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { setImmediate } from "node:timers";
import { URL } from "node:url";

import { initCameras, resetCameraView } from "../js/cameras.js";
import { updateCameraPreview } from "../js/camera-preview.js";

test("camera preview follows the snapshot URL independently of stream status", () => {
  const thumb = {
    innerHTML: "",
    querySelector(selector) {
      if (selector === "img" && this.innerHTML.includes("<img")) {
        return {};
      }
      if (selector === "video" && this.innerHTML.includes("<video")) {
        return {};
      }
      return null;
    },
  };

  const camera = {
    id: "camera1",
    name: "Camera 1",
    status: "online",
    snapshot_url: "/api/cameras/camera1/snapshot",
  };

  const renderPreview = (current) =>
    !current.snapshot_url
      ? '<div class="camera-placeholder">Camera offline</div>'
      : `<img src="${current.snapshot_url}" alt="Camera snapshot" />`;

  const renderStream = () => "<video></video>";

  const refresh = () =>
    updateCameraPreview(thumb, camera, false, renderPreview, renderStream);

  // Initially online: JPEG preview.
  refresh();
  assert.match(thumb.innerHTML, /<img/);

  // A MediaMTX outage leaves the snapshot visible.
  camera.status = "offline";
  refresh();
  assert.match(thumb.innerHTML, /<img/);

  camera.snapshot_url = null;
  refresh();
  assert.doesNotMatch(thumb.innerHTML, /<img/);
  assert.match(thumb.innerHTML, /Camera offline/);

  camera.snapshot_url = "/api/cameras/camera1/snapshot";
  refresh();
  assert.match(thumb.innerHTML, /<img/);
  assert.doesNotMatch(thumb.innerHTML, /Camera offline/);
});

test("Initial Cameras markup has no livestream iframe", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  const cameras = html.match(
    /<section\s+id="camerasView"[^>]*>([\s\S]*?)<\/section>/,
  )?.[1];
  assert.ok(cameras);
  assert.match(cameras, /<div class="cams" id="camGrid"><\/div>/);
  assert.doesNotMatch(cameras, /<iframe\b/i);
});

test("Cameras refresh snapshots every 30 seconds and retry without rebuilding the preview", async (t) => {
  // Mock Date and setInterval manually instead of using t.mock.timers.enable()
  // to avoid cleanup order issues with globalThis.document mock.
  const originalDate = globalThis.Date;
  const originalSetInterval = globalThis.setInterval;
  const originalClearInterval = globalThis.clearInterval;
  let mockNow = 0;
  const mockTimers = new Map();
  let mockTimerId = 1;

  globalThis.Date = class extends Date {
    constructor(...args) {
      if (args.length === 0) {
        return new originalDate(mockNow);
      }
      return new originalDate(...args);
    }
    static now() {
      return mockNow;
    }
    static UTC(...args) {
      return originalDate.UTC(...args);
    }
    static parse(...args) {
      return originalDate.parse(...args);
    }
  };

  globalThis.setInterval = (callback, delay) => {
    const id = mockTimerId++;
    mockTimers.set(id, { callback, delay, nextRun: mockNow + delay });
    return id;
  };

  globalThis.clearInterval = (id) => {
    mockTimers.delete(id);
  };

  function tick(ms) {
    mockNow += ms;
    for (const [id, timer] of mockTimers) {
      while (timer.nextRun <= mockNow) {
        timer.callback();
        timer.nextRun += timer.delay;
      }
    }
  }

  const records = [
    { id: "ready", status: "online", snapshot_url: "/snapshot" },
    { id: "offline", status: "offline" },
    { id: "missing", status: "online" },
  ];
  const requests = [];
  const handlers = {};
  let fallback;
  const doc = {
    hidden: false,
    createElement: () => ({
      remove: () => {
        fallback = null;
      },
    }),
    addEventListener() {},
    getElementById: (id) =>
      ({ camGrid: grid, camBack: back, camerasView: view })[id],
  };
  const image = {
    tagName: "IMG",
    ownerDocument: doc,
    after: (element) => {
      fallback = element;
    },
    set src(value) {
      requests.push(value);
    },
  };
  let player;
  let rebuilds = 0;
  let markup = "";
  const cards = records.map((record) => {
    const thumb = {
      querySelector: (selector) => {
        // The live player is a <video>.
        if (selector.includes("video"))
          return record.id === "ready" ? player : null;
        return !player && record.id === "ready" ? image : null;
      },
      contains: (element) => element === player,
      get innerHTML() {
        return record.status === "offline"
          ? '<div class="camera-placeholder">Camera offline</div>'
          : '<div class="camera-placeholder">Online</div>';
      },
      set innerHTML(value) {
        // Allow video player to be added when camera is selected
        if (value.includes("<video")) {
          player = {};
          return;
        }
        // But fail on unexpected snapshot rebuilds
        if (record.id !== "offline" && !value.includes("Camera offline")) {
          assert.fail(`Unexpected preview rebuild: ${value}`);
        }
      },
    };
    return {
      dataset: { cam: record.id },
      querySelector: (selector) => {
        if (selector === ".thumb") return thumb;
        if (selector === ".thumb img") return thumb.querySelector("img");
        return null;
      },
      // The status labels: in the title, and on an open camera's video.
      querySelectorAll: () => [],
      getBoundingClientRect: () => ({ top: 10, bottom: 100 }),
    };
  });
  const grid = {
    classList: { toggle() {} },
    addEventListener(type, handler) {
      handlers[type] = handler;
    },
    querySelectorAll: () => cards,
    get innerHTML() {
      return markup;
    },
    set innerHTML(value) {
      markup = value;
      // Only the cards count: "Loading cameras..." comes first.
      if (value.includes('class="camcard')) rebuilds++;
    },
    replaceChildren() {
      this.innerHTML = "";
    },
  };
  const back = { querySelector: () => ({ addEventListener() {} }) };
  const view = { hidden: true };

  // Save original globalThis properties to restore later
  // Don't delete document - leave a minimal mock to avoid "document is not defined"
  // in test framework's async cleanup
  const originalProps = {};
  for (const [key, value] of Object.entries({
    document: doc,
    location: new URL("https://dashboard.test/cameras"),
    innerHeight: 600,
  })) {
    originalProps[key] = globalThis[key];
    Object.defineProperty(globalThis, key, { configurable: true, value });
  }
  let statusRequests = 0;
  t.mock.method(globalThis, "fetch", async () => {
    statusRequests++;
    return { ok: true, json: async () => records };
  });

  try {
    initCameras();
    resetCameraView();
    const flush = () => new Promise((resolve) => setImmediate(resolve));
    await flush();
    assert.equal(statusRequests, 0);
    view.hidden = false;
    resetCameraView();
    await flush();
    assert.equal(statusRequests, 1);
    assert.match(markup, /src="\/snapshot"/);
    assert.doesNotMatch(markup, /src="\/offline"/);
    assert.equal((markup.match(/<img/g) || []).length, 1);

    handlers.error({ target: image });
    assert.equal(image.hidden, true);
    assert.equal(fallback.textContent, "Snapshot unavailable");
    tick(29999);
    await flush();
    assert.deepEqual(requests, []);
    tick(1);
    await flush();
    assert.deepEqual(requests, ["https://dashboard.test/snapshot?t=30000"]);
    handlers.load({ target: image });
    assert.equal(image.hidden, false);
    assert.equal(fallback, null);
    tick(30000);
    await flush();
    assert.equal(requests.at(-1), "https://dashboard.test/snapshot?t=60000");
    assert.equal(rebuilds, 1);

    // A click anywhere on the card opens it.
    handlers.click({
      target: {
        closest: (selector) => (selector === ".camcard" ? cards[0] : null),
      },
    });
    const activePlayer = player;
    assert.ok(activePlayer);
    tick(30000);
    await flush();
    assert.equal(player, activePlayer);
    assert.equal(rebuilds, 2);
    assert.equal(requests.length, 2);

    view.hidden = true;
    resetCameraView();
    const countBeforeLeaving = statusRequests;
    tick(30000);
    await flush();
    assert.equal(statusRequests, countBeforeLeaving);
    assert.equal(requests.length, 2);
  } finally {
    // Restore original Date and setInterval, but leave document mock in place
    // to avoid "ReferenceError: document is not defined" in test framework's
    // async cleanup that runs after this finally block.
    globalThis.Date = originalDate;
    globalThis.setInterval = originalSetInterval;
    globalThis.clearInterval = originalClearInterval;
    for (const [key, value] of Object.entries(originalProps)) {
      if (key === "document") {
        // Keep document mock to avoid cleanup issues
        continue;
      }
      if (value === undefined) {
        Reflect.deleteProperty(globalThis, key);
      } else {
        Object.defineProperty(globalThis, key, { configurable: true, value });
      }
    }
  }
});

// A thumb whose querySelector understands "a, b" like the DOM does.
function thumbWith(html) {
  return {
    innerHTML: html,
    querySelector(selector) {
      const tags = selector.split(",").map((s) => s.trim());
      return tags.some((tag) => this.innerHTML.includes(`<${tag}`)) ? {} : null;
    },
  };
}

for (const status of ["online", "unknown"]) {
  test(`a refresh keeps the playing video of an expanded ${status} camera`, () => {
    // The Cameras view refreshes every 30 s; replacing the <video> stopped
    // live playback. Staging reports "unknown" without MediaMTX.
    const playing = '<video id="video-camera1"></video>';
    const thumb = thumbWith(playing);
    let started = 0;

    updateCameraPreview(
      thumb,
      { id: "camera1", status },
      true,
      () => '<div class="camera-placeholder">Unknown</div>',
      () => {
        started += 1;
        return "<video></video>";
      },
    );

    assert.equal(thumb.innerHTML, playing);
    assert.equal(started, 0);
  });
}

test("an expanded camera without a player gets one", () => {
  const thumb = thumbWith('<div class="camera-placeholder">Unknown</div>');

  updateCameraPreview(
    thumb,
    { id: "camera1", status: "unknown" },
    true,
    () => '<div class="camera-placeholder">Unknown</div>',
    () => '<video id="video-camera1"></video>',
  );

  assert.equal(thumb.innerHTML, '<video id="video-camera1"></video>');
});

test("an offline camera's video gives way to the placeholder", () => {
  const thumb = thumbWith('<video id="video-camera1"></video>');

  updateCameraPreview(
    thumb,
    { id: "camera1", status: "offline" },
    true,
    () => '<div class="camera-placeholder">Camera offline</div>',
    () => "<video></video>",
  );

  assert.equal(
    thumb.innerHTML,
    '<div class="camera-placeholder">Camera offline</div>',
  );
});
