import { test } from "node:test";
import { setImmediate } from "node:timers/promises";
import { URL } from "node:url";
import assert from "node:assert/strict";
import {
  renderZonesLinesCameras,
  renderSavedGeometry,
  loadZonesLines,
  resetZonesLines,
} from "../js/zones-lines.js";

test("TestU3_22_01_ShowsAvailableCameras", () => {
  const html = renderZonesLinesCameras([
    { id: "cam-1", name: "Entrance", location: "Main building" },
    { id: "cam-2", name: "Exit", location: "North wing" },
  ]);

  assert.match(html, /Entrance/);
  assert.match(html, /Main building/);
  assert.match(html, /Exit/);
  assert.match(html, /North wing/);
  assert.equal((html.match(/class="zone-camera-card"/g) || []).length, 2);
});

test("TestU3_22_01_LoadsCamerasFromAPI", async () => {
  const grid = { innerHTML: "" };
  let requestedPath = null;

  await loadZonesLines(grid, async (path) => {
    requestedPath = path;
    return [{ id: "cam-1", name: "Entrance" }];
  });

  assert.equal(requestedPath, "/cameras");
  assert.match(grid.innerHTML, /Entrance/);
});

test("TestU3_22_01_EscapesCameraNames", () => {
  const html = renderZonesLinesCameras([
    { id: "cam-1", name: "<script>alert(1)</script>" },
  ]);

  assert.doesNotMatch(html, /<script>/);
  assert.match(html, /&lt;script&gt;/);
});

test("TestU3_22_04_ShowsMessagesWhenNoCamerasExist", async () => {
  const grid = { innerHTML: "" };

  await loadZonesLines(grid, async () => []);

  assert.match(grid.innerHTML, /No cameras registered/);
  assert.doesNotMatch(grid.innerHTML, /zone-camera-card/);
});

test("TestU3_22_04_ShowsErrorWhenCameraRequestFails", async () => {
  const grid = { innerHTML: "" };
  const originalWarn = console.warn;
  console.warn = () => {};

  try {
    await loadZonesLines(grid, async () => {
      throw new Error("API unavailable");
    });

    assert.match(grid.innerHTML, /Could not load cameras/);
    assert.doesNotMatch(grid.innerHTML, /No cameras registered/);
  } finally {
    console.warn = originalWarn;
  }
});

test("TestU3_22_02_ShowsCameraNamesAndZoneLineCounts", () => {
  const html = renderZonesLinesCameras([
    {
      id: "camera1",
      name: "Entrance",
      location: "Door",
      zone_count: 2,
      line_count: 1,
    },
    {
      id: "camera2",
      name: "Lab",
      location: "Room 2",
      zone_count: 0,
      line_count: 0,
    },
  ]);

  assert.match(html, /Entrance/);
  assert.match(html, /Lab/);
  assert.match(html, /2 zones · 1 line/);
  assert.match(html, /0 zones · 0 lines/);
});

test("TestU3_22_01_RendersCameraSnapshotsAndEscapesAttributes", () => {
  const html = renderZonesLinesCameras([
    {
      id: 'cam-"1',
      name: 'Entrance "north"',
      location: "<Main building>",
      snapshot_url: '/api/cameras/1/snapshot?x=1&label="north"',
      zone_count: 2,
      line_count: 3,
    },
  ]);

  assert.match(html, /class="zone-camera-preview"/);
  assert.match(html, /class="zone-camera-info"/);
  assert.match(html, /<h3>Entrance &quot;north&quot;<\/h3>/);
  assert.match(html, /&lt;Main building&gt;/);
  assert.match(html, /data-cam="cam-&quot;1"/);
  assert.match(
    html,
    /src="\/api\/cameras\/1\/snapshot\?x=1&amp;label=&quot;north&quot;"/,
  );
  assert.match(html, /alt="Snapshot from Entrance &quot;north&quot;"/);
  assert.match(html, /loading="lazy"/);
});

test("TestU3_22_01_MissingSnapshotsAndLocationsShowFallbacks", () => {
  const html = renderZonesLinesCameras([{ id: "cam-1", name: "Entrance" }]);

  // No status and no snapshot: there is no image to show.
  assert.match(html, /No image/);
  assert.match(html, /Location not specified/);
  assert.doesNotMatch(html, /<img/);
  assert.doesNotMatch(html, /<button|<canvas|<iframe/);
});

test("Zones & lines overview retries snapshots when camera status polling fails", async (t) => {
  t.mock.timers.enable({ apis: ["setInterval", "Date"], now: 0 });
  const cameras = [
    {
      id: "ready",
      name: "Entrance",
      status: "online",
      snapshot_url: "/snapshot?channel=1",
    },
    { id: "offline", status: "offline", snapshot_url: "/offline" },
    { id: "missing", status: "online" },
  ];
  const changes = [];
  const snapshot = {
    tagName: "IMG",
    ownerDocument: {
      createElement: () => ({ remove: () => changes.push("removed") }),
    },
    after: (fallback) => changes.push(fallback.textContent),
    set src(value) {
      changes.push(value);
    },
  };
  const mediaChanges = [];
  const preview = (id) => ({
    set outerHTML(markup) {
      mediaChanges.push({ id, markup });
    },
  });
  const handlers = new Map();
  const grid = {
    innerHTML: "",
    ownerDocument: { hidden: false },
    addEventListener(type, handler, capture) {
      assert.equal(capture, true);
      handlers.set(type, handler);
    },
    querySelectorAll(selector) {
      assert.equal(selector, ".zone-camera-card");
      return cameras.map((camera) => ({
        dataset: { cam: camera.id },
        querySelector: (selector) => {
          if (selector.endsWith("img"))
            return camera.id === "ready" ? snapshot : null;
          return preview(camera.id);
        },
      }));
    },
  };
  const win = {
    URL,
    location: new URL("https://dashboard.test/zones-lines"),
    setInterval: globalThis.setInterval,
    clearInterval: globalThis.clearInterval,
  };

  let statusRequests = 0;
  const warn = t.mock.method(console, "warn", () => {});
  await loadZonesLines(
    grid,
    async () => {
      statusRequests++;
      if (statusRequests === 2) throw new Error("Camera list unavailable");
      if (statusRequests === 3) return { invalid: true };
      return cameras.map((camera) => ({ ...camera }));
    },
    win,
  );
  const gallery = grid.innerHTML;
  assert.doesNotMatch(gallery, /Snapshot unavailable|onerror=/);
  handlers.get("error")({ target: snapshot });
  handlers.get("error")({ target: snapshot });
  assert.equal(snapshot.hidden, true);
  t.mock.timers.tick(29999);
  assert.deepEqual(changes, ["Snapshot unavailable"]);
  t.mock.timers.tick(1);
  await setImmediate();
  assert.equal(snapshot.loading, "eager");
  assert.equal(snapshot.hidden, true);
  assert.equal(
    changes.at(-1),
    "https://dashboard.test/snapshot?channel=1&t=30000",
  );
  handlers.get("load")({ target: snapshot });
  assert.equal(snapshot.hidden, false);
  t.mock.timers.tick(30000);
  await setImmediate();
  assert.deepEqual(changes, [
    "Snapshot unavailable",
    "https://dashboard.test/snapshot?channel=1&t=30000",
    "removed",
    "https://dashboard.test/snapshot?channel=1&t=60000",
  ]);
  assert.equal(grid.innerHTML, gallery);
  assert.deepEqual(mediaChanges, []);
  assert.equal(warn.mock.callCount(), 2);

  cameras[1].status = "online";
  cameras[2].snapshot_url = "/now-configured";
  t.mock.timers.tick(30000);
  await setImmediate();
  assert.deepEqual(
    mediaChanges.map(({ id }) => id),
    ["missing"],
  );
  assert.match(mediaChanges[0].markup, /<img src="\/now-configured"/);
  assert.equal(grid.innerHTML, gallery);

  grid.ownerDocument.hidden = true;
  t.mock.timers.tick(30000);
  await setImmediate();
  assert.equal(statusRequests, 4);
  grid.ownerDocument.hidden = false;
  resetZonesLines(grid);
  t.mock.timers.tick(30000);
  await setImmediate();
  assert.equal(statusRequests, 4);
});

test("TestU3_22_01_ShowsLoadingUntilCameraRequestResolves", async () => {
  const grid = { innerHTML: "" };
  let resolve;
  const pending = loadZonesLines(
    grid,
    () => new Promise((done) => (resolve = done)),
  );
  assert.match(grid.innerHTML, /Loading cameras/);
  resolve([{ id: "cam-1", name: "Entrance" }]);
  await pending;
  assert.match(grid.innerHTML, /Entrance/);
  assert.doesNotMatch(grid.innerHTML, /Loading cameras/);
});

test("TestU3_22_04_InvalidAPIResponseShowsErrorState", async () => {
  const grid = { innerHTML: "" };
  const originalWarn = console.warn;
  console.warn = () => {};
  try {
    await loadZonesLines(grid, async () => ({ cameras: [] }));
    assert.match(grid.innerHTML, /Could not load cameras/);
  } finally {
    console.warn = originalWarn;
  }
});

test("TestU3_22_01_OfflineCamerasStillRequestConfiguredSnapshots", () => {
  const html = renderZonesLinesCameras([
    {
      id: "offline",
      name: "Offline",
      status: "offline",
      snapshot_url: "/snapshot",
    },
  ]);
  assert.match(html, /<img src="\/snapshot"/);
});

test("TestU3_22_01_MissingSnapshotURLsShowStatusPlaceholders", () => {
  for (const [status, label] of [
    ["online", "Online"],
    ["connecting", "Connecting"],
    ["unknown", "No image"],
  ]) {
    const html = renderZonesLinesCameras([
      { id: "cam", name: "Camera", status },
    ]);
    assert.match(
      html,
      // "No image" has the player's icon before it.
      new RegExp(
        `<div class="camera-placeholder">(<svg[^]*</svg>)?${label}</div>`,
      ),
    );
    assert.doesNotMatch(html, /<img|Snapshot unavailable/);
  }
});

// Requirement: U3-23-01. Saved zones use SVG geometry and separate HTML labels.
test("TestU3_23_01_SavedZonesUseSVGPolygonsAndUnstretchedHTMLLabels", () => {
  const html = renderSavedGeometry([
    {
      zone_id: "z1",
      name: "Entrance <north>",
      polygon: [
        { x: 0.1, y: 0.2 },
        { x: 0.3, y: 0.2 },
        { x: 0.2, y: 0.5 },
      ],
    },
  ]);
  assert.match(html, /<svg[^>]*viewBox="0 0 100 100"/);
  assert.match(html, /<polygon[^>]*data-zone-id="z1"/);
  assert.match(html, /points="10,20 30,20 20,50"/);
  assert.match(html, /class="zone-shape-label"/);
  assert.match(html, /left: 20%; top: 30%/);
  assert.match(html, /Entrance &lt;north&gt;/);
  assert.doesNotMatch(html, /<text[\s>]/);
});

test("TestU3_23_01_InvalidSavedZonesKeepCameraAndShowError", async () => {
  for (const badResponse of [null, "unexpected", { zones: [] }]) {
    const grid = { innerHTML: "" };
    const win = { location: { search: "?camera=camera1" } };
    const originalWarn = console.warn;
    console.warn = () => {};
    try {
      await loadZonesLines(
        grid,
        async (path) =>
          path === "/cameras"
            ? [
                {
                  id: "camera1",
                  name: "Entrance",
                  camera_id: "abc",
                  snapshot_url: "/snapshot",
                },
              ]
            : badResponse,
        win,
      );
      assert.match(grid.innerHTML, /Entrance/);
      assert.match(grid.innerHTML, /Could not load saved zones/);
      assert.doesNotMatch(grid.innerHTML, /Could not load cameras/);
      assert.doesNotMatch(grid.innerHTML, /<polygon/);
    } finally {
      console.warn = originalWarn;
    }
  }
});
