// T3-30: the start page's AI summary of a day.
import { afterEach, beforeEach, test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  initDaySummary,
  pointTarget,
  shortTitle,
  showSummaryDay,
  summarize,
  summaryMeta,
  summaryPointsHtml,
  summaryTitle,
} from "../js/day-summary.js";
import { applyFilters } from "../js/anomaly-filters.js";

const saturday = {
  date: "2026-11-21",
  title: "Saturday 21 November 2026",
  so_far: false,
  until: null,
  quiet: false,
  points: [
    { text: "Saturday had 15 anomalies.", filters: {} },
    {
      text: "Camera 1 had <7>.",
      filters: { camera_id: "00000000-0000-0000-0000-0000000000c2" },
    },
  ],
  model: "claude-haiku-5-5",
  created_at: "2026-11-22T13:17:31Z",
};

const today = {
  ...saturday,
  date: "2026-11-22",
  title: "Sunday 22 November 2026",
  so_far: true,
  until: "14:17",
  quiet: true,
  points: [{ text: "Quiet so far today.", filters: {} }],
  created_at: null,
};

test("TestU3_30_01_TheCardShowsTheDayAndWhenItWasMade", () => {
  assert.equal(shortTitle("Saturday 21 November 2026"), "Saturday 21 November");
  assert.equal(summaryTitle(saturday), "Saturday 21 November");
  assert.equal(summaryMeta(saturday), "Made 22 Nov, 14:17");
});

test("TestU3_30_04_TodaysSummarySaysItCoversTheDaySoFar", () => {
  assert.equal(summaryTitle(today), "Today so far, until 14:17");
  assert.equal(summaryMeta(today), "Covers the day until 14:17");
});

test("TestU3_30_03_EachPointIsALinkToItsAnomalies", () => {
  const html = summaryPointsHtml(saturday);
  assert.match(html, /<ul class="ai-summary-points">/);
  assert.equal(html.match(/class="ai-summary-point"/g).length, 2);
  assert.match(html, /data-point="1"/);
  // The AI's text is escaped.
  assert.match(html, /Camera 1 had &lt;7&gt;\./);
  assert.deepEqual(pointTarget(saturday, 1), {
    date: "2026-11-21",
    camera_id: "00000000-0000-0000-0000-0000000000c2",
  });
  assert.deepEqual(pointTarget(saturday, 0), { date: "2026-11-21" });
  assert.equal(pointTarget(saturday, 5), null);
});

test("A quiet day's one sentence is text, not a link", () => {
  assert.equal(
    summaryPointsHtml(today),
    '<p class="ai-summary-quiet">Quiet so far today.</p>',
  );
  assert.equal(summaryPointsHtml(null), "");
});

test("TestU3_30_01_TheButtonAndCardAreOnTheStartPage", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  const day = html.slice(
    html.indexOf('id="anomaliesView"'),
    html.indexOf('id="anomalyList"'),
  );
  // Hidden until Part 3 says it has an AI key (U3-30-06).
  assert.match(day, /<button[^>]*id="daySummarize"[^>]*hidden/s);
  // The card is between the day's numbers and its hours.
  assert.ok(day.indexOf('id="daySummary"') > day.indexOf('id="dayBars"'));
  assert.ok(day.indexOf('id="daySummary"') < day.indexOf('id="dayHourFilter"'));
});

// ------------------------------------------------------------------
// The card in a small fake DOM
// ------------------------------------------------------------------

const realFetch = globalThis.fetch;
let nodes;
let requests;
let answers;

function node() {
  const classes = new Set();
  return {
    hidden: false,
    disabled: false,
    textContent: "",
    innerHTML: "",
    listeners: {},
    attributes: {},
    classList: {
      toggle: (name, on) => (on ? classes.add(name) : classes.delete(name)),
      contains: (name) => classes.has(name),
    },
    setAttribute(name, value) {
      this.attributes[name] = String(value);
    },
    addEventListener(type, listener) {
      this.listeners[type] = listener;
    },
  };
}

beforeEach(() => {
  nodes = {};
  for (const id of [
    "daySummarize",
    "daySummary",
    "daySummaryTitle",
    "daySummaryStatus",
    "daySummaryBody",
    "daySummaryFoot",
    "daySummaryMeta",
    "daySummaryRegenerate",
    "daySummaryClose",
  ])
    nodes[id] = node();
  globalThis.document = { getElementById: (id) => nodes[id] ?? null };
  requests = [];
  answers = [];
  globalThis.fetch = async (url, options = {}) => {
    requests.push(`${options.method ?? "GET"} ${url}`);
    const { status = 200, body } = answers.shift();
    return { ok: status < 400, status, json: async () => body };
  };
});

afterEach(async () => {
  // Let pending answers settle before the fake document goes.
  await new Promise((resolve) => setTimeout(resolve, 20));
  delete globalThis.document;
  globalThis.fetch = realFetch;
});

test("TestU3_30_06_WithoutAiTheButtonStaysHidden", async () => {
  answers.push({ body: { available: false, summary: null } });
  await showSummaryDay("2026-11-23", true);
  assert.deepEqual(requests, ["GET /api/day-summary?date=2026-11-23"]);
  assert.equal(nodes.daySummarize.hidden, true);
  assert.equal(nodes.daySummary.hidden, true);
});

test("TestU3_30_01_AStoredSummaryOpensWithTheDay", async () => {
  answers.push({ body: { available: true, summary: saturday } });
  await showSummaryDay("2026-11-24", false);
  assert.equal(nodes.daySummary.hidden, false);
  assert.equal(nodes.daySummarize.hidden, true);
  assert.equal(nodes.daySummaryTitle.textContent, "Saturday 21 November");
  assert.match(nodes.daySummaryBody.innerHTML, /Saturday had 15 anomalies/);
  assert.equal(nodes.daySummaryRegenerate.textContent, "Regenerate");
});

test("TestU3_30_01_TheButtonAsksForASummaryAndShowsIt", async () => {
  const opened = [];
  initDaySummary((target) => opened.push(target));
  answers.push({ body: { available: true, summary: null } });
  await showSummaryDay("2026-11-25", true);
  assert.equal(nodes.daySummarize.hidden, false);
  assert.equal(nodes.daySummary.hidden, true);

  answers.push({ body: today });
  const asking = summarize();
  assert.equal(nodes.daySummaryStatus.textContent, "Summarizing…");
  assert.equal(nodes.daySummary.attributes["aria-busy"], "true");
  await asking;

  assert.equal(requests.at(-1), "POST /api/day-summary?date=2026-11-25");
  assert.equal(nodes.daySummaryStatus.hidden, true);
  assert.equal(nodes.daySummaryTitle.textContent, "Today so far, until 14:17");
  assert.equal(nodes.daySummaryRegenerate.textContent, "Update");

  // Closing shows the button again.
  nodes.daySummaryClose.listeners.click();
  assert.equal(nodes.daySummary.hidden, true);
  assert.equal(nodes.daySummarize.hidden, false);
});

test("TestU3_30_05_TheUserIsToldWhenNoSummaryCouldBeMade", async () => {
  answers.push({ body: { available: true, summary: null } });
  await showSummaryDay("2026-11-26", false);
  const message =
    "The summary could not be made: the AI's text did not match the day's data. Try again in a minute.";
  answers.push({ status: 502, body: { detail: message } });
  await summarize();
  assert.equal(nodes.daySummaryStatus.textContent, message);
  assert.equal(nodes.daySummaryStatus.classList.contains("error"), true);
  assert.equal(nodes.daySummaryBody.innerHTML, "");
  assert.equal(nodes.daySummaryRegenerate.textContent, "Try again");
});

test("TestU3_30_03_ClickingAPointOpensItsFilters", async () => {
  const opened = [];
  initDaySummary((target) => opened.push(target));
  answers.push({ body: { available: true, summary: saturday } });
  await showSummaryDay("2026-11-27", false);
  nodes.daySummaryBody.listeners.click({
    target: { closest: () => ({ dataset: { point: "1" } }) },
  });
  assert.deepEqual(opened, [
    {
      date: "2026-11-21",
      camera_id: "00000000-0000-0000-0000-0000000000c2",
    },
  ]);
});

test("TestU3_30_03_APointSetsTheEventLogFilters", async () => {
  const ids = {
    camera: "c",
    zone: "z",
    eventType: "e",
    anomalyType: "a",
    startDate: "sd",
    endDate: "ed",
    startTime: "st",
    endTime: "et",
  };
  const controls = Object.fromEntries(
    Object.values(ids).map((id) => [id, { value: "old" }]),
  );
  globalThis.document = { getElementById: (id) => controls[id] ?? null };
  let reloads = 0;
  await applyFilters(
    ids,
    {
      date: "2026-11-21",
      camera_id: "cam-2",
      start_time: "14:00",
      end_time: "14:59",
    },
    // A load that succeeds; undefined would be a failed one.
    async () => {
      reloads += 1;
      return {};
    },
  );
  assert.deepEqual(
    Object.fromEntries(Object.entries(controls).map(([k, v]) => [k, v.value])),
    {
      c: "cam-2",
      z: "",
      e: "",
      a: "",
      sd: "2026-11-21",
      ed: "2026-11-21",
      st: "14:00",
      et: "14:59",
    },
  );
  // The options are loaded before the camera is set, and once more since
  // the camera narrows the selects after it.
  assert.equal(reloads, 2);
});

test("TestU3_30_03_APointLoadsTheOptionsOnlyWhenASelectionNarrowsThem", async () => {
  const ids = {
    camera: "c",
    zone: "z",
    eventType: "e",
    anomalyType: "a",
    startDate: "sd",
    endDate: "ed",
    startTime: "st",
    endTime: "et",
  };
  const controls = Object.fromEntries(
    Object.values(ids).map((id) => [id, { value: "old" }]),
  );
  globalThis.document = { getElementById: (id) => controls[id] ?? null };

  const seen = [];
  const reload = async () => {
    seen.push(`${controls.c.value}|${controls.z.value}|${controls.a.value}`);

    controls.a.options = [{ value: "" }, { value: "unusually_long_duration" }];

    return {
      anomaly_types: ["unusually_long_duration"],
    };
  };

  // Only times: the options are loaded once, without the old selections.
  await applyFilters(ids, { date: "2026-11-21", start_time: "14:08" }, reload);
  assert.deepEqual(seen, ["||"]);

  // A camera and an anomaly type: the type is set after the options the
  // camera narrows, and does not narrow any itself.
  seen.length = 0;
  await applyFilters(
    ids,
    {
      date: "2026-11-21",
      camera_id: "cam-1",
      anomaly_type: "unusually_long_duration",
    },
    reload,
  );
  assert.deepEqual(seen, ["||", "cam-1||"]);
  assert.equal(controls.a.value, "unusually_long_duration");
});
