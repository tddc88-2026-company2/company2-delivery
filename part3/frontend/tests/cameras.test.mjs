import assert from "node:assert/strict";
import test, { mock } from "node:test";

import {
  wsVideoUrl,
  statusLabel,
  playerLabel,
  snapshotMarkup,
  cameraCard,
  createVideoElement,
  cleanupVideoStream,
  stopVideoStream,
  startVideoStream,
  mediaSourcesMap,
  sourceBuffersMap,
  initCameras,
  resetCameraView,
  liveEdgeTarget,
  staleRange,
  MAX_LIVE_LAG_S,
  LATE_FRAGMENT_S,
  LIVE_EDGE_MARGIN_S,
  KEPT_VIDEO_S,
  STEP_WINDOW,
  recentGop,
} from "../js/cameras.js";

// Mock DOM elements for tests that need it
function setupMockDOM() {
  globalThis.document = {
    createElement: (tag) => {
      const element = {
        tagName: tag.toUpperCase(),
        controls: false,
        muted: true,
        playsInline: true,
        style: {},
        src: "",
        _ws: null,
        id: "",
        outerHTML: `<${tag}></${tag}>`,
        addEventListener: () => {},
        removeEventListener: () => {},
        querySelector: () => null,
        querySelectorAll: () => [],
        closest: () => null,
        getBoundingClientRect: () => ({ bottom: 0, top: 0 }),
      };
      if (tag === "video") {
        element.controls = false;
        element.muted = true;
        element.playsInline = true;
      }
      return element;
    },
    getElementById: (id) => {
      const elements = {
        camGrid: {
          innerHTML: "",
          classList: { toggle: () => {} },
          querySelectorAll: () => [],
          addEventListener: () => {},
        },
        camBack: {
          hidden: true,
          querySelector: () => ({ addEventListener: () => {} }),
        },
        camerasView: { hidden: false },
      };
      return (
        elements[id] || {
          hidden: true,
          innerHTML: "",
          addEventListener: () => {},
          querySelector: () => null,
          querySelectorAll: () => [],
        }
      );
    },
    querySelector: () => null,
    querySelectorAll: () => [],
    addEventListener: () => {},
    removeEventListener: () => {},
  };

  globalThis.localStorage = {
    getItem: () => "{}",
    setItem: () => {},
  };

  globalThis.URL = {
    createObjectURL: () => "blob:http://localhost/test",
    revokeObjectURL: () => {},
  };

  globalThis.setInterval = () => {};
  globalThis.clearInterval = () => {};

  // Mock MediaSource
  globalThis.MediaSource = class MockMediaSource {
    static isTypeSupported() {
      return true;
    }
    constructor() {
      this.readyState = "closed";
      this.sourceBuffers = [];
      this._eventListeners = {};
      // Trigger sourceopen asynchronously to match real MediaSource behavior
      setTimeout(() => {
        this.readyState = "open";
        if (this._eventListeners.sourceopen) {
          this._eventListeners.sourceopen();
        }
      }, 0);
    }
    addEventListener(event, handler) {
      this._eventListeners[event] = handler;
    }
    removeEventListener(event) {
      delete this._eventListeners[event];
    }
    addSourceBuffer() {
      const sb = {
        mode: "",
        updating: false,
        appendBuffer: () => {},
        abort: () => {},
      };
      this.sourceBuffers.push(sb);
      return sb;
    }
    endOfStream() {}
  };

  // Mock WebSocket
  globalThis.WebSocket = class MockWebSocket {
    constructor(url) {
      this.binaryType = "arraybuffer";
      this.readyState = 1; // OPEN
      setTimeout(() => {
        if (this.onopen) this.onopen();
      }, 0);
    }
    close() {}
    addEventListener(event, handler) {
      if (event === "message") {
        setTimeout(() => handler({ data: new ArrayBuffer(8) }), 0);
      }
    }
    send() {}
  };
}

test("wsVideoUrl goes through the /api proxy on the page's host", () => {
  const camera = { id: "camera1", stream_path: "custom_path" };

  // The camera's id, not its MediaMTX stream path.
  assert.equal(
    wsVideoUrl(camera, { protocol: "http:", host: "localhost:8080" }),
    "ws://localhost:8080/api/ws/video/camera1",
  );
  assert.equal(
    wsVideoUrl(camera, { protocol: "https:", host: "dashboard.test" }),
    "wss://dashboard.test/api/ws/video/camera1",
  );
});

test("wsVideoUrl encodes special characters in camera id", () => {
  const camera = { id: "camera with spaces", stream_path: "path" };
  const url = wsVideoUrl(camera, { protocol: "http:", host: "localhost" });

  assert.equal(url, "ws://localhost/api/ws/video/camera%20with%20spaces");
});

test("statusLabel returns correct labels", () => {
  assert.equal(statusLabel({ status: "online" }), "Online");
  assert.equal(statusLabel({ status: "offline" }), "Offline");
  assert.equal(statusLabel({ status: "connecting" }), "Connecting");
  assert.equal(statusLabel({ status: "unknown" }), "Unknown");
  assert.equal(statusLabel({}), "Unknown");
});

test("snapshotMarkup returns placeholder for offline camera", () => {
  const result = snapshotMarkup({ status: "offline" });
  assert.match(result, /Camera offline/);
});

test("snapshotMarkup returns placeholder when no snapshot_url", () => {
  const result = snapshotMarkup({ status: "online", snapshot_url: null });
  assert.match(result, /Online/);
});

test("snapshotMarkup returns img tag when online with snapshot", () => {
  const result = snapshotMarkup({
    status: "online",
    snapshot_url: "/api/cameras/camera1/snapshot",
  });
  assert.match(result, /<img/);
  assert.match(result, /\/api\/cameras\/camera1\/snapshot/);
});

test("cameraCard creates markup with camcard class", () => {
  setupMockDOM();
  const camera = {
    id: "camera1",
    name: "Camera 1",
    location: "Entrance",
    status: "online",
    stream_path: "camera1",
  };

  const result = cameraCard(camera);
  assert.match(result, /camcard/);
  assert.match(result, /Camera 1/);
  assert.match(result, /Entrance/);
  assert.match(result, /Online/);
});

test("cameraCard creates snapshot for non-selected camera", () => {
  setupMockDOM();
  const camera = {
    id: "camera1",
    name: "Camera 1",
    location: "Entrance",
    status: "online",
    snapshot_url: "/api/cameras/camera1/snapshot",
    stream_path: "camera1",
  };

  const result = cameraCard(camera);
  assert.match(result, /camcard/);
  assert.match(result, /<img/);
  assert.match(result, /\/api\/cameras\/camera1\/snapshot/);
});

test("createVideoElement creates video with correct attributes", () => {
  const video = createVideoElement();

  assert.equal(video.tagName, "VIDEO");
  assert.equal(video.controls, false);
  assert.equal(video.muted, true);
  assert.equal(video.playsInline, true);
  assert.equal(video.style.width, "100%");
  assert.equal(video.style.height, "100%");
  assert.equal(video.style.objectFit, "cover");
});

test("cleanupVideoStream cleans up source buffer and media source", () => {
  // Add mock entries
  const mockSourceBuffer = { abort: () => {}, updating: false };
  const mockMediaSource = { readyState: "open", endOfStream: () => {} };

  mediaSourcesMap.set("camera1", mockMediaSource);
  sourceBuffersMap.set("camera1", mockSourceBuffer);

  cleanupVideoStream("camera1");

  assert.equal(mediaSourcesMap.has("camera1"), false);
  assert.equal(sourceBuffersMap.has("camera1"), false);
});

test("stopVideoStream cleans up WebSocket and object URL", () => {
  const video = {
    _ws: { close: () => {} },
    src: "blob:http://localhost/123",
  };

  // Mock URL.revokeObjectURL
  const originalRevoke = globalThis.URL.revokeObjectURL;
  let revoked = null;
  globalThis.URL.revokeObjectURL = (url) => {
    revoked = url;
  };

  stopVideoStream(video);

  assert.equal(revoked, "blob:http://localhost/123");
  assert.equal(video.src, "");
  assert.equal(video._ws, null);

  globalThis.URL.revokeObjectURL = originalRevoke;
});

// Test that video element gets WebSocket attached
test("startVideoStream attaches WebSocket to video element", async () => {
  setupMockDOM();
  globalThis.location = {
    protocol: "http:",
    hostname: "localhost",
    port: "8080",
    host: "localhost:8080",
  };

  const video = createVideoElement();
  const camera = { id: "camera1", stream_path: "camera1" };

  await startVideoStream(camera, video);

  // Wait for async operations
  await new Promise((r) => setTimeout(r, 50));

  assert.ok(video._ws);
  assert.ok(mediaSourcesMap.has("camera1"));
  assert.ok(sourceBuffersMap.has("camera1"));
});
// A MediaSource, SourceBuffer and WebSocket the test drives by hand.
function controllableStream() {
  setupMockDOM();
  globalThis.location = { protocol: "http:", host: "localhost:8080" };
  const appended = [];
  const handlers = {};
  const sb = {
    mode: "",
    updating: false,
    listeners: {},
    addEventListener(event, handler) {
      this.listeners[event] = handler;
    },
    appendBuffer(data) {
      appended.push(data);
      this.updating = true;
    },
    abort() {},
  };
  let fireOpen;
  globalThis.MediaSource = class {
    static isTypeSupported() {
      return true;
    }
    constructor() {
      this.readyState = "closed";
      fireOpen = () => {
        this.readyState = "open";
        this.onopen();
      };
    }
    addEventListener(event, handler) {
      if (event === "sourceopen") this.onopen = handler;
    }
    addSourceBuffer() {
      return sb;
    }
    endOfStream() {}
  };
  globalThis.WebSocket = class {
    addEventListener(event, handler) {
      handlers[event] = handler;
    }
    close() {}
  };
  const video = createVideoElement();
  video.play = () => Promise.resolve();
  startVideoStream({ id: "camera1" }, video);
  return {
    appended,
    sb,
    fireOpen: () => fireOpen(),
    receive: (data) => handlers.message({ data }),
    // The append ends; "updateend" is a separate, later event.
    finishAppend: () => {
      sb.updating = false;
    },
    updateend: () => sb.listeners.updateend(),
  };
}

test("pieces keep their order when one arrives just before updateend", () => {
  const s = controllableStream();
  s.fireOpen();
  s.receive("A"); // appended at once
  s.receive("B"); // busy: queued
  s.finishAppend();
  s.receive("C"); // buffer free but B waits: C must not go first
  assert.deepEqual(s.appended, ["A", "B"]);
  s.finishAppend();
  s.updateend();
  assert.deepEqual(s.appended, ["A", "B", "C"]);
});

test("pieces that arrive before sourceopen are appended, init first", () => {
  const s = controllableStream();
  s.receive("init");
  s.receive("fragment");
  s.fireOpen();
  assert.deepEqual(s.appended, ["init"]);
  s.finishAppend();
  s.updateend();
  assert.deepEqual(s.appended, ["init", "fragment"]);
});

test("a video error restarts the stream instead of freezing", async () => {
  setupMockDOM();
  globalThis.location = { protocol: "http:", host: "localhost:8080" };
  let sockets = 0;
  globalThis.WebSocket = class {
    constructor() {
      sockets += 1;
    }
    addEventListener() {}
    close() {}
  };
  const listeners = {};
  const video = createVideoElement();
  video.isConnected = true;
  video.play = () => Promise.resolve();
  video.addEventListener = (event, handler) => {
    listeners[event] = handler;
  };

  startVideoStream({ id: "camera1" }, video);
  assert.equal(sockets, 1);

  // The browser could not parse a fragment.
  listeners.error();
  assert.equal(video._ws, null, "the broken stream is closed");
  await new Promise((resolve) => setTimeout(resolve, 1100));

  assert.equal(sockets, 2, "a new stream was started");
  assert.ok(video._ws);
});

// A player in an open card, with the note over it and the card's status.
// Its WebSocket and MediaSource do nothing on their own. Its
// listeners keep their signal, as a browser's, so the tests can count them.
function playerInCard() {
  setupMockDOM();
  globalThis.location = { protocol: "http:", host: "localhost:8080" };
  globalThis.MediaSource = class {
    addEventListener() {}
  };
  const sockets = [];
  globalThis.WebSocket = class {
    constructor() {
      this.listeners = {};
      sockets.push(this);
    }
    addEventListener(type, listener) {
      this.listeners[type] = listener;
    }
    close() {}
  };
  let writes = 0;
  const note = {
    hidden: false,
    html: "",
    get innerHTML() {
      return this.html;
    },
    set innerHTML(value) {
      writes += 1;
      this.html = value;
    },
  };
  const badge = { textContent: "Unknown", dataset: {} };
  const card = { querySelectorAll: (s) => (s === ".badge" ? [badge] : []) };
  const added = [];
  const video = createVideoElement();
  video.play = () => Promise.resolve();
  video.parentElement = {
    querySelector: (s) => (s === ".video-signal" ? note : null),
  };
  video.closest = (s) => (s === ".camcard" ? card : null);
  video.addEventListener = (type, listener, options) => {
    added.push({ type, listener, signal: options?.signal });
  };
  const active = (type) =>
    added.filter((a) => a.type === type && !a.signal?.aborted);
  return {
    note,
    badge,
    video,
    sockets,
    writes: () => writes,
    // The player's events, to its listeners that are still added.
    fire: (type) => active(type).forEach((a) => a.listener()),
    listenerCount: () => active("loadeddata").length,
  };
}

// Runs a test with Node's fake setTimeout.
function withTimers(run) {
  return () => {
    mock.timers.enable({ apis: ["setTimeout"] });
    try {
      run();
    } finally {
      mock.timers.reset();
    }
  };
}

test(
  "a player without a picture says No signal, not a black box",
  withTimers(() => {
    const p = playerInCard();
    startVideoStream({ id: "camera1", status: "unknown" }, p.video);
    assert.match(p.note.innerHTML, /Connecting…/);
    assert.equal(p.note.hidden, false);
    assert.equal(p.badge.textContent, "Connecting");

    // 10 s: up to about two GOPs may pass before the first picture.
    mock.timers.tick(9999);
    assert.match(p.note.innerHTML, /Connecting…/);
    mock.timers.tick(1);
    assert.match(p.note.innerHTML, /No signal/);
    // The socket is open, so it still waits; nothing says it retries.
    assert.match(p.note.innerHTML, /Waiting for video/);
    assert.equal(p.note.hidden, false);
    assert.equal(p.badge.textContent, "No signal");
    assert.equal(p.badge.dataset.state, undefined);
    // The note over the player says it; the status above does not again.
    assert.equal(p.badge.hidden, true);

    // A picture comes after all: a green "Live".
    p.fire("loadeddata");
    assert.equal(p.note.hidden, true);
    assert.equal(p.badge.textContent, "Live");
    assert.equal(p.badge.hidden, false);
    assert.equal(p.badge.dataset.state, "live");
    stopVideoStream(p.video);
  }),
);

test(
  "a picture that stops moving says No signal, and Live when it moves again",
  withTimers(() => {
    const p = playerInCard();
    startVideoStream({ id: "camera1", status: "unknown" }, p.video);
    p.fire("loadeddata");
    // The picture moves on for a while: still live.
    for (let i = 0; i < 20; i += 1) {
      mock.timers.tick(5000);
      p.fire("timeupdate");
    }
    assert.equal(p.badge.textContent, "Live");

    // The camera goes silent with the socket open: the picture freezes.
    // 6 s without the picture moving on.
    mock.timers.tick(5999);
    assert.equal(p.badge.textContent, "Live");
    mock.timers.tick(1);
    assert.equal(p.badge.textContent, "No signal");
    assert.equal(p.badge.dataset.state, undefined, "no longer green");
    assert.equal(p.note.hidden, false);

    // Data comes back and the picture moves on.
    p.fire("timeupdate");
    assert.equal(p.badge.textContent, "Live");
    assert.equal(p.badge.dataset.state, "live");
    assert.equal(p.note.hidden, true);
    stopVideoStream(p.video);
  }),
);

test(
  "a stopped player shows no No signal afterwards",
  withTimers(() => {
    const p = playerInCard();
    startVideoStream({ id: "camera1", status: "unknown" }, p.video);
    stopVideoStream(p.video);
    mock.timers.tick(10000);
    assert.match(p.note.innerHTML, /Connecting…/);
    assert.equal(p.badge.textContent, "Connecting");
  }),
);

test(
  "a picture of an earlier stream does not make the new one live",
  withTimers(() => {
    const p = playerInCard();
    // The first stream's picture listeners, kept as a late event that is
    // already on its way would find them.
    const old = [];
    const add = p.video.addEventListener;
    p.video.addEventListener = (type, listener, options) => {
      if (type === "loadeddata" || type === "timeupdate") old.push(listener);
      add(type, listener, options);
    };
    startVideoStream({ id: "camera1", status: "unknown" }, p.video);
    p.video.addEventListener = add;
    startVideoStream({ id: "camera1", status: "unknown" }, p.video);
    for (const listener of old) listener();
    assert.equal(p.badge.textContent, "Connecting");
    stopVideoStream(p.video);
  }),
);

test(
  "a stream that keeps closing does not pile up listeners",
  withTimers(() => {
    const p = playerInCard();
    p.video.isConnected = true;
    startVideoStream({ id: "camera1", status: "unknown" }, p.video);
    for (let i = 0; i < 5; i += 1) {
      p.sockets.at(-1).listeners.close({ code: 1011 });
      mock.timers.tick(5000);
    }
    assert.equal(p.sockets.length, 6, "it tried again each time");
    assert.equal(p.listenerCount(), 1);
    stopVideoStream(p.video);
    assert.equal(p.listenerCount(), 0);
  }),
);

test("a camera Part 3 will not stream says No signal at once", () => {
  const p = playerInCard();
  startVideoStream({ id: "camera1", status: "unknown" }, p.video);
  p.sockets[0].listeners.close({ code: 1008 });
  assert.match(p.note.innerHTML, /No signal/);
  // It does not try again, so the note does not say it waits.
  assert.doesNotMatch(p.note.innerHTML, /Waiting/);
  assert.equal(p.badge.textContent, "No signal");
  assert.equal(p.video._ws, null);
});

test(
  "a stream that keeps closing before a picture says No signal",
  withTimers(() => {
    const p = playerInCard();
    p.video.isConnected = true;
    startVideoStream({ id: "camera1", status: "unknown" }, p.video);
    // Each restart would otherwise start the wait for a picture again.
    p.sockets[0].listeners.close({ code: 1006 });
    assert.match(p.note.innerHTML, /No signal/);
    assert.match(p.note.innerHTML, /Waiting for video/);
    const writes = p.writes();
    mock.timers.tick(5000);
    p.sockets[1].listeners.close({ code: 1006 });
    mock.timers.tick(5000);
    assert.equal(p.sockets.length, 3, "it tries again");
    assert.match(p.note.innerHTML, /No signal/);
    assert.equal(p.badge.textContent, "No signal");
    // The note is a live region: the same text is not written again.
    assert.equal(p.writes(), writes);
    stopVideoStream(p.video);
  }),
);

test(
  "a live stream that drops says Connecting until it is back",
  withTimers(() => {
    const p = playerInCard();
    startVideoStream({ id: "camera1", status: "unknown" }, p.video);
    p.fire("loadeddata");
    p.sockets[0].listeners.close({ code: 1011 });
    assert.match(p.note.innerHTML, /Connecting…/);
    assert.equal(p.note.hidden, false);
    assert.equal(p.badge.dataset.state, undefined, "no longer green");
    stopVideoStream(p.video);
  }),
);

test(
  "an online camera without video says No signal, not Online",
  withTimers(() => {
    const p = playerInCard();
    startVideoStream({ id: "camera1", status: "online" }, p.video);
    mock.timers.tick(10000);
    assert.equal(p.badge.textContent, "No signal");
    stopVideoStream(p.video);
  }),
);

test("the open camera's player has its note in the page", async () => {
  const page = await openCameraWithLiveVideo();
  try {
    assert.match(
      page.thumb.innerHTML,
      /<video [^>]*><\/video><div class="video-signal" role="status"><b>Connecting…<\/b><\/div>/,
    );
  } finally {
    page.restore();
  }
});

test("a status poll keeps the status the player tells", async () => {
  const page = await openCameraWithLiveVideo();
  try {
    page.video._signal = "live";
    await page.poll();
    assert.equal(page.badge.textContent, "Live");
    assert.equal(page.badge.dataset.state, "live");
    page.video._signal = "none";
    await page.poll();
    assert.equal(page.badge.textContent, "No signal");
    assert.equal(page.badge.hidden, true);
  } finally {
    page.restore();
  }
});

test("a card without a snapshot says No image, not No signal", () => {
  // A missing snapshot says nothing about the video: snapshots may be
  // turned off while video works.
  const html = cameraCard({ id: "cam", name: "Camera", status: "unknown" });
  assert.match(
    html,
    /<div class="camera-placeholder"><svg class="video-signal-icon"[^]*<\/svg>No image<\/div>/,
  );
  assert.match(html, /<span class="badge">Unknown<\/span>/);
  assert.doesNotMatch(html, /No signal/);
  // An offline camera has the same icon.
  const offline = cameraCard({ id: "cam", name: "Camera", status: "offline" });
  assert.match(
    offline,
    /<div class="camera-placeholder"><svg class="video-signal-icon"[^]*<\/svg>Camera offline<\/div>/,
  );
  assert.match(offline, /<span class="badge">Offline<\/span>/);
});

test("the icon is written as the browser writes it back", () => {
  // Else the placeholder never compares equal and is rewritten each poll.
  const html = snapshotMarkup({ id: "cam", status: "unknown" });
  assert.doesNotMatch(html, /\/>/);
});

test("playerLabel lets the player tell an online or unknown status", () => {
  assert.equal(playerLabel({ status: "unknown" }, "none"), "No signal");
  assert.equal(playerLabel({ status: "unknown" }, "live"), "Live");
  assert.equal(playerLabel({ status: "online" }, "none"), "No signal");
  assert.equal(playerLabel({ status: "online" }, "live"), "Live");
  // Without a player nothing is known about the video.
  assert.equal(playerLabel({ status: "unknown" }), "Unknown");
  assert.equal(playerLabel({ status: "online" }), "Online");
  // A camera that is not streamed keeps its own status.
  assert.equal(playerLabel({ status: "offline" }, "live"), "Offline");
});

// A Cameras view with one camera and just enough page for it to open the
// camera and start its live video. Returns what the test needs to drive it.
// camera adds fields to the camera; openEventLog is initCameras' fourth
// callback.
async function openCameraWithLiveVideo({ camera = {}, openEventLog } = {}) {
  setupMockDOM();
  globalThis.location = { protocol: "http:", host: "localhost:8080" };
  // Its source never opens: these tests are about the WebSocket.
  globalThis.MediaSource = class {
    addEventListener() {}
  };
  const sockets = [];
  globalThis.WebSocket = class {
    constructor(url) {
      this.url = url;
      this.closed = false;
      this.listeners = {};
      sockets.push(this);
    }
    addEventListener(type, listener) {
      this.listeners[type] = listener;
    }
    close() {
      this.closed = true;
      this.emitClose(1000);
    }
    emitClose(code) {
      this.listeners.close({ code });
    }
  };
  const video = createVideoElement();
  video.isConnected = true;
  video.play = () => Promise.resolve();
  let videos = [];
  // The cards' markup as last drawn.
  let cardsHtml = "";
  const thumb = {
    html: "",
    get innerHTML() {
      return this.html;
    },
    set innerHTML(value) {
      this.html = value;
      videos = value.includes("<video") ? [video] : [];
    },
    querySelector: (selector) =>
      selector.includes("video") ? (videos[0] ?? null) : null,
    contains: (element) => videos.includes(element),
  };
  const badge = { textContent: "", dataset: {} };
  const card = {
    dataset: { cam: "camera1" },
    querySelector: (selector) => (selector === ".thumb" ? thumb : null),
    querySelectorAll: (selector) => (selector === ".badge" ? [badge] : []),
  };
  const handlers = {};
  const grid = {
    classList: { toggle() {} },
    addEventListener(type, handler) {
      handlers[type] = handler;
    },
    querySelector: () => null,
    querySelectorAll: (selector) => (selector === "video" ? videos : [card]),
    // Rebuilding the cards removes the player from the page.
    set innerHTML(value) {
      cardsHtml = value;
      videos = [];
    },
    replaceChildren() {
      videos = [];
    },
  };
  let goBack;
  const back = {
    querySelector: () => ({
      addEventListener(_type, handler) {
        goBack = handler;
      },
    }),
  };
  const view = { hidden: false };
  const elements = {
    camGrid: grid,
    camBack: back,
    camerasView: view,
    "video-camera1": video,
  };
  globalThis.document.getElementById = (id) => elements[id] ?? null;
  const realFetch = globalThis.fetch;
  globalThis.fetch = async () => ({
    ok: true,
    json: async () => [
      { id: "camera1", name: "Camera 1", status: "unknown", ...camera },
    ],
  });
  const wait = () => new Promise((resolve) => setTimeout(resolve, 10));
  // The view's status poll, the last interval initCameras sets.
  const intervals = [];
  globalThis.setInterval = (callback) => intervals.push(callback);
  // The page's keydown listeners on the document.
  const keydownListeners = [];
  globalThis.document.addEventListener = (type, listener) => {
    if (type === "keydown") keydownListeners.push(listener);
  };

  initCameras(undefined, undefined, undefined, openEventLog);
  const poll = intervals.at(-1);
  resetCameraView();
  await wait();
  handlers.click({
    target: {
      closest: (selector) => (selector === ".camcard" ? card : null),
    },
  });
  await wait();

  return {
    sockets,
    view,
    thumb,
    badge,
    video,
    poll,
    click: (event) => handlers.click(event),
    change: (event) => handlers.change(event),
    keydown: (event) => keydownListeners.forEach((listener) => listener(event)),
    intervals,
    cardsHtml: () => cardsHtml,
    goBack: () => goBack(),
    restore() {
      globalThis.fetch = realFetch;
    },
  };
}

test("TestU3_08_03_OnlineCameraPlaysOverWsVideo", async () => {
  // Part 3 reports cameras online from Part 1 without MediaMTX,
  // where there is no MediaMTX player page to show in an iframe.
  const page = await openCameraWithLiveVideo({
    camera: { status: "online" },
  });
  try {
    assert.doesNotMatch(page.cardsHtml(), /<iframe\b|:8889/);
    assert.match(page.cardsHtml(), /camcard expanded/);
    assert.equal(page.sockets.length, 1);
    assert.equal(
      page.sockets[0].url,
      "ws://localhost:8080/api/ws/video/camera1",
    );
  } finally {
    page.goBack();
    page.restore();
  }
});

test("closing the open camera closes its live video", async () => {
  const page = await openCameraWithLiveVideo();
  try {
    assert.equal(page.sockets.length, 1);
    assert.equal(
      page.sockets[0].url,
      "ws://localhost:8080/api/ws/video/camera1",
    );
    assert.equal(page.sockets[0].closed, false);

    // "← All cameras": or Part 3 keeps streaming to a player that is gone.
    page.goBack();

    assert.equal(page.sockets[0].closed, true);
  } finally {
    page.restore();
  }
});

test("leaving the Cameras view closes the open camera's live video", async () => {
  const page = await openCameraWithLiveVideo();
  try {
    assert.equal(page.sockets.at(-1).closed, false);

    page.view.hidden = true;
    resetCameraView();

    assert.equal(page.sockets.at(-1).closed, true);
  } finally {
    page.restore();
  }
});

test("the open camera's name and actions share one row that wraps", async () => {
  const page = await openCameraWithLiveVideo();
  try {
    const open = cameraCard({
      id: "camera1",
      name: "Developer camera 1",
      location: "Developer computer in the lab on the second floor",
      status: "unknown",
      camera_id: "00000000-0000-0000-0000-0000000000d1",
    });
    // One container holds the name and then the actions, so the actions
    // take their own space and move under a long name instead of
    // covering it.
    assert.match(
      open,
      /<div class="cam-head"><button type="button" class="cc-body"[\s\S]*Developer computer in the lab on the second floor[\s\S]*<\/button><div class="cam-actions">/,
    );
    assert.equal((open.match(/class="cam-head"/g) ?? []).length, 1);

    // A closed camera keeps its card as before.
    const closed = cameraCard({
      id: "camera2",
      name: "Camera 2",
      location: "Office",
      status: "online",
    });
    assert.doesNotMatch(closed, /cam-head|cam-actions/);
    assert.match(closed, /<button type="button" class="cc-body"/);
  } finally {
    page.restore();
  }
});

// A click on the element that matches selector, inside the open camera's
// live anomalies.
function clickIn(...selectors) {
  const target = {
    closest: (selector) => (selectors.includes(selector) ? target : null),
  };
  return { target };
}

// The camera list is kept between tests while the view stays shown, so
// leave the view first: the camera then loads again with these options.
async function openCameraAfresh(options) {
  const before = await openCameraWithLiveVideo();
  before.view.hidden = true;
  resetCameraView();
  before.restore();
  return openCameraWithLiveVideo(options);
}

test("See all in Event log opens the Event log with the open camera's UUID", async () => {
  const opened = [];
  const page = await openCameraAfresh({
    camera: { camera_id: "00000000-0000-0000-0000-0000000000d1" },
    openEventLog: (cameraId) => opened.push({ camera_id: cameraId }),
  });
  try {
    page.click(clickIn("button[data-camera-event-log]", ".live-anomalies"));

    // The camera's UUID, as the Event log's camera select uses, not its
    // dashboard id.
    assert.deepEqual(opened, [
      { camera_id: "00000000-0000-0000-0000-0000000000d1" },
    ]);
  } finally {
    page.restore();
  }
});

test("Elsewhere in the live anomalies the Event log does not open", async () => {
  const opened = [];
  const page = await openCameraAfresh({
    camera: { camera_id: "00000000-0000-0000-0000-0000000000d1" },
    openEventLog: (cameraId) => opened.push(cameraId),
  });
  try {
    page.click(clickIn(".live-anomalies"));

    assert.deepEqual(opened, []);
  } finally {
    page.restore();
  }
});

// ------------------------------------------------------------------
// The open camera's Zoom and focus (T1-21)
// ------------------------------------------------------------------

const OPTICS_CAMERA_ID = "00000000-0000-0000-0000-0000000000d1";

// Opens the open camera's Zoom and focus, whose readings answer with
// Camera 1's optics at focus 63. Returns the URLs fetched from then on.
async function openZoomAndFocus(page) {
  const fetched = [];
  globalThis.fetch = async (url) => {
    fetched.push(url);
    return {
      ok: true,
      json: async () => ({
        enabled: true,
        connected: true,
        available: true,
        zoom_supported: true,
        magnification: 1.28,
        max_magnification: 2.41,
        focus_position: 0.63,
      }),
    };
  };
  const host = { insertAdjacentHTML() {} };
  const toggle = {
    dataset: { opticsToggle: OPTICS_CAMERA_ID },
    setAttribute() {},
    closest: (selector) => (selector === ".cam-actions" ? host : null),
  };
  page.click({
    target: {
      closest: (selector) =>
        selector === "button[data-optics-toggle]" ? toggle : null,
    },
  });
  await new Promise((resolve) => setTimeout(resolve, 10));
  return fetched;
}

// Escape pressed with the focus on target, outside the controls by default.
function escape(target = { closest: () => null }) {
  return { key: "Escape", target, preventDefault() {} };
}

test("TestU1_21_07_EscapeInTheZoomConfirmationKeepsTheCameraOpen", async () => {
  const page = await openCameraWithLiveVideo();
  try {
    await openZoomAndFocus(page);
    page.change({ target: { dataset: { optics: "zoom" }, value: "1.5" } });

    page.keydown(escape());

    assert.equal(page.sockets.at(-1).closed, false);

    // The zoom is cancelled: the next Escape closes the camera, as before.
    page.keydown(escape());

    assert.equal(page.sockets.at(-1).closed, true);
  } finally {
    page.restore();
  }
});

test("TestU1_21_03_EscapeInTheFocusValueKeepsTheCameraOpen", async () => {
  const page = await openCameraWithLiveVideo();
  try {
    await openZoomAndFocus(page);
    const typed = {
      dataset: { optics: "focus-value" },
      value: "80",
      closest: (selector) => (selector === ".optics-panel" ? {} : null),
    };

    page.keydown(escape(typed));

    assert.equal(typed.value, "63");
    assert.equal(page.sockets.at(-1).closed, false);
  } finally {
    page.goBack();
    page.restore();
  }
});

test("TestU1_21_07_EscapeElsewhereInTheOpenCameraClosesIt", async () => {
  const page = await openCameraWithLiveVideo();
  try {
    await openZoomAndFocus(page);
    const slider = {
      dataset: { optics: "focus" },
      value: "80",
      closest: (selector) => (selector === ".optics-panel" ? {} : null),
    };

    page.keydown(escape(slider));

    assert.equal(page.sockets.at(-1).closed, true);
  } finally {
    page.restore();
  }
});

test("TestU1_21_14_LeavingTheCamerasViewStopsReadingZoomAndFocus", async () => {
  const page = await openCameraWithLiveVideo();
  const realClearInterval = globalThis.clearInterval;
  try {
    const fetched = await openZoomAndFocus(page);
    const reading = page.intervals.at(-1);
    const readingId = page.intervals.length;
    const cleared = [];
    globalThis.clearInterval = (id) => cleared.push(id);
    fetched.length = 0;

    page.view.hidden = true;
    resetCameraView();
    reading();

    assert.deepEqual(cleared, [readingId]);
    assert.deepEqual(
      fetched.filter((url) => url.includes("/optics")),
      [],
    );
  } finally {
    globalThis.clearInterval = realClearInterval;
    page.restore();
  }
});

test("starting a player again closes the WebSocket it had", () => {
  setupMockDOM();
  globalThis.location = { protocol: "http:", host: "localhost:8080" };
  globalThis.MediaSource = class {
    addEventListener() {}
  };
  const sockets = [];
  globalThis.WebSocket = class {
    constructor() {
      this.closed = false;
      sockets.push(this);
    }
    addEventListener() {}
    close() {
      this.closed = true;
    }
  };
  const video = createVideoElement();

  startVideoStream({ id: "camera1" }, video);
  startVideoStream({ id: "camera1" }, video);

  assert.equal(sockets.length, 2);
  assert.equal(sockets[0].closed, true);
  assert.equal(sockets[1].closed, false);
  assert.equal(video._ws, sockets[1]);
});

// Controlled sockets, media sources and timers: no camera or real wait.
function reconnectingPlayer() {
  setupMockDOM();
  globalThis.location = { protocol: "http:", host: "localhost:8080" };
  globalThis.MediaSource = class {
    addEventListener() {}
  };
  const sockets = [];
  globalThis.WebSocket = class {
    constructor() {
      this.listeners = {};
      sockets.push(this);
    }
    addEventListener(type, listener) {
      this.listeners[type] = listener;
    }
    close() {
      this.emitClose(1000);
    }
    emitClose(code) {
      this.listeners.close({ code });
    }
  };
  mock.timers.enable({ apis: ["setTimeout"] });
  const video = createVideoElement();
  video.isConnected = true;
  const camera = { id: "camera1" };
  startVideoStream(camera, video);
  return {
    sockets,
    video,
    camera,
    restore() {
      stopVideoStream(video);
      cleanupVideoStream(camera.id);
      mock.timers.reset();
    },
  };
}

test("TestU3_08_03_ServerCloseReconnectsAfterAWait", () => {
  const player = reconnectingPlayer();
  try {
    player.sockets[0].emitClose(1000);
    assert.equal(player.video._ws, null);
    mock.timers.tick(4999);
    assert.equal(player.sockets.length, 1);
    mock.timers.tick(1);
    assert.equal(player.sockets.length, 2);
    assert.equal(player.video._ws, player.sockets[1]);
    assert.ok(mediaSourcesMap.has("camera1"));
  } finally {
    player.restore();
  }
});

test("TestU3_08_03_UnreachableServerRetriesWithAWaitBetweenAttempts", () => {
  const player = reconnectingPlayer();
  try {
    for (let attempt = 1; attempt <= 3; attempt++) {
      player.sockets.at(-1).emitClose(1006);
      mock.timers.tick(4999);
      assert.equal(player.sockets.length, attempt);
      mock.timers.tick(1);
      assert.equal(player.sockets.length, attempt + 1);
    }
  } finally {
    player.restore();
  }
});

test("TestU3_08_03_StoppingThePlayerCancelsPendingReconnect", () => {
  const player = reconnectingPlayer();
  try {
    player.sockets[0].emitClose(1006);
    stopVideoStream(player.video);
    mock.timers.tick(10000);
    assert.equal(player.sockets.length, 1);
  } finally {
    player.restore();
  }
});

test("TestU3_08_03_DeliberateCloseDoesNotReconnect", () => {
  const player = reconnectingPlayer();
  try {
    stopVideoStream(player.video);
    mock.timers.tick(10000);
    assert.equal(player.sockets.length, 1);
  } finally {
    player.restore();
  }
});

test("TestU3_08_03_ReplacedPlayerIgnoresOldCloseAndCancelsOldRetry", () => {
  const player = reconnectingPlayer();
  try {
    player.sockets[0].emitClose(1006);
    startVideoStream(player.camera, player.video);
    const replacement = player.sockets[1];
    player.sockets[0].emitClose(1006);
    mock.timers.tick(10000);
    assert.equal(player.sockets.length, 2);
    assert.equal(player.video._ws, replacement);
    assert.ok(mediaSourcesMap.has("camera1"));
  } finally {
    player.restore();
  }
});

test("TestU3_08_03_RemovedPlayerDoesNotReconnect", () => {
  const player = reconnectingPlayer();
  try {
    player.sockets[0].emitClose(1006);
    player.video.isConnected = false;
    mock.timers.tick(10000);
    assert.equal(player.sockets.length, 1);
  } finally {
    player.restore();
  }
});

test("TestU3_08_03_PolicyRefusalDoesNotReconnect", () => {
  const player = reconnectingPlayer();
  try {
    player.sockets[0].emitClose(1008);
    mock.timers.tick(10000);
    assert.equal(player.sockets.length, 1);
    assert.equal(player.video._ws, null);
  } finally {
    player.restore();
  }
});

test("TestU3_08_03_ClosingCameraCancelsItsPendingReconnect", async () => {
  const page = await openCameraWithLiveVideo();
  mock.timers.enable({ apis: ["setTimeout"] });
  try {
    page.sockets[0].emitClose(1006);
    page.goBack();
    mock.timers.tick(10000);
    assert.equal(page.sockets.length, 1);
  } finally {
    mock.timers.reset();
    page.restore();
  }
});

test("TestU3_08_03_LeavingCamerasCancelsItsPendingReconnect", async () => {
  const page = await openCameraWithLiveVideo();
  mock.timers.enable({ apis: ["setTimeout"] });
  try {
    page.sockets[0].emitClose(1006);
    page.view.hidden = true;
    resetCameraView();
    mock.timers.tick(10000);
    assert.equal(page.sockets.length, 1);
  } finally {
    mock.timers.reset();
    page.restore();
  }
});

test("TestU3_08_03_ReplacedStreamIgnoresLateSourceOpen", () => {
  setupMockDOM();
  globalThis.location = { protocol: "http:", host: "localhost:8080" };
  const sources = [];
  globalThis.MediaSource = class {
    static isTypeSupported() {
      return true;
    }
    constructor() {
      this.bufferCount = 0;
      sources.push(this);
    }
    addEventListener(type, listener) {
      if (type === "sourceopen") this.open = listener;
    }
    addSourceBuffer() {
      this.bufferCount += 1;
      this.buffer = { addEventListener() {} };
      return this.buffer;
    }
  };
  globalThis.WebSocket = class {
    addEventListener() {}
    close() {}
  };
  const video = createVideoElement();
  let plays = 0;
  video.play = () => {
    plays += 1;
    return Promise.resolve();
  };
  try {
    startVideoStream({ id: "camera1" }, video);
    startVideoStream({ id: "camera1" }, video);

    sources[0].open();

    assert.equal(sources[0].bufferCount, 0);
    assert.equal(plays, 0);
    assert.equal(sourceBuffersMap.has("camera1"), false);
    sources[1].open();
    assert.equal(sources[1].bufferCount, 1);
    assert.equal(plays, 1);
    assert.equal(sourceBuffersMap.get("camera1"), sources[1].buffer);
  } finally {
    stopVideoStream(video);
    cleanupVideoStream("camera1");
  }
});

// A playing live video whose buffer and playhead the test sets:
// buffered from `start` to `end`, playing at `current`.
function playingLiveVideo({ start = 0, end, current }) {
  setupMockDOM();
  globalThis.location = { protocol: "http:", host: "localhost:8080" };
  const page = { visibilityState: "visible", listeners: {} };
  globalThis.document.addEventListener = (type, listener) => {
    page.listeners[type] = listener;
  };
  globalThis.document.removeEventListener = (type, listener) => {
    if (page.listeners[type] === listener) delete page.listeners[type];
  };
  Object.defineProperty(globalThis.document, "visibilityState", {
    get: () => page.visibilityState,
    configurable: true,
  });
  const appended = [];
  const removed = [];
  const handlers = {};
  const sb = {
    updating: false,
    listeners: {},
    addEventListener(type, listener) {
      this.listeners[type] = listener;
    },
    appendBuffer(data) {
      appended.push(data);
      this.updating = true;
    },
    remove(from, to) {
      removed.push([from, to]);
      this.updating = true;
    },
    abort() {},
  };
  let open;
  globalThis.MediaSource = class {
    static isTypeSupported() {
      return true;
    }
    addEventListener(type, listener) {
      if (type === "sourceopen") open = listener;
    }
    addSourceBuffer() {
      return sb;
    }
    endOfStream() {}
  };
  globalThis.WebSocket = class {
    addEventListener(type, listener) {
      handlers[type] = listener;
    }
    close() {}
  };
  const video = createVideoElement();
  const range = { start, end };
  // More ranges, before range, when a test sets them.
  const earlier = [];
  video.buffered = {
    get length() {
      return earlier.length + 1;
    },
    start: (i) => (i < earlier.length ? earlier[i].start : range.start),
    end: (i) => (i < earlier.length ? earlier[i].end : range.end),
  };
  video.currentTime = current;
  video.paused = false;
  let plays = 0;
  video.play = () => {
    plays += 1;
    return Promise.resolve();
  };
  startVideoStream({ id: "camera1" }, video);
  open();
  plays = 0; // The play() when the source opened is not what we test.
  return {
    video,
    page,
    range,
    earlier,
    sb,
    appended,
    removed,
    plays: () => plays,
    receive: (data) => handlers.message({ data }),
    // An append or removal ended and the buffer fired "updateend".
    updateend() {
      sb.updating = false;
      sb.listeners.updateend();
    },
    stop() {
      stopVideoStream(video);
      cleanupVideoStream("camera1");
    },
  };
}

test("TestU3_08_03_PlayerBehindTheNewestVideoJumpsToIt", () => {
  // Paused for 15 s, as when the tab was hidden: 15 s behind.
  const s = playingLiveVideo({ end: 30, current: 15 });
  try {
    s.updateend();
    assert.equal(s.video.currentTime, 30 - LIVE_EDGE_MARGIN_S);
  } finally {
    s.stop();
  }
});

test("TestU3_08_03_PlayerCloseToTheNewestVideoKeepsPlaying", () => {
  const s = playingLiveVideo({ end: 30, current: 30 - MAX_LIVE_LAG_S });
  try {
    s.updateend();
    assert.equal(s.video.currentTime, 30 - MAX_LIVE_LAG_S);
  } finally {
    s.stop();
  }
});

test("TestU3_08_03_ShownTabContinuesLive", () => {
  const s = playingLiveVideo({ end: 30, current: 20 });
  try {
    s.video.paused = true; // The browser paused it while hidden.
    s.page.visibilityState = "visible";
    s.page.listeners.visibilitychange();
    assert.equal(s.video.currentTime, 30 - LIVE_EDGE_MARGIN_S);
    assert.equal(s.plays(), 1);
  } finally {
    s.stop();
  }
});

test("TestU3_08_03_HiddenTabIsNotStartedAgain", () => {
  const s = playingLiveVideo({ end: 30, current: 20 });
  try {
    s.video.paused = true;
    s.page.visibilityState = "hidden";
    s.page.listeners.visibilitychange();
    assert.equal(s.video.currentTime, 20);
    assert.equal(s.plays(), 0);
  } finally {
    s.stop();
  }
});

test("TestU3_08_03_StoppedPlayerNoLongerFollowsTheTab", () => {
  const s = playingLiveVideo({ end: 30, current: 20 });
  assert.ok(s.page.listeners.visibilitychange);
  s.stop();
  assert.equal(s.page.listeners.visibilitychange, undefined);
});

test("TestU3_08_03_OldLiveVideoIsRemovedFromTheBuffer", () => {
  const s = playingLiveVideo({ start: 0, end: 60.5, current: 60 });
  try {
    s.receive("fragment"); // Appended at once.
    s.receive("next"); // Waits for the append to end.
    s.updateend();
    // The removal goes first; "next" waits for its "updateend".
    assert.deepEqual(s.removed, [[0, 60 - KEPT_VIDEO_S]]);
    assert.deepEqual(s.appended, ["fragment"]);
    s.range.start = 60 - KEPT_VIDEO_S;
    s.updateend();
    assert.deepEqual(s.appended, ["fragment", "next"]);
    assert.equal(s.removed.length, 1);
  } finally {
    s.stop();
  }
});

test("TestU3_08_03_NothingBufferedMeansNoJumpAndNoTrim", () => {
  const empty = { buffered: { length: 0 }, currentTime: 0 };
  assert.equal(liveEdgeTarget(empty), null);
  assert.equal(staleRange(empty), null);
  assert.equal(liveEdgeTarget({ currentTime: 0 }), null);
});

test("TestU3_08_03_JumpLandsInTheLastBufferedRange", () => {
  // A last range shorter than the margin: end - margin is in the gap.
  const s = playingLiveVideo({ start: 29.9, end: 30, current: 5 });
  s.earlier.push({ start: 0, end: 10 });
  try {
    s.updateend();
    assert.equal(s.video.currentTime, 29.9);
  } finally {
    s.stop();
  }
});

// performance.now() as the test sets it, in milliseconds from 0.
function fakeClock() {
  let now = 0;
  const method = mock.method(globalThis.performance, "now", () => now);
  return {
    tick(ms) {
      now += ms;
    },
    restore: () => method.mock.restore(),
  };
}

// A burst of "updateend"s that grows the buffer by `pieces` tenths of a
// second, 10 ms apart, as Chromium shows a fragment sent in WebSocket
// pieces. end is kept in tenths to avoid float drift.
function receiveInPieces(s, time, clock, pieces) {
  for (let i = 0; i < pieces; i += 1) {
    clock.tenths += 1;
    s.range.end = clock.tenths / 10;
    s.updateend();
    time.tick(10);
  }
}

// Steps add tenths of a second, so sums are close to, not exactly, whole.
function assertNear(actual, expected, message) {
  assert.ok(
    Math.abs(actual - expected) < 1e-9,
    `${message ?? "value"}: ${actual}, want ${expected}`,
  );
}

test("TestU3_08_03_FragmentArrivingInPiecesCountsAsOneStep", () => {
  // A camera with a 2 s GOP: each fragment arrives as 20 pieces of 0.1 s.
  // The player waits just behind the newest video, so it is 2.2 s behind
  // after a whole fragment: within the limit, as the step is 2 s.
  const time = fakeClock();
  const clock = { tenths: 20 };
  const s = playingLiveVideo({ end: 2, current: 1.8 });
  try {
    s.updateend();
    for (let fragment = 1; fragment <= 5; fragment += 1) {
      time.tick(1800); // Until the next keyframe.
      const waiting = clock.tenths / 10 - 0.2;
      s.video.currentTime = waiting;
      receiveInPieces(s, time, clock, 20);
      assert.equal(s.video.currentTime, waiting, `fragment ${fragment}`);
    }
    // A hidden tab still makes it jump once it is far behind, to one GOP
    // before the newest video.
    s.video.currentTime = clock.tenths / 10 - 10;
    time.tick(1800);
    receiveInPieces(s, time, clock, 1);
    assertNear(s.video.currentTime, s.range.end - 2, "landing");
  } finally {
    s.stop();
    time.restore();
  }
});

test("TestU3_08_03_FlushedBacklogMakesThePlayerJump", () => {
  // A 1 s GOP, then a network stall: 20 s of video arrive in one burst
  // while the player stands still. As one 20 s step it would never jump.
  const time = fakeClock();
  const clock = { tenths: 10 };
  const s = playingLiveVideo({ end: 1, current: 0.8 });
  try {
    s.updateend();
    for (let fragment = 1; fragment <= 3; fragment += 1) {
      time.tick(900);
      s.video.currentTime = clock.tenths / 10 - 0.2;
      receiveInPieces(s, time, clock, 10);
    }
    const before = s.video.currentTime;
    time.tick(1000);
    receiveInPieces(s, time, clock, 200);
    const behind = s.range.end - s.video.currentTime;
    assert.ok(s.video.currentTime > before, "it jumped");
    assert.ok(behind <= 1 + LATE_FRAGMENT_S + 1e-9, `${behind} s`);
  } finally {
    s.stop();
    time.restore();
  }
});

test("TestU3_08_03_FlushedBacklogDoesNotRaiseTheLimitAfterwards", () => {
  // 2 s GOP, then a 10 s backlog in one burst, then 2 s GOPs again.
  const time = fakeClock();
  const clock = { tenths: 20 };
  const s = playingLiveVideo({ end: 2, current: 1.8 });
  try {
    s.updateend();
    time.tick(1800);
    receiveInPieces(s, time, clock, 20);
    time.tick(1800);
    receiveInPieces(s, time, clock, 100); // The backlog.
    time.tick(1800);
    const waiting = clock.tenths / 10 - 0.2;
    s.video.currentTime = waiting;
    receiveInPieces(s, time, clock, 20);
    assert.equal(s.video.currentTime, waiting, "a 2 s GOP is still fine");
    // 3.5 s behind: past the 3 s limit of a 2 s GOP. Counting the 10 s
    // backlog as the GOP, the limit would be 11 s and the player would
    // stay behind.
    s.video.currentTime = clock.tenths / 10 - 3.5;
    time.tick(1800);
    receiveInPieces(s, time, clock, 1);
    assertNear(s.video.currentTime, s.range.end - 2, "landing");
  } finally {
    s.stop();
    time.restore();
  }
});

test("TestU3_08_03_GopIsTheSecondLongestRecentStep", () => {
  assert.equal(recentGop([]), 0);
  assert.equal(recentGop([2]), 2);
  assert.equal(recentGop([1, 2, 1.5]), 1.5);
  // One flushed backlog does not count.
  assert.equal(recentGop([2, 20, 2, 1]), 2);
  // A long GOP does, however long (over 5 s).
  assert.equal(recentGop([6, 6, 6]), 6);
  assert.equal(recentGop([12, 12]), 12);
});

test("TestU3_08_03_LongerStepsAreForgottenAfterTheWindow", () => {
  // Two 3 s steps, then 1 s steps: 2.5 s behind is fine while the 3 s
  // steps are remembered, and too far once only 1 s steps are.
  const time = fakeClock();
  const s = playingLiveVideo({ end: 1, current: 1 });
  const step = (seconds, behind = 0) => {
    time.tick(1000);
    s.range.end += seconds;
    s.video.currentTime = s.range.end - behind;
    s.updateend();
  };
  try {
    s.updateend();
    step(3);
    step(3);
    step(1, 2.5);
    assert.equal(s.video.currentTime, s.range.end - 2.5, "3 s GOP");
    for (let i = 1; i < STEP_WINDOW; i += 1) step(1);
    step(1, 2.5);
    assert.equal(s.video.currentTime, s.range.end - 1, "1 s GOP");
  } finally {
    s.stop();
    time.restore();
  }
});

test("TestU3_08_03_ShownTabLandsOneGopBehind", () => {
  // A 2 s GOP, then the tab is hidden for 10 s. Shown again, the player
  // lands one GOP before the newest video, so it plays on while the next
  // fragment arrives instead of freezing (03-m).
  const time = fakeClock();
  const clock = { tenths: 20 };
  const s = playingLiveVideo({ end: 2, current: 1.8 });
  try {
    s.updateend();
    for (let fragment = 1; fragment <= 3; fragment += 1) {
      time.tick(1800);
      s.video.currentTime = clock.tenths / 10 - 0.2;
      receiveInPieces(s, time, clock, 20);
    }
    s.video.currentTime = s.range.end - 10;
    s.video.paused = true;
    s.page.visibilityState = "visible";
    s.page.listeners.visibilitychange();
    assertNear(s.video.currentTime, s.range.end - 2, "landing");
    assert.equal(s.plays(), 1);
  } finally {
    s.stop();
    time.restore();
  }
});

test("TestU3_08_03_FourSecondStallCatchesUp", () => {
  // A 1 s GOP. After a 4 s network stall, in which the player plays out
  // its buffer and waits, the missed video arrives in one burst. The
  // player jumps instead of staying 4 s behind.
  const time = fakeClock();
  const clock = { tenths: 10 };
  const s = playingLiveVideo({ end: 1, current: 0.8 });
  try {
    s.updateend();
    for (let fragment = 1; fragment <= 4; fragment += 1) {
      time.tick(900);
      s.video.currentTime = clock.tenths / 10 - 0.2;
      receiveInPieces(s, time, clock, 10);
    }
    time.tick(4000);
    s.video.currentTime = s.range.end; // Played to the end, then waited.
    receiveInPieces(s, time, clock, 50);
    const behind = s.range.end - s.video.currentTime;
    assert.ok(behind <= 1 + LATE_FRAGMENT_S + 1e-9, `${behind} s behind`);
  } finally {
    s.stop();
    time.restore();
  }
});

// Plays a live stream in the test player as a browser would: fragments of `gop` seconds arrive at `arrivals` (seconds), each
// as `pieces` WebSocket pieces 10 ms apart. Between pieces the playhead
// moves with the clock while video is buffered ahead of it, and stands
// still when there is none. A removal from the buffer goes up to the next
// keyframe after its end, as SourceBuffer.remove() does; keyframes are at
// each fragment's start. Returns the jumps the player made and the seconds
// it stood still, both counted from `from` seconds on, the removals, and
// how many of them took the GOP being played.
function playStream({ gop, arrivals, pieces, from }) {
  const time = fakeClock();
  const s = playingLiveVideo({ end: gop, current: 0 });
  let nowMs = 0;
  let jumps = 0;
  let frozen = 0;
  let playingGopRemoved = 0;
  const applyRemovals = (seen) => {
    for (const [, to] of s.removed.slice(seen)) {
      const keyframe = Math.ceil(to / gop - 1e-9) * gop;
      if (keyframe > s.video.currentTime + 1e-9) playingGopRemoved += 1;
      s.range.start = keyframe;
    }
  };
  const advanceTo = (ms) => {
    if (ms <= nowMs) return;
    const elapsed = (ms - nowMs) / 1000;
    const ahead = Math.max(0, s.range.end - s.video.currentTime);
    const played = Math.min(elapsed, ahead);
    s.video.currentTime += played;
    if (nowMs >= from * 1000) frozen += elapsed - played;
    time.tick(ms - nowMs);
    nowMs = ms;
  };
  try {
    s.updateend();
    for (const at of arrivals) {
      for (let i = 0; i < pieces; i += 1) {
        advanceTo(at * 1000 + i * 10);
        s.range.end += gop / pieces;
        const before = s.video.currentTime;
        const seen = s.removed.length;
        s.updateend();
        applyRemovals(seen);
        if (s.video.currentTime !== before && nowMs >= from * 1000) {
          jumps += 1;
        }
      }
    }
    advanceTo((arrivals.at(-1) + gop) * 1000);
    return { jumps, frozen, removals: s.removed.length, playingGopRemoved };
  } finally {
    s.stop();
    time.restore();
  }
}

// Delays from 0 to max seconds, the same in every run (Park-Miller).
function delaysUpTo(max, count) {
  let x = 42;
  return Array.from({ length: count }, () => {
    x = (x * 16807) % 2147483647;
    return (x / 2147483647) * max;
  });
}

test("TestU3_08_03_LateFragmentsDoNotMakeThePlayerJump", () => {
  // GOV 32 at 30 fps, a 1.07 s GOP, with each fragment up to 0.6 s or 1 s
  // late, as on a busy network. After the first seconds
  // the player does not jump, and it stands still for at most the largest
  // delay in all: each time a fragment is later than any before, the
  // player waits for it once, and then has that delay as its cushion.
  const gop = 32 / 30;
  for (const max of [0.6, 1]) {
    const late = delaysUpTo(max, 60);
    const arrivals = late.map((delay, k) => (k + 1) * gop + delay);
    const { jumps, frozen } = playStream({ gop, arrivals, pieces: 8, from: 5 });
    assert.equal(jumps, 0, `up to ${max} s late: jumps`);
    assert.ok(
      frozen <= Math.max(...late) + 1e-9,
      `up to ${max} s late: stood still for ${frozen} s`,
    );
  }
});

test("TestU3_08_03_GopOverFiveSecondsPlaysWithoutJumps", () => {
  // Cameras with a GOP of 6 s and 12 s, fragments arriving on time: after
  // the first fragments the player plays on without a jump or a freeze.
  for (const gop of [6, 12]) {
    const arrivals = Array.from({ length: 10 }, (_, k) => (k + 1) * gop);
    const { jumps, frozen } = playStream({
      gop,
      arrivals,
      pieces: 30,
      from: 3 * gop,
    });
    assert.equal(jumps, 0, `${gop} s GOP: jumps`);
    assert.ok(frozen < 1e-9, `${gop} s GOP: stood still for ${frozen} s`);
  }
});

test("TestU3_08_03_TrimKeepsTheGopBeingPlayedWhenItIsLongerThanKeptVideo", () => {
  // A GOP longer than KEPT_VIDEO_S: removing up to
  // KEPT_VIDEO_S behind the playhead would reach into the GOP being
  // played, as the removal goes on to the next keyframe, and the video
  // would freeze. Fragments up to 1 s late, as in the review, leave the
  // playhead just before a keyframe when a removal runs; on time, it is
  // always just after one. Old video is still removed.
  const late = delaysUpTo(1, 15);
  for (const gop of [12, 15, 20]) {
    const arrivals = late.map((delay, k) => (k + 1) * gop + delay);
    const { removals, playingGopRemoved } = playStream({
      gop,
      arrivals,
      pieces: 30,
      from: 0,
    });
    assert.ok(gop > KEPT_VIDEO_S);
    assert.ok(removals > 0, `${gop} s GOP: old video is removed`);
    assert.equal(playingGopRemoved, 0, `${gop} s GOP: playing GOP removed`);
  }
});

test("TestU3_08_03_StaleRangeEndsOneGopFurtherBack", () => {
  const video = {
    buffered: { length: 1, start: () => 0, end: () => 100 },
    currentTime: 90,
  };
  assert.deepEqual(staleRange(video), { start: 0, end: 90 - KEPT_VIDEO_S });
  assert.deepEqual(staleRange(video, 12), {
    start: 0,
    end: 90 - KEPT_VIDEO_S - 12,
  });
  // Too little old video to be worth a removal yet.
  assert.equal(staleRange(video, 70), null);
});

test("TestU3_08_03_ReplacedPlayerDoesNotMoveThePlayhead", () => {
  const s = playingLiveVideo({ end: 30, current: 10 });
  const oldUpdateEnd = s.sb.listeners.updateend;
  try {
    // The player gets a new stream; the old one's events come late.
    startVideoStream({ id: "camera1" }, s.video);
    s.sb.updating = false;
    oldUpdateEnd();
    assert.equal(s.video.currentTime, 10);
  } finally {
    s.stop();
  }
});

test("TestU3_08_03_FailedStartLeavesNoTabListener", () => {
  const s = playingLiveVideo({ end: 30, current: 10 });
  s.stop();
  globalThis.WebSocket = class {
    constructor() {
      throw new Error("blocked");
    }
  };
  assert.throws(() => startVideoStream({ id: "camera1" }, s.video));
  assert.equal(s.page.listeners.visibilitychange, undefined);
  cleanupVideoStream("camera1");
});
