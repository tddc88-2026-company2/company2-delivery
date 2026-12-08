import assert from "node:assert/strict";
import test from "node:test";

import {
  loadZonesLines,
  renderSelectedCamera,
  renderSavedGeometry,
} from "../js/zones-lines.js";

const CAMERA_ID = "00000000-0000-0000-0000-0000000000c1";

const camera = {
  id: "camera1",
  camera_id: CAMERA_ID,
  name: "Camera 1",
  location: "Entrance",
  status: "online",
  snapshot_url: "/snapshot.jpg",
  zone_count: 2,
  line_count: 0,
};

const entrance = {
  zone_id: "zone-1",
  name: "Entrance",
  channel_id: "1",
  polygon: [
    { x: 0.1, y: 0.2 },
    { x: 0.9, y: 0.2 },
    { x: 0.5, y: 1 },
  ],
};

const loadingDock = {
  zone_id: "zone-2",
  name: "Loading dock",
  channel_id: "1",
  polygon: [
    { x: 0.2, y: 0.3 },
    { x: 0.4, y: 0.3 },
    { x: 0.4, y: 0.6 },
    { x: 0.2, y: 0.6 },
  ],
};

function fixture(id = "camera1") {
  const grid = {
    innerHTML: "",
    classList: { toggle() {} },
    addEventListener() {},
    ownerDocument: { activeElement: null },
  };

  const win = {
    location: {
      search: id === null ? "" : `?camera=${encodeURIComponent(id)}`,
      pathname: "/zones-lines",
    },
  };

  return { grid, win };
}

test("TestU3_23_01_RendersPolygonAtSavedCornerPoints", () => {
  const html = renderSavedGeometry([entrance]);

  assert.match(html, /<svg\b/);
  assert.match(html, /viewBox="0 0 100 100"/);
  assert.match(html, /class="zone-overlay-polygon"/);
  assert.match(html, /data-zone-id="zone-1"/);
  assert.match(html, /points="10,20 90,20 50,100"/);
});

test("TestU3_23_01_DisplaysEachZonesName", () => {
  const html = renderSavedGeometry([entrance, loadingDock]);

  assert.match(html, /class="zone-shape-label"/);
  assert.match(html, />Entrance<\/span>/);
  assert.match(html, />Loading dock<\/span>/);

  // Names must not be SVG text, which stretches with the image.
  assert.doesNotMatch(html, /<text\b/);
});

test("TestU3_23_01_MultipleZonesRetainIndependentGeometry", () => {
  const html = renderSavedGeometry([entrance, loadingDock]);

  assert.equal((html.match(/<polygon\b/g) ?? []).length, 2);
  assert.equal((html.match(/class="zone-shape-label"/g) ?? []).length, 2);

  assert.match(html, /data-zone-id="zone-1"/);
  assert.match(html, /points="10,20 90,20 50,100"/);

  assert.match(html, /data-zone-id="zone-2"/);
  assert.match(html, /points="20,30 40,30 40,60 20,60"/);

  // Labels use the same normalised coordinate system as the polygons.
  assert.match(html, /left: 50%; top: 46\.6667%/);
  assert.match(html, /left: 30%; top: 45%/);
});

test("TestU3_23_01_EscapesZoneNamesAndIdentifiers", () => {
  const html = renderSavedGeometry([
    {
      ...entrance,
      zone_id: 'zone-"bad"',
      name: '<script>alert("test")</script>',
    },
  ]);

  assert.doesNotMatch(html, /<script>/);
  assert.doesNotMatch(html, /data-zone-id="zone-"bad"/);
  assert.match(html, /&lt;script&gt;/);
  assert.match(html, /zone-&quot;bad&quot;/);
});

test("TestU3_23_01_IgnoresInvalidPolygonCoordinates", () => {
  const invalid = {
    ...entrance,
    polygon: [
      { x: 0.1, y: 0.2 },
      { x: 1.5, y: 0.2 },
      { x: 0.5, y: 0.8 },
    ],
  };

  const html = renderSavedGeometry([invalid, loadingDock]);

  assert.doesNotMatch(html, /data-zone-id="zone-1"/);
  assert.match(html, /data-zone-id="zone-2"/);
  assert.equal((html.match(/<polygon\b/g) ?? []).length, 1);
});

test("TestU3_23_01_SelectedCameraRendersZonesOverSnapshot", () => {
  const html = renderSelectedCamera(camera, { zones: [entrance] });

  assert.match(html, /<img\b[^>]*src="\/snapshot\.jpg"/);
  assert.match(html, /class="zone-camera-overlay"/);
  assert.match(html, /data-zone-id="zone-1"/);

  const imagePosition = html.indexOf('src="/snapshot.jpg"');
  const overlayPosition = html.indexOf('class="zone-camera-overlay"');

  assert.ok(imagePosition >= 0);
  assert.ok(overlayPosition > imagePosition);
});

test("TestU3_23_01_LoadsSavedZonesUsingDatabaseCameraId", async () => {
  const { grid, win } = fixture();
  const paths = [];

  const fetchJson = async (path) => {
    paths.push(path);

    if (path === "/cameras") return [camera];
    if (path === `/cameras/${CAMERA_ID}/zones`) {
      return [entrance, loadingDock];
    }

    if (path === `/cameras/${CAMERA_ID}/lines`) return [];
    throw new Error(`Unexpected API request: ${path}`);
  };

  await loadZonesLines(grid, fetchJson, win);

  assert.deepEqual(paths, [
    "/cameras",
    `/cameras/${CAMERA_ID}/zones`,
    `/cameras/${CAMERA_ID}/lines`,
  ]);

  assert.match(grid.innerHTML, /data-zone-id="zone-1"/);
  assert.match(grid.innerHTML, /data-zone-id="zone-2"/);
});

test("TestU3_23_03_EmptyZoneListProducesNoOverlay", () => {
  assert.equal(renderSavedGeometry([]), "");

  const html = renderSelectedCamera(camera, { zones: [] });

  assert.match(html, /src="\/snapshot\.jpg"/);
  assert.doesNotMatch(html, /zone-camera-overlay/);
  assert.doesNotMatch(html, /<polygon\b/);
});

test("TestU3_23_03_EmptyApiResponsePreservesCameraImage", async () => {
  const { grid, win } = fixture();

  const fetchJson = async (path) => {
    if (path === "/cameras") return [camera];
    if (path === `/cameras/${CAMERA_ID}/zones`) return [];
    if (path === `/cameras/${CAMERA_ID}/lines`) return [];
    throw new Error(`Unexpected API request: ${path}`);
  };

  await loadZonesLines(grid, fetchJson, win);

  assert.match(grid.innerHTML, /src="\/snapshot\.jpg"/);
  assert.doesNotMatch(grid.innerHTML, /zone-camera-overlay/);
  assert.doesNotMatch(grid.innerHTML, /<polygon\b/);
});

test("TestU3_23_01_KeepsSavedPolygonsReadyForSnapshotRecovery", () => {
  const offline = renderSelectedCamera(
    { ...camera, status: "offline", snapshot_url: null },
    { zones: [entrance] },
  );

  const missingSnapshot = renderSelectedCamera(
    { ...camera, snapshot_url: null },
    { zones: [entrance] },
  );

  assert.match(
    offline,
    /Camera offline<\/div><div class="zone-saved-shapes zone-saved-geometry"><svg class="zone-camera-overlay"/,
  );
  assert.match(
    missingSnapshot,
    /Online<\/div><div class="zone-saved-shapes zone-saved-geometry"><svg class="zone-camera-overlay"/,
  );
  assert.doesNotMatch(offline, /<img/);
  assert.doesNotMatch(missingSnapshot, /<img/);
});

test("TestU3_23_01_OlderZoneResponseCannotReplaceNewerCamera", async () => {
  const { grid, win } = fixture();

  let resolveOldZones;

  const oldZones = new Promise((resolve) => {
    resolveOldZones = resolve;
  });

  const fetchJson = async (path) => {
    if (path === "/cameras") return [camera];
    if (path === `/cameras/${CAMERA_ID}/zones`) return oldZones;
    if (path === `/cameras/${CAMERA_ID}/lines`) return [];
    throw new Error(`Unexpected API request: ${path}`);
  };

  const firstLoad = loadZonesLines(grid, fetchJson, win);

  // Let the first request reach the saved-zones fetch.
  await Promise.resolve();
  await Promise.resolve();

  // Navigate back to the camera overview before it completes.
  win.location.search = "";
  await loadZonesLines(grid, fetchJson, win);

  resolveOldZones([entrance]);
  await firstLoad;

  assert.match(grid.innerHTML, /class="zone-camera-card"/);
  assert.doesNotMatch(grid.innerHTML, /zone-camera-overlay/);
});
