import { afterEach, test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { initStatistics, loadStatistics } from "../js/statistics.js";

const CAMERA = "11111111-1111-4111-8111-111111111111";
const ZONE = "22222222-2222-4222-8222-222222222222";
const QUERY = `?from=2026-11-17&to=2026-11-23&camera=${CAMERA}&measure=events`;

const realFetch = globalThis.fetch;
const realLocation = globalThis.location;

afterEach(() => {
  globalThis.fetch = realFetch;
  globalThis.location = realLocation;
  delete globalThis.document;
});

// Any element the view asks for, created on first use. A click handler
// on the view is kept so a test can click a button by its id.
function fakePage() {
  const page = new Map();
  const fake = (id) => ({
    id,
    hidden: false,
    value: "",
    textContent: "",
    innerHTML: "",
    options: [{ value: "", textContent: "All" }],
    dataset: {},
    attributes: {},
    setAttribute(name, value) {
      this.attributes[name] = value;
    },
    addEventListener(type, listener) {
      this[type] = listener;
    },
    querySelectorAll: () => [],
    appendChild(option) {
      this.options.push(option);
    },
    remove(index) {
      this.options.splice(index, 1);
    },
  });
  const element = (id) => {
    if (!page.has(id)) page.set(id, fake(id));
    return page.get(id);
  };
  globalThis.document = {
    getElementById: element,
    createElement: () => ({}),
  };
  return element;
}

// A button with this id, as event.target.closest finds it.
const clickOn = (id) => ({
  target: { closest: (selector) => (selector === `#${id}` ? { id } : null) },
});

const totals = { events: 120, anomalies: 6, followed_up: 1, high: 1 };

// GET /statistics with one camera and its zone; the zones of the camera
// are answered with zones() and GET /cameras with cameras. The paths
// asked for are kept, and the query of each /statistics request. A path
// in requests.hold is not answered until its release() in requests.held
// is called.
function respond(zones, cameras = [], shown = totals) {
  const requests = [];
  requests.queries = [];
  requests.hold = new Set();
  requests.held = [];
  globalThis.fetch = async (url) => {
    const { pathname: path, searchParams } = new URL(url, "http://localhost");
    requests.push(path);
    if (path === "/api/statistics")
      requests.queries.push(Object.fromEntries(searchParams));
    if (path === "/api/statistics")
      return new Response(
        JSON.stringify({
          period: {
            from: "2026-11-17",
            to: "2026-11-23",
            previous_from: "2026-11-10",
            previous_to: "2026-11-16",
            bucket: "day",
          },
          totals: shown,
          previous_totals: totals,
          trend: [],
          heatmap: [],
          cameras: [
            { camera_id: CAMERA, name: "Entrance", events: 120, anomalies: 6 },
          ],
          zones: [
            { zone_id: ZONE, name: "Doorway", camera_id: CAMERA, events: 50 },
          ],
          object_types: [],
          event_types: [],
        }),
      );
    const answer = new Response(
      JSON.stringify(path === "/api/cameras" ? cameras : zones()),
    );
    if (!requests.hold.has(path)) return answer;
    return new Promise((resolve) =>
      requests.held.push({ path, release: () => resolve(answer) }),
    );
  };
  return requests;
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 10));

test("Refresh loads the statistics and the chosen camera's zones again", async () => {
  const element = fakePage();
  globalThis.location = { pathname: "/statistics", search: QUERY };
  let drawn = [];
  const requests = respond(() => drawn);
  initStatistics();
  const view = element("statisticsView");

  loadStatistics();
  await settle();
  const zonesPath = `/api/cameras/${CAMERA}/zones`;
  assert.deepEqual(
    requests.filter((path) => path !== "/api/cameras"),
    ["/api/statistics", zonesPath],
  );
  const polygon = [
    { x: 0.1, y: 0.1 },
    { x: 0.9, y: 0.1 },
    { x: 0.9, y: 0.9 },
  ];
  drawn = [{ zone_id: ZONE, name: "Doorway", polygon }];
  requests.length = 0;
  requests.hold.add(zonesPath);
  view.click(clickOn("statsRefresh"));
  await settle();
  // While the zones are awaited the map keeps what it showed.
  assert.match(element("statsZoneMap").innerHTML, /No zones/i);

  // A zone drawn since the view opened appears when they arrive.
  for (const { release } of requests.held) release();
  await settle();
  assert.deepEqual(
    requests.filter((path) => path !== "/api/cameras"),
    ["/api/statistics", zonesPath],
  );
  assert.match(element("statsZoneMap").innerHTML, /Doorway/);
  assert.match(element("statsUpdated").textContent, /^Updated /);
});

test("Refresh keeps the camera's image while the zones are reloaded", async () => {
  const element = fakePage();
  // Another camera than the tests before, whose zones the view has kept.
  const cameraId = "33333333-3333-4333-8333-333333333333";
  globalThis.location = {
    pathname: "/statistics",
    search: QUERY.replace(CAMERA, cameraId),
  };
  const polygon = [
    { x: 0.1, y: 0.1 },
    { x: 0.9, y: 0.1 },
    { x: 0.9, y: 0.9 },
  ];
  const camera = {
    camera_id: cameraId,
    name: "Exit",
    snapshot_url: "/snapshots/exit.jpg",
  };
  const requests = respond(
    () => [{ zone_id: ZONE, name: "Doorway", polygon }],
    [camera],
  );
  initStatistics();
  loadStatistics();
  await settle();
  const map = element("statsZoneMap");
  const image = /<img src="\/snapshots\/exit\.jpg"/;
  assert.match(map.innerHTML, image);

  // The zones come back before the cameras: the map is drawn again
  // with the image it already had, not on a plain surface.
  const zonesPath = `/api/cameras/${cameraId}/zones`;
  requests.hold.add(zonesPath).add("/api/cameras");
  element("statisticsView").click(clickOn("statsRefresh"));
  await settle();
  assert.match(map.innerHTML, image);
  const release = (path) =>
    requests.held.find((held) => held.path === path).release();
  release(zonesPath);
  await settle();
  assert.match(map.innerHTML, /Doorway/);
  assert.match(map.innerHTML, image);

  release("/api/cameras");
  await settle();
  assert.match(map.innerHTML, image);
});

test("Refresh keeps the period, the filters and the measure", async () => {
  const element = fakePage();
  globalThis.location = { pathname: "/statistics", search: QUERY };
  const requests = respond(() => []);
  initStatistics();
  loadStatistics();
  await settle();
  const before = element("statsCameras").innerHTML;
  assert.match(before, /120/);

  element("statisticsView").click(clickOn("statsRefresh"));
  await settle();
  assert.equal(requests.queries.length, 2);
  assert.deepEqual(requests.queries[1], requests.queries[0]);
  assert.equal(requests.queries[1].from, "2026-11-17");
  assert.equal(requests.queries[1].to, "2026-11-23");
  assert.equal(requests.queries[1].camera_id, CAMERA);
  // Still All events: the camera's bar shows its 120 events.
  assert.equal(element("statsCameras").innerHTML, before);
});

test("TestU3_35_17_TheEventLogLinkIsOffWhenTheFiltersMatchNoAnomalies", async () => {
  const element = fakePage();
  globalThis.location = { pathname: "/statistics", search: QUERY };
  respond(() => [], [], { ...totals, anomalies: 0 });
  initStatistics();
  loadStatistics();
  await settle();

  assert.equal(element("statsEventLog").disabled, true);
  assert.equal(
    element("statsEventLogNote").textContent,
    "No anomalies to show for these filters.",
  );

  respond(() => []);
  element("statisticsView").click(clickOn("statsRefresh"));
  await settle();
  assert.equal(element("statsEventLog").disabled, false);
  assert.equal(
    element("statsEventLogNote").textContent,
    "The Event log lists each anomaly by when it was detected, and one event can have several, so its count can differ slightly.",
  );
});

test("The Refresh button sits after the measure, like the Baselines one", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  const tags = html.match(/<button[^>]*\bid="statsRefresh"[^>]*>/g) ?? [];
  assert.equal(tags.length, 1);
  assert.match(tags[0], /\bclass="control"/);
  const refresh = html.indexOf('id="statsRefresh"');
  assert.match(
    html.slice(refresh),
    /^id="statsRefresh">\s*Refresh\s*<\/button>/,
  );
  assert.ok(html.indexOf('id="statsMeasure"') < refresh);
  assert.ok(refresh < html.indexOf('id="statsPeriodText"'));
});
