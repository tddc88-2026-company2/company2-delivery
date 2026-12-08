import { afterEach, test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  closeAnomalyDetail,
  initAnomalyDetail,
  detailHead,
  normalToggle,
  factRows,
  factsTable,
  openAnomalyDetail,
  openEventDetail,
  notesHtml,
  submitNote,
  updateNoteButton,
} from "../js/anomaly-detail.js";
import { eventLogCard } from "../js/event-log.js";
import { fmtDateTime } from "../js/format.js";
import { onStarToggled } from "../js/saved.js";
import { initStars } from "../js/star.js";

const anomaly = {
  anomaly_id: "00000000-0000-0000-0000-000000000401",
  anomaly_type: "unusually_long_duration",
  score_method: "percentile",
  object_type: "unknown",
  observed_value: 2.7,
  detected_at: "2026-09-20T20:09:15Z",
  camera_name: "Entrance camera",
  location: "Main entrance",
};

const realFetch = globalThis.fetch;
let page;

function fakeToggle() {
  return {
    textContent: "",
    attributes: {},
    addEventListener(type, listener) {
      this[type] = listener;
    },
    setAttribute(name, value) {
      this.attributes[name] = value;
    },
  };
}

// A card star (render.js's starButton) as the browser makes it. dataset
// is { anomalyId } for an anomaly's star, { eventId } for an event's.
function fakeStar(anomalyId, saved, dataset = { anomalyId }) {
  const attributes = { "aria-pressed": String(saved) };
  return {
    dataset,
    title: "",
    textContent: saved ? "★" : "☆",
    getAttribute: (name) => attributes[name],
    setAttribute: (name, value) => {
      attributes[name] = value;
    },
    closest(selector) {
      return selector === ".star" ? this : null;
    },
  };
}

// Where the panel puts its star: each markup written gives a new
// star, and the earlier one is gone from the page, as in the browser.
function starHolder() {
  let html = "";
  return {
    star: null,
    get innerHTML() {
      return html;
    },
    set innerHTML(value) {
      html = value;
      const saved = value.includes('aria-pressed="true"');
      const id = value.match(/data-anomaly-id="([^"]*)"/)?.[1];
      const eventId = value.match(/data-event-id="([^"]*)"/)?.[1];
      if (id) this.star = fakeStar(id, saved);
      else if (eventId) this.star = fakeStar(null, saved, { eventId });
      else this.star = null;
    },
  };
}

// openAnomalyDetail writes into these elements from index.html.
function focusable() {
  return {
    isConnected: true,
    tabIndex: 0,
    focus() {
      document.activeElement = this;
    },
    matches() {
      return false;
    },
    getClientRects() {
      return [1];
    },
    addEventListener(type, listener) {
      this[type] = listener;
    },
  };
}

function fakeVideoArea() {
  let innerHTML = "";
  let textContent = "Snapshot / video of the event, coming soon";
  let videoEl = null;
  return {
    className: "placeholder snapshot",
    get innerHTML() {
      return innerHTML;
    },
    set innerHTML(val) {
      innerHTML = val;
      if (val && val.includes("<video")) {
        videoEl = {
          paused: false,
          loaded: false,
          attributes: { src: "active" },
          pause() {
            this.paused = true;
          },
          removeAttribute(name) {
            delete this.attributes[name];
          },
          querySelectorAll(sel) {
            if (sel === "source") return [{ remove() {} }];
            return [];
          },
          load() {
            this.loaded = true;
          },
        };
      } else {
        videoEl = null;
      }
    },
    get textContent() {
      return textContent;
    },
    set textContent(val) {
      textContent = val;
      innerHTML = "";
      videoEl = null;
    },
    querySelector(sel) {
      if (sel === "video") return videoEl;
      return null;
    },
  };
}

function fakePage() {
  page = {
    detailPanel: {
      ...focusable(),
      hidden: true,
      querySelectorAll() {
        return [page.detailClose];
      },
    },
    detailClose: focusable(),
    detailSave: starHolder(),
    detailScrim: { ...focusable(), hidden: true },
    detailContent: { hidden: true },
    detailError: { hidden: true },
    detailNotFound: { hidden: true },
    detailTitle: { textContent: "" },
    detailMeta: { textContent: "" },
    detailSeverity: { innerHTML: "" },
    detailExplanation: { hidden: true, textContent: "" },
    detailComparison: { hidden: true, innerHTML: "" },
    detailNotes: { textContent: "", innerHTML: "" },
    detailNoteInput: {
      value: "",
      disabled: false,
      focus() {},
      addEventListener() {},
    },
    detailNoteSubmit: {
      disabled: true,
    },
    detailNoteError: {
      hidden: true,
    },
    detailNoteForm: {
      addEventListener() {},
    },
    detailMore: { hidden: true },
    detailRaw: { hidden: true },
    detailMoreToggle: fakeToggle(),
    detailFacts: { innerHTML: "" },
    detailNormalToggle: {
      ...focusable(),
      hidden: true,
      disabled: false,
      textContent: "",
      title: "",
    },
    detailNormalError: { textContent: "" },
    videoArea: fakeVideoArea(),
  };
  globalThis.document = {
    activeElement: focusable(),
    getElementById: (id) => page[id],
    querySelector: () => null,
    querySelectorAll: () => [],
    addEventListener(type, listener) {
      this[type] = listener;
    },
  };
}

function respondWith(body, status = 200) {
  globalThis.fetch = async (url) => {
    if (String(url).endsWith("/comments")) {
      return new Response(JSON.stringify([]), { status: 200 });
    }
    if (typeof url === "string" && url.includes("/video/info")) {
      return new Response(JSON.stringify({ exists: false }), { status: 200 });
    }
    return new Response(JSON.stringify(body), { status });
  };
}

afterEach(async () => {
  await new Promise((resolve) => setImmediate(resolve));
  globalThis.fetch = realFetch;
  delete globalThis.document;
});

test("TestU3_02_02_DetailShowsTypeTimestampCameraAndLocation", () => {
  const { title, meta } = detailHead(anomaly);
  // The title is the card's headline; the type is first in the meta line.
  assert.equal(title, "Object stayed 2.7 s");
  const [type, timestamp, camera, location] = meta.split(" · ");
  assert.equal(type, "Unusually long duration");
  assert.equal(timestamp, fmtDateTime(new Date(anomaly.detected_at)));
  assert.equal(camera, "Entrance camera");
  assert.equal(location, "Main entrance");
});

// The panel showed day and month only.
test("TestU3_02_02_DetailTimestampHasTheYear", () => {
  // The panel gives the full timestamp; the Event log's card, like the
  // start page's, its time and date.
  const [, timestamp] = detailHead(anomaly).meta.split(" · ");
  assert.equal(timestamp, fmtDateTime(new Date(anomaly.detected_at)));
  assert.ok(timestamp.includes("2026"));
});

test("The panel title matches the card headline", async () => {
  const { anomalyCard } = await import("../js/render.js");
  const { title } = detailHead(anomaly);
  assert.ok(
    anomalyCard({ ...anomaly, score: 0.8 }).includes(`<h3>${title}</h3>`),
  );
});

test("TestU3_02_02_DetailNamesAnUnnamedCameraByItsUuidEnd", () => {
  // As in the other views, not a dash or the whole UUID.
  const id = "00000000-0000-0000-0000-0000000000c1";
  for (const camera_name of [null, `Camera ${id}`]) {
    const [, , camera] = detailHead({
      ...anomaly,
      camera_name,
      camera_id: id,
    }).meta.split(" · ");
    assert.equal(camera, "Camera …00c1");
  }
});

test("TestU3_02_02_DetailShowsDashWhenLocationMissing", () => {
  for (const location of [null, undefined, ""]) {
    const { meta } = detailHead({ ...anomaly, location });
    assert.ok(meta.endsWith(" · Entrance camera · –"));
  }
});

// An anomaly with all supporting data, as GET /anomalies/{id} returns it.
const detailed = {
  ...anomaly,
  explanation: "Stayed 82.0 s, normal is at most 47.6 s",
  observed_value: 82.00021,
  threshold_value: 47.5601278,
  score: 1.72,
  score_method: "ratio",
  event_type: "Stationary object",
  event_start: "2026-09-20T20:08:00Z",
  event_end: "2026-09-20T20:09:15Z",
  metrics: [{ name: "stationary_duration", value: 82.00021, unit: "seconds" }],
  object_types: ["human", "vehicle"],
};

test("TestU3_02_03_ShowsExplanationObservedValueAndThreshold", async () => {
  fakePage();
  respondWith(detailed);

  await openAnomalyDetail(detailed.anomaly_id);

  // The readable comparison is the lede of What happened.
  assert.equal(page.detailExplanation.hidden, false);
  assert.equal(
    page.detailExplanation.textContent,
    "Stayed 1 min 22 s; normally at most 48 s for objects here on Sundays 22:00–22:30.",
  );
  // Observed value, threshold and Part 2's explanation are under "Show more
  // detailed data", in the unit of the anomaly type.
  assert.equal(page.detailMore.hidden, false);
  assert.match(
    page.detailFacts.innerHTML,
    /<td>Time stayed<\/td><td>1 min 22 s<\/td>/,
  );
  assert.match(
    page.detailFacts.innerHTML,
    /<td>Usual maximum<\/td><td>48 s<\/td>/,
  );
  assert.match(
    page.detailFacts.innerHTML,
    /<td>Technical explanation<\/td><td>Stayed 82.0 s, normal is at most 47.6 s<\/td>/,
  );
});

test("TestU3_02_03_FactRowsCoverTheAnomalyAndItsEvent", () => {
  const rows = Object.fromEntries(factRows(detailed));
  assert.equal(rows["Score"], "1.72");
  assert.equal(rows["Score method"], "ratio");
  assert.equal(rows["Event type"], undefined);
  assert.match(detailHead(detailed).meta, /^Stationary object · /);
  assert.doesNotMatch(detailHead(detailed).meta, /Unusually long duration/);
  assert.equal(
    rows["Event start"],
    fmtDateTime(new Date(detailed.event_start)),
  );
  assert.equal(rows["Event end"], fmtDateTime(new Date(detailed.event_end)));
  assert.equal(rows["Explanation"], undefined);
});

test("TestU3_02_03_ListsMetricsAndObjectTypes", () => {
  const rows = Object.fromEntries(
    factRows({
      ...detailed,
      metrics: [
        ...detailed.metrics,
        {
          name: "top_speed",
          value: 0.4249,
          unit: "normalised_image_units_per_s",
        },
      ],
    }),
  );
  // stationary_duration is the observed value, so it has no row of its own.
  assert.equal(rows["Stationary duration"], undefined);
  assert.equal(rows["Time stayed"], "1 min 22 s");
  // Other metrics get a readable unit.
  assert.equal(rows["Top speed"], "0.425 image units/s");
  assert.equal(rows["Objects involved"], "Human, Vehicle");
});

test("TestU3_02_03_LeavesOutMissingFields", async () => {
  const sparse = {
    ...detailed,
    explanation: "",
    threshold_value: null,
    event_end: null,
    metrics: [],
    object_types: [],
  };
  const labels = factRows(sparse).map(([label]) => label);
  for (const missing of [
    "Usual maximum",
    "Event end",
    "Stationary duration",
    "Objects involved",
  ]) {
    assert.ok(!labels.includes(missing), missing);
  }
  assert.ok(labels.includes("Time stayed"));

  fakePage();
  respondWith(sparse);
  await openAnomalyDetail(sparse.anomaly_id);
  // No empty lede for a missing explanation.
  assert.equal(page.detailExplanation.hidden, true);
});

test("factRows lists the channel and the full track ID", () => {
  const rows = Object.fromEntries(
    factRows({
      ...detailed,
      channel_id: "1",
      track_id: "815bcccc-5a94-4722-89ce-b317c08204cc",
    }),
  );
  assert.equal(rows["Channel"], "1");
  assert.equal(rows["Track"], "815bcccc-5a94-4722-89ce-b317c08204cc");
});

test("factRows shows the score with three decimals", () => {
  const score = (value) =>
    Object.fromEntries(factRows({ ...detailed, score: value }))["Score"];
  assert.equal(score(0.999), "0.999");
  assert.equal(score(1), "1");
  assert.equal(score(0.5), "0.5");
});

test("factRows keeps a value of zero", () => {
  const rows = Object.fromEntries(
    factRows({ ...detailed, threshold_value: 0 }),
  );
  assert.equal(rows["Usual maximum"], "0 s");
});

test("factsTable escapes strings from the API", () => {
  const html = factsTable([["Score method", "<b>x</b>"]]);
  assert.equal(
    html,
    "<tr><td>Score method</td><td>&lt;b&gt;x&lt;/b&gt;</td></tr>",
  );
});

test("TestU3_02_03_HidesDetailedDataWithoutSupportingData", async () => {
  fakePage();
  page.detailMore.hidden = false;
  // Only the core fields: no explanation and nothing for the facts table.
  const core = {
    anomaly_id: anomaly.anomaly_id,
    anomaly_type: anomaly.anomaly_type,
    detected_at: anomaly.detected_at,
    camera_name: anomaly.camera_name,
    location: anomaly.location,
  };
  respondWith(core);

  await openAnomalyDetail(core.anomaly_id);

  assert.equal(page.detailExplanation.hidden, true);
  assert.equal(page.detailMore.hidden, true);
  assert.equal(page.detailFacts.innerHTML, "");
});

test("Detailed data opens collapsed for each anomaly", async () => {
  fakePage();
  page.detailRaw.hidden = false;
  respondWith(detailed);

  await openAnomalyDetail(detailed.anomaly_id);

  assert.equal(page.detailRaw.hidden, true);
  assert.equal(page.detailMoreToggle.attributes["aria-expanded"], "false");
  assert.equal(page.detailMoreToggle.textContent, "Show more detailed data");
});

test("TestU3_02_02_OpeningRequestsTheSelectedAnomaly", async () => {
  fakePage();
  const requested = [];
  globalThis.fetch = async (url) => {
    requested.push(url);
    if (typeof url === "string" && url.endsWith("/comments")) {
      return new Response(JSON.stringify([]));
    }
    if (typeof url === "string" && url.includes("/video/info")) {
      return new Response(JSON.stringify({ exists: false }));
    }
    return new Response(JSON.stringify(anomaly));
  };

  await openAnomalyDetail(anomaly.anomaly_id);

  assert.ok(requested.includes(`/api/anomalies/${anomaly.anomaly_id}`));
  assert.equal(page.detailPanel.hidden, false);
  assert.equal(page.detailScrim.hidden, false);
  assert.equal(page.detailContent.hidden, false);
  assert.equal(page.detailTitle.textContent, "Object stayed 2.7 s");
  assert.match(
    page.detailMeta.textContent,
    /^Unusually long duration · .* · Entrance camera · Main entrance$/,
  );
});

test("openAnomalyDetail shows a not-found message for an unknown ID", async (t) => {
  fakePage();
  const warn = t.mock.method(console, "warn", () => {});
  respondWith({ detail: "Anomaly not found" }, 404);

  await openAnomalyDetail("00000000-0000-0000-0000-000000000000");

  assert.equal(page.detailPanel.hidden, false);
  assert.equal(page.detailNotFound.hidden, false);
  assert.equal(page.detailError.hidden, true);
  assert.equal(page.detailContent.hidden, true);
  assert.equal(warn.mock.callCount(), 0);
  assert.equal(page.detailTitle.textContent, "Event detail");
  assert.equal(page.detailMeta.textContent, "");
});

test("TestU3_02_05_MalformedIdInTheURLShowsNotFound", async (t) => {
  fakePage();
  const warn = t.mock.method(console, "warn", () => {});
  respondWith({ detail: "Input should be a valid UUID" }, 422);

  await openAnomalyDetail("not-a-real-id");

  assert.equal(page.detailNotFound.hidden, false);
  assert.equal(page.detailError.hidden, true);
  assert.equal(warn.mock.callCount(), 0);
});

test("openAnomalyDetail hides the not-found message for a known anomaly", async () => {
  fakePage();
  respondWith({ detail: "Anomaly not found" }, 404);
  await openAnomalyDetail("unknown");

  respondWith(anomaly);
  await openAnomalyDetail(anomaly.anomaly_id);

  assert.equal(page.detailNotFound.hidden, true);
  assert.equal(page.detailContent.hidden, false);
});

test("openAnomalyDetail shows an error when the request fails", async (t) => {
  fakePage();
  t.mock.method(console, "warn", () => {});
  respondWith({}, 500);

  await openAnomalyDetail(anomaly.anomaly_id);

  assert.equal(page.detailPanel.hidden, false);
  assert.equal(page.detailContent.hidden, true);
  assert.equal(page.detailError.hidden, false);
  assert.equal(page.detailNotFound.hidden, true);
});

test("openAnomalyDetail ignores an older response that arrives late", async () => {
  fakePage();
  const pending = {};
  globalThis.fetch = (url) =>
    new Promise((resolve) => {
      pending[url] = (body) => resolve(new Response(JSON.stringify(body)));
    });

  const first = openAnomalyDetail("a");
  const second = openAnomalyDetail("b");
  pending["/api/anomalies/b"]({ ...anomaly, camera_name: "Second" });
  await second;
  pending["/api/anomalies/a"]({ ...anomaly, camera_name: "First" });
  await first;

  assert.match(page.detailMeta.textContent, /Second/);
});

test("closeAnomalyDetail hides the panel and drops a pending response", async () => {
  fakePage();
  let resolve;
  globalThis.fetch = () => new Promise((r) => (resolve = r));

  const opening = openAnomalyDetail(anomaly.anomaly_id);
  closeAnomalyDetail();
  resolve(new Response(JSON.stringify(anomaly)));
  await opening;

  assert.equal(page.detailPanel.hidden, true);
  assert.equal(page.detailScrim.hidden, true);
  assert.equal(page.detailContent.hidden, true);
});

test("TestU3_02_05_OpenAndCloseReportTheAnomalyForTheURL", async () => {
  fakePage();
  const reported = [];
  initAnomalyDetail((anomalyId) => reported.push(anomalyId));
  respondWith(anomaly);

  await openAnomalyDetail(anomaly.anomaly_id);
  closeAnomalyDetail();

  assert.deepEqual(reported, [anomaly.anomaly_id, null]);
});

function tab(shiftKey = false) {
  let prevented = false;
  document.keydown({
    key: "Tab",
    shiftKey,
    preventDefault() {
      prevented = true;
    },
  });
  return prevented;
}

test("opening focuses Close before the request completes", async () => {
  fakePage();
  let resolve;
  globalThis.fetch = () =>
    new Promise((done) => {
      resolve = done;
    });
  const pending = openAnomalyDetail("a");
  assert.equal(document.activeElement, page.detailClose);
  resolve(new Response(JSON.stringify(anomaly)));
  await pending;
});

test("Tab and Shift+Tab wrap within visible enabled controls", async () => {
  fakePage();
  initAnomalyDetail();
  respondWith(anomaly);
  await openAnomalyDetail("a");
  assert.equal(tab(), true);
  assert.equal(document.activeElement, page.detailClose);
  assert.equal(tab(true), true);
  const last = focusable();
  const disabled = {
    ...focusable(),
    matches() {
      return true;
    },
  };
  const hidden = {
    ...focusable(),
    getClientRects() {
      return [];
    },
  };
  page.detailPanel.querySelectorAll = () => [
    page.detailClose,
    last,
    disabled,
    hidden,
  ];
  assert.equal(tab(), false);
  last.focus();
  assert.equal(tab(), true);
  assert.equal(document.activeElement, page.detailClose);
  assert.equal(tab(true), true);
  assert.equal(document.activeElement, last);
  focusable().focus();
  assert.equal(tab(), true);
  assert.equal(document.activeElement, page.detailClose);
});

for (const dismissal of ["close", "escape", "backdrop"]) {
  test(`${dismissal} dismisses and restores the original focus`, async () => {
    fakePage();
    initAnomalyDetail();
    respondWith(anomaly);
    const opener = document.activeElement;
    await openAnomalyDetail("a");
    await openAnomalyDetail("b");
    if (dismissal === "close") page.detailClose.click();
    if (dismissal === "escape") document.keydown({ key: "Escape" });
    if (dismissal === "backdrop") page.detailScrim.click();
    assert.equal(page.detailPanel.hidden, true);
    assert.equal(page.detailScrim.hidden, true);
    assert.equal(document.activeElement, opener);
    assert.equal(tab(), false);
  });
}

test("closing skips a removed focus target", async () => {
  fakePage();
  respondWith(anomaly);
  const opener = document.activeElement;
  await openAnomalyDetail("a");
  opener.isConnected = false;
  opener.focus = () => assert.fail("Removed opener must not receive focus");
  closeAnomalyDetail();
  assert.equal(page.detailPanel.hidden, true);
});

test("Closing when nothing had focus leaves focus alone", async () => {
  fakePage();
  respondWith(anomaly);
  document.activeElement = null;
  await openAnomalyDetail("a");
  document.activeElement = null;

  closeAnomalyDetail();

  assert.equal(page.detailPanel.hidden, true);
  assert.equal(document.activeElement, null);
});

test("panel itself receives focus if it has no tab stops", async () => {
  fakePage();
  initAnomalyDetail();
  respondWith(anomaly);
  await openAnomalyDetail("a");
  page.detailPanel.querySelectorAll = () => [];
  assert.equal(tab(), true);
  assert.equal(document.activeElement, page.detailPanel);
});

test("The toggle shows and hides the detailed data", async () => {
  fakePage();
  initAnomalyDetail();
  respondWith(detailed);
  await openAnomalyDetail(detailed.anomaly_id);

  page.detailMoreToggle.click();
  assert.equal(page.detailRaw.hidden, false);
  assert.equal(page.detailMoreToggle.attributes["aria-expanded"], "true");
  assert.equal(page.detailMoreToggle.textContent, "Hide detailed data");

  page.detailMoreToggle.click();
  assert.equal(page.detailRaw.hidden, true);
});

// The headline of an Event log card.
function logName(a) {
  return eventLogCard(a).match(/<h3>(.*?)<\/h3>/)[1];
}

for (const [kind, a] of [
  [
    "a duration anomaly",
    { ...anomaly, object_type: "vehicle", observed_value: 121 },
  ],
  [
    "a frequency anomaly",
    {
      ...anomaly,
      score_method: "frequency",
      anomaly_type: "rare_occurrence",
      explanation: "Person entered the loading dock in 1 of 30 slots.",
    },
  ],
]) {
  test(`TestU3_02_04_PanelTitleIsTheNameInTheLog for ${kind}`, async () => {
    fakePage();
    respondWith(a);

    await openAnomalyDetail(a.anomaly_id);

    assert.equal(page.detailTitle.textContent, logName(a));
  });
}

test("TestU3_02_03_WhatHappenedLeadsWithTheReadableComparison", async () => {
  fakePage();
  const car = {
    ...anomaly,
    score_method: "percentile",
    object_type: "car",
    observed_value: 121,
    threshold_value: 120,
    detected_at: "2026-11-05T10:56:58Z",
    explanation:
      "Car track observed for 121.0s; threshold was 120.0s (p95=120.0s, p99=300.0s) for slot 23.",
  };
  respondWith(car);

  await openAnomalyDetail(car.anomaly_id);

  assert.equal(
    page.detailExplanation.textContent,
    "Stayed 2 min 1 s; normally at most 2 min for cars here on Thursdays 11:30–12:00.",
  );
  // Part 2's text is kept as technical detail.
  assert.match(
    page.detailFacts.innerHTML,
    /<td>Technical explanation<\/td><td>Car track observed for 121\.0s;/,
  );
});

test("What happened falls back to Part 2's text without a comparison", async () => {
  fakePage();
  const rare = {
    ...anomaly,
    score_method: "frequency",
    explanation: "Person entered the loading dock in 1 of 30 slots.",
  };
  respondWith(rare);

  await openAnomalyDetail(rare.anomaly_id);

  assert.equal(page.detailExplanation.textContent, rare.explanation);
  assert.doesNotMatch(page.detailFacts.innerHTML, /Technical explanation/);
});
test("TestU3_07_04_NoNotesShowsEmptyMessages", () => {
  assert.equal(notesHtml([]), "<p>No notes yet</p>");
});

test("TestU3_07_04_NoteTextIsEscaped", () => {
  const html = notesHtml([
    {
      text: "<script>alert('xss')</script>",
      created_at: "2026-11-11T10:30:00Z",
    },
  ]);

  assert.ok(html.includes("&lt;script&gt;"));
  assert.ok(!html.includes("<script>"));
  assert.ok(html.includes(fmtDateTime(new Date("2026-11-11T10:30:00Z"))));
});

test("TestU3_07_04_OpeningLoadsAndDisplaysAllStoredNotes", async () => {
  fakePage();

  const notes = [
    {
      comment_id: "comment-1",
      text: "Operator checked the event",
      created_at: "2026-11-11T10:30:00Z",
    },
    {
      comment_id: "comment-2",
      text: "Camera footage reviewed",
      created_at: "2026-11-11T11:00:00Z",
    },
    {
      comment_id: "comment-3",
      text: "Investigation completed",
      created_at: "2026-11-11T11:45:00Z",
    },
  ];

  const requested = [];

  globalThis.fetch = async (url) => {
    requested.push(url);

    return new Response(
      JSON.stringify(url.endsWith("/comments") ? notes : anomaly),
    );
  };

  await openAnomalyDetail(anomaly.anomaly_id);
  await new Promise((resolve) => setImmediate(resolve));

  assert.ok(
    requested.includes(`/api/anomalies/${anomaly.anomaly_id}/comments`),
  );
  assert.equal(page.detailContent.hidden, false);

  const html = page.detailNotes.innerHTML;

  // Every note appears once, with its own creation timestamp.
  for (const note of notes) {
    assert.equal(html.split(note.text).length - 1, 1);
    assert.ok(html.includes(fmtDateTime(new Date(note.created_at))));
  }

  // Notes preserve the oldest-first order returned by the API.
  const positions = notes.map((note) => html.indexOf(note.text));

  assert.ok(positions.every((position) => position >= 0));
  assert.ok(
    positions.every((position, i) => i === 0 || position > positions[i - 1]),
  );
});

test("TestU3_07_04_NoStoredNotesShowsEmptyMessage", async () => {
  fakePage();
  respondWith(anomaly);

  await openAnomalyDetail(anomaly.anomaly_id);
  await new Promise((resolve) => setImmediate(resolve));

  assert.equal(page.detailNotes.innerHTML, "<p>No notes yet</p>");
});

test("TestU3_07_04_FailedRequestKeepsAnomalyVisible", async (t) => {
  fakePage();
  t.mock.method(console, "warn", () => {});

  globalThis.fetch = async (url) => {
    if (url.endsWith("/comments")) {
      return new Response("Unavailable", { status: 503 });
    }
    return new Response(JSON.stringify(anomaly));
  };

  await openAnomalyDetail(anomaly.anomaly_id);
  await new Promise((resolve) => setImmediate(resolve));

  assert.equal(page.detailContent.hidden, false);
  assert.equal(page.detailError.hidden, true);
  assert.equal(page.detailNotes.textContent, "Could not load notes.");
});

test("TestU3_07_04_LateNotesFromAnotherAnomalyAreIgnored", async () => {
  fakePage();

  let resolveOldNotes;

  globalThis.fetch = (url) => {
    if (url === "/api/anomalies/a/comments") {
      return new Promise((resolve) => {
        resolveOldNotes = resolve;
      });
    }

    if (url === "/api/anomalies/b/comments") {
      return Promise.resolve(
        new Response(
          JSON.stringify([
            { text: "Notes for B", created_at: "2026-11-11T12:00:00Z" },
          ]),
        ),
      );
    }
    return Promise.resolve(new Response(JSON.stringify(anomaly)));
  };

  await openAnomalyDetail("a");
  await openAnomalyDetail("b");
  await new Promise((resolve) => setImmediate(resolve));

  assert.match(page.detailNotes.innerHTML, /Notes for B/);

  resolveOldNotes(
    new Response(
      JSON.stringify([
        { text: "Old notes for A", created_at: "2026-11-11T11:00:00Z" },
      ]),
    ),
  );

  await new Promise((resolve) => setImmediate(resolve));

  assert.match(page.detailNotes.innerHTML, /Notes for B/);
  assert.doesNotMatch(page.detailNotes.innerHTML, /Old notes for A/);
});

// U3-07-01 / U3-07-03

const noteResponse = (body, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });

const flushNotes = () => new Promise((resolve) => setImmediate(resolve));

test("TestU3_07_01_AddNoteDisabledForEmptyOrWhitespaceOnlyText", () => {
  fakePage();

  for (const text of ["", " ", "   \n\t  "]) {
    page.detailNoteInput.value = text;
    updateNoteButton();
    assert.equal(page.detailNoteSubmit.disabled, true);
  }

  page.detailNoteInput.value = "Operator checked footage";
  updateNoteButton();

  assert.equal(page.detailNoteSubmit.disabled, false);
});

test("TestU3_07_03_SuccessfulPostDisplaysServerNoteAndClearsInput", async () => {
  fakePage();

  const id = anomaly.anomaly_id;
  const created = {
    comment_id: 42,
    text: "Camera checked",
    created_at: "2026-11-11T18:30:00Z",
  };

  let postedText = null;
  let postedUrl = null;

  globalThis.fetch = async (url, options = {}) => {
    if (options.method === "POST") {
      postedUrl = url;
      postedText = JSON.parse(options.body).text;
      return noteResponse(created, 201);
    }

    if (url.endsWith("/comments")) return noteResponse([]);
    return noteResponse(anomaly);
  };

  await openAnomalyDetail(id);
  await flushNotes();

  page.detailNoteInput.value = "  Camera checked  ";
  updateNoteButton();
  await submitNote();

  assert.equal(postedUrl, `/api/anomalies/${id}/comments`);
  assert.equal(postedText, "Camera checked");
  assert.equal(page.detailNoteInput.value, "");
  assert.equal(page.detailNoteSubmit.disabled, true);
  assert.equal(page.detailNoteError.hidden, true);
  assert.match(page.detailNotes.innerHTML, /Camera checked/);
  assert.ok(
    page.detailNotes.innerHTML.includes(
      fmtDateTime(new Date(created.created_at)),
    ),
  );
});

test("TestU3_07_03_FailedPostPreservesTextAndShowsError", async (t) => {
  fakePage();
  t.mock.method(console, "warn", () => {});

  globalThis.fetch = async (url, options = {}) => {
    if (options.method === "POST") {
      return noteResponse({ detail: "Server error" }, 500);
    }

    if (url.endsWith("/comments")) return noteResponse([]);
    return noteResponse(anomaly);
  };

  await openAnomalyDetail(anomaly.anomaly_id);
  await flushNotes();

  page.detailNoteInput.value = "Important observation";
  await submitNote();

  assert.equal(page.detailNoteInput.value, "Important observation");
  assert.equal(page.detailNoteError.hidden, false);
  assert.equal(page.detailNoteInput.disabled, false);
  assert.equal(page.detailNoteSubmit.disabled, false);
});

test("TestU3_07_03_PendingPostBlocksDuplicateSubmissions", async () => {
  fakePage();

  let postCount = 0;
  let finishPost;

  globalThis.fetch = (url, options = {}) => {
    if (options.method === "POST") {
      postCount++;

      return new Promise((resolve) => {
        finishPost = () =>
          resolve(
            noteResponse(
              {
                comment_id: 43,
                text: "One note only",
                created_at: "2026-11-11T18:30:00Z",
              },
              201,
            ),
          );
      });
    }

    if (url.endsWith("/comments")) return Promise.resolve(noteResponse([]));
    return Promise.resolve(noteResponse(anomaly));
  };

  await openAnomalyDetail(anomaly.anomaly_id);
  await flushNotes();

  page.detailNoteInput.value = "One note only";

  const first = submitNote();

  assert.equal(page.detailNoteSubmit.disabled, true);
  assert.equal(page.detailNoteInput.disabled, true);

  const second = submitNote();

  assert.equal(postCount, 1);

  finishPost();
  await Promise.all([first, second]);

  assert.equal(postCount, 1);
  assert.equal(page.detailNoteInput.value, "");
  assert.equal(page.detailNoteInput.disabled, false);
});

test("TestU3_07_03_ReopeningShowsNotesForCorrectAnomaly", async () => {
  fakePage();

  const firstId = anomaly.anomaly_id;
  const secondId = "another-anomaly";
  const stored = new Map();

  globalThis.fetch = async (url, options = {}) => {
    const match = url.match(/^\/api\/anomalies\/([^/]+)(\/comments)?$/);
    if (!match) throw new Error(`Unexpected URL: ${url}`);

    const id = decodeURIComponent(match[1]);
    const isComments = Boolean(match[2]);

    if (options.method === "POST" && isComments) {
      const note = {
        comment_id: 44,
        text: JSON.parse(options.body).text,
        created_at: "2026-11-11T18:30:00Z",
      };

      stored.set(id, [...(stored.get(id) ?? []), note]);
      return noteResponse(note, 201);
    }

    if (isComments) return noteResponse(stored.get(id) ?? []);

    return noteResponse({ ...anomaly, anomaly_id: id });
  };

  await openAnomalyDetail(firstId);
  await flushNotes();

  page.detailNoteInput.value = "Only for the first anomaly";
  await submitNote();

  closeAnomalyDetail();

  await openAnomalyDetail(secondId);
  await flushNotes();

  assert.doesNotMatch(page.detailNotes.innerHTML, /Only for the first anomaly/);
  assert.match(page.detailNotes.innerHTML, /No notes yet/);

  closeAnomalyDetail();

  await openAnomalyDetail(firstId);
  await flushNotes();

  assert.match(page.detailNotes.innerHTML, /Only for the first anomaly/);
});

test("TestU3_07_03_LatePostCannotModifyAnotherAnomaly", async () => {
  fakePage();

  let finishPost;

  globalThis.fetch = (url, options = {}) => {
    if (options.method === "POST") {
      return new Promise((resolve) => {
        finishPost = () =>
          resolve(
            noteResponse(
              {
                comment_id: 45,
                text: "First anomaly note",
                created_at: "2026-11-11T18:30:00Z",
              },
              201,
            ),
          );
      });
    }

    if (url.endsWith("/comments")) {
      return Promise.resolve(noteResponse([]));
    }

    return Promise.resolve(noteResponse(anomaly));
  };

  await openAnomalyDetail("first");
  await flushNotes();

  page.detailNoteInput.value = "First anomaly note";
  const pending = submitNote();

  await openAnomalyDetail("second");
  await flushNotes();

  finishPost();
  await pending;

  assert.doesNotMatch(page.detailNotes.innerHTML, /First anomaly note/);
  assert.equal(page.detailNoteInput.value, "");
  assert.equal(page.detailNoteError.hidden, true);
});

test("TestU3_06_01_DetailShowsVideoWhenClipExists", async () => {
  fakePage();
  globalThis.fetch = async (url) => {
    if (typeof url === "string" && url.includes("/video/info")) {
      return new Response(
        JSON.stringify({
          available: true,
          duration_ms: 10000,
          file_size: 1024,
        }),
      );
    }
    return new Response(JSON.stringify(anomaly));
  };

  await openAnomalyDetail(anomaly.anomaly_id);
  await new Promise((r) => setTimeout(r, 0));

  assert.equal(page.videoArea.className, "snapshot");
  assert.match(page.videoArea.innerHTML, /<video class="anomaly-video-player"/);
  assert.match(
    page.videoArea.innerHTML,
    new RegExp(`/api/anomalies/${anomaly.anomaly_id}/video`),
  );
});

test("TestU3_06_02_DetailShowsLoadingVideoWhileClipInfoPending", async () => {
  fakePage();
  let resolveInfo;
  const infoPromise = new Promise((resolve) => {
    resolveInfo = resolve;
  });
  globalThis.fetch = async (url) => {
    if (typeof url === "string" && url.includes("/video/info")) {
      return infoPromise;
    }
    return new Response(JSON.stringify(anomaly));
  };

  await openAnomalyDetail(anomaly.anomaly_id);

  assert.equal(page.videoArea.className, "placeholder snapshot");
  assert.equal(page.videoArea.textContent, "Loading video\u2026");

  resolveInfo(new Response(JSON.stringify({ available: false })));
  await new Promise((r) => setTimeout(r, 0));

  assert.equal(page.videoArea.className, "placeholder snapshot");
  assert.equal(page.videoArea.textContent, "No Media Available");
});

test("TestU3_06_02_DetailShowsNoMediaAvailableWhenNoClip", async () => {
  fakePage();
  globalThis.fetch = async (url) => {
    if (typeof url === "string" && url.includes("/video/info")) {
      return new Response(JSON.stringify({ available: false }));
    }
    return new Response(JSON.stringify(anomaly));
  };

  await openAnomalyDetail(anomaly.anomaly_id);
  await new Promise((r) => setTimeout(r, 0));

  assert.equal(page.videoArea.className, "placeholder snapshot");
  assert.equal(page.videoArea.textContent, "No Media Available");
  assert.doesNotMatch(page.videoArea.innerHTML, /<video/);
});

test("TestU3_06_02_DetailShowsNoMediaAvailableWhenVideoFetchFails", async () => {
  fakePage();
  globalThis.fetch = async (url) => {
    if (typeof url === "string" && url.includes("/video/info")) {
      return new Response(JSON.stringify({ detail: "Unavailable" }), {
        status: 503,
      });
    }
    return new Response(JSON.stringify(anomaly));
  };

  await openAnomalyDetail(anomaly.anomaly_id);
  await new Promise((r) => setTimeout(r, 0));

  assert.equal(page.videoArea.className, "placeholder snapshot");
  assert.equal(page.videoArea.textContent, "No Media Available");
});

test("closeAnomalyDetail pauses video and cleans up playback", async () => {
  fakePage();
  globalThis.fetch = async (url) => {
    if (typeof url === "string" && url.includes("/video/info")) {
      return new Response(JSON.stringify({ available: true }));
    }
    return new Response(JSON.stringify(anomaly));
  };

  await openAnomalyDetail(anomaly.anomaly_id);
  await new Promise((r) => setTimeout(r, 0));

  const video = page.videoArea.querySelector("video");
  assert.ok(video);
  assert.equal(video.paused, false);

  closeAnomalyDetail();

  assert.equal(video.paused, true);
  assert.equal(video.loaded, true);
  assert.equal(page.videoArea.className, "placeholder snapshot");
  assert.equal(page.videoArea.textContent, "No Media Available");
  assert.equal(page.detailPanel.hidden, true);
});

test("TestU3_26_01_OpenEventDetailShowsNormalEventWithItsOwnNotes", async () => {
  fakePage();
  page.detailNotesSection = { hidden: false };
  page.detailNotFoundTitle = { textContent: "" };
  page.detailErrorText = { textContent: "" };

  const normalEvent = {
    event_id: "00000000-0000-0000-0000-000000000202",
    is_anomaly: false,
    occurred_at: "2026-10-12T08:10:45Z",
    anomaly_id: null,
    anomaly_type: null,
    camera_name: "Entrance camera",
    location: "Main entrance",
    channel_id: "1",
    event_type: "Stationary object",
    object_type: "human",
    track_id: "axis-1002",
    event_start: "2026-10-12T08:10:00Z",
    event_end: "2026-10-12T08:10:45Z",
    metrics: [{ name: "stationary_duration", value: 12.0, unit: "seconds" }],
    object_types: ["human"],
    attributes: {},
    tracks: [],
  };

  const requests = [];
  const selectedEvents = [];
  globalThis.fetch = async (url) => {
    requests.push(url);
    if (url.endsWith("/video/info")) {
      return new Response(JSON.stringify({ available: false }));
    }
    if (url.endsWith("/comments")) return new Response("[]");
    return new Response(JSON.stringify(normalEvent));
  };

  initAnomalyDetail(
    () => {},
    (id) => selectedEvents.push(id),
  );
  await openEventDetail(normalEvent.event_id);
  await new Promise((r) => setTimeout(r, 0));

  // The event's own clip is asked for (T3-33), and its own notes,
  // never an anomaly's.
  const path = `/api/events/${encodeURIComponent(normalEvent.event_id)}`;
  assert.deepEqual(requests.toSorted(), [
    path,
    `${path}/comments`,
    `${path}/video/info`,
  ]);
  assert.deepEqual(selectedEvents, [normalEvent.event_id]);
  assert.equal(page.detailNotesSection.hidden, false);
  assert.equal(page.detailNotes.innerHTML, "<p>No notes yet</p>");
  assert.equal(page.detailContent.hidden, false);
  assert.equal(page.detailTitle.textContent, "Human — Stationary object");
  assert.match(page.detailMeta.textContent, /^Normal event · /);
  assert.equal(
    page.detailExplanation.textContent,
    "Normal event (no anomaly detected).",
  );
  assert.match(page.detailFacts.innerHTML, /Stationary duration/);
  assert.match(page.detailFacts.innerHTML, /12 s/);
  assert.doesNotMatch(page.detailFacts.innerHTML, /Stationary object/);
  assert.equal(page.videoArea.textContent, "No Media Available");

  closeAnomalyDetail();
  assert.deepEqual(selectedEvents, [normalEvent.event_id, null]);
});

test("TestU3_26_01_UnknownNormalEventShowsNotFound", async () => {
  fakePage();
  page.detailNotesSection = { hidden: false };
  page.detailNotFoundTitle = { textContent: "" };

  globalThis.fetch = async () => new Response("Not found", { status: 404 });

  await openEventDetail("missing-event");

  assert.equal(page.detailNotFound.hidden, false);
  assert.equal(page.detailNotFoundTitle.textContent, "Event not found.");
});

// T3-33: a regular event's own clip, the same way as an anomaly's.
const regularEvent = {
  event_id: "00000000-0000-0000-0000-000000000303",
  is_anomaly: false,
  occurred_at: "2026-10-12T08:10:45Z",
  anomaly_id: null,
  camera_name: "Entrance camera",
  channel_id: "1",
  event_type: "Line crossed",
  object_type: "human",
  event_start: "2026-10-12T08:10:40Z",
  event_end: "2026-10-12T08:10:45Z",
  metrics: [],
  object_types: ["human"],
  attributes: {},
  tracks: [],
};

function respondToEvent(event, videoInfo) {
  const requests = [];
  globalThis.fetch = async (url) => {
    requests.push(url);
    if (url.endsWith("/comments")) return new Response("[]");
    if (url.endsWith("/video/info")) {
      return videoInfo instanceof Error
        ? new Response("unavailable", { status: 503 })
        : new Response(JSON.stringify(videoInfo));
    }
    return new Response(JSON.stringify(event));
  };
  return requests;
}

test("TestU3_33_01_RegularEventDetailShowsItsVideo", async () => {
  fakePage();
  const requests = respondToEvent(regularEvent, {
    available: true,
    file_size: 1024,
    duration_ms: 15000,
  });

  await openEventDetail(regularEvent.event_id);
  await new Promise((r) => setTimeout(r, 0));

  assert.ok(
    requests.includes(`/api/events/${regularEvent.event_id}/video/info`),
  );
  assert.equal(page.videoArea.className, "snapshot");
  assert.match(page.videoArea.innerHTML, /<video class="anomaly-video-player"/);
  assert.match(page.videoArea.innerHTML, /controls/);
  assert.match(
    page.videoArea.innerHTML,
    new RegExp(`src="/api/events/${regularEvent.event_id}/video"`),
  );
});

test("TestU3_33_02_RegularEventWithoutClipShowsNoMedia", async () => {
  fakePage();
  respondToEvent(regularEvent, { available: false, file_size: 0 });

  await openEventDetail(regularEvent.event_id);
  assert.equal(page.videoArea.textContent, "Loading video…");
  await new Promise((r) => setTimeout(r, 0));

  assert.equal(page.videoArea.className, "placeholder snapshot");
  assert.equal(page.videoArea.textContent, "No Media Available");
  assert.doesNotMatch(page.videoArea.innerHTML, /<video/);
});

test("TestU3_33_02_RegularEventVideoErrorShowsNoMedia", async () => {
  fakePage();
  respondToEvent(regularEvent, new Error("video-service down"));

  await openEventDetail(regularEvent.event_id);
  await new Promise((r) => setTimeout(r, 0));

  assert.equal(page.videoArea.className, "placeholder snapshot");
  assert.equal(page.videoArea.textContent, "No Media Available");
});

test("Event that is an anomaly keeps the anomaly's video", async () => {
  fakePage();
  const anomalousEvent = {
    ...regularEvent,
    is_anomaly: true,
    anomaly_id: anomaly.anomaly_id,
  };
  const requests = respondToEvent(anomalousEvent, {
    available: true,
    file_size: 1024,
  });

  await openEventDetail(anomalousEvent.event_id);
  await new Promise((r) => setTimeout(r, 0));

  assert.ok(
    requests.includes(`/api/anomalies/${anomaly.anomaly_id}/video/info`),
  );
  assert.ok(
    !requests.some(
      (url) => url.startsWith("/api/events/") && url.includes("/video"),
    ),
  );
  assert.match(
    page.videoArea.innerHTML,
    new RegExp(`src="/api/anomalies/${anomaly.anomaly_id}/video"`),
  );
});

// ------------------------------------------------------------------
// A regular event's video is marked as an anomaly's is (U3-34-11)
// ------------------------------------------------------------------

// An element with what mountOverlay uses of it.
function markingElement(hidden = false) {
  return {
    hidden,
    textContent: "",
    className: "",
    style: {},
    attributes: {},
    children: [],
    listeners: {},
    setAttribute(name, value) {
      this.attributes[name] = value;
    },
    addEventListener(type, listener) {
      this.listeners[type] = listener;
    },
    removeEventListener(type) {
      delete this.listeners[type];
    },
    append(...nodes) {
      this.children.push(...nodes);
    },
    replaceChildren(...nodes) {
      this.children = nodes;
    },
    remove() {},
  };
}

// fakePage with the controls of the markings, as in index.html: the bar
// and the control for zones and lines start hidden.
function fakeMarkingsPage() {
  fakePage();
  page.videoMarkingsBar = markingElement(true);
  page.videoMarkingsToggle = markingElement();
  page.videoPlacesToggle = markingElement(true);
  page.videoMarkingsLegend = markingElement();
  document.createElement = () => markingElement();
  document.createDocumentFragment = () => markingElement();
  const area = page.videoArea;
  const find = area.querySelector.bind(area);
  area.layers = [];
  area.append = (...nodes) => area.layers.push(...nodes);
  // The video must take listeners for the markings to follow it.
  area.querySelector = (selector) => {
    const found = find(selector);
    if (found && !found.addEventListener) {
      found.listeners = {};
      found.addEventListener = (type, listener) => {
        found.listeners[type] = listener;
      };
      found.removeEventListener = (type) => delete found.listeners[type];
    }
    return found;
  };
}

const eventOverlay = {
  clip_start: "2026-10-12T08:10:35Z",
  clip_end: "2026-10-12T08:10:50Z",
  tracks: [
    {
      track_id: "axis-7",
      role: "subject",
      object_type: "Human",
      boxes: [
        [1000, 0.1, 0.2, 0.3, 0.6],
        [1200, 0.2, 0.2, 0.4, 0.6],
      ],
    },
  ],
  zone: null,
  zones: [
    {
      name: "Entrance",
      polygon: [
        { x: 0.1, y: 0.1 },
        { x: 0.5, y: 0.1 },
        { x: 0.5, y: 0.5 },
      ],
      involved: false,
    },
  ],
  lines: [],
  max_box_age_ms: 1000,
};

const withClip = { available: true, file_size: 1024, duration_ms: 15000 };

// Answers as the backend does for one event: the event, its clip's info
// and what to mark in the clip. An Error as overlay is a failed request.
function respondToEventWithOverlay(event, overlay, videoInfo = withClip) {
  const requests = [];
  globalThis.fetch = async (url) => {
    requests.push(url);
    if (url.endsWith("/comments")) return new Response("[]");
    if (url.endsWith("/video/info")) {
      return new Response(JSON.stringify(videoInfo));
    }
    if (url.endsWith("/overlay")) {
      return overlay instanceof Error
        ? new Response("unavailable", { status: 503 })
        : new Response(JSON.stringify(overlay));
    }
    return new Response(JSON.stringify(event));
  };
  return requests;
}

async function settled() {
  await new Promise((r) => setTimeout(r, 0));
  await new Promise((r) => setTimeout(r, 0));
}

test("TestU3_34_11_RegularEventVideoGetsItsMarkings", async () => {
  fakeMarkingsPage();
  const requests = respondToEventWithOverlay(regularEvent, eventOverlay);

  await openEventDetail(regularEvent.event_id);
  await settled();

  assert.ok(requests.includes(`/api/events/${regularEvent.event_id}/overlay`));
  // The same controls and legend as for an anomaly.
  assert.equal(page.videoMarkingsBar.hidden, false);
  assert.equal(page.videoMarkingsToggle.hidden, false);
  assert.equal(page.videoMarkingsToggle.textContent, "Hide markings");
  assert.equal(page.videoPlacesToggle.hidden, false);
  assert.equal(page.videoPlacesToggle.textContent, "Show zones and lines");
  assert.equal(page.videoMarkingsLegend.children[0].children.length, 1);
  // The layer is over the video and follows it as it plays and seeks.
  assert.equal(page.videoArea.layers.length, 1);
  assert.equal(page.videoArea.layers[0].className, "video-markings");
  const video = page.videoArea.querySelector("video");
  assert.deepEqual(Object.keys(video.listeners).sort(), [
    "loadedmetadata",
    "play",
    "seeked",
    "timeupdate",
  ]);
  closeAnomalyDetail();
});

test("TestU3_34_11_RegularEventMarkingsAreOfTheClipItPlays", async () => {
  fakeMarkingsPage();
  const requests = respondToEventWithOverlay(regularEvent, eventOverlay);

  await openEventDetail(regularEvent.event_id);
  await settled();

  // The video and its markings are asked of the same event, so the
  // boxes are counted from the start of the clip that plays.
  const clip = `/api/events/${regularEvent.event_id}`;
  assert.match(page.videoArea.innerHTML, new RegExp(`src="${clip}/video"`));
  assert.deepEqual(
    requests.filter((url) => url.endsWith("/overlay")),
    [`${clip}/overlay`],
  );
  assert.ok(!requests.some((url) => url.startsWith("/api/anomalies/")));
  closeAnomalyDetail();
});

test("TestU3_34_11_AnomalousEventKeepsTheAnomalysMarkings", async () => {
  fakeMarkingsPage();
  const anomalousEvent = {
    ...regularEvent,
    is_anomaly: true,
    anomaly_id: anomaly.anomaly_id,
  };
  const requests = respondToEventWithOverlay(anomalousEvent, eventOverlay);

  await openEventDetail(anomalousEvent.event_id);
  await settled();

  assert.deepEqual(
    requests.filter((url) => url.endsWith("/overlay")),
    [`/api/anomalies/${anomaly.anomaly_id}/overlay`],
  );
  assert.equal(page.videoMarkingsBar.hidden, false);
  closeAnomalyDetail();
});

test("TestU3_34_11_AnomalyVideoIsMarkedAsBefore", async () => {
  fakeMarkingsPage();
  const requests = respondToEventWithOverlay(anomaly, eventOverlay);

  await openAnomalyDetail(anomaly.anomaly_id);
  await settled();

  assert.deepEqual(
    requests.filter((url) => url.endsWith("/overlay")),
    [`/api/anomalies/${anomaly.anomaly_id}/overlay`],
  );
  assert.equal(page.videoMarkingsBar.hidden, false);
  assert.equal(page.videoMarkingsToggle.textContent, "Hide markings");
  closeAnomalyDetail();
});

test("TestU3_34_11_RegularEventWithNothingToMarkHidesTheControls", async () => {
  fakeMarkingsPage();
  respondToEventWithOverlay(regularEvent, {
    ...eventOverlay,
    tracks: [],
    zones: [],
  });

  await openEventDetail(regularEvent.event_id);
  await settled();

  assert.match(page.videoArea.innerHTML, /<video class="anomaly-video-player"/);
  assert.equal(page.videoMarkingsBar.hidden, true);
  assert.equal(page.videoArea.layers.length, 0);
});

test("TestU3_34_11_RegularEventPlaysWhenMarkingsCannotBeLoaded", async () => {
  fakeMarkingsPage();
  respondToEventWithOverlay(regularEvent, new Error("influxdb down"));

  await openEventDetail(regularEvent.event_id);
  await settled();

  assert.equal(page.videoArea.className, "snapshot");
  assert.match(page.videoArea.innerHTML, /<video class="anomaly-video-player"/);
  assert.equal(page.videoMarkingsBar.hidden, true);
  assert.equal(page.detailError.hidden, true);
});

test("TestU3_34_11_RegularEventWithoutClipAsksForNoMarkings", async () => {
  fakeMarkingsPage();
  const requests = respondToEventWithOverlay(regularEvent, eventOverlay, {
    available: false,
    file_size: 0,
  });

  await openEventDetail(regularEvent.event_id);
  await settled();

  assert.equal(page.videoArea.textContent, "No Media Available");
  assert.ok(!requests.some((url) => url.endsWith("/overlay")));
  assert.equal(page.videoMarkingsBar.hidden, true);
});

test("TestU3_34_11_MarkingsOfOneEventGoWhenTheNextOpens", async () => {
  fakeMarkingsPage();
  respondToEventWithOverlay(regularEvent, eventOverlay);
  await openEventDetail(regularEvent.event_id);
  await settled();
  assert.equal(page.videoMarkingsBar.hidden, false);

  respondToEventWithOverlay(regularEvent, {
    ...eventOverlay,
    tracks: [],
    zones: [],
  });
  await openEventDetail("00000000-0000-0000-0000-000000000304");
  await settled();

  assert.equal(page.videoMarkingsBar.hidden, true);
  assert.equal(page.videoMarkingsLegend.children.length, 0);
});

// ------------------------------------------------------------------
// A star by the detail panel's title saves the anomaly
// ------------------------------------------------------------------

test("the anomaly detail shows a star with the anomaly's state", async () => {
  for (const saved of [false, true]) {
    fakePage();
    respondWith({ ...anomaly, saved });
    await openAnomalyDetail(anomaly.anomaly_id);

    const star = page.detailSave.star;
    assert.match(page.detailSave.innerHTML, /class="star"/);
    assert.match(page.detailSave.innerHTML, /aria-label="Save anomaly"/);
    assert.equal(star.dataset.anomalyId, anomaly.anomaly_id);
    assert.equal(star.getAttribute("aria-pressed"), String(saved));
    assert.equal(star.textContent, saved ? "★" : "☆");
  }
});

test("the panel's title has a place for the star", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  const panel = html.slice(html.indexOf('id="detailPanel"'));
  // The title's wrapper, up to its end: the star sits beside the title.
  const start = panel.indexOf('class="detail-title"');
  const title = panel.slice(start, panel.indexOf("</div>", start));
  assert.match(title, /id="detailTitle"/);
  assert.match(title, /<span id="detailSave"><\/span>/);
});

test("the panel's title has a place for the severity pill", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  const panel = html.slice(html.indexOf('id="detailPanel"'));
  const start = panel.indexOf('class="detail-title"');
  const title = panel.slice(start, panel.indexOf("</div>", start));
  assert.match(title, /<span id="detailSeverity"><\/span>/);
});

test("an event's star saves its anomaly; a normal event's saves itself", async () => {
  fakePage();
  respondWith({ ...anomaly, event_id: "e-1", saved: true });
  await openEventDetail("e-1");
  assert.equal(page.detailSave.star.dataset.anomalyId, anomaly.anomaly_id);
  assert.equal(page.detailSave.star.getAttribute("aria-pressed"), "true");

  for (const saved of [false, true]) {
    fakePage();
    respondWith({
      event_id: "e-2",
      event_type: "Zone entry",
      anomaly_id: null,
      saved,
    });
    await openEventDetail("e-2");
    assert.deepEqual(page.detailSave.star.dataset, { eventId: "e-2" });
    assert.match(page.detailSave.innerHTML, /aria-label="Save event"/);
    assert.equal(
      page.detailSave.star.getAttribute("aria-pressed"),
      String(saved),
    );
  }
});

test("the previous anomaly's star goes while the next loads and when it is not found", async () => {
  fakePage();
  respondWith(anomaly);
  await openAnomalyDetail(anomaly.anomaly_id);
  assert.ok(page.detailSave.star);

  respondWith({}, 404);
  const opening = openAnomalyDetail("unknown");
  assert.equal(page.detailSave.star, null);
  await opening;
  assert.equal(page.detailNotFound.hidden, false);
  assert.equal(page.detailSave.star, null);
});

// The panel head shows the card's severity pill.
test("the panel head shows the anomaly's severity pill, as its card does", async () => {
  const { anomalyCard } = await import("../js/render.js");
  for (const [score, label] of [
    [0.5, "Low"],
    [0.8, "Medium"],
    [1.2, "High"],
  ]) {
    assert.equal(detailHead({ ...anomaly, score }).severity, label);
    fakePage();
    respondWith({ ...anomaly, score });
    await openAnomalyDetail(anomaly.anomaly_id);
    const pill = `<span class="pill ${label.toLowerCase()}">${label}</span>`;
    assert.equal(page.detailSeverity.innerHTML, pill);
    assert.ok(anomalyCard({ ...anomaly, score }).includes(pill));
  }
});

test("an event's anomaly gets the pill; a normal event and a loading panel none", async () => {
  fakePage();
  respondWith({ ...anomaly, event_id: "e-1", score: 1.5 });
  await openEventDetail("e-1");
  assert.equal(
    page.detailSeverity.innerHTML,
    '<span class="pill high">High</span>',
  );

  respondWith({ event_id: "e-2", event_type: "Zone entry", anomaly_id: null });
  const opening = openEventDetail("e-2");
  assert.equal(page.detailSeverity.innerHTML, "");
  await opening;
  assert.equal(page.detailSeverity.innerHTML, "");
  assert.equal(
    detailHead({ event_type: "Zone entry", anomaly_id: null }).severity,
    null,
  );
});

// The panel's star with main.js's wiring: a click saves through the API,
// and the anomaly's stars elsewhere follow. Undo is offered only when the
// panel is closed by the time the answer comes. toggled stands in for
// onStarToggled where a test checks what it is told.
const PANEL_STARS = `initStars(document.getElementById("detailPanel"), (star) =>
  onStarToggled(star, {
    withUndo: document.getElementById("detailPanel").hidden,
  }),
);`;
const words = (text) => text.replace(/\s+/g, " ");

function wireStars(cardStars, toggled = onStarToggled) {
  const main = readFileSync(new URL("../js/main.js", import.meta.url), "utf8");
  assert.ok(
    words(main).includes(words(PANEL_STARS)),
    "main.js wires the panel",
  );
  initStars(page.detailPanel, (star) =>
    toggled(star, {
      withUndo: document.getElementById("detailPanel").hidden,
    }),
  );
  page.savedView = { hidden: true };
  document.querySelectorAll = (selector) =>
    cardStars.filter((s) => selector.includes(s.dataset.anomalyId));
}

test("the panel's star offers Undo only if the panel closed before the answer", async () => {
  for (const closeFirst of [false, true]) {
    fakePage();
    respondWith({ ...anomaly, saved: true });
    await openAnomalyDetail(anomaly.anomaly_id);
    const told = [];
    wireStars([], (star, options) => told.push(options));
    let answer;
    globalThis.fetch = () =>
      new Promise((resolve) => {
        answer = () => resolve(new Response(null, { status: 204 }));
      });

    const click = page.detailPanel.click({ target: page.detailSave.star });
    if (closeFirst) closeAnomalyDetail();
    answer();
    await click;

    assert.deepEqual(told, [{ withUndo: closeFirst }]);
  }
});

test("clicking the panel's star saves the anomaly and its card follows", async () => {
  fakePage();
  respondWith({ ...anomaly, saved: false });
  await openAnomalyDetail(anomaly.anomaly_id);
  const card = fakeStar(anomaly.anomaly_id, false);
  wireStars([card]);
  const requests = [];
  globalThis.fetch = async (url, options) => {
    requests.push(`${options?.method} ${url}`);
    return new Response(null, { status: 204 });
  };

  const star = page.detailSave.star;
  await page.detailPanel.click({ target: star });

  assert.deepEqual(requests, [
    `PUT /api/anomalies/${anomaly.anomaly_id}/saved`,
  ]);
  assert.equal(star.getAttribute("aria-pressed"), "true");
  assert.equal(card.getAttribute("aria-pressed"), "true");
  assert.equal(card.textContent, "★");
});

test("a save still on its way when another anomaly opens stays with its anomaly", async () => {
  const B = "00000000-0000-0000-0000-000000000402";
  fakePage();
  respondWith({ ...anomaly, saved: false });
  await openAnomalyDetail(anomaly.anomaly_id);
  const cardA = fakeStar(anomaly.anomaly_id, false);
  const cardB = fakeStar(B, false);
  wireStars([cardA, cardB]);

  // A's save answers only after B is open.
  let answer;
  const requests = [];
  globalThis.fetch = async (url, options) => {
    if (options?.method) {
      requests.push(`${options.method} ${url}`);
      return new Promise((resolve) => {
        answer = () => resolve(new Response(null, { status: 204 }));
      });
    }
    if (String(url).endsWith("/comments")) {
      return new Response(JSON.stringify([]));
    }
    return new Response(
      JSON.stringify({ ...anomaly, anomaly_id: B, saved: false }),
    );
  };
  const starA = page.detailSave.star;
  const click = page.detailPanel.click({ target: starA });
  await openAnomalyDetail(B);
  const starB = page.detailSave.star;
  answer();
  await click;

  assert.deepEqual(requests, [
    `PUT /api/anomalies/${anomaly.anomaly_id}/saved`,
  ]);
  assert.equal(starA.getAttribute("aria-pressed"), "true");
  assert.equal(cardA.getAttribute("aria-pressed"), "true");
  assert.equal(starB.dataset.anomalyId, B);
  assert.equal(starB.getAttribute("aria-pressed"), "false");
  assert.equal(cardB.getAttribute("aria-pressed"), "false");
});

// The card that opened the panel was replaced by a reload of Saved.
function replacedCard() {
  return {
    ...focusable(),
    isConnected: false,
    dataset: { anomalyId: anomaly.anomaly_id },
    focus: () => assert.fail("A removed card must not receive focus"),
  };
}

test("closing after the list reloaded focuses the anomaly's new card", async () => {
  fakePage();
  document.activeElement = replacedCard();
  respondWith(anomaly);
  await openAnomalyDetail(anomaly.anomaly_id);
  const hidden = { ...focusable(), getClientRects: () => [] };
  const shown = focusable();
  const selectors = [];
  document.querySelectorAll = (selector) => {
    selectors.push(selector);
    return [hidden, shown];
  };
  // The nav button is only for when the card is gone.
  document.querySelector = () => focusable();

  closeAnomalyDetail();

  assert.deepEqual(selectors, [
    `.card[data-anomaly-id="${anomaly.anomaly_id}"]`,
  ]);
  assert.equal(document.activeElement, shown);
});

test("closing focuses the opener still on the page, not a card or nav button", async () => {
  fakePage();
  const opener = {
    ...focusable(),
    dataset: { anomalyId: anomaly.anomaly_id },
  };
  document.activeElement = opener;
  respondWith(anomaly);
  await openAnomalyDetail(anomaly.anomaly_id);
  document.querySelectorAll = () => [focusable()];
  document.querySelector = () => focusable();

  closeAnomalyDetail();

  assert.equal(document.activeElement, opener);
});

test("closing after its card left the list focuses the view's nav button", async () => {
  fakePage();
  document.activeElement = replacedCard();
  respondWith(anomaly);
  await openAnomalyDetail(anomaly.anomaly_id);
  const nav = focusable();
  document.querySelector = (selector) =>
    selector === '.nav button[aria-current="true"]' ? nav : null;

  closeAnomalyDetail();

  assert.equal(document.activeElement, nav);
});

test("closing after Saved reloaded focuses the normal event's new card", async () => {
  fakePage();
  const eventId = "e-8";
  document.activeElement = {
    ...focusable(),
    isConnected: false,
    dataset: { eventId },
    focus: () => assert.fail("A removed card must not receive focus"),
  };
  respondWith({ event_id: eventId, anomaly_id: null, saved: true });
  await openEventDetail(eventId);
  const shown = focusable();
  const selectors = [];
  document.querySelectorAll = (selector) => {
    selectors.push(selector);
    return [shown];
  };
  document.querySelector = () => focusable();

  closeAnomalyDetail();

  assert.deepEqual(selectors, [`.card[data-event-id="${eventId}"]`]);
  assert.equal(document.activeElement, shown);
});

// ------------------------------------------------------------------
// A normal event's value against its threshold
// ------------------------------------------------------------------

test("a normal event's detailed data has its value and usual maximum", () => {
  const rows = Object.fromEntries(
    factRows({
      event_id: "e-3",
      anomaly_id: null,
      event_type_code: "loitering",
      observed_value: 34,
      threshold_value: 60,
      threshold_source: "default",
      default_threshold: 60,
    }),
  );
  assert.equal(rows["Time stayed"], "34 s");
  assert.equal(rows["Usual maximum"], "1 min");
});

test("a normal event's measured metric is listed once", () => {
  const rows = factRows({
    event_id: "e-9",
    anomaly_id: null,
    event_type_code: "fast_movement",
    observed_value: 0.8,
    threshold_value: 1.5,
    threshold_source: "default",
    metrics: [
      { name: "top_speed", value: 0.8, unit: "normalised_image_units_per_s" },
    ],
  });
  const labels = rows.map(([label]) => label);
  assert.equal(labels.filter((label) => label === "Top speed").length, 1);
});

test("a normal event without a threshold has no value rows", () => {
  const rows = Object.fromEntries(
    factRows({
      event_id: "e-4",
      anomaly_id: null,
      event_type_code: "loitering",
    }),
  );
  assert.equal(rows["Time stayed"], undefined);
  assert.equal(rows["Usual maximum"], undefined);
});

test("the panel shows a normal event's bar", async () => {
  fakePage();
  respondWith({
    event_id: "e-5",
    anomaly_id: null,
    is_anomaly: false,
    event_type: "Fast movement",
    event_type_code: "fast_movement",
    observed_value: 0.8,
    threshold_value: 1.5,
    threshold_source: "default",
    default_threshold: 1.5,
    occurred_at: "2026-09-20T20:09:15Z",
    saved: false,
  });

  await openEventDetail("e-5");

  assert.equal(page.detailComparison.hidden, false);
  assert.match(page.detailComparison.innerHTML, /class="compare"/);
  assert.match(
    page.detailComparison.innerHTML,
    /Top speed 0\.8 image units\/s/,
  );
  assert.match(page.detailComparison.innerHTML, /Usual max 1\.5</);
});

// ------------------------------------------------------------------
// A normal event has notes of its own
// ------------------------------------------------------------------

test("a note on a normal event is added to the event", async () => {
  fakePage();
  page.detailNotesSection = { hidden: true };
  const eventId = "e-6";
  const created = {
    comment_id: "c-1",
    text: "Checked the camera",
    created_at: "2026-12-03T10:00:00Z",
  };
  const stored = [
    { comment_id: "c-0", text: "Earlier", created_at: "2026-12-02T10:00:00Z" },
  ];
  let posted = null;
  globalThis.fetch = async (url, options = {}) => {
    if (options.method === "POST") {
      posted = { url, text: JSON.parse(options.body).text };
      return noteResponse(created, 201);
    }
    if (url.endsWith("/comments")) return noteResponse(stored);
    return noteResponse({ event_id: eventId, anomaly_id: null, saved: false });
  };

  await openEventDetail(eventId);
  await flushNotes();
  assert.equal(page.detailNotesSection.hidden, false);
  assert.match(page.detailNotes.innerHTML, /Earlier/);

  page.detailNoteInput.value = "Checked the camera";
  await submitNote();

  assert.deepEqual(posted, {
    url: `/api/events/${eventId}/comments`,
    text: "Checked the camera",
  });
  assert.match(page.detailNotes.innerHTML, /Earlier[\s\S]*Checked the camera/);
});

test("an event with an anomaly shows the anomaly's notes", async () => {
  fakePage();
  const requested = [];
  globalThis.fetch = async (url) => {
    requested.push(url);
    if (url.endsWith("/comments")) return noteResponse([]);
    return noteResponse({ ...anomaly, event_id: "e-7" });
  };

  await openEventDetail("e-7");
  await flushNotes();

  assert.ok(
    requested.includes(`/api/anomalies/${anomaly.anomaly_id}/comments`),
  );
  assert.ok(!requested.includes("/api/events/e-7/comments"));
});

// Mark as normal: an anomaly's event becomes a normal event, and an event
// a user marked as normal can be marked as an anomaly again.
const markedEventId = "00000000-0000-0000-0000-000000000e01";

test("normalToggle marks an anomaly's event, and unmarks a marked event", () => {
  const eventWithAnomaly = { anomaly_id: anomaly.anomaly_id };
  assert.deepEqual(
    normalToggle({ ...anomaly, event_id: markedEventId }, "anomaly", "a"),
    { eventId: markedEventId, normal: true },
  );
  assert.deepEqual(normalToggle(eventWithAnomaly, "event", markedEventId), {
    eventId: markedEventId,
    normal: true,
  });
  assert.deepEqual(
    normalToggle({ marked_normal: true }, "event", markedEventId),
    { eventId: markedEventId, normal: false },
  );
  // Part 2 found it normal: there is nothing to mark.
  assert.equal(normalToggle({}, "event", markedEventId), null);
});

test("The head of an event marked as normal says so", () => {
  const head = detailHead({
    occurred_at: anomaly.detected_at,
    camera_name: "Entrance camera",
    location: "Main entrance",
    marked_normal: true,
  });
  assert.equal(head.severity, null);
  assert.match(head.meta, /^Normal event \(marked as normal\) · /);
});

// The click handler does not return its promise: let the requests finish.
async function settle() {
  for (let i = 0; i < 20; i++) {
    await new Promise((resolve) => setImmediate(resolve));
  }
}

// The event as GET /events returns it before and after it is marked.
function markingFetch(requests, { failMark = false } = {}) {
  let marked = false;
  globalThis.fetch = async (url, options = {}) => {
    const method = options.method ?? "GET";
    requests.push(`${method} ${url}`);
    if (String(url).endsWith("/comments")) {
      return new Response(JSON.stringify([]));
    }
    if (String(url).includes("/video/info")) {
      return new Response(JSON.stringify({ exists: false }));
    }
    if (String(url).endsWith("/normal")) {
      if (failMark) return new Response("", { status: 503 });
      marked = method === "PUT";
      return new Response(null, { status: 204 });
    }
    if (String(url).startsWith(`/api/events/${markedEventId}`)) {
      return new Response(
        JSON.stringify(
          marked
            ? {
                event_id: markedEventId,
                is_anomaly: false,
                marked_normal: true,
                occurred_at: anomaly.detected_at,
                camera_name: "Entrance camera",
              }
            : { ...anomaly, event_id: markedEventId, is_anomaly: true },
        ),
      );
    }
    return new Response(
      JSON.stringify({ ...anomaly, event_id: markedEventId }),
    );
  };
}

test("Mark as normal shows the anomaly as its normal event", async () => {
  fakePage();
  const requests = [];
  const changes = [];
  const shownEvents = [];
  initAnomalyDetail(
    () => {},
    (id) => shownEvents.push(id),
    (target) => changes.push(target),
  );
  markingFetch(requests);

  await openAnomalyDetail(anomaly.anomaly_id);
  assert.equal(page.detailNormalToggle.hidden, false);
  assert.equal(page.detailNormalToggle.textContent, "Mark as normal");

  page.detailNormalToggle.click();
  await settle();

  assert.ok(requests.includes(`PUT /api/events/${markedEventId}/normal`));
  assert.deepEqual(changes, [{ eventId: markedEventId, normal: true }]);
  // The panel now shows the event, named in the URL instead.
  assert.deepEqual(shownEvents, [markedEventId]);
  assert.equal(page.detailPanel.hidden, false);
  assert.match(
    page.detailMeta.textContent,
    /^Normal event \(marked as normal\)/,
  );
  assert.equal(page.detailSeverity.innerHTML, "");
  assert.equal(page.detailNormalToggle.textContent, "Mark as anomaly");
  assert.equal(document.activeElement, page.detailNormalToggle);

  // And back: an anomaly again.
  page.detailNormalToggle.click();
  await settle();
  assert.ok(requests.includes(`DELETE /api/events/${markedEventId}/normal`));
  assert.deepEqual(changes[1], { eventId: markedEventId, normal: false });
  assert.equal(page.detailNormalToggle.textContent, "Mark as normal");
});

test("A failed Mark as normal says so and changes nothing", async (t) => {
  t.mock.method(console, "warn", () => {});
  fakePage();
  const requests = [];
  const changes = [];
  initAnomalyDetail(
    () => {},
    () => {},
    (target) => changes.push(target),
  );
  markingFetch(requests, { failMark: true });

  await openAnomalyDetail(anomaly.anomaly_id);
  page.detailNormalToggle.click();
  await settle();

  assert.deepEqual(changes, []);
  assert.equal(
    page.detailNormalError.textContent,
    "Could not mark the event as normal. Try again.",
  );
  assert.equal(page.detailNormalToggle.disabled, false);
  assert.equal(page.detailNormalToggle.textContent, "Mark as normal");
  assert.ok(!requests.some((r) => r.startsWith(`GET /api/events/`)));
});

test("A normal event Part 2 found normal has no Mark button", async () => {
  fakePage();
  respondWith({
    event_id: markedEventId,
    is_anomaly: false,
    occurred_at: anomaly.detected_at,
  });
  await openEventDetail(markedEventId);
  assert.equal(page.detailNormalToggle.hidden, true);
});
