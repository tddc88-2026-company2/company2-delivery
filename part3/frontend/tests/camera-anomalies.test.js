import { test } from "node:test";
import assert from "node:assert/strict";
import {
  CAMERA_FEED_LIMIT,
  createCameraFeed,
  liveAnomaliesHtml,
  liveAnomalyRow,
  liveEventLogLink,
  mergeAnomalies,
} from "../js/camera-anomalies.js";

const CAM = "00000000-0000-0000-0000-0000000000c1";
const OTHER = "00000000-0000-0000-0000-0000000000c2";

function anomaly(n, cameraId = CAM, minute = n) {
  return {
    anomaly_id: `a-${n}`,
    anomaly_type: "unusually_long_duration",
    object_type: "human",
    observed_value: 121,
    score: 0.82,
    detected_at: `2026-11-20T10:${String(minute).padStart(2, "0")}:00Z`,
    camera_id: cameraId,
    camera_name: "Entrance camera",
    location: "Main entrance",
  };
}

const ids = (list) => list.map((a) => a.anomaly_id);

// A feed whose load() answers when the test resolves it.
function feedWithLoads() {
  const loads = [];
  const renders = [];
  const feed = createCameraFeed({
    load: (cameraId) =>
      new Promise((resolve, reject) =>
        loads.push({ cameraId, resolve, reject }),
      ),
    render: (state, newId) =>
      renders.push({
        status: state.status,
        ids: ids(state.anomalies),
        newId,
      }),
  });
  return { feed, loads, renders };
}

const settle = () => new Promise((resolve) => setImmediate(resolve));

test("TestU3_28_01_OnlyTheSelectedCamerasAnomaliesAreShown", async () => {
  const { feed, loads } = feedWithLoads();
  feed.show(CAM);
  loads[0].resolve([anomaly(2), anomaly(1, OTHER)]);
  await settle();
  feed.push(anomaly(3, OTHER));
  feed.push(anomaly(4, CAM.toUpperCase()));

  assert.deepEqual(ids(feed.state.anomalies), ["a-4", "a-2"]);
});

test("TestU3_28_01_NothingIsShownWithoutAnOpenCamera", () => {
  const { feed, loads, renders } = feedWithLoads();
  feed.push(anomaly(1));

  assert.equal(loads.length, 0);
  assert.equal(renders.length, 0);
  assert.deepEqual(feed.state.anomalies, []);
});

test("TestU3_28_02_OpeningACameraLoadsItsMostRecentAnomaliesNewestFirst", async () => {
  const { feed, loads, renders } = feedWithLoads();
  feed.show(CAM);
  assert.equal(loads[0].cameraId, CAM);
  assert.equal(renders.at(-1).status, "loading");

  loads[0].resolve([anomaly(1), anomaly(3), anomaly(2)]);
  await settle();

  assert.equal(feed.state.status, "ready");
  assert.deepEqual(ids(feed.state.anomalies), ["a-3", "a-2", "a-1"]);
});

test("TestU3_28_02_AtMostTwentyAnomaliesAreShown", () => {
  const many = Array.from({ length: 25 }, (_, i) => anomaly(i));
  const merged = mergeAnomalies([many]);

  assert.equal(CAMERA_FEED_LIMIT, 20);
  assert.equal(merged.length, 20);
  assert.equal(merged[0].anomaly_id, "a-24");
});

test("TestU3_28_03_APushedAnomalyGoesToTheTopAndIsHighlighted", async () => {
  const { feed, loads, renders } = feedWithLoads();
  feed.show(CAM);
  loads[0].resolve([anomaly(5), anomaly(4)]);
  await settle();
  // Stored late by Part 2: still on top, as it is new to the operator.
  feed.push(anomaly(9, CAM, 1));

  assert.deepEqual(ids(feed.state.anomalies), ["a-9", "a-5", "a-4"]);
  assert.equal(renders.at(-1).newId, "a-9");
});

test("TestU3_28_03_APushedAnomalyIsShownOnce", async () => {
  const { feed, loads } = feedWithLoads();
  feed.show(CAM);
  loads[0].resolve([anomaly(1)]);
  await settle();
  feed.push(anomaly(1));
  feed.push(anomaly(2));
  feed.push(anomaly(2));

  assert.deepEqual(ids(feed.state.anomalies), ["a-2", "a-1"]);
});

test("TestU3_28_03_AnomaliesPushedWhileLoadingAreKept", async () => {
  const { feed, loads } = feedWithLoads();
  feed.show(CAM);
  feed.push(anomaly(3));
  loads[0].resolve([anomaly(3), anomaly(2)]);
  await settle();

  assert.deepEqual(ids(feed.state.anomalies), ["a-3", "a-2"]);
});

test("TestU3_28_04_ARowCanBeSelected", () => {
  const row = liveAnomalyRow(anomaly(1));

  assert.match(row, /data-anomaly-id="a-1"/);
  assert.match(row, /tabindex="0"/);
});

test("TestU3_28_05_AReconnectReloadsTheList", async () => {
  const { feed, loads } = feedWithLoads();
  feed.show(CAM);
  loads[0].resolve([anomaly(1)]);
  await settle();

  const reloaded = feed.reload();
  assert.equal(loads.length, 2);
  // Stored while disconnected, so never pushed.
  loads[1].resolve([anomaly(3), anomaly(2), anomaly(1)]);
  await reloaded;

  assert.deepEqual(ids(feed.state.anomalies), ["a-3", "a-2", "a-1"]);
});

test("A reconnect without an open camera loads nothing", async () => {
  const { feed, loads } = feedWithLoads();
  await feed.reload();

  assert.equal(loads.length, 0);
});

test("An answer for a camera closed meanwhile is dropped", async () => {
  const { feed, loads } = feedWithLoads();
  feed.show(CAM);
  feed.show(OTHER);
  loads[0].resolve([anomaly(1)]);
  loads[1].resolve([anomaly(2, OTHER)]);
  await settle();

  assert.equal(feed.state.cameraId, OTHER);
  assert.deepEqual(ids(feed.state.anomalies), ["a-2"]);
});

test("Opening the same camera again keeps its list", async () => {
  const { feed, loads } = feedWithLoads();
  feed.show(CAM);
  loads[0].resolve([anomaly(1)]);
  await settle();
  feed.show(CAM);

  assert.equal(loads.length, 1);
  assert.deepEqual(ids(feed.state.anomalies), ["a-1"]);
});

test("Closing the camera empties the list", async () => {
  const { feed, loads } = feedWithLoads();
  feed.show(CAM);
  loads[0].resolve([anomaly(1)]);
  await settle();
  feed.show(null);

  assert.equal(feed.state.status, "idle");
  assert.deepEqual(feed.state.anomalies, []);
});

test("A failed load says so and keeps pushed anomalies", async () => {
  const { feed, loads } = feedWithLoads();
  const warn = console.warn;
  console.warn = () => {};
  try {
    feed.show(CAM);
    feed.push(anomaly(2));
    loads[0].reject(new Error("503"));
    await settle();
  } finally {
    console.warn = warn;
  }

  assert.equal(feed.state.status, "error");
  assert.deepEqual(ids(feed.state.anomalies), ["a-2"]);
  assert.match(liveAnomaliesHtml(feed.state), /Could not load/);
  assert.match(liveAnomaliesHtml(feed.state), /data-anomaly-id="a-2"/);
});

test("The list says when it is loading, empty or failed", () => {
  assert.match(
    liveAnomaliesHtml({ status: "loading", anomalies: [] }),
    /Loading/,
  );
  assert.match(
    liveAnomaliesHtml({ status: "ready", anomalies: [] }),
    /No anomalies from this camera yet/,
  );
  assert.match(
    liveAnomaliesHtml({ status: "error", anomalies: [] }),
    /Could not load/,
  );
});

test("With anomalies the heading gets a link to the camera's anomalies in the Event log", () => {
  const state = { status: "ready", anomalies: [anomaly(2), anomaly(1)] };

  const link = liveEventLogLink(state);

  assert.equal(
    link,
    `<button type="button" class="linkish" data-camera-event-log>See all in Event log →</button>`,
  );
});

test("The link is beside the heading, not under the list", () => {
  const html = liveAnomaliesHtml({
    status: "ready",
    anomalies: [anomaly(2), anomaly(1)],
  });

  assert.match(html, /<\/ul>$/);
  assert.doesNotMatch(html, /data-camera-event-log/);
});

test("Anomalies pushed while loading or after an error keep the link", () => {
  for (const status of ["loading", "error"])
    assert.match(
      liveEventLogLink({ status, anomalies: [anomaly(1)] }),
      /data-camera-event-log/,
      status,
    );
});

test("Without anomalies there is no link to the Event log", () => {
  for (const status of ["idle", "loading", "ready", "error"]) {
    const state = { status, anomalies: [] };

    assert.equal(liveEventLogLink(state), "", status);
    assert.doesNotMatch(liveAnomaliesHtml(state), /Event log/, status);
  }
});

test("A pushed anomaly gives the link while the load is still running", () => {
  const shown = [];
  const feed = createCameraFeed({
    load: () => new Promise(() => {}),
    render: (state) => shown.push(liveEventLogLink(state)),
  });
  feed.show(CAM);

  feed.push(anomaly(1));

  assert.equal(shown[0], "");
  assert.match(shown.at(-1), /data-camera-event-log/);
});

test("A row shows the time, headline and severity, escaped", () => {
  const row = liveAnomalyRow({
    ...anomaly(1),
    anomaly_id: '"><script>',
    score: 1.2,
  });

  assert.match(row, /<span class="pill high">High<\/span>/);
  assert.doesNotMatch(row, /<script>/);
});
