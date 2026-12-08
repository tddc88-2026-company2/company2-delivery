import assert from "node:assert/strict";
import test from "node:test";

import {
  loadZonesLines,
  renderSavedGeometry,
  renderSelectedCamera,
} from "../js/zones-lines.js";

const CAMERA_A = "00000000-0000-0000-0000-0000000000a1";
const CAMERA_B = "00000000-0000-0000-0000-0000000000b1";

const camera = (id, cameraId) => ({
  id,
  camera_id: cameraId,
  name: `Camera ${id}`,
  location: "Entrance",
  status: "online",
  snapshot_url: `/${id}.jpg`,
  zone_count: 0,
  line_count: 1,
});

const cameras = [camera("a", CAMERA_A), camera("b", CAMERA_B)];

const gate = {
  line_id: "line-1",
  name: "Gate",
  channel_id: "1",
  points: [
    { x: 0.1, y: 0.2 },
    { x: 0.9, y: 0.8 },
  ],
};

const exit = {
  line_id: "line-2",
  name: "Exit",
  channel_id: "1",
  points: [
    { x: 0.6, y: 0.1 },
    { x: 0.6, y: 0.7 },
  ],
};

const platform = {
  zone_id: "zone-1",
  name: "Platform",
  channel_id: "1",
  polygon: [
    { x: 0.2, y: 0.3 },
    { x: 0.4, y: 0.3 },
    { x: 0.4, y: 0.6 },
  ],
};

const count = (html, pattern) => (html.match(pattern) ?? []).length;

// Camera B has a zone and two lines; camera A has nothing saved.
function api({ lines = () => [gate, exit] } = {}) {
  const paths = [];
  const fetchJson = async (path) => {
    paths.push(path);
    if (path === "/cameras") return cameras;
    if (path === `/cameras/${CAMERA_B}/zones`) return [platform];
    if (path === `/cameras/${CAMERA_B}/lines`) return lines();
    if (path === `/cameras/${CAMERA_A}/zones`) return [];
    if (path === `/cameras/${CAMERA_A}/lines`) return [];
    throw new Error(`Unexpected API request: ${path}`);
  };
  return { paths, fetchJson };
}

function fixture(id) {
  const grid = {
    innerHTML: "",
    classList: { toggle() {} },
    addEventListener() {},
    ownerDocument: { activeElement: null },
  };
  const win = {
    location: { search: `?camera=${id}`, pathname: "/zones-lines" },
  };
  return { grid, win };
}

test("TestU3_23_02_DrawsALineBetweenItsTwoPoints", () => {
  const html = renderSavedGeometry([], [gate]);

  assert.match(html, /<svg[^>]*viewBox="0 0 100 100"/);
  assert.match(
    html,
    /<line class="zone-overlay-line" data-line-id="line-1" x1="10" y1="20" x2="90" y2="80" \/>/,
  );
});

test("TestU3_23_02_NamesEachLineAtItsMidpoint", () => {
  const html = renderSavedGeometry([], [gate]);

  assert.match(
    html,
    /<span class="zone-shape-label" data-line-id="line-1" style="left: 50%; top: 50%">Gate<\/span>/,
  );
  // Names are HTML, not SVG text, so they do not stretch with the image.
  assert.doesNotMatch(html, /<text\b/);
});

test("TestU3_23_02_MultipleLinesRetainIndependentGeometry", () => {
  const html = renderSavedGeometry([], [gate, exit]);

  assert.equal(count(html, /<line\b/g), 2);
  assert.match(html, /data-line-id="line-1" x1="10" y1="20" x2="90" y2="80"/);
  assert.match(html, /data-line-id="line-2" x1="60" y1="10" x2="60" y2="70"/);
  assert.match(html, /left: 60%; top: 40%">Exit</);
});

test("TestU3_23_02_ZonesAndLinesShareOneOverlay", () => {
  const html = renderSavedGeometry([platform], [gate]);

  assert.equal(count(html, /<svg\b/g), 1);
  assert.match(
    html,
    /<svg[^>]*>.*<polygon[^>]*data-zone-id="zone-1".*<line[^>]*data-line-id="line-1".*<\/svg>/,
  );
  assert.match(html, />Platform<\/span>/);
  assert.match(html, />Gate<\/span>/);
});

test("TestU3_23_02_EscapesLineNamesAndIdentifiers", () => {
  const html = renderSavedGeometry(
    [],
    [{ ...gate, line_id: 'line-"bad"', name: "<b>Gate & dock</b>" }],
  );

  assert.doesNotMatch(html, /<b>/);
  assert.match(html, /&lt;b&gt;Gate &amp; dock&lt;\/b&gt;/);
  assert.match(html, /data-line-id="line-&quot;bad&quot;"/);
});

test("TestU3_23_02_IgnoresLinesWithoutTwoPointsOnTheImage", () => {
  const html = renderSavedGeometry(
    [],
    [
      { ...gate, line_id: "one-point", points: [{ x: 0.1, y: 0.1 }] },
      {
        ...gate,
        line_id: "three-points",
        points: [...gate.points, { x: 0.5, y: 0.5 }],
      },
      {
        ...gate,
        line_id: "off-image",
        points: [
          { x: 0.1, y: 0.1 },
          { x: 1.2, y: 0.5 },
        ],
      },
      { ...gate, line_id: "no-points", points: null },
      exit,
    ],
  );

  assert.equal(count(html, /<line\b/g), 1);
  assert.match(html, /data-line-id="line-2"/);
  assert.doesNotMatch(html, /Gate/);
});

test("TestU3_23_02_KeepsSavedLinesReadyForSnapshotRecovery", () => {
  for (const unavailable of [
    { ...cameras[1], status: "offline", snapshot_url: null },
    { ...cameras[1], snapshot_url: null },
  ]) {
    const html = renderSelectedCamera(unavailable, { lines: [gate] });
    assert.match(html, /zone-camera-overlay/);
    assert.match(html, /<line\b/);
    assert.doesNotMatch(html, /<img\b/);
  }
});

test("TestU3_23_02_LoadsSavedLinesUsingDatabaseCameraId", async () => {
  const { grid, win } = fixture("b");
  const { paths, fetchJson } = api();

  await loadZonesLines(grid, fetchJson, win);

  assert.deepEqual(paths, [
    "/cameras",
    `/cameras/${CAMERA_B}/zones`,
    `/cameras/${CAMERA_B}/lines`,
  ]);
  assert.match(grid.innerHTML, /src="\/b\.jpg"/);
  assert.match(grid.innerHTML, /data-zone-id="zone-1"/);
  assert.match(grid.innerHTML, /data-line-id="line-1"/);
  assert.match(grid.innerHTML, /data-line-id="line-2"/);
  assert.doesNotMatch(grid.innerHTML, /Could not load/);
});

test("TestU3_23_02_FailedLinesKeepZonesAndShowError", async () => {
  const originalWarn = console.warn;
  console.warn = () => {};
  try {
    for (const lines of [
      () => {
        throw new Error("Could not load lines");
      },
      () => null,
      () => ({ lines: [] }),
    ]) {
      const { grid, win } = fixture("b");
      await loadZonesLines(grid, api({ lines }).fetchJson, win);

      assert.match(grid.innerHTML, /data-zone-id="zone-1"/);
      assert.doesNotMatch(grid.innerHTML, /<line\b/);
      assert.match(
        grid.innerHTML,
        /<p role="alert">Could not load saved lines\. <button [^>]*data-zone-action="reload-saved" data-kind="lines"[^>]*>Retry<\/button><\/p>/,
      );
      assert.doesNotMatch(grid.innerHTML, /Could not load saved zones/);
    }
  } finally {
    console.warn = originalWarn;
  }
});

test("TestU3_23_03_NoZonesOrLinesShowsOnlyTheImage", async () => {
  assert.equal(renderSavedGeometry([], []), "");

  const { grid, win } = fixture("a");
  await loadZonesLines(grid, api().fetchJson, win);

  assert.match(grid.innerHTML, /src="\/a\.jpg"/);
  assert.doesNotMatch(grid.innerHTML, /zone-camera-overlay|<polygon|<line\b/);
  assert.doesNotMatch(grid.innerHTML, /role="alert"/);
});

test("TestU3_23_03_CameraAShowsNoLinesFromCameraB", async () => {
  const { grid, win } = fixture("b");
  const { fetchJson } = api();

  await loadZonesLines(grid, fetchJson, win);
  assert.match(grid.innerHTML, /data-line-id="line-1"/);

  win.location.search = "?camera=a";
  await loadZonesLines(grid, fetchJson, win);

  assert.match(grid.innerHTML, /src="\/a\.jpg"/);
  assert.doesNotMatch(grid.innerHTML, /data-line-id|data-zone-id|Gate/);
});

test("Saved lines show their direction and sides A and B", () => {
  const html = renderSavedGeometry([], [gate, exit]);

  assert.equal(count(html, /<div class="line-directions"/g), 1);
  // An arrowhead at each line's end and its sides A and B by its start.
  assert.match(
    html,
    /<span class="line-arrow" style="left: 90.00%; top: 80.00%; --dx: 0.8; --dy: 0.6"><\/span><span class="line-sides" style="left: 10.00%; top: 20.00%; --dx: 0.8; --dy: 0.6"><span class="line-side">A<\/span><span class="line-side line-side-b">B<\/span><\/span>/,
  );
  assert.match(
    html,
    /class="line-arrow" style="left: 60.00%; top: 70.00%; --dx: 0; --dy: 0.6"/,
  );
  assert.equal(renderSavedGeometry([platform], []).includes("line-"), false);
});

test("Saved lines describe their direction and sides A and B for screen readers", () => {
  const html = renderSavedGeometry([], [gate, exit]);

  assert.match(
    html,
    /<ul class="visually-hidden" aria-label="Line directions"><li>Gate: from \[0\.100, 0\.200\] to \[0\.900, 0\.800\]\. Side A is to the left of the direction, side B to the right\.<\/li><li>Exit: from \[0\.600, 0\.100\] to \[0\.600, 0\.700\]\. Side A is to the left of the direction, side B to the right\.<\/li><\/ul>/,
  );
  // No list without lines.
  assert.doesNotMatch(renderSavedGeometry([platform], []), /Line directions/);
});

// The final coordinates are listed with each saved zone and line, not
// only while drawing.
test("TestU3_27_13_SavedLinesAndZonesListTheirCoordinates", () => {
  const html = renderSelectedCamera(cameras[1], {
    zones: [platform],
    lines: [gate],
  });

  assert.match(
    html,
    /<li>Platform<ol class="zone-corners" aria-label="Corners of Platform"><li>1 · \[0\.200, 0\.300\]<\/li><li>2 · \[0\.400, 0\.300\]<\/li><li>3 · \[0\.400, 0\.600\]<\/li><\/ol><\/li>/,
  );
  assert.match(
    html,
    /<li>Gate<ol class="zone-corners" aria-label="Points of Gate"><li>Start · \[0\.100, 0\.200\]<\/li><li>End · \[0\.900, 0\.800\]<\/li><\/ol><\/li>/,
  );
});

test("TestU3_27_04_SavedCoordinatesOnTheImageEdgesShowAsZeroAndOne", () => {
  const corner = {
    ...gate,
    name: "<b>Edge</b>",
    points: [
      { x: 0, y: 0 },
      { x: 1, y: 1 },
    ],
  };
  const html = renderSelectedCamera(cameras[1], { lines: [corner] });

  assert.match(
    html,
    /aria-label="Points of &lt;b&gt;Edge&lt;\/b&gt;"><li>Start · \[0\.000, 0\.000\]<\/li><li>End · \[1\.000, 1\.000\]<\/li>/,
  );
  assert.doesNotMatch(html, /<b>/);
});

test("Saved items without usable points list no coordinates", () => {
  const html = renderSelectedCamera(cameras[1], {
    zones: [{ ...platform, polygon: null }],
    lines: [{ ...gate, points: [{ x: "a", y: 0 }, gate.points[1]] }],
  });

  assert.match(html, /<li>Platform<\/li>/);
  assert.match(html, /<li>Gate<\/li>/);
  assert.doesNotMatch(html, /zone-corners/);
});
