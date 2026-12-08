import { afterEach, test } from "node:test";
import { initRouter } from "../js/router.js";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  onEventLogViewChange,
  openEventLog,
  cutHours,
  eventLogCard,
  openEventLogWith,
  eventLogFilterParams,
  eventLogListHtml,
  hourGroups,
  initEventLog,
  loadEventLog,
  loadEventLogFilterOptions,
} from "../js/event-log.js";

// The Event log asks for its total and the totals of the hours cut
// by the page after the list; most tests leave them unknown and
// only look at the list requests.
const isCount = (url) =>
  /^\/api\/(anomalies|events)\/(count|hourly-counts)\?/.test(url);

const anomaly = {
  anomaly_id: "00000000-0000-0000-0000-000000000401",
  anomaly_type: "unusually_long_duration",
  score_method: "percentile",
  object_type: "vehicle",
  observed_value: 121,
  score: 0.82,
  detected_at: "2026-09-20T20:09:15Z",
  camera_name: "Entrance camera",
  location: "Main entrance",
  event_type: "Loitering",
};

// The line under a card's headline.
const factsOf = (html) => html.match(/<p>(.*?)<\/p>/)[1];

test("TestU3_01_02_CardShowsCameraLocationTypeAndSeverity", () => {
  const html = eventLogCard(anomaly);
  assert.equal(factsOf(html), "Entrance camera · Main entrance · Loitering");
  assert.match(html, /class="pill medium">Medium</);
});

test("Card names an event type anomaly once, by its title", () => {
  const html = eventLogCard({
    ...anomaly,
    anomaly_type: "tailgating",
    anomaly_type_name: "Possible tailgating",
    event_type: "Possible tailgating",
  });
  assert.equal(
    factsOf(html),
    "Entrance camera · Main entrance · Possible tailgating",
  );
});

test("TestU3_01_02_CardIsTheStartPageCardWithTheType", async () => {
  // Same design as the start page: the same card, with the type
  // added to the line under the headline.
  const { anomalyCard } = await import("../js/render.js");
  const startPage = anomalyCard(anomaly);
  const html = eventLogCard(anomaly);
  assert.equal(
    html.replace(factsOf(html), ""),
    startPage.replace(factsOf(startPage), ""),
  );
});

test("Event log card shows what was detected as its headline", () => {
  assert.match(eventLogCard(anomaly), /<h3>Vehicle stayed 2 min 1 s<\/h3>/);
});

test("Event log card escapes what was detected", () => {
  const html = eventLogCard({
    ...anomaly,
    anomaly_type: "rare_occurrence",
    score_method: "frequency",
    explanation: "<b>x</b>",
  });
  assert.match(html, /<h3>&lt;b&gt;x&lt;\/b&gt;<\/h3>/);
});

test("TestU3_05_01_CardHasAStarForItsAnomaly", () => {
  assert.match(
    eventLogCard(anomaly),
    /<button class="star" data-anomaly-id="00000000-0000-0000-0000-000000000401"[^>]*aria-pressed="false">☆<\/button>/,
  );
});

test("TestU3_05_04_CardStarShowsSavedState", () => {
  const html = eventLogCard({ ...anomaly, saved: true });
  assert.match(html, /aria-pressed="true">★<\/button>/);
});

test("TestU3_01_02_CardNamesACameraWithoutAName", () => {
  // The same fallback as the start page cards, instead of "null".
  const html = eventLogCard({
    ...anomaly,
    camera_name: null,
    camera_id: "00000000-0000-0000-0000-0000000000c1",
  });
  assert.match(factsOf(html), /^Camera …00c1 · Main entrance · /);
});

test("TestU3_01_02_CardShowsADashWhenLocationMissing", () => {
  // "" is a camera configured without a location; as on the start page.
  for (const location of [null, ""]) {
    assert.match(
      factsOf(eventLogCard({ ...anomaly, location })),
      /^Entrance camera · – · /,
    );
  }
});

test("TestU3_01_02_CardNamesATypeOnceWhenBothAreTheSame", () => {
  const html = eventLogCard({
    ...anomaly,
    event_type: "Bag picked up",
    anomaly_type: "bag_picked_up",
  });
  assert.equal(
    factsOf(html),
    "Entrance camera · Main entrance · Bag picked up",
  );
});

test("TestU3_04_01_CardLeavesOutAMissingEventType", () => {
  assert.equal(
    factsOf(eventLogCard({ ...anomaly, event_type: null })),
    "Entrance camera · Main entrance · Unusually long duration",
  );
});

test("TestU3_01_02_CardShowsTimeAndDate", async () => {
  const { fmtDate, fmtTime } = await import("../js/format.js");
  const d = new Date(anomaly.detected_at);
  assert.ok(
    eventLogCard(anomaly).includes(
      `<b>${fmtTime(d)}</b><small>${fmtDate(d)}</small>`,
    ),
  );
});

const normalEvent = {
  event_id: "00000000-0000-0000-0000-000000000202",
  event_type: "Stationary object",
  object_type: "human",
  occurred_at: "2026-09-20T19:05:00Z",
  camera_name: "Entrance camera",
  location: "Main entrance",
};

test("TestU3_26_01_NormalEventIsACardWithItsOwnStar", () => {
  const html = eventLogCard(normalEvent);
  assert.match(
    html,
    /^<article class="card normal-event" data-event-id="00000000-0000-0000-0000-000000000202" tabindex="0">/,
  );
  assert.match(html, /<h3>Human — Stationary object<\/h3>/);
  // The headline names the type, so the line under it does not.
  assert.equal(factsOf(html), "Entrance camera · Main entrance");
  assert.match(html, /<span class="pill normal">Normal<\/span>/);
  // Its star saves the event itself.
  assert.match(
    html,
    /<button class="star" data-event-id="00000000-0000-0000-0000-000000000202" aria-label="Save event" aria-pressed="false">☆<\/button>/,
  );
  assert.doesNotMatch(html, /data-anomaly-id/);
});

// Items at Stockholm hours: 21:09 and 21:01 on 20 Sep, 20:30 on 20 Sep,
// and 23:40 on 19 Sep.
const at = (id, detectedAt) => ({
  ...anomaly,
  anomaly_id: id,
  detected_at: detectedAt,
});
const page1 = [
  at("a", "2026-09-20T19:09:00Z"),
  at("b", "2026-09-20T19:01:00Z"),
  at("c", "2026-09-20T18:30:00Z"),
  at("d", "2026-09-19T21:40:00Z"),
];

test("TestU3_01_01_ItemsAreGroupedPerStockholmDayAndHourInOrder", () => {
  assert.deepEqual(
    hourGroups(page1).map((g) => [
      g.date,
      g.hour,
      g.items.map((a) => a.anomaly_id),
    ]),
    [
      ["2026-09-20", 21, ["a", "b"]],
      ["2026-09-20", 20, ["c"]],
      ["2026-09-19", 23, ["d"]],
    ],
  );
});

test("The groups follow the API's order and never split it", () => {
  // The same hour twice, with another between, stays two groups.
  const items = [page1[0], page1[2], page1[1]];
  assert.deepEqual(
    hourGroups(items).map((g) => g.hour),
    [21, 20, 21],
  );
});

// All events is sorted by when each event occurred (GET /events). An
// anomaly is detected after its event ends, here at 11:00:05 for an event
// that ended at 10:59:10 UTC (Stockholm 12:00:05 and 11:59:10).
const allEventsPage = [
  { ...normalEvent, event_id: "n1", occurred_at: "2026-11-17T10:59:30Z" },
  {
    ...anomaly,
    event_id: "a1",
    anomaly_id: "x",
    occurred_at: "2026-11-17T10:59:10Z",
    detected_at: "2026-11-17T11:00:05Z",
  },
  { ...normalEvent, event_id: "n2", occurred_at: "2026-11-17T10:58:00Z" },
];

test("TestU3_01_01_AllEventsAreGroupedByWhenTheyOccurred", () => {
  // Act
  const groups = hourGroups(allEventsPage, { events: true });

  // Assert: one 11:00 group, not 11:00, 12:00 and 11:00 again.
  assert.deepEqual(
    groups.map((g) => [g.hour, g.items.map((e) => e.event_id)]),
    [[11, ["n1", "a1", "n2"]]],
  );
});

test("TestU3_01_01_AnomaliesAreGroupedByWhenTheyWereDetected", () => {
  assert.deepEqual(
    hourGroups([allEventsPage[1]]).map((g) => g.hour),
    [12],
  );
});

test("A card's time matches its hour heading in both lists", async () => {
  const { fmtTime } = await import("../js/format.js");
  const timeOf = (html) => html.match(/<div class="when"><b>(.*?)<\/b>/)[1];
  const item = allEventsPage[1];

  assert.equal(
    timeOf(eventLogCard(item, { events: true })),
    fmtTime(new Date(item.occurred_at)),
  );
  assert.equal(timeOf(eventLogCard(item)), fmtTime(new Date(item.detected_at)));
  const html = eventLogListHtml(allEventsPage, { events: true });
  assert.equal(html.match(/<section class="hour-group/g).length, 1);
  assert.match(html, /<b>11:00<\/b><span class="hour-count">3 events<\/span>/);
});

test("Hour headings are like the start page's, with a date over several days", async () => {
  const { dayHeading } = await import("../js/day-view.js");
  const dateOf = (date) => {
    const { weekday, day } = dayHeading(date);
    return `<span class="hour-date">${weekday.slice(0, 3)} ${day}</span>`;
  };
  const html = eventLogListHtml(page1);
  const heads = [
    ...html.matchAll(/<h3 class="hour-head hour-label">(.*?)<\/h3>/g),
  ].map((m) => m[1]);
  assert.deepEqual(heads, [
    `<b>21:00</b>${dateOf("2026-09-20")}<span class="hour-count">2 anomalies</span>`,
    `<b>20:00</b>${dateOf("2026-09-20")}<span class="hour-count">1 anomaly</span>`,
    `<b>23:00</b>${dateOf("2026-09-19")}<span class="hour-count">1 anomaly</span>`,
  ]);
  assert.equal(html.match(/<article class="card"/g).length, 4);
  assert.equal(html.match(/<div class="cardlist hour-cards">/g).length, 3);
});

test("One day's hours have no date, and all events are counted as events", () => {
  const html = eventLogListHtml([page1[0], normalEvent], { events: true });
  assert.doesNotMatch(html, /hour-date/);
  assert.match(html, /<b>21:00<\/b><span class="hour-count">2 events<\/span>/);
});

test("An empty page has no groups", () => {
  assert.equal(eventLogListHtml([]), "");
});

test("Only the hours at a page's edges can go on beyond it", () => {
  const groups = hourGroups(page1);
  const hoursOf = (cut) => cut.map((g) => [g.date, g.hour]);
  // The next page's first row: in the page's last hour (23:10 on 19 Sep),
  // or in the hour before it (22:50), where the last hour is whole.
  const sameHour = at("e", "2026-09-19T21:10:00Z");
  const otherHour = at("f", "2026-09-19T20:50:00Z");

  assert.deepEqual(cutHours(groups, { page: 0 }), []);
  assert.deepEqual(hoursOf(cutHours(groups, { page: 0, next: sameHour })), [
    ["2026-09-19", 23],
  ]);
  assert.deepEqual(cutHours(groups, { page: 0, next: otherHour }), []);
  assert.deepEqual(hoursOf(cutHours(groups, { page: 2 })), [
    ["2026-09-20", 21],
  ]);
  assert.deepEqual(hoursOf(cutHours(groups, { page: 2, next: sameHour })), [
    ["2026-09-20", 21],
    ["2026-09-19", 23],
  ]);
  assert.deepEqual(hoursOf(cutHours(groups, { page: 2, next: otherHour })), [
    ["2026-09-20", 21],
  ]);
  // A page within one hour: that hour, once.
  assert.deepEqual(
    hoursOf(
      cutHours(hourGroups([page1[0]]), {
        page: 1,
        next: at("g", "2026-09-20T19:00:00Z"),
      }),
    ),
    [["2026-09-20", 21]],
  );
  assert.deepEqual(cutHours([], { page: 1, next: sameHour }), []);
  // The same hour a day earlier (23:10 on 18 Sep) is another hour.
  const dayBefore = at("h", "2026-09-18T21:10:00Z");
  assert.deepEqual(cutHours(groups, { page: 0, next: dayBefore }), []);
});

test("Only a cut hour says 'on this page', not the same hour on another date", () => {
  // 22:00 on 20 Sep goes on to the page before; 22:00 on 19 Sep is whole,
  // and so is 21:00 on 20 Sep (the same date, another hour).
  const items = [
    at("a", "2026-09-20T20:09:00Z"),
    at("c", "2026-09-20T19:30:00Z"),
    at("b", "2026-09-19T20:30:00Z"),
  ];
  const html = eventLogListHtml(items, {
    cut: [{ date: "2026-09-20", hour: 22 }],
  });
  const counts = [...html.matchAll(/<span class="hour-count">(.*?)<\/span>/g)];
  assert.deepEqual(
    counts.map((m) => m[1]),
    ["1 anomaly on this page", "1 anomaly", "1 anomaly"],
  );
});

test("In All events, the next row's hour is when its event occurred", () => {
  // The page ends in 23:00 on 19 Sep. The next row's event occurred at
  // 23:10 that night but was detected at 00:05 on 20 Sep.
  const groups = hourGroups(
    [{ ...normalEvent, occurred_at: "2026-09-19T21:30:00Z" }],
    { events: true },
  );
  const next = {
    ...anomaly,
    occurred_at: "2026-09-19T21:10:00Z",
    detected_at: "2026-09-19T22:05:00Z",
  };

  assert.equal(cutHours(groups, { page: 0, next, events: true }).length, 1);
});

// A click or key event whose target is inside a row with this anomaly ID.
function rowEvent(type, anomalyId, key) {
  const row = anomalyId ? { dataset: { anomalyId } } : null;
  return {
    type,
    key,
    target: { closest: (selector) => (selector === "button" ? null : row) },
    preventDefault() {
      this.prevented = true;
    },
  };
}

test("TestU3_02_01_CardCarriesItsAnomalyIdAndIsFocusable", () => {
  const html = eventLogCard(anomaly);
  assert.ok(html.includes(`data-anomaly-id="${anomaly.anomaly_id}"`));
  assert.match(html, /tabindex="0"/);
});

test("TestU3_02_01_SelectingARowOpensItsDetail", async () => {
  fakePage();
  respondWith(1);
  const opened = [];
  await initEventLog((id) => opened.push(id));

  page.eventLogRows.click(rowEvent("click", anomaly.anomaly_id));
  const enter = rowEvent("keydown", anomaly.anomaly_id, "Enter");
  page.eventLogRows.keydown(enter);
  page.eventLogRows.click(rowEvent("click", null));

  assert.deepEqual(opened, [anomaly.anomaly_id, anomaly.anomaly_id]);
  assert.equal(enter.prevented, true);
});

// Paging: loadEventLog writes into these elements from index.html.
const realFetch = globalThis.fetch;
let page;

function fakeButton() {
  return {
    disabled: false,
    addEventListener(type, listener) {
      this.click = listener;
    },
  };
}

// The nav button that opens the Event log (index.html).
const EVENT_LOG_NAV = '.nav button[data-view="eventLog"]';

function fakePage() {
  page = {
    eventLogTable: { hidden: false },
    eventLogRows: {
      innerHTML: "",
      addEventListener(type, listener) {
        this[type] = listener;
      },
    },
    eventLogEmpty: { hidden: true },
    eventLogError: { hidden: true },
    eventLogPager: { hidden: false },
    eventLogPageLabel: { textContent: "" },
    eventLogPrev: fakeButton(),
    eventLogNext: fakeButton(),
    eventLogRetry: fakeButton(),
    eventLogRefresh: fakeButton(),
    seeAllEvents: fakeButton(),
    [EVENT_LOG_NAV]: fakeButton(),
  };
  globalThis.document = {
    getElementById: (id) => page[id],
    querySelector: (selector) => page[selector],
  };
}

const FILTER_CONTROL_IDS = [
  "eventLogCamera",
  "eventLogZone",
  "eventLogEventType",
  "eventLogAnomalyType",
  "eventLogStartDate",
  "eventLogEndDate",
  "eventLogStartTime",
  "eventLogEndTime",
];

function fakeFilterControl(isSelect = false) {
  return {
    value: "",
    options: isSelect ? [{ value: "", textContent: "All" }] : undefined,
    addEventListener(type, listener) {
      this[type] = listener;
    },
    appendChild(option) {
      this.options.push(option);
    },
    remove(index) {
      this.options.splice(index, 1);
    },
  };
}

function fakeFilterPage() {
  fakePage();

  for (const id of FILTER_CONTROL_IDS) {
    const isSelect = [
      "eventLogCamera",
      "eventLogZone",
      "eventLogEventType",
      "eventLogAnomalyType",
    ].includes(id);

    page[id] = fakeFilterControl(isSelect);
  }

  page.eventLogClearFilters = fakeButton();
  page.eventLogAnomalyContext = {
    hidden: true,
    textContent: "",
  };
  page.eventLogNoMatches = { hidden: true };
  page.eventLogFilterValidation = {
    hidden: true,
    textContent: "",
  };

  globalThis.document.createElement = () => ({
    value: "",
    textContent: "",
  });
}

const filterOptions = {
  cameras: [
    {
      id: "00000000-0000-0000-0000-000000000001",
      name: "Entrance camera",
      location: "Main entrance",
    },
    {
      id: "00000000-0000-0000-0000-000000000002",
      name: "Warehouse camera",
    },
  ],
  zones: [
    {
      id: "00000000-0000-0000-0000-0000000000a1",
      name: "Gate",
      camera_id: "00000000-0000-0000-0000-000000000001",
      camera_name: "Entrance camera",
    },
    { id: "00000000-0000-0000-0000-0000000000a2", name: "Platform" },
  ],
  locations: ["Main entrance", "Warehouse"],
  event_types: [
    { id: 1, name: "Loitering" },
    { id: 2, name: "Stationary object" },
  ],
  anomaly_types: ["unusually_long_duration", "frequency"],
};
// A zone the filter options offer.
const GATE = filterOptions.zones[0].id;

function respondWithFilters(anomalies = [anomaly]) {
  const requests = [];

  globalThis.fetch = async (url) => {
    if (isCount(url)) return new Response("{}");
    requests.push(url);

    if (url.startsWith("/api/anomalies/filter-options")) {
      return new Response(JSON.stringify(filterOptions));
    }

    return new Response(JSON.stringify(anomalies));
  };

  return requests;
}

// The filter options asked for after a selection, and the anomaly
// request that follows them.
function optionsAndListAfter(requests, count) {
  return requests.slice(count).map((url) => new URL(url, "http://localhost"));
}

test("TestU3_04_01_SelectionsNarrowTheOptionsAfterThem", async () => {
  fakeFilterPage();
  const requests = respondWithFilters();
  await initEventLog();
  await new Promise((resolve) => setImmediate(resolve));

  page.eventLogCamera.value = filterOptions.cameras[0].id;
  let count = requests.length;
  await page.eventLogCamera.change();
  let [options, list] = optionsAndListAfter(requests, count);
  assert.equal(options.pathname, "/api/anomalies/filter-options");
  assert.deepEqual(Object.fromEntries(options.searchParams), {
    camera_id: filterOptions.cameras[0].id,
  });
  // The log loads after the options, with the same camera.
  assert.equal(list.pathname, "/api/anomalies");
  assert.equal(list.searchParams.get("camera_id"), filterOptions.cameras[0].id);

  page.eventLogZone.value = GATE;
  await page.eventLogZone.change();
  page.eventLogEventType.value = "1";
  count = requests.length;
  await page.eventLogEventType.change();
  [options] = optionsAndListAfter(requests, count);
  assert.deepEqual(Object.fromEntries(options.searchParams), {
    camera_id: filterOptions.cameras[0].id,
    zone_id: GATE,
    event_type_id: "1",
  });

  // The anomaly type does not narrow anything.
  page.eventLogAnomalyType.value = "duration";
  count = requests.length;
  await page.eventLogAnomalyType.change();
  assert.deepEqual(
    optionsAndListAfter(requests, count).map((url) => url.pathname),
    ["/api/anomalies"],
  );
});

test("TestU3_04_01_LocationWithSeveralCamerasCanBeFilteredAsAWhole", async () => {
  fakeFilterPage();
  // Two cameras in the Yard, one in the Hall, one without a location.
  const cameras = [
    { id: "c-dock", name: "Dock camera", location: "Yard" },
    { id: "c-lobby", name: "Lobby camera", location: "Hall" },
    { id: "c-gate", name: "Gate camera", location: "Yard" },
    { id: "c-spare", name: "Spare camera" },
  ];
  const requests = [];
  globalThis.fetch = async (url) => {
    if (isCount(url)) return new Response("{}");
    requests.push(url);
    return new Response(
      JSON.stringify(
        url.startsWith("/api/anomalies/filter-options")
          ? { ...filterOptions, cameras }
          : [anomaly],
      ),
    );
  };
  await initEventLog();
  await new Promise((resolve) => setImmediate(resolve));

  // Grouped by location; only the Yard has a whole-location option.
  assert.deepEqual(
    page.eventLogCamera.options.slice(1).map((option) => option.textContent),
    [
      "Lobby camera (Hall)",
      "All cameras in Yard",
      "Dock camera (Yard)",
      "Gate camera (Yard)",
      "Spare camera",
    ],
  );

  page.eventLogCamera.value = page.eventLogCamera.options[2].value;
  const count = requests.length;
  await page.eventLogCamera.change();
  const [options, list] = optionsAndListAfter(requests, count);
  // The options and the log are filtered by the location, not a camera.
  for (const url of [options, list]) {
    assert.equal(url.searchParams.get("location"), "Yard");
    assert.equal(url.searchParams.has("camera_id"), false);
  }
  assert.equal(page.eventLogCamera.value, "location:Yard");
});

test("Anomaly type filter is sorted by the shown title", async () => {
  fakeFilterPage();
  globalThis.fetch = async (url) => {
    if (isCount(url)) return new Response("{}");
    return new Response(
      JSON.stringify(
        url.startsWith("/api/anomalies/filter-options")
          ? {
              ...filterOptions,
              // Sorted by code, as the API sends them.
              anomaly_types: [
                "bag_picked_up",
                "entered_zone",
                "exited_zone",
                "tailgating",
                "unattended_item",
              ],
              anomaly_type_names: {
                entered_zone: "Zone entry",
                exited_zone: "Zone exit",
                tailgating: "Possible tailgating",
              },
            }
          : [anomaly],
      ),
    );
  };
  await initEventLog();
  await new Promise((resolve) => setImmediate(resolve));

  assert.deepEqual(
    page.eventLogAnomalyType.options
      .slice(1)
      .map((option) => [option.textContent, option.value]),
    [
      ["Bag picked up", "bag_picked_up"],
      ["Possible tailgating", "tailgating"],
      ["Unattended item", "unattended_item"],
      ["Zone entry", "entered_zone"],
      ["Zone exit", "exited_zone"],
    ],
  );
});

test("TestU3_04_01_SelectionThatIsNoLongerOfferedIsReset", async () => {
  fakeFilterPage();
  const requests = respondWithFilters();
  await initEventLog();
  await new Promise((resolve) => setImmediate(resolve));
  page.eventLogZone.value = GATE;

  // The other camera has no Gate zone, so the zone filter goes back to
  // All zones before the log loads.
  const narrowed = { ...filterOptions, zones: [filterOptions.zones[1]] };
  globalThis.fetch = async (url) => {
    if (isCount(url)) return new Response("{}");
    requests.push(url);
    return new Response(
      JSON.stringify(
        url.startsWith("/api/anomalies/filter-options") ? narrowed : [anomaly],
      ),
    );
  };
  page.eventLogCamera.value = filterOptions.cameras[1].id;
  await page.eventLogCamera.change();

  assert.equal(page.eventLogZone.value, "");
  const list = new URL(requests.at(-1), "http://localhost");
  assert.equal(list.searchParams.has("zone_id"), false);
  assert.equal(list.searchParams.get("camera_id"), filterOptions.cameras[1].id);
});

test("TestU3_04_01_OlderOptionsDoNotReplaceNewerOnes", async () => {
  fakeFilterPage();
  const pending = [];
  globalThis.fetch = (url) =>
    new Promise((resolve) => pending.push({ url, resolve }));

  page.eventLogCamera.value = filterOptions.cameras[0].id;
  const first = loadEventLogFilterOptions();
  page.eventLogCamera.value = filterOptions.cameras[1].id;
  const second = loadEventLogFilterOptions();

  const answer = (index, zones) =>
    pending[index].resolve(
      new Response(JSON.stringify({ ...filterOptions, zones })),
    );
  answer(1, [filterOptions.zones[1]]);
  await second;
  answer(0, filterOptions.zones);
  await first;

  assert.deepEqual(
    page.eventLogZone.options.slice(1).map((option) => option.value),
    [filterOptions.zones[1].id],
  );
});

function respondWith(count) {
  globalThis.fetch = async () =>
    new Response(JSON.stringify(Array(count).fill(anomaly)));
}

afterEach(() => {
  globalThis.fetch = realFetch;
  delete globalThis.document;
});

test("loadEventLog enables Next when there are more than 50 events", async () => {
  fakePage();
  respondWith(51);

  await loadEventLog(0);

  assert.equal(page.eventLogRows.innerHTML.match(/<article /g).length, 50);
  assert.equal(page.eventLogEmpty.hidden, true);
  assert.equal(page.eventLogError.hidden, true);
  assert.equal(page.eventLogNext.disabled, false);
});

test("loadEventLog disables Next when the page holds the last events", async () => {
  fakePage();
  respondWith(50);

  await loadEventLog(0);

  assert.equal(page.eventLogNext.disabled, true);
});

test("loadEventLog disables Previous only on the first page", async () => {
  fakePage();
  respondWith(1);

  await loadEventLog(0);
  assert.equal(page.eventLogPrev.disabled, true);
  assert.equal(page.eventLogPageLabel.textContent, "Page 1");

  await loadEventLog(1);
  assert.equal(page.eventLogPrev.disabled, false);
  assert.equal(page.eventLogPageLabel.textContent, "Page 2");
});

test("loadEventLog requests the page after the ones already shown", async () => {
  fakePage();
  let requested;
  globalThis.fetch = async (url) => {
    if (isCount(url)) return new Response("{}");
    requested = url;
    return new Response("[]");
  };

  await loadEventLog(2);

  assert.equal(requested, "/api/anomalies?limit=51&offset=100");
});

test("TestU3_01_03_NoAnomaliesShowsMessageAndNoTable", async () => {
  fakePage();
  respondWith(0);

  await loadEventLog(0);

  assert.equal(page.eventLogRows.innerHTML, "");
  assert.equal(page.eventLogTable.hidden, true);
  assert.equal(page.eventLogEmpty.hidden, false);
  assert.equal(page.eventLogError.hidden, true);
});

test("loadEventLog shows the table again once there are events", async () => {
  fakePage();
  respondWith(0);
  await loadEventLog(0);

  respondWith(1);
  await loadEventLog(0);

  assert.equal(page.eventLogTable.hidden, false);
  assert.equal(page.eventLogEmpty.hidden, true);
});

test("loadEventLog hides the pager when there are no events", async () => {
  fakePage();
  respondWith(0);

  await loadEventLog(0);

  assert.equal(page.eventLogPager.hidden, true);
});

test("loadEventLog shows the pager again once there are events", async () => {
  fakePage();
  respondWith(0);
  await loadEventLog(0);

  respondWith(1);
  await loadEventLog(0);

  assert.equal(page.eventLogPager.hidden, false);
});

test("loadEventLog keeps the pager on an empty later page", async () => {
  fakePage();
  respondWith(0);

  await loadEventLog(2);

  assert.equal(page.eventLogPager.hidden, false);
  assert.equal(page.eventLogPrev.disabled, false);
});

test("TestU3_01_03_FailedRequestShowsErrorNotEmptyMessage", async (t) => {
  fakePage();
  t.mock.method(console, "warn", () => {});
  globalThis.fetch = async () => new Response("", { status: 500 });

  await loadEventLog(0);

  assert.equal(page.eventLogRows.innerHTML, "");
  assert.equal(page.eventLogEmpty.hidden, true);
  assert.equal(page.eventLogError.hidden, false);
});

test("loadEventLog hides the error message once events load again", async (t) => {
  fakePage();
  t.mock.method(console, "warn", () => {});
  globalThis.fetch = async () => new Response("", { status: 500 });
  await loadEventLog(0);

  respondWith(1);
  await loadEventLog(0);

  assert.equal(page.eventLogError.hidden, true);
  assert.equal(page.eventLogRows.innerHTML.match(/<article /g).length, 1);
});

test("Retry loads the event log again after the first load failed", async (t) => {
  fakePage();
  t.mock.method(console, "warn", () => {});
  globalThis.fetch = async () => new Response("", { status: 500 });
  await initEventLog();
  assert.equal(page.eventLogError.hidden, false);

  let requested;
  globalThis.fetch = async (url) => {
    if (isCount(url)) return new Response("{}");
    requested = url;
    return new Response(JSON.stringify(Array(51).fill(anomaly)));
  };
  await page.eventLogRetry.click();

  assert.equal(requested, "/api/anomalies?limit=51&offset=0");
  assert.equal(page.eventLogError.hidden, true);
  assert.equal(page.eventLogRows.innerHTML.match(/<article /g).length, 50);
  assert.equal(page.eventLogNext.disabled, false);
});

test("Retry reloads the page that is shown after Next failed", async (t) => {
  fakePage();
  t.mock.method(console, "warn", () => {});
  respondWith(51);
  await initEventLog();
  await page.eventLogNext.click();
  assert.equal(page.eventLogPageLabel.textContent, "Page 2");

  globalThis.fetch = async () => new Response("", { status: 500 });
  await page.eventLogNext.click();
  assert.equal(page.eventLogError.hidden, false);
  assert.equal(page.eventLogPageLabel.textContent, "Page 2");

  let requested;
  globalThis.fetch = async (url) => {
    if (isCount(url)) return new Response("{}");
    requested = url;
    return new Response(JSON.stringify(Array(51).fill(anomaly)));
  };
  await page.eventLogRetry.click();

  assert.equal(requested, "/api/anomalies?limit=51&offset=50");
  assert.equal(page.eventLogError.hidden, true);
  assert.equal(page.eventLogPageLabel.textContent, "Page 2");
});

test("loadEventLog ignores an older response that arrives after a newer one", async () => {
  fakePage();
  const pending = {};
  globalThis.fetch = (url) =>
    new Promise((resolve) => {
      pending[url] = (count) =>
        resolve(new Response(JSON.stringify(Array(count).fill(anomaly))));
    });

  // Next (page 2) then Previous (page 1); page 1 answers first.
  const next = loadEventLog(1);
  const previous = loadEventLog(0);
  pending["/api/anomalies?limit=51&offset=0"](51);
  await previous;
  pending["/api/anomalies?limit=51&offset=50"](3);
  await next;

  assert.equal(page.eventLogPageLabel.textContent, "Page 1");
  assert.equal(page.eventLogRows.innerHTML.match(/<article /g).length, 50);
  assert.equal(page.eventLogPrev.disabled, true);
  assert.equal(page.eventLogNext.disabled, false);
});

test("TestU3_04_01_AllSixFilterControlsExist", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  for (const id of FILTER_CONTROL_IDS) {
    const tags = html.match(new RegExp(`<[^>]+\\bid="${id}"[^>]*>`, "g")) ?? [];
    assert.equal(tags.length, 1, `${id} should exist exactly once`);
    if (id.endsWith("Date")) {
      // Hidden fields, filled by the calendars (js/filter-controls.js).
      assert.match(tags[0], /^<input\b/);
      assert.ok(tags[0].includes('type="hidden"'));
      assert.match(html, new RegExp(`data-date-for="${id}"`));
    } else if (id.endsWith("Time")) {
      // Hidden fields, filled by the time lists (js/filter-controls.js),
      // each with its own date.
      assert.match(tags[0], /^<input\b/);
      assert.ok(tags[0].includes('type="hidden"'));
      const date = id.replace("Time", "Date");
      assert.match(
        html,
        new RegExp(`data-time-for="${id}"\\s+data-date="${date}"`),
      );
    } else {
      assert.match(tags[0], /^<select\b/);
    }
  }
  assert.match(html, /<button\b[^>]*id="eventLogClearFilters"/);
  // No date slider and no daily times any more.
  assert.doesNotMatch(html, /type="range"[^>]*id="dateRange/);
  assert.doesNotMatch(html, /Daily (start|end) time/);
  assert.match(html, /id="filterWhenTitle">When <small>Local time<\/small>/);
  // The camera filter shows each camera's location, so there is no
  // separate location filter.
  assert.doesNotMatch(html, /id="eventLogLocation"/);
  assert.doesNotMatch(html, /Placeholder \(later story\)/);
});

test("TestU3_04_01_FilterOptionsPopulateDropdowns", async () => {
  fakeFilterPage();
  const requests = respondWithFilters();

  await initEventLog();

  // Filter options load independently of the anomaly request.
  await new Promise((resolve) => setImmediate(resolve));

  assert.ok(requests.includes("/api/anomalies/filter-options"));

  assert.deepEqual(
    page.eventLogCamera.options.slice(1).map((option) => option.value),
    filterOptions.cameras.map((camera) => camera.id),
  );

  assert.equal(page.eventLogZone.disabled, true);
  assert.equal(
    page.eventLogZone.options[0].textContent,
    "Select a camera first",
  );
  page.eventLogCamera.value = filterOptions.cameras[0].id;
  await page.eventLogCamera.change();
  assert.equal(page.eventLogZone.disabled, false);
  assert.deepEqual(
    page.eventLogZone.options.slice(1).map((option) => option.value),
    filterOptions.zones.map((zone) => zone.id),
  );

  assert.deepEqual(
    page.eventLogEventType.options.slice(1).map((option) => option.value),
    ["1", "2"],
  );

  // Sorted by the shown label, not the API's order.
  assert.deepEqual(
    page.eventLogAnomalyType.options.slice(1).map((option) => option.value),
    ["frequency", "unusually_long_duration"],
  );

  // A camera's location is part of the camera filter.
  assert.equal(
    page.eventLogCamera.options[1].textContent,
    "Entrance camera (Main entrance)",
  );
  assert.equal(page.eventLogCamera.options[2].textContent, "Warehouse camera");
  assert.equal(
    page.eventLogZone.options[1].textContent,
    "Gate (Entrance camera)",
  );
  assert.equal(page.eventLogZone.options[2].textContent, "Platform");
  assert.equal(page.eventLogEventType.options[1].textContent, "Loitering");
});

test("TestU3_04_04_CombinedFiltersUseBackendParameterNames", async () => {
  fakeFilterPage();

  page.eventLogCamera.value = filterOptions.cameras[0].id;
  page.eventLogZone.value = filterOptions.zones[0].id;
  page.eventLogEventType.value = "1";
  page.eventLogAnomalyType.value = "duration";

  let requested;
  globalThis.fetch = async (url) => {
    if (isCount(url)) return new Response("{}");
    requested = url;
    return new Response(JSON.stringify([anomaly]));
  };

  await loadEventLog(0);

  const url = new URL(requested, "http://localhost");

  assert.equal(url.searchParams.get("camera_id"), filterOptions.cameras[0].id);
  assert.equal(url.searchParams.get("zone_id"), filterOptions.zones[0].id);
  assert.equal(url.searchParams.get("event_type_id"), "1");
  assert.equal(url.searchParams.get("anomaly_type"), "duration");
  assert.equal(url.searchParams.get("limit"), "51");
  assert.equal(url.searchParams.get("offset"), "0");
});

test("TestU3_04_04_ChangingFilterReloadsFirstPage", async () => {
  fakeFilterPage();
  const requests = respondWithFilters(Array(51).fill(anomaly));

  await initEventLog();
  await page.eventLogNext.click();

  assert.equal(page.eventLogPageLabel.textContent, "Page 2");

  for (const id of FILTER_CONTROL_IDS) {
    await loadEventLog(1);
    // A time needs its date.
    if (id.endsWith("Time")) {
      page.eventLogStartDate.value = "2026-11-04";
      page.eventLogEndDate.value = "2026-11-04";
      page.eventLogStartTime.value = "09:00";
      page.eventLogEndTime.value = "17:00";
    } else if (id.endsWith("Date")) {
      page[id].value = "2026-11-04";
    } else {
      page[id].value = id === "eventLogEventType" ? "1" : "Warehouse";
    }
    await page[id].change();
    const url = new URL(requests.at(-1), "http://localhost");
    assert.equal(url.searchParams.get("offset"), "0", id);
    assert.equal(page.eventLogPageLabel.textContent, "Page 1", id);
    assert.equal(page.eventLogPrev.disabled, true, id);
  }
});

test("TestU3_04_04_RemovingOneFilterPreservesOthers", async () => {
  fakeFilterPage();
  const requests = respondWithFilters();

  await initEventLog();

  page.eventLogCamera.value = filterOptions.cameras[0].id;
  await page.eventLogCamera.change();

  page.eventLogZone.value = GATE;
  await page.eventLogZone.change();

  // Remove only the zone filter.
  page.eventLogZone.value = "";
  await page.eventLogZone.change();

  const url = new URL(requests.at(-1), "http://localhost");

  assert.equal(url.searchParams.get("camera_id"), filterOptions.cameras[0].id);
  assert.equal(url.searchParams.has("zone_id"), false);
  assert.equal(page.eventLogCamera.value, filterOptions.cameras[0].id);
});

test("TestU3_04_04_ClearAllRestoresUnfilteredLog", async () => {
  fakeFilterPage();
  const requests = respondWithFilters();

  await initEventLog();

  page.eventLogCamera.value = filterOptions.cameras[0].id;
  page.eventLogZone.value = GATE;
  page.eventLogEventType.value = "1";
  page.eventLogAnomalyType.value = "duration";
  page.eventLogStartDate.value = "2026-11-04";
  page.eventLogStartTime.value = "12:00";

  await page.eventLogClearFilters.click();

  for (const id of FILTER_CONTROL_IDS) {
    assert.equal(page[id].value, "", `${id} should be cleared`);
  }

  assert.equal(requests.at(-1), "/api/anomalies?limit=51&offset=0");
  assert.equal(page.eventLogZone.disabled, true);
  assert.equal(page.eventLogPageLabel.textContent, "Page 1");
  assert.equal(page.eventLogFilterValidation.hidden, true);
});

test("TestU3_04_04_NoMatchesShowsFilteredEmptyState", async () => {
  fakeFilterPage();
  page.eventLogZone.value = GATE;

  globalThis.fetch = async () => new Response("[]");

  await loadEventLog(0);

  assert.equal(page.eventLogTable.hidden, true);
  assert.equal(page.eventLogNoMatches.hidden, false);
  assert.equal(page.eventLogEmpty.hidden, true);
  assert.equal(page.eventLogError.hidden, true);
  assert.equal(page.eventLogPager.hidden, true);
});

test("TestU3_04_04_UnfilteredEmptyStateRemainsDistinct", async () => {
  fakeFilterPage();

  globalThis.fetch = async () => new Response("[]");

  await loadEventLog(0);

  assert.equal(page.eventLogEmpty.hidden, false);
  assert.equal(page.eventLogNoMatches.hidden, true);
});

// Part 2 flags many anomaly types, so the empty-state hints on the start
// page and in the Event log must not name only dwell time.
test("The empty-state hints do not single out one anomaly type", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  const text = html.replace(/\s+/g, " ");

  assert.doesNotMatch(text, /stayed longer than usual/);
  assert.match(
    text,
    /<small id="eventLogEmptyHint"> Nothing unusual has been detected by the cameras yet\.<\/small/,
  );
  assert.match(
    text,
    /<div class="empty" id="emptyState" hidden> <p>No anomalies on this day\.<\/p> <small> Nothing unusual was detected by the cameras on this day\.<\/small/,
  );
});

test("TestU3_04_04_DateRangeUsesLocalDayBoundaries", async () => {
  fakeFilterPage();

  page.eventLogStartDate.value = "2026-11-04";
  page.eventLogEndDate.value = "2026-11-05";

  let requested;
  globalThis.fetch = async (url) => {
    if (isCount(url)) return new Response("{}");
    requested = url;
    return new Response("[]");
  };

  await loadEventLog(0);

  const url = new URL(requested, "http://localhost");

  // Local time is Stockholm's (UTC+1 in November), whatever the
  // browser's time zone is.
  assert.equal(url.searchParams.get("start_time"), "2026-11-03T23:00:00.000Z");
  assert.equal(url.searchParams.get("end_time"), "2026-11-05T22:59:59.999Z");
});

test("TestU3_04_04_StartAndEndTimesMakeOneOvernightRange", async () => {
  // 21 Nov 19:00 to 22 Nov 01:00 is one range, with the late hours
  // of the 21st and the early hours of the 22nd, and no other hours.
  fakeFilterPage();

  page.eventLogStartDate.value = "2026-11-21";
  page.eventLogStartTime.value = "19:00";
  page.eventLogEndDate.value = "2026-11-22";
  page.eventLogEndTime.value = "01:00";

  let requested;
  globalThis.fetch = async (url) => {
    if (isCount(url)) return new Response("{}");
    requested = url;
    return new Response("[]");
  };

  await loadEventLog(0);

  const url = new URL(requested, "http://localhost");

  // The end minute is included, as 01:00:59 is still 01:00.
  assert.equal(url.searchParams.get("start_time"), "2026-11-21T18:00:00.000Z");
  assert.equal(url.searchParams.get("end_time"), "2026-11-22T00:00:59.999Z");
  assert.equal(url.searchParams.has("start_time_of_day"), false);
  assert.equal(url.searchParams.has("end_time_of_day"), false);
});

test("TestU3_04_04_OneEndCanHaveATimeWithoutTheOther", () => {
  fakeFilterPage();
  page.eventLogStartDate.value = "2026-11-21";
  page.eventLogStartTime.value = "19:00";
  page.eventLogEndDate.value = "2026-11-22";
  let params = eventLogFilterParams();
  assert.equal(params.get("start_time"), "2026-11-21T18:00:00.000Z");
  assert.equal(params.get("end_time"), "2026-11-22T22:59:59.999Z");

  // Only a start: open-ended, from that minute on.
  fakeFilterPage();
  page.eventLogStartDate.value = "2026-11-21";
  page.eventLogStartTime.value = "19:00";
  params = eventLogFilterParams();
  assert.equal(params.get("start_time"), "2026-11-21T18:00:00.000Z");
  assert.equal(params.has("end_time"), false);
});

test("TestU3_04_04_LocalTimeIsStockholmAlsoInSummer", () => {
  fakeFilterPage();
  page.eventLogStartDate.value = "2026-07-01";
  page.eventLogStartTime.value = "19:00";
  page.eventLogEndDate.value = "2026-07-02";
  page.eventLogEndTime.value = "01:00";
  const params = eventLogFilterParams();
  assert.equal(params.get("start_time"), "2026-07-01T17:00:00.000Z");
  assert.equal(params.get("end_time"), "2026-07-01T23:00:59.999Z");
});

for (const invalid of ["9:00", "24:00", "12:60", "09:00:01"]) {
  test(`TestU3_04_04_MalformedTime_${invalid}`, async () => {
    fakeFilterPage();
    page.eventLogStartDate.value = "2026-11-21";
    page.eventLogStartTime.value = invalid;
    const requests = respondWithFilters();
    await loadEventLog(0);
    assert.equal(requests.length, 0);
    assert.match(page.eventLogFilterValidation.textContent, /HH:MM/);
  });
}

// A day the month lacks shows the usual message, not a TypeError.
for (const impossible of ["2026-02-31", "2026-04-31", "2027-02-29"]) {
  test(`TestU3_04_04_ImpossibleDate_${impossible}`, async () => {
    fakeFilterPage();
    page.eventLogStartDate.value = impossible;
    const requests = respondWithFilters();
    await loadEventLog(0);
    assert.equal(requests.length, 0);
    assert.equal(
      page.eventLogFilterValidation.textContent,
      "Invalid date or time.",
    );
  });
}

test("TestU3_04_04_TimeWithoutItsDateShowsValidation", async () => {
  fakeFilterPage();

  page.eventLogEndDate.value = "2026-11-22";
  page.eventLogStartTime.value = "12:00";

  let requested = false;
  globalThis.fetch = async () => {
    requested = true;
    return new Response("[]");
  };

  await loadEventLog(0);

  assert.equal(requested, false);
  assert.equal(page.eventLogFilterValidation.hidden, false);
  assert.match(
    page.eventLogFilterValidation.textContent,
    /Choose a start date for the start time/,
  );
});

test("TestU3_04_04_ReversedDateRangeShowsValidation", async () => {
  fakeFilterPage();

  page.eventLogStartDate.value = "2026-11-05";
  page.eventLogEndDate.value = "2026-11-04";

  let requested = false;
  globalThis.fetch = async () => {
    requested = true;
    return new Response("[]");
  };

  await loadEventLog(0);

  assert.equal(requested, false);
  assert.equal(page.eventLogFilterValidation.hidden, false);
  assert.match(
    page.eventLogFilterValidation.textContent,
    /^The start date can't be after the end date\.$/,
  );
});

test("The event log updates only when Refresh is clicked", async () => {
  fakePage();
  let requests = 0;
  let stored = 1;
  globalThis.fetch = async (url) => {
    if (isCount(url)) return new Response("{}");
    requests++;
    return new Response(JSON.stringify(Array(stored).fill(anomaly)));
  };
  await initEventLog();

  // A new anomaly is stored; the table keeps what it showed.
  stored = 2;
  assert.equal(requests, 1);
  assert.equal(page.eventLogRows.innerHTML.match(/<article /g).length, 1);

  await page.eventLogRefresh.click();

  assert.equal(requests, 2);
  assert.equal(page.eventLogRows.innerHTML.match(/<article /g).length, 2);
});

// Anomalies pushed to the start page were missing from the log until
// Refresh was clicked as well.
test("Opening the event log with the nav button reloads it", async () => {
  fakePage();
  let stored = 1;
  globalThis.fetch = async () =>
    new Response(JSON.stringify(Array(stored).fill(anomaly)));
  await initEventLog();
  stored = 2;

  await page[EVENT_LOG_NAV].click();

  assert.equal(page.eventLogRows.innerHTML.match(/<article /g).length, 2);
});

// "See all in Event log" opens the log with the start page's day
// (js/main.js), so the log's own opener, which loads the emptied filters,
// must not run on the same click.
test("See all in Event log does not also open the log without filters", async () => {
  fakePage();
  globalThis.fetch = async () => new Response(JSON.stringify([anomaly]));

  await initEventLog();

  assert.equal(page.seeAllEvents.click, undefined);
  assert.equal(typeof page[EVENT_LOG_NAV].click, "function");
});

test("The start page's day and hour open the Event log on page 1 in Anomalies mode", async () => {
  fakeFilterPage();
  const attributes = { "aria-pressed": "false" };
  page.eventLogAllEvents = {
    addEventListener(type, listener) {
      this[type] = listener;
    },
    setAttribute(name, value) {
      attributes[name] = value;
    },
    getAttribute(name) {
      return attributes[name];
    },
  };
  const requests = respondWithFilters(Array(51).fill(anomaly));
  await initEventLog();
  // The log was left in All events on page 2, which empties its filters.
  await page.eventLogAllEvents.click();
  await page.eventLogNext.click();
  onEventLogViewChange("anomalies", "eventLog");

  await openEventLogWith({
    date: "2026-11-28",
    start_time: "14:00",
    end_time: "14:59",
  });

  assert.equal(page.eventLogStartDate.value, "2026-11-28");
  assert.equal(page.eventLogEndDate.value, "2026-11-28");
  assert.equal(page.eventLogStartTime.value, "14:00");
  assert.equal(page.eventLogEndTime.value, "14:59");
  assert.equal(page.eventLogAllEvents.getAttribute("aria-pressed"), "false");
  const url = new URL(requests.at(-1), "http://localhost");
  assert.equal(url.pathname, "/api/anomalies");
  assert.equal(url.searchParams.get("offset"), "0");
  // 14:00–14:59 in Stockholm (UTC+1 in November), the last minute whole.
  assert.equal(url.searchParams.get("start_time"), "2026-11-28T13:00:00.000Z");
  assert.equal(url.searchParams.get("end_time"), "2026-11-28T13:59:59.999Z");
});

test("Refresh reloads the page that is shown", async () => {
  fakePage();
  const requested = [];
  globalThis.fetch = async (url) => {
    if (isCount(url)) return new Response("{}");
    requested.push(url);
    return new Response(JSON.stringify(Array(51).fill(anomaly)));
  };
  await initEventLog();
  await page.eventLogNext.click();

  await page.eventLogRefresh.click();

  assert.equal(requested.at(-1), "/api/anomalies?limit=51&offset=50");
});

test("Refresh keeps the active filters", async () => {
  fakeFilterPage();
  page.eventLogCamera.value = filterOptions.cameras[0].id;
  const requests = respondWithFilters();
  await initEventLog();

  page.eventLogZone.value = GATE;
  await page.eventLogZone.change();
  await page.eventLogRefresh.click();

  const url = new URL(requests.at(-1), "http://localhost");
  assert.equal(url.searchParams.get("zone_id"), GATE);
  assert.equal(url.searchParams.get("offset"), "0");
});

test("On a single date, a start time after the end time is invalid", () => {
  for (const [start, end] of [
    ["22:00", "06:00"],
    ["15:30", "15:10"],
  ]) {
    fakeFilterPage();
    page.eventLogStartDate.value = "2026-11-09";
    page.eventLogEndDate.value = "2026-11-09";
    page.eventLogStartTime.value = start;
    page.eventLogEndTime.value = end;

    assert.throws(
      () => eventLogFilterParams(),
      /^Error: The start time can't be after the end time\.$/,
      `${start}–${end}`,
    );
  }

  // A later start date is a date error, even when its time is earlier.
  fakeFilterPage();
  page.eventLogStartDate.value = "2026-11-10";
  page.eventLogEndDate.value = "2026-11-09";
  page.eventLogStartTime.value = "06:00";
  page.eventLogEndTime.value = "22:00";
  assert.throws(
    () => eventLogFilterParams(),
    /^Error: The start date can't be after the end date\.$/,
  );

  // 02:10 to 02:30 (or to 02:10) on 29 Mar is in order, but in the hour
  // the clocks skip, so it holds no moments. Its message must not blame
  // the times.
  for (const end of ["02:30", "02:10"]) {
    fakeFilterPage();
    page.eventLogStartDate.value = "2026-03-29";
    page.eventLogEndDate.value = "2026-03-29";
    page.eventLogStartTime.value = "02:10";
    page.eventLogEndTime.value = end;
    assert.throws(
      () => eventLogFilterParams(),
      /^Error: The start can't be after the end\.$/,
      `02:10–${end}`,
    );
  }

  // The same minute is one minute long.
  fakeFilterPage();
  page.eventLogStartDate.value = "2026-11-09";
  page.eventLogEndDate.value = "2026-11-09";
  page.eventLogStartTime.value = "15:10";
  page.eventLogEndTime.value = "15:10";
  const params = eventLogFilterParams();
  assert.equal(params.get("start_time"), "2026-11-09T14:10:00.000Z");
  assert.equal(params.get("end_time"), "2026-11-09T14:10:59.999Z");
});

test("TestU3_26_01_ToggleAllEventsFetchesEventsAndRendersNormalRows", async () => {
  fakeFilterPage();
  const attributes = { "aria-pressed": "false" };
  page.eventLogAllEvents = {
    addEventListener(type, listener) {
      this[type] = listener;
    },
    setAttribute(name, value) {
      attributes[name] = value;
    },
    getAttribute(name) {
      return attributes[name];
    },
  };
  page.eventLogListTitle = { textContent: "Anomalies" };
  page.eventLogEmptyTitle = { textContent: "No anomalies found." };
  page.eventLogEmptyHint = { hidden: false };

  const normalEvent = {
    event_id: "00000000-0000-0000-0000-000000000202",
    is_anomaly: false,
    occurred_at: "2026-10-12T08:10:45Z",
    anomaly_id: null,
    anomaly_type: null,
    camera_id: "00000000-0000-0000-0000-000000000001",
    camera_name: "Entrance camera",
    location: "Main entrance",
    channel_id: "1",
    event_type: "Stationary object",
    object_type: "human",
    track_id: "axis-1002",
    saved: false,
  };

  const requests = [];
  globalThis.fetch = async (url) => {
    if (isCount(url)) return new Response("{}");
    requests.push(url);
    if (url.includes("filter-options")) {
      return new Response(JSON.stringify(filterOptions));
    }
    return new Response(
      JSON.stringify(
        url.startsWith("/api/events?") ? [normalEvent] : [anomaly],
      ),
    );
  };

  const openedEvents = [];
  await initEventLog(
    () => {},
    (id) => openedEvents.push(id),
  );

  await page.eventLogAllEvents.click();

  assert.equal(page.eventLogAllEvents.getAttribute("aria-pressed"), "true");
  assert.equal(page.eventLogListTitle.textContent, "All events");
  assert.equal(page.eventLogEmptyHint.hidden, true);
  assert.ok(requests.some((u) => u.startsWith("/api/events/filter-options")));
  assert.ok(requests.some((u) => u.startsWith("/api/events?")));
  assert.match(
    page.eventLogRows.innerHTML,
    /data-event-id="00000000-0000-0000-0000-000000000202"/,
  );
  assert.match(page.eventLogRows.innerHTML, /Human — Stationary object/);
  assert.match(
    page.eventLogRows.innerHTML,
    /<span class="pill normal">Normal<\/span>/,
  );
  assert.match(
    page.eventLogRows.innerHTML,
    /class="star" data-event-id="00000000-0000-0000-0000-000000000202"/,
  );

  const normalRowEvent = {
    type: "click",
    target: {
      closest(selector) {
        if (selector === "button") return null;
        if (selector === "[data-event-id]") {
          return { dataset: { eventId: normalEvent.event_id } };
        }
        return null;
      },
    },
    preventDefault() {},
  };
  page.eventLogRows.click(normalRowEvent);
  assert.deepEqual(openedEvents, [normalEvent.event_id]);
});

test("TestU3_26_02_ToggleBackRestoresAnomaliesOnly", async () => {
  fakeFilterPage();
  const attributes = { "aria-pressed": "false" };
  page.eventLogAllEvents = {
    addEventListener(type, listener) {
      this[type] = listener;
    },
    setAttribute(name, value) {
      attributes[name] = value;
    },
    getAttribute(name) {
      return attributes[name];
    },
  };
  page.eventLogListTitle = { textContent: "Anomalies" };

  const requests = respondWithFilters();
  await initEventLog();

  await page.eventLogAllEvents.click();
  assert.equal(page.eventLogAllEvents.getAttribute("aria-pressed"), "true");

  await page.eventLogAllEvents.click();
  assert.equal(page.eventLogAllEvents.getAttribute("aria-pressed"), "false");
  assert.equal(page.eventLogListTitle.textContent, "Anomalies");
  assert.match(requests.at(-1), /^\/api\/anomalies\?/);
});

test("TestU3_26_04_OpeningEventLogDefaultsToAnomaliesOnly", async () => {
  fakeFilterPage();
  const attributes = { "aria-pressed": "false" };
  page.eventLogAllEvents = {
    addEventListener(type, listener) {
      this[type] = listener;
    },
    setAttribute(name, value) {
      attributes[name] = value;
    },
    getAttribute(name) {
      return attributes[name];
    },
  };
  const requests = respondWithFilters();
  await initEventLog();

  assert.match(requests.at(-1), /^\/api\/anomalies\?/);

  await page.eventLogAllEvents.click();
  assert.match(requests.at(-1), /^\/api\/events\?/);

  // Manual Refresh preserves All events mode.
  await page.eventLogRefresh.click();
  assert.match(requests.at(-1), /^\/api\/events\?/);
  assert.equal(page.eventLogAllEvents.getAttribute("aria-pressed"), "true");

  // Re-opening the Event log resets to Anomalies only by default.
  await page[EVENT_LOG_NAV].click();
  assert.equal(page.eventLogAllEvents.getAttribute("aria-pressed"), "false");
  assert.match(requests.at(-1), /^\/api\/anomalies\?/);
});

// The total for the filters and the number of pages.
test("The Event log shows the total found and the number of pages", async () => {
  fakeFilterPage();
  page.eventLogFound = { hidden: true, textContent: "" };
  const counted = [];
  globalThis.fetch = async (url) => {
    if (isCount(url)) {
      counted.push(url);
      return new Response(JSON.stringify({ total: 120 }));
    }
    if (url.startsWith("/api/anomalies/filter-options"))
      return new Response(JSON.stringify(filterOptions));
    return new Response(JSON.stringify([anomaly]));
  };
  await initEventLog();
  await new Promise((resolve) => setImmediate(resolve));

  assert.equal(page.eventLogPageLabel.textContent, "Page 1 of 3");
  assert.equal(page.eventLogFound.textContent, "120 anomalies");
  assert.equal(page.eventLogFound.hidden, false);

  // The count takes the same filters as the list.
  page.eventLogCamera.value = filterOptions.cameras[0].id;
  await page.eventLogCamera.change();
  await new Promise((resolve) => setImmediate(resolve));
  const url = new URL(counted.at(-1), "http://localhost");
  assert.equal(url.pathname, "/api/anomalies/count");
  assert.equal(url.searchParams.get("camera_id"), filterOptions.cameras[0].id);
  assert.equal(url.searchParams.get("limit"), null);
  assert.equal(
    page.eventLogFound.textContent,
    "120 anomalies match the filters",
  );
});

test("Without a total the Event log shows only the page number", async () => {
  fakeFilterPage();
  page.eventLogFound = { hidden: true, textContent: "" };
  respondWithFilters();
  await initEventLog();
  await new Promise((resolve) => setImmediate(resolve));

  assert.equal(page.eventLogPageLabel.textContent, "Page 1");
  assert.equal(page.eventLogFound.hidden, true);
});

// A failed list leaves no count next to "Could not load…".
// failList() says whether the list request fails; the count answers
// count(url), 120 by default.
function failingList(failList, count = async () => ({ total: 120 })) {
  globalThis.fetch = async (url) => {
    if (isCount(url)) return new Response(JSON.stringify(await count(url)));
    if (url.includes("/filter-options"))
      return new Response(JSON.stringify(filterOptions));
    if (failList()) return new Response("", { status: 500 });
    return new Response(JSON.stringify([anomaly]));
  };
}

test("A failed list hides the Event log's count until a load succeeds", async (t) => {
  // Arrange: a filtered load that shows "120 anomalies match the filters".
  fakeFilterPage();
  t.mock.method(console, "warn", () => {});
  page.eventLogFound = { hidden: true, textContent: "" };
  let fail = false;
  failingList(() => fail);
  await initEventLog();
  page.eventLogCamera.value = filterOptions.cameras[0].id;
  await page.eventLogCamera.change();
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(
    page.eventLogFound.textContent,
    "120 anomalies match the filters",
  );

  // Act: a reload of the list fails on the server.
  fail = true;
  await page.eventLogRefresh.click();
  await new Promise((resolve) => setImmediate(resolve));

  // Assert: the error, and no count next to it.
  assert.equal(page.eventLogError.hidden, false);
  assert.equal(page.eventLogPager.hidden, true);
  assert.equal(page.eventLogFound.hidden, true);
  assert.equal(page.eventLogFound.textContent, "");

  // Act: Retry succeeds.
  fail = false;
  await page.eventLogRetry.click();
  await new Promise((resolve) => setImmediate(resolve));

  // Assert: the count is back.
  assert.equal(page.eventLogError.hidden, true);
  assert.equal(page.eventLogFound.hidden, false);
  assert.equal(
    page.eventLogFound.textContent,
    "120 anomalies match the filters",
  );
});

test("A count answered after a failed list does not bring it back", async (t) => {
  // Arrange: the first load's count is held back.
  fakeFilterPage();
  t.mock.method(console, "warn", () => {});
  page.eventLogFound = { hidden: true, textContent: "" };
  let fail = false;
  let answerCount;
  const held = new Promise((resolve) => {
    answerCount = resolve;
  });
  failingList(
    () => fail,
    () => held,
  );
  await initEventLog();

  // Act: a later list fails, then the first load's count arrives.
  fail = true;
  await page.eventLogRefresh.click();
  answerCount({ total: 120 });
  await new Promise((resolve) => setImmediate(resolve));

  // Assert
  assert.equal(page.eventLogError.hidden, false);
  assert.equal(page.eventLogFound.hidden, true);
  assert.equal(page.eventLogFound.textContent, "");
});

test("A failed All events list hides the Event log's count", async (t) => {
  // Arrange: All events with its count shown.
  fakeFilterPage();
  t.mock.method(console, "warn", () => {});
  const attributes = { "aria-pressed": "false" };
  page.eventLogAllEvents = {
    addEventListener(type, listener) {
      this[type] = listener;
    },
    setAttribute(name, value) {
      attributes[name] = value;
    },
    getAttribute(name) {
      return attributes[name];
    },
  };
  page.eventLogListTitle = { textContent: "Anomalies" };
  page.eventLogFound = { hidden: true, textContent: "" };
  let fail = false;
  failingList(() => fail);
  await initEventLog();
  await page.eventLogAllEvents.click();
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(page.eventLogFound.hidden, false);

  try {
    // Act: the events list fails on Refresh.
    fail = true;
    await page.eventLogRefresh.click();
    await new Promise((resolve) => setImmediate(resolve));

    // Assert
    assert.equal(page.eventLogError.hidden, false);
    assert.equal(page.eventLogFound.hidden, true);
    assert.equal(page.eventLogFound.textContent, "");
  } finally {
    // Back to Anomalies only, for the tests after this one.
    fail = false;
    await page.eventLogAllEvents.click();
    await new Promise((resolve) => setImmediate(resolve));
  }
});

// An hour with 150 anomalies, more than one page holds. The
// anomaly is at 22:09 in Stockholm (UTC+2 in September). list(url) is
// what the other requests answer: by default 51 anomalies, a full page
// with a next one.
function fakeHourCount(hourlyCounts, list = () => Array(51).fill(anomaly)) {
  const hourCount = { textContent: "" };
  const selectors = [];
  page.eventLogRows.querySelectorAll = (selector) => {
    selectors.push(selector);
    return [hourCount];
  };
  const counted = [];
  globalThis.fetch = async (url) => {
    if (url.includes("/hourly-counts?")) {
      counted.push(new URL(url, "http://localhost"));
      return hourlyCounts();
    }
    if (isCount(url)) return new Response("{}");
    return new Response(JSON.stringify(list(url)));
  };
  return { hourCount, selectors, counted };
}

// A date's hourly counts as the API gives them: all 24 hours, with the
// hours not named here at 0.
const dayCounts = (counts) =>
  Array.from({ length: 24 }, (_, hour) => ({ hour, count: counts[hour] ?? 0 }));

test("A heading cut by the page shows its whole hour's count, with the filters", async () => {
  fakeFilterPage();
  page.eventLogCamera.value = filterOptions.cameras[0].id;
  const { hourCount, selectors, counted } = fakeHourCount(
    async () =>
      new Response(
        JSON.stringify([
          { hour: 21, count: 3 },
          { hour: 22, count: 150 },
        ]),
      ),
  );

  await loadEventLog(1);
  // Until the hour's total is loaded, the heading says it counts only
  // the page's rows.
  assert.match(
    page.eventLogRows.innerHTML,
    /<span class="hour-count">50 anomalies on this page<\/span>/,
  );
  await new Promise((resolve) => setImmediate(resolve));

  // The page is all 22:00, cut at both ends: one request for its date.
  assert.equal(counted.length, 1);
  assert.equal(counted[0].pathname, "/api/anomalies/hourly-counts");
  assert.equal(counted[0].searchParams.get("date"), "2026-09-20");
  assert.equal(
    counted[0].searchParams.get("camera_id"),
    filterOptions.cameras[0].id,
  );
  // Only the filters and the date: no paging.
  assert.deepEqual([...counted[0].searchParams.keys()].sort(), [
    "camera_id",
    "date",
  ]);
  assert.deepEqual(selectors, [
    '.hour-group[data-date="2026-09-20"][data-hour="22"] .hour-count',
  ]);
  assert.equal(hourCount.textContent, "50 of 150 anomalies");
});

test("A failed hour count leaves the page's count in the heading", async (t) => {
  fakeFilterPage();
  t.mock.method(console, "warn", () => {});
  const { hourCount } = fakeHourCount(
    async () => new Response("", { status: 503 }),
  );

  await loadEventLog(0);
  await new Promise((resolve) => setImmediate(resolve));

  // It must not read as the whole hour, which is the reported bug.
  assert.match(
    page.eventLogRows.innerHTML,
    /<span class="hour-count">50 anomalies on this page<\/span>/,
  );
  assert.equal(hourCount.textContent, "");
});

test("On a later page, the hour continued from the page before gets its total", async () => {
  fakeFilterPage();
  // The last page: 30 anomalies at 22:00, which began on the page before.
  const { hourCount, counted } = fakeHourCount(
    async () => new Response(JSON.stringify([{ hour: 22, count: 150 }])),
    () => Array(30).fill(anomaly),
  );

  await loadEventLog(2);
  await new Promise((resolve) => setImmediate(resolve));

  assert.equal(counted.length, 1);
  assert.equal(hourCount.textContent, "30 of 150 anomalies");
});

test("A page that ends the list asks for no hour totals", async () => {
  fakeFilterPage();
  // Exactly one full page and nothing after it: every hour is whole.
  const { counted } = fakeHourCount(
    async () => new Response("[]"),
    () => Array(50).fill(anomaly),
  );

  await loadEventLog(0);
  await new Promise((resolve) => setImmediate(resolve));

  assert.equal(counted.length, 0);
  assert.match(
    page.eventLogRows.innerHTML,
    /<span class="hour-count">50 anomalies<\/span>/,
  );
});

test("A page whose next row is in another hour asks for no hour totals", async () => {
  fakeFilterPage();
  // 50 anomalies at 22:09, then the next page starts at 21:30: the
  // page's last hour is whole, so it is neither counted nor "on this page".
  const { counted } = fakeHourCount(
    async () => new Response("[]"),
    () => [...Array(50).fill(anomaly), at("older", "2026-09-20T19:30:00Z")],
  );

  await loadEventLog(0);
  await new Promise((resolve) => setImmediate(resolve));

  assert.equal(counted.length, 0);
  assert.match(
    page.eventLogRows.innerHTML,
    /<span class="hour-count">50 anomalies<\/span>/,
  );
  assert.equal(page.eventLogNext.disabled, false);
});

test("Hours cut on two dates each get their own date's total", async () => {
  fakeFilterPage();
  // Page 2 runs from 22:00 on 20 Sep back to 23:00 on 19 Sep, and both
  // hours go on beyond it: the first to page 1, the last to page 3.
  const late = at("late", "2026-09-20T20:09:00Z");
  const early = at("early", "2026-09-19T21:40:00Z");
  // Each date's answer has every hour, so a date's counts given to the
  // other date's heading would show.
  const counts = {
    "2026-09-20": dayCounts({ 22: 150, 23: 7 }),
    "2026-09-19": dayCounts({ 22: 3, 23: 40 }),
  };
  const { counted } = fakeHourCount(
    async () =>
      new Response(
        JSON.stringify(counts[counted.at(-1).searchParams.get("date")]),
      ),
    () => [...Array(25).fill(late), ...Array(26).fill(early)],
  );
  const headings = {};
  page.eventLogRows.querySelectorAll = (selector) => [
    (headings[selector] ??= { textContent: "" }),
  ];

  await loadEventLog(1);
  await new Promise((resolve) => setImmediate(resolve));

  assert.deepEqual(counted.map((url) => url.searchParams.get("date")).sort(), [
    "2026-09-19",
    "2026-09-20",
  ]);
  const heading = (date, hour) =>
    headings[
      `.hour-group[data-date="${date}"][data-hour="${hour}"] .hour-count`
    ]?.textContent;
  assert.equal(heading("2026-09-20", 22), "25 of 150 anomalies");
  assert.equal(heading("2026-09-19", 23), "25 of 40 anomalies");
});

test("A failed count for one date leaves the other date's total", async (t) => {
  fakeFilterPage();
  t.mock.method(console, "warn", () => {});
  // As above, but 19 Sep's count fails.
  const late = at("late", "2026-09-20T20:09:00Z");
  const early = at("early", "2026-09-19T21:40:00Z");
  const { counted } = fakeHourCount(
    async () =>
      counted.at(-1).searchParams.get("date") === "2026-09-20"
        ? new Response(JSON.stringify(dayCounts({ 22: 150, 23: 7 })))
        : new Response("", { status: 503 }),
    () => [...Array(25).fill(late), ...Array(26).fill(early)],
  );
  const headings = {};
  page.eventLogRows.querySelectorAll = (selector) => [
    (headings[selector] ??= { textContent: "" }),
  ];

  await loadEventLog(1);
  await new Promise((resolve) => setImmediate(resolve));

  assert.equal(counted.length, 2);
  assert.deepEqual(headings, {
    '.hour-group[data-date="2026-09-20"][data-hour="22"] .hour-count': {
      textContent: "25 of 150 anomalies",
    },
  });
  // 19 Sep's heading keeps the page's count.
  assert.match(
    page.eventLogRows.innerHTML,
    /<b>23:00<\/b><span class="hour-date">[^<]*<\/span><span class="hour-count">25 anomalies on this page<\/span>/,
  );
  assert.equal(console.warn.mock.callCount(), 1);
});

test("A date whose count never answers does not hold back the other", async () => {
  fakeFilterPage();
  // As above, but 20 Sep's count never answers. It is the page's first
  // date, so 19 Sep is only counted if the dates are asked for together.
  const late = at("late", "2026-09-20T20:09:00Z");
  const early = at("early", "2026-09-19T21:40:00Z");
  const { counted } = fakeHourCount(
    () =>
      counted.at(-1).searchParams.get("date") === "2026-09-19"
        ? Promise.resolve(
            new Response(JSON.stringify(dayCounts({ 22: 3, 23: 40 }))),
          )
        : new Promise(() => {}),
    () => [...Array(25).fill(late), ...Array(26).fill(early)],
  );
  const headings = {};
  page.eventLogRows.querySelectorAll = (selector) => [
    (headings[selector] ??= { textContent: "" }),
  ];

  await loadEventLog(1);
  await new Promise((resolve) => setImmediate(resolve));

  assert.equal(counted.length, 2);
  assert.deepEqual(headings, {
    '.hour-group[data-date="2026-09-19"][data-hour="23"] .hour-count': {
      textContent: "25 of 40 anomalies",
    },
  });
});

test("Two cut hours on the same date share one request", async () => {
  fakeFilterPage();
  // Page 2 runs from 22:00 back to 21:00 on 20 Sep; both hours go on.
  const late = at("late", "2026-09-20T20:09:00Z");
  const early = at("early", "2026-09-20T19:40:00Z");
  const { counted } = fakeHourCount(
    async () =>
      new Response(
        JSON.stringify([
          { hour: 21, count: 60 },
          { hour: 22, count: 150 },
        ]),
      ),
    () => [...Array(25).fill(late), ...Array(26).fill(early)],
  );
  const headings = {};
  page.eventLogRows.querySelectorAll = (selector) => [
    (headings[selector] ??= { textContent: "" }),
  ];

  await loadEventLog(1);
  await new Promise((resolve) => setImmediate(resolve));

  assert.equal(counted.length, 1);
  const heading = (hour) =>
    headings[
      `.hour-group[data-date="2026-09-20"][data-hour="${hour}"] .hour-count`
    ]?.textContent;
  assert.equal(heading(22), "25 of 150 anomalies");
  assert.equal(heading(21), "25 of 60 anomalies");
});

test("In All events, a cut hour's total comes from the event hourly counts", async () => {
  fakeFilterPage();
  page.eventLogAllEvents = {
    addEventListener(type, listener) {
      this[type] = listener;
    },
    setAttribute() {},
  };
  // 51 normal events at 21:05 in Stockholm: a full page with a next one.
  const { hourCount, counted } = fakeHourCount(
    async () => new Response(JSON.stringify([{ hour: 21, count: 120 }])),
    (url) =>
      url.startsWith("/api/events?")
        ? Array(51).fill(normalEvent)
        : url.includes("filter-options")
          ? filterOptions
          : [],
  );
  await initEventLog();

  await page.eventLogAllEvents.click();
  try {
    assert.match(
      page.eventLogRows.innerHTML,
      /<span class="hour-count">50 events on this page<\/span>/,
    );
    await new Promise((resolve) => setImmediate(resolve));

    assert.deepEqual(
      counted.map((url) => url.pathname),
      ["/api/events/hourly-counts"],
    );
    assert.equal(counted[0].searchParams.get("date"), "2026-09-20");
    assert.equal(hourCount.textContent, "50 of 120 events");
  } finally {
    // Back to Anomalies only, so later tests start in that mode.
    await page.eventLogAllEvents.click();
  }
});

test("In All events, an anomaly at the page's edge is cut by when its event occurred", async () => {
  fakeFilterPage();
  page.eventLogAllEvents = {
    addEventListener(type, listener) {
      this[type] = listener;
    },
    setAttribute() {},
  };
  // The page's last row, and the next page's first, are anomalies whose
  // events occurred at 21:10 and 21:05 but were detected at 22:00
  // (Stockholm). The list and its 21:00 heading go by when events
  // occurred, and so must the cut hour and the row after the page.
  const lastRow = {
    ...anomaly,
    event_id: "edge",
    anomaly_id: "edge",
    occurred_at: "2026-09-20T19:10:00Z",
    detected_at: "2026-09-20T20:00:05Z",
  };
  const rows = [
    ...Array(49).fill({ ...normalEvent, occurred_at: "2026-09-20T19:30:00Z" }),
    lastRow,
    {
      ...lastRow,
      event_id: "next",
      anomaly_id: "next",
      occurred_at: "2026-09-20T19:05:00Z",
    },
  ];
  const { counted } = fakeHourCount(
    async () =>
      new Response(
        JSON.stringify([
          { hour: 21, count: 120 },
          { hour: 22, count: 9 },
        ]),
      ),
    (url) =>
      url.startsWith("/api/events?")
        ? rows
        : url.includes("filter-options")
          ? filterOptions
          : [],
  );
  const headings = {};
  page.eventLogRows.querySelectorAll = (selector) => [
    (headings[selector] ??= { textContent: "" }),
  ];
  await initEventLog();

  await page.eventLogAllEvents.click();
  try {
    await new Promise((resolve) => setImmediate(resolve));

    assert.equal(counted.at(-1).pathname, "/api/events/hourly-counts");
    assert.deepEqual(Object.keys(headings), [
      '.hour-group[data-date="2026-09-20"][data-hour="21"] .hour-count',
    ]);
    assert.equal(Object.values(headings)[0].textContent, "50 of 120 events");
  } finally {
    // Back to Anomalies only, so later tests start in that mode.
    await page.eventLogAllEvents.click();
  }
});

test("A total that arrives while switching to All events keeps the anomaly wording", async () => {
  fakeFilterPage();
  page.eventLogAllEvents = {
    addEventListener(type, listener) {
      this[type] = listener;
    },
    setAttribute() {},
  };
  const headings = {};
  page.eventLogRows.querySelectorAll = (selector) => [
    (headings[selector] ??= { textContent: "" }),
  ];
  let answerHours;
  let holdOptions = false;
  let releaseOptions = () => {};
  globalThis.fetch = async (url) => {
    if (url.includes("/hourly-counts?"))
      return new Promise((resolve) => {
        answerHours = resolve;
      });
    if (isCount(url)) return new Response("{}");
    if (url.includes("filter-options")) {
      if (holdOptions)
        await new Promise((resolve) => {
          releaseOptions = resolve;
        });
      return new Response(JSON.stringify(filterOptions));
    }
    const rows = url.startsWith("/api/anomalies?")
      ? Array(51).fill(anomaly)
      : [];
    return new Response(JSON.stringify(rows));
  };
  // Anomalies only: 22:00 is cut, and its total is still loading.
  await initEventLog();
  await new Promise((resolve) => setImmediate(resolve));

  // The switch changes the mode at once, but its own load waits for the
  // filter options, so the old load is still the latest when its total
  // arrives. The list still shows anomalies.
  holdOptions = true;
  const switching = page.eventLogAllEvents.click();
  try {
    answerHours(new Response(JSON.stringify([{ hour: 22, count: 150 }])));
    await new Promise((resolve) => setImmediate(resolve));

    assert.deepEqual(
      Object.values(headings).map((h) => h.textContent),
      ["50 of 150 anomalies"],
    );
  } finally {
    releaseOptions();
    await switching;
    holdOptions = false;
    // Back to Anomalies only, so later tests start in that mode.
    await page.eventLogAllEvents.click();
  }
});

test("A list that arrives while switching to All events keeps the anomaly mode", async () => {
  // Arrange: Anomalies only, with Next's list still loading.
  fakeFilterPage();
  page.eventLogFound = { hidden: true, textContent: "" };
  page.eventLogAllEvents = {
    addEventListener(type, listener) {
      this[type] = listener;
    },
    setAttribute() {},
  };
  const headings = {};
  page.eventLogRows.querySelectorAll = (selector) => [
    (headings[selector] ??= { textContent: "" }),
  ];
  const counted = [];
  let holdList = false;
  let answerList = () => {};
  let holdOptions = false;
  let releaseOptions = () => {};
  globalThis.fetch = async (url) => {
    if (isCount(url)) {
      counted.push(new URL(url, "http://localhost").pathname);
      return new Response(
        JSON.stringify(
          url.includes("/hourly-counts?")
            ? [{ hour: 22, count: 150 }]
            : { total: 147 },
        ),
      );
    }
    if (url.includes("filter-options")) {
      if (holdOptions)
        await new Promise((resolve) => {
          releaseOptions = resolve;
        });
      return new Response(JSON.stringify(filterOptions));
    }
    if (holdList)
      await new Promise((resolve) => {
        answerList = resolve;
      });
    const rows = url.startsWith("/api/anomalies?")
      ? Array(51).fill(anomaly)
      : [];
    return new Response(JSON.stringify(rows));
  };
  await initEventLog();
  await new Promise((resolve) => setImmediate(resolve));
  holdList = true;
  const next = page.eventLogNext.click();
  await new Promise((resolve) => setImmediate(resolve));
  counted.length = 0;
  for (const key of Object.keys(headings)) delete headings[key];

  // Act: switch to All events (its own load waits for the filter options),
  // then Next's anomalies arrive while that load is still the latest.
  holdOptions = true;
  const switching = page.eventLogAllEvents.click();
  try {
    holdList = false;
    answerList();
    await next;
    await new Promise((resolve) => setImmediate(resolve));

    // Assert: the anomalies are listed, counted and headed as anomalies.
    assert.match(
      page.eventLogRows.innerHTML,
      /<span class="hour-count">50 anomalies on this page<\/span>/,
    );
    assert.deepEqual(counted.sort(), [
      "/api/anomalies/count",
      "/api/anomalies/hourly-counts",
    ]);
    assert.deepEqual(
      Object.values(headings).map((h) => h.textContent),
      ["50 of 150 anomalies"],
    );
    assert.equal(page.eventLogFound.textContent, "147 anomalies");
  } finally {
    releaseOptions();
    await switching;
    holdOptions = false;
    // Back to Anomalies only, so later tests start in that mode.
    await page.eventLogAllEvents.click();
  }
});

test("An hour count that arrives after a newer load is ignored", async () => {
  fakeFilterPage();
  let answerOld;
  const pages = [
    Array(51).fill(anomaly), // page 2 of the old load: 22:00 is cut
    [anomaly], // the newer load: one hour, whole
  ];
  const { hourCount, selectors, counted } = fakeHourCount(
    () =>
      new Promise((resolve) => {
        answerOld = resolve;
      }),
    () => pages.shift() ?? [],
  );

  await loadEventLog(1);
  assert.equal(counted.length, 1);
  await loadEventLog(0);
  answerOld(new Response(JSON.stringify([{ hour: 22, count: 150 }])));
  await new Promise((resolve) => setImmediate(resolve));

  // The newer list stands as it was rendered; no heading was touched.
  assert.equal(counted.length, 1);
  assert.deepEqual(selectors, []);
  assert.equal(hourCount.textContent, "");
  assert.match(
    page.eventLogRows.innerHTML,
    /<span class="hour-count">1 anomaly<\/span>/,
  );
});

test("Leaving the event log clears filters without requests and reloads page one on return", async () => {
  fakeFilterPage();
  const requests = respondWithFilters();
  await initEventLog();
  await new Promise((resolve) => setImmediate(resolve));
  const win = {
    location: { pathname: "/event-log", search: "" },
    history: {
      pushState(_state, _title, path) {
        win.location.pathname = path;
      },
    },
    addEventListener(type, listener) {
      this[type] = listener;
    },
  };
  let canLeave = true;
  const navigate = initRouter(onEventLogViewChange, win, () => canLeave);
  for (const leave of [
    () => navigate("anomalies"),
    () => {
      win.location.pathname = "/startpage";
      win.popstate();
    },
  ]) {
    page.eventLogCamera.value = filterOptions.cameras[0].id;
    page.eventLogZone.value = GATE;
    page.eventLogEventType.value = "1";
    page.eventLogAnomalyType.value = "duration";
    page.eventLogStartDate.value = "2026-11-09";
    page.eventLogEndDate.value = "2026-11-09";
    page.eventLogStartTime.value = "09:00";
    page.eventLogEndTime.value = "09:59";
    await loadEventLog(2);
    navigate("eventLog");
    assert.equal(page.eventLogZone.value, GATE);
    canLeave = false;
    navigate("anomalies");
    assert.equal(page.eventLogZone.value, GATE);
    canLeave = true;
    const count = requests.length;
    leave();
    await new Promise((resolve) => setImmediate(resolve));
    assert.equal(requests.length, count);
    assert.deepEqual(
      FILTER_CONTROL_IDS.map((id) => page[id].value),
      Array(8).fill(""),
    );
    assert.equal(page.eventLogFilterValidation.hidden, true);
    navigate("eventLog");
    await openEventLog();
    assert.equal(page.eventLogPageLabel.textContent, "Page 1");
    assert.equal(
      new URL(requests.at(-1), "http://localhost").searchParams.toString(),
      "limit=51&offset=0",
    );
    assert.equal(
      requests.slice(count).filter((url) => url.includes("filter-options"))
        .length,
      1,
    );
  }
});

test("Zone requires a specific camera and clears immediately for All cameras or a location", async () => {
  fakeFilterPage();
  respondWithFilters();
  await initEventLog();
  assert.equal(page.eventLogZone.disabled, true);
  page.eventLogCamera.value = filterOptions.cameras[0].id;
  await page.eventLogCamera.change();
  assert.equal(page.eventLogZone.disabled, false);
  for (const camera of ["", "location:Main entrance"]) {
    page.eventLogCamera.value = camera;
    page.eventLogZone.value = GATE;
    const change = page.eventLogCamera.change();
    assert.equal(page.eventLogZone.disabled, true);
    assert.equal(page.eventLogZone.value, "");
    assert.equal(page.eventLogZone.options.length, 1);
    await change;
  }
});

test("TestU3_30_03_ZoneOnlySummaryLinksSelectTheOwningCamera", async () => {
  fakeFilterPage();
  const requests = respondWithFilters();
  await initEventLog();
  await openEventLogWith({ zone_id: GATE, date: "2026-11-21" });
  assert.equal(page.eventLogCamera.value, filterOptions.cameras[0].id);
  assert.equal(page.eventLogZone.disabled, false);
  assert.equal(page.eventLogZone.value, GATE);
  const params = new URL(requests.at(-1), "http://localhost").searchParams;
  assert.equal(params.get("camera_id"), filterOptions.cameras[0].id);
  assert.equal(params.get("zone_id"), GATE);
});

test("An unavailable summary zone is reported instead of showing unfiltered results", async () => {
  fakeFilterPage();
  const requests = respondWithFilters();
  await initEventLog();
  const count = requests.length;
  await openEventLogWith({ zone_id: "missing-zone" });
  assert.equal(page.eventLogFilterValidation.hidden, false);
  assert.match(page.eventLogFilterValidation.textContent, /zone's camera/);
  assert.equal(
    requests.slice(count).some((url) => url.startsWith("/api/anomalies?")),
    false,
  );
});

test("Failed option requests show a load error instead of blaming the summary zone", async () => {
  fakeFilterPage();
  respondWithFilters();
  await initEventLog();
  await new Promise((resolve) => setImmediate(resolve));
  globalThis.fetch = async () => new Response("Unavailable", { status: 503 });

  await openEventLogWith({ zone_id: GATE });

  assert.equal(page.eventLogFilterValidation.hidden, false);
  assert.match(
    page.eventLogFilterValidation.textContent,
    /Could not load filter options/,
  );
  assert.doesNotMatch(
    page.eventLogFilterValidation.textContent,
    /find the zone's camera/,
  );
});

test("TestU3_35_17_FailedOptionsAreNotReportedAsACameraWithoutAnomalies", async () => {
  // The options loaded with the page still offer the camera, but the
  // link's own options request fails.
  fakeFilterPage();
  respondWithFilters();
  await initEventLog();
  await new Promise((resolve) => setImmediate(resolve));
  const requests = [];
  globalThis.fetch = async (url) => {
    requests.push(url);
    return new Response("Unavailable", { status: 503 });
  };

  await openEventLogWith({ camera_id: filterOptions.cameras[0].id });

  assert.equal(page.eventLogFilterValidation.hidden, false);
  assert.equal(
    page.eventLogFilterValidation.textContent,
    "Could not load filter options. Please try again.",
  );
  assert.equal(
    requests.some((url) => url.startsWith("/api/anomalies?")),
    false,
  );
});

test("Superseded options are retried without dropping the current link", async () => {
  fakeFilterPage();
  respondWithFilters();
  await initEventLog();
  await new Promise(setImmediate);
  let release;
  let first = true;
  globalThis.fetch = async (url) => {
    if (url.includes("filter-options")) {
      if (first) {
        first = false;
        await new Promise((resolve) => {
          release = resolve;
        });
      }
      return new Response(JSON.stringify(filterOptions));
    }
    if (isCount(url)) return new Response("{}");
    return new Response("[]");
  };
  const opening = openEventLogWith({ zone_id: GATE });
  await loadEventLogFilterOptions();
  release();
  await opening;
  assert.equal(page.eventLogZone.value, GATE);
  assert.equal(page.eventLogFilterValidation.hidden, true);
});

for (const cameraSpecified of [false, true]) {
  test(`Zone link keeps a camera with no anomalies (${cameraSpecified ? "explicit camera" : "zone only"})`, async () => {
    fakeFilterPage();
    respondWithFilters();
    await initEventLog();
    await new Promise(setImmediate);
    const queries = [];
    let optionCalls = 0;
    globalThis.fetch = async (url) => {
      if (url.includes("filter-options")) {
        optionCalls += 1;
        return new Response(
          JSON.stringify({
            ...filterOptions,
            cameras: [filterOptions.cameras[0]],
          }),
        );
      }
      if (isCount(url)) return new Response('{"total":0}');
      queries.push(new URL(url, "http://localhost").searchParams);
      return new Response("[]");
    };

    await openEventLogWith({
      zone_id: GATE,
      ...(cameraSpecified ? { camera_id: filterOptions.cameras[0].id } : {}),
      start_date: "2026-11-01",
      end_date: "2026-11-02",
    });

    await new Promise(setImmediate);
    assert.equal(page.eventLogCamera.value, filterOptions.cameras[0].id);
    assert.equal(page.eventLogZone.value, GATE);
    assert.equal(queries.length, 1);
    assert.equal(queries[0].get("zone_id"), GATE);
    assert.equal(queries[0].get("camera_id"), filterOptions.cameras[0].id);
    assert.equal(page.eventLogNoMatches.hidden, false);
    assert.equal(optionCalls, 3);
  });
}

test("Failed camera-plus-zone options hide old results without a broader list request", async () => {
  fakeFilterPage();
  respondWithFilters();
  await initEventLog();
  await new Promise(setImmediate);
  assert.notEqual(page.eventLogRows.innerHTML, "");
  let lists = 0;
  globalThis.fetch = async (url) => {
    if (url.includes("filter-options"))
      return new Response("Unavailable", { status: 503 });
    lists += 1;
    return new Response(JSON.stringify([anomaly]));
  };

  await openEventLogWith({
    camera_id: filterOptions.cameras[0].id,
    zone_id: GATE,
  });

  assert.equal(lists, 0);
  assert.equal(page.eventLogRows.innerHTML, "");
  assert.equal(page.eventLogTable.hidden, true);
  assert.equal(page.eventLogPager.hidden, true);
  assert.equal(page.eventLogFilterValidation.hidden, false);
});

test("A superseded failing zone link cannot alter the newer link's results", async () => {
  fakeFilterPage();
  respondWithFilters();
  await initEventLog();
  await new Promise(setImmediate);
  let answerOld;
  let first = true;
  globalThis.fetch = async (url) => {
    if (url.includes("filter-options")) {
      if (first) {
        first = false;
        return new Promise((resolve) => {
          answerOld = resolve;
        });
      }
      return new Response(JSON.stringify(filterOptions));
    }
    if (isCount(url)) return new Response("{}");
    return new Response(JSON.stringify([anomaly]));
  };
  const old = openEventLogWith({ zone_id: "old-zone" });
  await openEventLogWith({
    camera_id: filterOptions.cameras[0].id,
    zone_id: GATE,
  });
  const shown = page.eventLogRows.innerHTML;
  answerOld(new Response("Unavailable", { status: 503 }));
  await old;
  assert.equal(page.eventLogFilterValidation.hidden, true);
  assert.equal(page.eventLogRows.innerHTML, shown);
  assert.equal(page.eventLogZone.value, GATE);
});

test("A failed camera options change shows a retry message while loading matching results", async () => {
  fakeFilterPage();
  respondWithFilters();
  await initEventLog();
  await new Promise(setImmediate);
  globalThis.fetch = async (url) =>
    url.includes("filter-options")
      ? new Response("Unavailable", { status: 503 })
      : new Response(JSON.stringify(isCount(url) ? {} : [anomaly]));
  page.eventLogCamera.value = filterOptions.cameras[0].id;
  await page.eventLogCamera.change();
  assert.equal(page.eventLogFilterValidation.hidden, false);
  assert.match(
    page.eventLogFilterValidation.textContent,
    /Could not load filter options/,
  );
  assert.notEqual(page.eventLogRows.innerHTML, "");
});

test("A camera-plus-zone link rejects a zone omitted from the final options", async () => {
  fakeFilterPage();
  respondWithFilters();
  await initEventLog();
  await new Promise(setImmediate);
  let listRequests = 0;
  globalThis.fetch = async (url) => {
    if (url.includes("filter-options"))
      return new Response(JSON.stringify({ ...filterOptions, zones: [] }));
    listRequests += 1;
    return new Response("[]");
  };
  await openEventLogWith({
    camera_id: filterOptions.cameras[0].id,
    zone_id: GATE,
  });
  assert.equal(listRequests, 0);
  assert.equal(page.eventLogRows.innerHTML, "");
  assert.match(
    page.eventLogFilterValidation.textContent,
    /Could not apply the selected zone/,
  );
});

for (const [action, zone] of [
  ["refresh", GATE],
  ["refresh", "missing-zone"],
  ["nav", GATE],
]) {
  test(`A ${action} during a delayed zone link still applies ${zone === GATE ? "the zone" : "its error"}`, async () => {
    fakeFilterPage();
    respondWithFilters();
    await initEventLog();
    await new Promise(setImmediate);
    let release;
    let first = true;
    const queries = [];
    globalThis.fetch = async (url) => {
      if (url.includes("filter-options")) {
        if (first) {
          first = false;
          await new Promise((resolve) => {
            release = resolve;
          });
        }
        return new Response(JSON.stringify(filterOptions));
      }
      if (isCount(url)) return new Response("{}");
      queries.push(new URL(url, "http://localhost").searchParams);
      return new Response(JSON.stringify([anomaly]));
    };
    const link = openEventLogWith({ zone_id: zone, date: "2026-11-21" });
    if (action === "refresh") await page.eventLogRefresh.click();
    else await page[EVENT_LOG_NAV].click();
    release();
    await link;
    if (zone === GATE) {
      assert.equal(queries.at(-1).get("zone_id"), GATE);
      assert.equal(page.eventLogFilterValidation.hidden, true);
    } else {
      assert.equal(page.eventLogRows.innerHTML, "");
      assert.equal(page.eventLogFilterValidation.hidden, false);
    }
  });
}

test("Failed options still load the selected camera's results and show a warning", async () => {
  fakeFilterPage();
  respondWithFilters();
  await initEventLog();
  await new Promise(setImmediate);
  const queries = [];
  globalThis.fetch = async (url) => {
    if (url.includes("filter-options"))
      return new Response("Unavailable", { status: 503 });
    if (isCount(url)) return new Response("{}");
    queries.push(new URL(url, "http://localhost").searchParams);
    return new Response(JSON.stringify([anomaly]));
  };
  page.eventLogCamera.value = filterOptions.cameras[0].id;
  await page.eventLogCamera.change();
  assert.equal(queries.at(-1)?.get("camera_id"), filterOptions.cameras[0].id);
  assert.notEqual(page.eventLogRows.innerHTML, "");
  assert.match(
    page.eventLogFilterValidation.textContent,
    /Could not load filter options/,
  );
});

test("A narrowing API keeps every offered zone camera and its location selectable", async () => {
  fakeFilterPage();
  const cameras = [
    filterOptions.cameras[0],
    { id: "empty-a", name: "Dock cam", location: "Storage" },
    { id: "empty-b", name: "Store cam", location: "Storage" },
  ];
  const zones = [
    { id: "dock", camera_id: "empty-a", name: "Dock" },
    { id: "store", camera_id: "empty-b", name: "Store" },
  ];
  globalThis.fetch = async (url) => {
    if (url.includes("filter-options")) {
      const camera = new URL(url, "http://localhost").searchParams.get(
        "camera_id",
      );
      return new Response(
        JSON.stringify({
          ...filterOptions,
          cameras,
          zones: zones.filter((zone) => !camera || zone.camera_id === camera),
        }),
      );
    }
    return new Response(JSON.stringify(isCount(url) ? {} : []));
  };
  await initEventLog();
  await new Promise(setImmediate);
  const offered = page.eventLogCamera.options.map((option) => option.value);
  for (const camera of ["empty-a", cameras[0].id, "empty-b"]) {
    page.eventLogCamera.value = camera;
    await page.eventLogCamera.change();
    assert.deepEqual(
      page.eventLogCamera.options.map((option) => option.value),
      offered,
    );
    assert.ok(
      page.eventLogCamera.options.some(
        (option) => option.textContent === "All cameras in Storage",
      ),
    );
    assert.ok(
      page.eventLogCamera.options.some(
        (option) => option.textContent === "Dock cam (Storage)",
      ),
    );
    assert.deepEqual(
      page.eventLogZone.options.slice(1).map((option) => option.value),
      zones.filter((zone) => zone.camera_id === camera).map((zone) => zone.id),
    );
  }
});

// The unified Type filter must preserve the precision of
// existing AI summary links without exposing a second dropdown.
test("A summary link preserves its anomaly restriction and shows it", async () => {
  fakeFilterPage();
  const requests = respondWithFilters();
  await initEventLog();

  await openEventLogWith({
    date: "2026-11-21",
    event_type_id: "1",
    anomaly_type: "unusually_long_duration",
  });

  const url = new URL(requests.at(-1), "http://localhost");

  assert.equal(url.searchParams.get("event_type_id"), "1");
  assert.equal(url.searchParams.get("anomaly_type"), "unusually_long_duration");
  assert.equal(page.eventLogEventType.value, "1");
  assert.equal(page.eventLogAnomalyContext.hidden, false);
  assert.equal(
    page.eventLogAnomalyContext.textContent,
    "Summary filter: Unusually long duration. Clear all to remove.",
  );
});

test("TestU3_04_01_ALinkHasItsFirstOptionsReadAgain", async () => {
  // The backend reuses the options for up to a minute, but the
  // link may come from a list that already shows a newer camera or type.
  fakeFilterPage();
  const requests = respondWithFilters();
  await initEventLog();
  await new Promise((resolve) => setImmediate(resolve));
  const refreshes = (count) =>
    optionsAndListAfter(requests, count)
      .filter((url) => url.pathname.endsWith("/filter-options"))
      .map((url) => url.searchParams.get("refresh"));

  let count = requests.length;
  await openEventLogWith({
    camera_id: filterOptions.cameras[0].id,
    event_type_id: "1",
    anomaly_type: "unusually_long_duration",
  });
  assert.equal(page.eventLogFilterValidation.hidden, true);
  assert.equal(page.eventLogAnomalyType.value, "unusually_long_duration");
  // Only the first load reads them again; the others reuse those rows.
  assert.deepEqual(refreshes(count), ["true", null, null]);

  // A filter change, and a link with only a date, reuse them.
  page.eventLogEventType.value = "2";
  count = requests.length;
  await page.eventLogEventType.change();
  await openEventLogWith({ date: "2026-11-21" });
  assert.deepEqual(refreshes(count), [null, null]);
});

test("A summary link names its anomaly type by the title", async () => {
  fakeFilterPage();
  globalThis.fetch = async (url) => {
    if (isCount(url)) return new Response("{}");
    return new Response(
      JSON.stringify(
        url.startsWith("/api/anomalies/filter-options")
          ? {
              ...filterOptions,
              anomaly_types: ["tailgating"],
              anomaly_type_names: { tailgating: "Possible tailgating" },
            }
          : [anomaly],
      ),
    );
  };
  await initEventLog();

  await openEventLogWith({ date: "2026-11-21", anomaly_type: "tailgating" });

  assert.equal(
    page.eventLogAnomalyContext.textContent,
    "Summary filter: Possible tailgating. Clear all to remove.",
  );
});

test("Manually changing Type removes the summary restriction", async () => {
  fakeFilterPage();
  const requests = respondWithFilters();
  await initEventLog();

  await openEventLogWith({
    date: "2026-11-21",
    event_type_id: "1",
    anomaly_type: "unusually_long_duration",
  });

  page.eventLogEventType.value = "2";
  await page.eventLogEventType.change();

  const url = new URL(requests.at(-1), "http://localhost");

  assert.equal(url.searchParams.get("event_type_id"), "2");
  assert.equal(url.searchParams.has("anomaly_type"), false);
  assert.equal(page.eventLogAnomalyType.value, "");
  assert.equal(page.eventLogAnomalyContext.hidden, true);
  assert.equal(page.eventLogStartDate.value, "2026-11-21");
});

test("Clear all removes the summary restriction and its context", async () => {
  fakeFilterPage();
  const requests = respondWithFilters();
  await initEventLog();

  await openEventLogWith({
    date: "2026-11-21",
    event_type_id: "1",
    anomaly_type: "unusually_long_duration",
  });

  assert.equal(page.eventLogAnomalyContext.hidden, false);

  await page.eventLogClearFilters.click();

  const url = new URL(requests.at(-1), "http://localhost");

  assert.equal(url.searchParams.has("event_type_id"), false);
  assert.equal(url.searchParams.has("anomaly_type"), false);
  assert.equal(page.eventLogAnomalyContext.hidden, true);
  assert.equal(page.eventLogAnomalyContext.textContent, "");
});

test("Switching to All events removes only the summary anomaly restriction", async () => {
  fakeFilterPage();

  page.eventLogAllEvents = {
    ...fakeButton(),
    setAttribute() {},
  };

  const requests = [];
  globalThis.fetch = async (url) => {
    if (isCount(url)) return new Response("{}");
    requests.push(url);

    return new Response(
      JSON.stringify(
        url.includes("filter-options") ? filterOptions : [anomaly],
      ),
    );
  };

  await initEventLog();

  await openEventLogWith({
    date: "2026-11-21",
    event_type_id: "1",
    anomaly_type: "unusually_long_duration",
  });

  await page.eventLogAllEvents.click();

  const url = new URL(requests.at(-1), "http://localhost");

  assert.equal(url.pathname, "/api/events");
  assert.equal(url.searchParams.get("event_type_id"), "1");
  assert.equal(url.searchParams.has("anomaly_type"), false);
  assert.equal(page.eventLogAnomalyContext.hidden, true);
  assert.equal(page.eventLogStartDate.value, "2026-11-21");
});

test("TestU3_35_17_AnEventTypeWithoutAnomaliesDoesNotShowBroaderResults", async () => {
  // Statistics links an event type that has no anomaly rows.
  fakeFilterPage();
  const requests = respondWithFilters();
  await initEventLog();
  const lists = () =>
    requests.filter(
      (url) => new URL(url, "http://localhost").pathname === "/api/anomalies",
    ).length;
  const before = lists();

  await openEventLogWith({
    start_date: "2026-11-01",
    end_date: "2026-11-30",
    event_type_id: 99,
  });

  assert.equal(lists(), before);
  assert.equal(page.eventLogRows.innerHTML, "");
  assert.equal(page.eventLogFilterValidation.hidden, false);
  assert.equal(
    page.eventLogFilterValidation.textContent,
    "There are no anomalies for the chosen event type.",
  );
});

test("An unavailable summary anomaly type does not show broader results", async () => {
  fakeFilterPage();
  const requests = respondWithFilters();
  await initEventLog();

  await openEventLogWith({
    anomaly_type: "unusually_long_duration",
  });

  assert.notEqual(page.eventLogRows.innerHTML, "");

  const before = requests.filter(
    (url) => new URL(url, "http://localhost").pathname === "/api/anomalies",
  ).length;

  await openEventLogWith({
    anomaly_type: "missing-anomaly-type",
  });

  const after = requests.filter(
    (url) => new URL(url, "http://localhost").pathname === "/api/anomalies",
  ).length;

  assert.equal(after, before);
  assert.equal(page.eventLogRows.innerHTML, "");
  assert.equal(page.eventLogFilterValidation.hidden, false);
  assert.equal(
    page.eventLogFilterValidation.textContent,
    "Could not apply the summary's anomaly filter. Please try again.",
  );
  assert.equal(page.eventLogAnomalyContext.hidden, true);
});
