import { test } from "node:test";
import { URL } from "node:url";
import { setImmediate } from "node:timers";
import assert from "node:assert/strict";
import { snapshotMarkup } from "../js/cameras.js";
import { cameraIdFromUrl, initRouter, setCameraIdInUrl } from "../js/router.js";
import {
  initZonesLines,
  loadZonesLines,
  renderSelectedCamera,
  renderZonesLinesCameras,
  resetZonesLines,
} from "../js/zones-lines.js";

const cameras = [
  {
    id: "camera1",
    camera_id: null,
    name: "Entrance",
    location: "Door",
    status: "online",
    snapshot_url: "/snapshot1",
    zone_count: 2,
    line_count: 1,
  },
  {
    id: "camera2",
    camera_id: "database-uuid",
    name: "Exit",
    location: "Gate",
    status: "offline",
    snapshot_url: "/snapshot2",
  },
];

function fixture(url = "/zones-lines") {
  const entries = [url];
  let index = 0;
  const listeners = {};
  const win = {
    location: {},
    history: {
      pushState(_state, _title, next) {
        entries.splice(++index, entries.length, next);
        update(next);
      },
      replaceState(_state, _title, next) {
        entries[index] = next;
        update(next);
      },
    },
    addEventListener(type, fn) {
      listeners[type] = fn;
    },
  };
  function update(next) {
    const parsed = new URL(next, "http://localhost");
    win.location = parsed;
  }
  update(url);
  const handlers = {};
  const focused = [];
  const ownerDocument = {
    activeElement: {},
    addEventListener(type, fn) {
      handlers[`document:${type}`] = fn;
    },
  };
  const focusable = (id) => ({
    dataset: { cam: id },
    focus(options) {
      ownerDocument.activeElement = this;
      focused.push({ id, options });
    },
  });
  const grid = {
    ownerDocument,
    querySelector() {
      return this.innerHTML.includes("data-all-cameras")
        ? focusable(null)
        : null;
    },
    querySelectorAll() {
      return [
        ...this.innerHTML.matchAll(
          /<a class="zone-camera-card" data-cam="([^"]*)"/g,
        ),
      ].map((match) => focusable(match[1]));
    },
    innerHTML: "",
    classList: { toggle() {} },
    addEventListener(type, fn) {
      handlers[type] = fn;
    },
  };
  function click(id, extra = {}) {
    let prevented = false;
    const link = { dataset: { cam: id }, hasAttribute: () => id === null };
    handlers.click({
      target: { closest: () => link },
      button: 0,
      preventDefault() {
        prevented = true;
      },
      ...extra,
    });
    return prevented;
  }
  return {
    win,
    grid,
    entries,
    handlers,
    focused,
    click,
    go(delta) {
      index += delta;
      update(entries[index]);
      listeners.popstate();
    },
  };
}
const tick = () => new Promise((resolve) => setImmediate(resolve));

test("TestU3_22_03_OpensSelectedCameraView", async () => {
  const f = fixture();
  initZonesLines(f.grid, async () => cameras, f.win);
  await loadZonesLines(f.grid, async () => cameras, f.win);
  assert.equal(f.click("camera2"), true);
  await tick();
  assert.equal(f.win.location.search, "?camera=camera2");
  assert.doesNotMatch(f.win.location.search, /database-uuid/);
  assert.match(
    f.grid.innerHTML,
    /Exit <span class="zone-camera-location">\/ Gate<\/span>/,
  );
  assert.match(f.grid.innerHTML, /← All cameras/);
  assert.match(f.grid.innerHTML, /<img src="\/snapshot2"/);
  assert.equal(f.click("camera2"), true);
  assert.equal(f.entries.length, 2);
  f.click("camera1");
  await tick();
  assert.match(
    f.grid.innerHTML,
    /Entrance <span class="zone-camera-location">\/ Door<\/span>/,
  );
  assert.match(f.grid.innerHTML, /2 zones · 1 line configured/);
  assert.match(f.grid.innerHTML, /src="\/snapshot1"/);
  f.click(null);
  await tick();
  assert.equal(f.win.location.search, "");
  assert.match(f.grid.innerHTML, /zone-camera-card/);
  assert.equal(f.entries.length, 4);
});

test("Escape on a camera goes back to all cameras, as in the Cameras view", async () => {
  const f = fixture("/zones-lines?camera=camera1");
  initZonesLines(f.grid, async () => cameras, f.win);
  await loadZonesLines(f.grid, async () => cameras, f.win);
  const escape = (key = "Escape") => {
    let prevented = false;
    f.handlers["document:keydown"]({
      key,
      defaultPrevented: false,
      preventDefault() {
        prevented = true;
      },
    });
    return prevented;
  };

  assert.equal(escape("Enter"), false);
  assert.equal(f.win.location.search, "?camera=camera1");
  assert.equal(escape(), true);
  await tick();
  assert.equal(f.win.location.search, "");
  assert.match(f.grid.innerHTML, /zone-camera-card/);
  // On all cameras, Escape does nothing.
  assert.equal(escape(), false);
});

test("With onLeave, the way back hands over to the dashboard", async () => {
  const f = fixture("/zones-lines?camera=camera1");
  const left = [];
  initZonesLines(
    f.grid,
    async () => cameras,
    f.win,
    (id) => left.push(id),
  );
  await loadZonesLines(f.grid, async () => cameras, f.win);

  // Its href also leads to the camera, for a middle-click or a new tab.
  assert.match(
    f.grid.innerHTML,
    /<a class="zone-camera-back" href="\/cameras\?camera=camera1" data-all-cameras>← Back to camera<\/a>/,
  );
  assert.equal(f.click(null), true);
  f.handlers["document:keydown"]({
    key: "Escape",
    defaultPrevented: false,
    preventDefault() {},
  });

  assert.deepEqual(left, ["camera1", "camera1"]);
  // The dashboard navigates; the URL is left to it.
  assert.equal(f.win.location.search, "?camera=camera1");
});

test("Direct camera URLs, refresh, and query-only Back/Forward restore selection", async () => {
  const f = fixture("/zones-lines?camera=camera2");
  const loads = [];
  initRouter((view) => {
    resetZonesLines(f.grid);
    if (view === "zonesLines")
      loads.push(loadZonesLines(f.grid, async () => cameras, f.win));
  }, f.win);
  await Promise.all(loads);
  assert.match(
    f.grid.innerHTML,
    /Exit <span class="zone-camera-location">\/ Gate<\/span>/,
  );
  await loadZonesLines(f.grid, async () => cameras, f.win);
  assert.match(
    f.grid.innerHTML,
    /Exit <span class="zone-camera-location">\/ Gate<\/span>/,
  );
  initZonesLines(f.grid, async () => cameras, f.win);
  f.click("camera1");
  await tick();
  f.click(null);
  await tick();
  f.go(-1);
  await Promise.all(loads);
  assert.match(
    f.grid.innerHTML,
    /Entrance <span class="zone-camera-location">\/ Door<\/span>/,
  );
  f.go(-1);
  await Promise.all(loads);
  assert.match(
    f.grid.innerHTML,
    /Exit <span class="zone-camera-location">\/ Gate<\/span>/,
  );
  f.go(1);
  await Promise.all(loads);
  assert.match(
    f.grid.innerHTML,
    /Entrance <span class="zone-camera-location">\/ Door<\/span>/,
  );
  f.go(1);
  await Promise.all(loads);
  assert.match(f.grid.innerHTML, /zone-camera-card/);
});

test("Native links support keyboard activation and modified clicks", async () => {
  const html = renderZonesLinesCameras(cameras);
  assert.match(
    html,
    /<a class="zone-camera-card" data-cam="camera1" href="\/zones-lines\?camera=camera1">/,
  );
  // Native links are focusable and Enter dispatches a click with button 0.
  const f = fixture();
  initZonesLines(f.grid, async () => cameras, f.win);
  assert.equal(f.click("camera1", { ctrlKey: true }), false);
  assert.equal(f.entries.length, 1);
  assert.equal(f.click("camera1", { detail: 0 }), true);
  await tick();
  assert.match(
    f.grid.innerHTML,
    /Entrance <span class="zone-camera-location">\/ Door<\/span>/,
  );
});

test("Unknown IDs and API failures are distinct and offer a return link", async () => {
  const f = fixture("/zones-lines?camera=missing");
  await loadZonesLines(f.grid, async () => cameras, f.win);
  assert.match(f.grid.innerHTML, /Camera not found/);
  assert.match(f.grid.innerHTML, /data-all-cameras/);
  const warn = console.warn;
  console.warn = () => {};
  try {
    await loadZonesLines(
      f.grid,
      async () => {
        throw Error("Unavailable");
      },
      f.win,
    );
    assert.match(f.grid.innerHTML, /Could not load cameras/);
    assert.match(f.grid.innerHTML, /data-all-cameras/);
    assert.doesNotMatch(f.grid.innerHTML, /Camera not found/);
  } finally {
    console.warn = warn;
  }
});

test("Selected snapshots preserve existing status fallbacks", () => {
  for (const [status, snapshot_url, expected] of [
    ["online", "/frame", /<img/],
    ["offline", "/frame", /<img/],
    ["online", null, /Online/],
    // Unknown without a snapshot: there is no image to show.
    ["unknown", null, /No image/],
    [undefined, null, /No image/],
    ["connecting", null, /Connecting/],
  ]) {
    const html = renderSelectedCamera({ ...cameras[0], status, snapshot_url });
    assert.match(html, expected);
    if (!snapshot_url) assert.match(html, /Snapshot unavailable/);
  }
});

test("Camera text, identifiers and URL parameters are escaped and round trip", () => {
  const camera = {
    ...cameras[0],
    id: 'a"&<>/?',
    name: '<script>"&',
    location: '<img onerror="bad">',
  };
  for (const html of [
    renderSelectedCamera(camera),
    renderZonesLinesCameras([camera]),
  ]) {
    assert.doesNotMatch(html, /<script>|<img onerror/);
    assert.match(html, /&lt;script&gt;&quot;&amp;/);
    assert.match(html, /data-cam="a&quot;&amp;&lt;&gt;\/\?"/);
  }
  const f = fixture("/zones-lines?other=value");
  setCameraIdInUrl(camera.id, f.win);
  assert.equal(cameraIdFromUrl(f.win), camera.id);
  setCameraIdInUrl(camera.id, f.win);
  assert.equal(f.entries.length, 2);
  setCameraIdInUrl(null, f.win);
  assert.equal(f.win.location.search, "?other=value");
});

test("Stale successes and failures cannot overwrite a newer camera or overview", async () => {
  const f = fixture("/zones-lines?camera=camera1");
  for (const rejectOld of [false, true]) {
    let finish;
    const old = loadZonesLines(
      f.grid,
      () =>
        new Promise((resolve, reject) => {
          finish = () =>
            rejectOld ? reject(Error("Old failure")) : resolve(cameras);
        }),
      f.win,
    );
    setCameraIdInUrl("camera2", f.win);
    await loadZonesLines(f.grid, async () => cameras, f.win);
    const current = f.grid.innerHTML;
    finish();
    await old;
    assert.equal(f.grid.innerHTML, current);
    setCameraIdInUrl(null, f.win);
    await loadZonesLines(f.grid, async () => cameras, f.win);
    assert.match(f.grid.innerHTML, /zone-camera-card/);
  }
  let resolve;
  const pending = loadZonesLines(
    f.grid,
    () =>
      new Promise((done) => {
        resolve = done;
      }),
    f.win,
  );
  resetZonesLines(f.grid); // main.js also invalidates when leaving the page.
  f.grid.innerHTML = "another view";
  resolve(cameras);
  await pending;
  assert.equal(f.grid.innerHTML, "another view");
});

test("Standalone loads register snapshot load and error handlers once per grid", async () => {
  const registrations = [];
  const makeGrid = () => ({
    innerHTML: "",
    addEventListener(type, _handler, capture) {
      registrations.push({ grid: this, type, capture });
    },
  });
  const first = makeGrid();
  const second = makeGrid();
  const win = fixture().win;
  await loadZonesLines(first, async () => cameras, win);
  resetZonesLines(first);
  setCameraIdInUrl("camera1", win);
  await loadZonesLines(first, async () => cameras, win);
  await loadZonesLines(second, async () => cameras, win);
  assert.deepEqual(registrations, [
    { grid: first, type: "error", capture: true },
    { grid: first, type: "load", capture: true },
    { grid: second, type: "error", capture: true },
    { grid: second, type: "load", capture: true },
  ]);
});

test("Selected view keeps the unmodified snapshot inside a viewport and shared workspace", () => {
  for (const camera of [
    cameras[0],
    cameras[1],
    { ...cameras[0], snapshot_url: null },
    { ...cameras[0], snapshot_url: null, status: "<script>bad</script>" },
  ]) {
    const html = renderSelectedCamera(camera);
    const snapshot = snapshotMarkup(camera);
    assert.ok(
      html.includes(
        `<div class="zone-camera-frame zone-camera-preview">${snapshot}<div class="zone-saved-shapes zone-saved-geometry"></div><div class="zone-overlay" hidden></div><div class="zone-edit-handles"></div></div>`,
      ),
    );
    assert.match(
      html,
      /class="zone-camera-workspace">\s*<div class="zone-toolbar" hidden><\/div>\s*<div class="zone-camera-image-area">/,
    );
    assert.match(
      html,
      /<\/div>\s*<section class="zone-camera-labels"[\s\S]*<\/section>\s*<\/div>\s*<\/div>$/,
    );
    if (!camera.snapshot_url && camera.status !== "offline") {
      assert.match(
        html,
        /<p class="zone-camera-snapshot-note">Snapshot unavailable<\/p>/,
      );
    } else {
      assert.doesNotMatch(html, /zone-camera-snapshot-note/);
    }
    // The only <svg> is the placeholder's icon.
    assert.doesNotMatch(
      html,
      /<script>|<svg(?! class="video-signal-icon")|<iframe/,
    );
  }
});

test("Selected view presents secondary location and a compact factual information strip", () => {
  const html = renderSelectedCamera(cameras[0]);
  assert.match(html, /class="zone-camera-back"[^>]*data-all-cameras/);
  assert.match(
    html,
    /<h3>Entrance <span class="zone-camera-location">\/ Door<\/span><\/h3>/,
  );
  assert.match(
    html,
    /<section class="zone-camera-labels"[^>]*>\s*<h4>Zones &amp; lines<\/h4>\s*<div class="zone-edit-selection" hidden><\/div>\s*<div>\s*<div class="zone-saved-lists"><\/div>\s*<ul class="zone-draft-list"><\/ul>\s*<\/div>\s*<div class="zone-draw-panel" hidden><\/div>\s*<\/section>/,
  );
  assert.doesNotMatch(html, /not loaded|<button|<svg/);
});

test("Keyboard selection focuses All cameras and returning restores the selected card without scrolling", async () => {
  const f = fixture();
  initZonesLines(f.grid, async () => cameras, f.win);
  await loadZonesLines(f.grid, async () => cameras, f.win);
  assert.deepEqual(f.focused, []);
  f.click("camera2", { detail: 0 });
  await tick();
  assert.deepEqual(f.focused, [{ id: null, options: { preventScroll: true } }]);
  f.click(null, { detail: 0 });
  await tick();
  assert.deepEqual(f.focused[1], {
    id: "camera2",
    options: { preventScroll: true },
  });
});

test("Direct loads, mouse navigation and modified keyboard clicks do not move focus", async () => {
  const f = fixture("/zones-lines?camera=camera1");
  initZonesLines(f.grid, async () => cameras, f.win);
  await loadZonesLines(f.grid, async () => cameras, f.win);
  f.click(null, { detail: 1 });
  await tick();
  f.click("camera2", { detail: 1 });
  await tick();
  assert.equal(f.click(null, { detail: 0, metaKey: true }), false);
  assert.deepEqual(f.focused, []);
});

test("Pending keyboard navigation cannot steal moved focus or focus an invalidated view", async () => {
  for (const invalidate of [false, true]) {
    const f = fixture();
    let resolve;
    initZonesLines(
      f.grid,
      () =>
        new Promise((done) => {
          resolve = done;
        }),
      f.win,
    );
    f.click("camera1", { detail: 0 });
    if (invalidate) resetZonesLines(f.grid);
    else f.grid.ownerDocument.activeElement = { name: "another control" };
    resolve(cameras);
    await tick();
    assert.deepEqual(f.focused, []);
  }
});

test("Returning by keyboard tolerates a camera removed during navigation", async () => {
  const f = fixture("/zones-lines?camera=removed");
  initZonesLines(f.grid, async () => cameras, f.win);
  f.click(null, { detail: 0 });
  await tick();
  assert.deepEqual(f.focused, []);
  assert.match(f.grid.innerHTML, /zone-camera-card/);
});

test("Snapshot timers follow camera switches, overview returns and route exits", async (t) => {
  t.mock.timers.enable({ apis: ["setInterval", "Date"], now: 0 });
  const f = fixture();
  const records = [
    cameras[0],
    { ...cameras[1], camera_id: null, status: "online" },
    { id: "offline", status: "offline" },
    { id: "missing", status: "online" },
  ];
  const activeTimers = new Set();
  const requests = [];
  const image = {
    set src(value) {
      requests.push(value);
    },
  };
  let delayedStatus;
  let statusRequests = 0;
  const fetchCameras = async () => {
    statusRequests++;
    return delayedStatus ?? records;
  };
  Object.assign(f.win, {
    URL,
    setInterval(callback, delay) {
      const timer = globalThis.setInterval(callback, delay);
      activeTimers.add(timer);
      assert.equal(activeTimers.size, 1);
      return timer;
    },
    clearInterval(timer) {
      activeTimers.delete(timer);
      globalThis.clearInterval(timer);
    },
  });
  const findCard = f.grid.querySelectorAll;
  f.grid.querySelectorAll = function (selector) {
    return findCard.call(this, selector).map((card) => ({
      ...card,
      querySelector: () => image,
    }));
  };
  const findBack = f.grid.querySelector;
  f.grid.querySelector = function (selector) {
    return selector === ".zone-camera-frame img"
      ? image
      : findBack.call(this, selector);
  };
  let hidden = false;
  f.grid.closest = () => (hidden ? {} : null);
  initZonesLines(f.grid, fetchCameras, f.win);
  let load;
  const navigate = initRouter((view) => {
    resetZonesLines(f.grid);
    if (view === "zonesLines")
      load = loadZonesLines(f.grid, fetchCameras, f.win);
  }, f.win);
  await load;

  f.click("camera1");
  await tick();
  t.mock.timers.tick(30000);
  await tick();
  assert.deepEqual(requests, ["http://localhost/snapshot1?t=30000"]);

  hidden = true;
  t.mock.timers.tick(30000);
  await tick();
  assert.equal(requests.length, 1);
  hidden = false;
  f.click(null);
  await tick();
  t.mock.timers.tick(30000);
  await tick();
  assert.deepEqual(requests.slice(1), [
    "http://localhost/snapshot1?t=90000",
    "http://localhost/snapshot2?t=90000",
  ]);

  f.click("camera2");
  await tick();
  t.mock.timers.tick(30000);
  await tick();
  assert.equal(requests.length, 4);
  assert.equal(requests.at(-1), "http://localhost/snapshot2?t=120000");
  f.go(-2);
  await load;
  t.mock.timers.tick(30000);
  await tick();
  assert.equal(requests.length, 5);
  assert.equal(requests.at(-1), "http://localhost/snapshot1?t=150000");
  for (const id of ["offline", "missing"]) {
    f.click(id);
    await tick();
    assert.equal(activeTimers.size, 1);
    t.mock.timers.tick(30000);
    await tick();
    assert.equal(requests.length, 5);
  }
  f.click("camera1");
  await tick();
  assert.equal(activeTimers.size, 1);
  let resolveStatus;
  let media;
  Object.defineProperty(image, "outerHTML", {
    set(markup) {
      media = markup;
    },
  });
  delayedStatus = new Promise((resolve) => {
    resolveStatus = resolve;
  });
  const beforePoll = statusRequests;
  t.mock.timers.tick(30000);
  assert.equal(requests.at(-1), "http://localhost/snapshot1?t=240000");
  t.mock.timers.tick(30000);
  assert.deepEqual(requests.slice(5), [
    "http://localhost/snapshot1?t=240000",
    "http://localhost/snapshot1?t=270000",
  ]);
  assert.equal(statusRequests, beforePoll + 1);

  resolveStatus([
    { ...records[0], status: "offline", snapshot_url: null },
    ...records.slice(1),
  ]);
  await tick();
  assert.match(media, /Camera offline/);
  assert.equal(requests.length, 7);

  delayedStatus = new Promise((resolve) => {
    resolveStatus = resolve;
  });
  t.mock.timers.tick(30000);
  assert.equal(statusRequests, beforePoll + 2);
  navigate("anomalies");
  resolveStatus([{ ...records[0], snapshot_url: "/new-snapshot" }]);
  await tick();
  assert.equal(activeTimers.size, 0);
  t.mock.timers.tick(30000);
  await tick();
  assert.equal(requests.length, 7);
  assert.match(media, /Camera offline/);
});
