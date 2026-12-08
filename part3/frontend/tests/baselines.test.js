import { afterEach, test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  applyBaselineFilters,
  BASELINE_PAGE_SIZE,
  changeAllContext,
  baselineFilterParams,
  baselineFoundText,
  baselineRow,
  clearBaselineFilters,
  formatMeasure,
  initBaselines,
  loadBaselineFilterOptions,
  loadBaselines,
  onBaselinesViewChange,
  openBaselines,
  slotOf,
  slotTime,
  usualValues,
  weekdayName,
} from "../js/baselines.js";
import { initRouter, ROUTES } from "../js/router.js";

const baseline = {
  baseline_id: "00000000-0000-0000-0000-000000000301",
  camera_id: "00000000-0000-0000-0000-0000000000c1",
  camera_name: "Entrance camera",
  location: "Main entrance",
  zone_id: null,
  zone_name: null,
  event_type_id: 1,
  event_type: "Loitering",
  metric_name: "stationary_duration",
  unit: "seconds",
  object_type: "human",
  weekday: 2,
  time_slot: 20,
  statistics: { p95: 45, p99: 70.4 },
};

const bagRate = {
  ...baseline,
  baseline_id: "00000000-0000-0000-0000-000000000302",
  zone_id: "00000000-0000-0000-0000-0000000000a1",
  zone_name: "Checkout",
  event_type_id: 2,
  event_type: "Object left behind",
  metric_name: "occurrence_rate",
  unit: "events_per_30min",
  object_type: "bag",
  statistics: { avg: 1.4 },
};

const ALL = {
  camera: "",
  zone: "",
  eventType: "",
  object: "",
  days: "",
  from: "",
  to: "",
};

const params = (values) =>
  Object.fromEntries(baselineFilterParams({ ...ALL, ...values }));

// ------------------------------------------------------------------
// Filters as API parameters
// ------------------------------------------------------------------

test("TestU3_25_05_NoFiltersAsksForEveryActiveBaseline", () => {
  assert.deepEqual(params({}), {});
});

test("TestU3_25_02_EveryFilterBecomesAParameter", () => {
  assert.deepEqual(
    params({
      camera: "cam-1",
      zone: "zone-1",
      eventType: "7",
      object: "human",
      days: "3",
      from: "10:00",
      to: "13:00",
    }),
    {
      camera_id: "cam-1",
      zone_id: "zone-1",
      event_type_id: "7",
      object_type: "human",
      weekdays: "3",
      slot_from: "20",
      slot_to: "25",
    },
  );
});

test("TestU3_25_02_OutsideZonesIsItsOwnChoice", () => {
  assert.deepEqual(params({ zone: "outside" }), { outside_zones: "true" });
});

test("TestU3_25_02_WeekdaysAndWeekendCoverSeveralDays", () => {
  assert.equal(params({ days: "weekdays" }).weekdays, "1,2,3,4,5");
  assert.equal(params({ days: "weekend" }).weekdays, "6,7");
});

test("TestU3_25_02_OneTimeOnlyRunsToTheStartOrEndOfTheDay", () => {
  assert.deepEqual(params({ from: "15:00" }), {
    slot_from: "30",
    slot_to: "47",
  });
  assert.deepEqual(params({ to: "06:30" }), { slot_from: "0", slot_to: "12" });
});

test("TestU3_25_02_AnEmptyTimeRangeIsRefused", () => {
  assert.throws(
    () => params({ from: "13:00", to: "13:00" }),
    /end time must be after the start time/,
  );
  assert.throws(() => params({ from: "14:00", to: "13:00" }));
});

test("Slots and times convert both ways", () => {
  assert.equal(slotOf("00:00"), 0);
  assert.equal(slotOf("10:30"), 21);
  assert.equal(slotTime(21), "10:30");
  assert.equal(slotTime(48), "24:00");
  assert.equal(weekdayName(7), "Sunday");
});

// ------------------------------------------------------------------
// Rows
// ------------------------------------------------------------------

// T2-22 reads the zone occupancy baseline, so its rows say so, and the
// page explains it when Unexpected object class in zone is chosen.
test("zone occupancy rows say unexpected object class uses them too", () => {
  const html = baselineRow({
    ...baseline,
    event_type_id: 13,
    event_type: "Zone occupancy",
    metric_name: "max_zone_occupancy",
    unit: "objects",
  });
  assert.match(
    html,
    /Zone occupancy<small>.*<\/small><small class="shared">Also used by Unexpected object class in zone<\/small><\/td>/,
  );
  assert.doesNotMatch(baselineRow(baseline), /Also used by/);
  const page = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  assert.match(
    page,
    /id="baselineSharedNote" hidden>[\s\S]*uses the Zone occupancy baseline[\s\S]*below a P99\s+of\s+1[\s\S]*id="baselineShowShared"/,
  );
});

test("TestU3_25_01_RowShowsWhereWhenWhatAndTheUsualValues", () => {
  const html = baselineRow(baseline);
  assert.match(
    html,
    /<td class="camera" data-label="Camera"><span class="clip" title="Entrance camera \(Main entrance\)">Entrance camera \(Main entrance\)<\/span><\/td>/,
  );
  assert.match(
    html,
    /<td class="zone" data-label="Zone"><span class="clip" title="Outside zones">Outside zones<\/span><\/td>/,
  );
  assert.match(
    html,
    /<td data-label="When">Tuesday<small class="slot">10:00–10:30<\/small><\/td>/,
  );
  assert.match(
    html,
    /<td data-label="Event type">Loitering<small>Stationary duration<\/small><\/td>/,
  );
  assert.match(html, /<td data-label="Object">Human<\/td>/);
  assert.match(
    html,
    /<td class="usual" data-label="Usual values">P95 45 s · P99 1 min 10 s<\/td>/,
  );
});

test("TestU3_25_01_ABooleanEventShowsHowOftenItUsuallyHappens", () => {
  const html = baselineRow(bagRate);
  assert.match(html, /<span class="clip" title="Checkout">Checkout<\/span>/);
  assert.match(
    html,
    /<td class="usual" data-label="Usual values">About 1\.4 per half hour<\/td>/,
  );
});

test("Row escapes names", () => {
  const html = baselineRow({ ...baseline, zone_name: "<b>Lane</b>" });
  assert.match(
    html,
    /title="&lt;b&gt;Lane&lt;\/b&gt;">&lt;b&gt;Lane&lt;\/b&gt;<\/span>/,
  );
});

// A long camera name must not push Threshold now and Status out of
// the box. It is cut with "…" in CSS and shown in full on hover.
test("A long camera name is clipped with its full name on hover", () => {
  const long = "North loading dock overview camera";
  const html = baselineRow({
    ...baseline,
    camera_name: long,
    location: "Staging",
  });
  assert.match(
    html,
    /<td class="camera" data-label="Camera"><span class="clip" title="North loading dock overview camera \(Staging\)">/,
  );
  const css = readFileSync(
    new URL("../css/baselines.css", import.meta.url),
    "utf8",
  );
  assert.match(css, /#baselineRows \.clip \{[^}]*line-clamp: 2/);
  assert.match(
    css,
    /#baselineRows td\.camera \{\s*min-width: \d+px;\s*max-width: \d+px/,
  );
  assert.doesNotMatch(css, /#baselineRows td \{[^}]*white-space: nowrap/);
  // Words in the other cells break only when they must, not mid-word, and
  // the time slot stays on one line. The rows stay vertically centred.
  assert.doesNotMatch(css, /#baselineRows td \{[^}]*overflow-wrap: anywhere/);
  assert.match(css, /#baselineRows td \{[^}]*vertical-align: middle/);
  assert.match(css, /#baselineRows td small\.slot \{[^}]*white-space: nowrap/);
});

test("Each cell names its column for the narrow-screen cards", () => {
  const html = baselineRow(baseline);
  for (const label of [
    "Camera",
    "Zone",
    "When",
    "Event type",
    "Object",
    "Usual values",
    "Threshold now",
    "Status",
  ]) {
    assert.match(html, new RegExp(`data-label="${label}"`));
  }
});

test("Usual values use the baseline's unit", () => {
  assert.equal(formatMeasure(0.4, "seconds"), "0.4 s");
  assert.equal(formatMeasure(125, "seconds"), "2 min 5 s");
  assert.equal(formatMeasure(12.345, "degrees"), "12.3°");
  assert.equal(
    formatMeasure(0.01234, "normalised_image_units_per_s"),
    "0.0123 image units/s",
  );
  assert.equal(
    formatMeasure(3, "normalised_image_units_per_s2"),
    "3 image units/s²",
  );
  assert.equal(formatMeasure(2, "objects"), "2 objects");
  assert.equal(
    formatMeasure(4, "objects_per_20s_window"),
    "4 objects within 20 s",
  );
  assert.equal(formatMeasure(null, "seconds"), "–");
  assert.equal(
    usualValues({ unit: "degrees", statistics: { p95: 20 } }),
    "P95 20° · P99 –",
  );
});

test("TestU3_25_03_FoundTextSaysWhetherFiltersAreOn", () => {
  assert.equal(baselineFoundText(361, false), "361 baselines");
  assert.equal(baselineFoundText(48, true), "48 baselines match the filters");
  assert.equal(baselineFoundText(1, true), "1 baseline matches the filters");
});

// ------------------------------------------------------------------
// The page
// ------------------------------------------------------------------

const realFetch = globalThis.fetch;
let page;
let requests;

// The list loads its total after it is shown, so a test waits for that
// request before the fake page goes away.
afterEach(async () => {
  await new Promise((resolve) => setTimeout(resolve, 20));
  globalThis.fetch = realFetch;
  delete globalThis.document;
});

function fakeControl() {
  return {
    value: "",
    options: [{ value: "", textContent: "All" }],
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

function fakeButton() {
  return {
    disabled: false,
    addEventListener(type, listener) {
      this[type] = listener;
    },
  };
}

function fakePage() {
  page = {
    baselineCamera: fakeControl(),
    baselineZone: fakeControl(),
    baselineEventType: fakeControl(),
    baselineObject: fakeControl(),
    baselineDays: fakeControl(),
    baselineFrom: fakeControl(),
    baselineTo: fakeControl(),
    baselineFilterValidation: { hidden: true, textContent: "" },
    baselineFound: { hidden: true, textContent: "" },
    baselineTable: { hidden: true },
    baselineRows: { innerHTML: "" },
    baselineEmpty: { hidden: true },
    baselineNoMatches: { hidden: true },
    baselineError: { hidden: true },
    baselinePager: { hidden: true },
    baselinePageLabel: { textContent: "" },
    baselinePrev: fakeButton(),
    baselineNext: fakeButton(),
    baselineClearFilters: fakeButton(),
    baselineRefresh: fakeButton(),
    baselineRetry: fakeButton(),
  };
  globalThis.document = {
    getElementById: (id) => page[id],
    createElement: () => ({}),
  };
}

const filterOptions = {
  cameras: [{ id: "cam-1", name: "Entrance camera", location: null }],
  zones: [{ id: "zone-1", name: "Checkout", camera_name: "Entrance camera" }],
  outside_zones: true,
  event_types: [{ id: 1, name: "Loitering" }],
  object_types: ["car", "human"],
};

// Answers the list with rows, the count with total and the options
// with options; the list and option URLs are kept.
function respond({
  rows = [baseline],
  total = rows.length,
  fail,
  options = filterOptions,
} = {}) {
  requests = [];
  globalThis.fetch = async (url) => {
    const parsed = new URL(url, "http://localhost");
    if (parsed.pathname === "/api/baselines/count") {
      return new Response(JSON.stringify({ total }));
    }
    requests.push(parsed);
    if (fail) return new Response("", { status: 503 });
    if (parsed.pathname === "/api/baselines/filter-options") {
      return new Response(JSON.stringify(options));
    }
    return new Response(JSON.stringify(rows));
  };
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

test("TestU3_25_01_TheListAsksForOnePageOfActiveBaselines", async () => {
  fakePage();
  respond({ total: 361 });

  await loadBaselines(0);
  await settle();

  const list = requests.find((url) => url.pathname === "/api/baselines");
  assert.equal(list.searchParams.get("limit"), String(BASELINE_PAGE_SIZE + 1));
  assert.equal(list.searchParams.get("offset"), "0");
  assert.equal(page.baselineTable.hidden, false);
  assert.match(page.baselineRows.innerHTML, /Entrance camera/);
  assert.equal(page.baselineFound.textContent, "361 baselines");
  assert.equal(page.baselinePageLabel.textContent, "Page 1 of 8");
});

test("TestU3_25_03_SelectedFiltersAreSentWithTheList", async () => {
  fakePage();
  respond({ total: 2 });
  page.baselineEventType.value = "1";
  page.baselineDays.value = "weekend";

  await loadBaselines(0);
  await settle();

  const list = requests.find((url) => url.pathname === "/api/baselines");
  assert.equal(list.searchParams.get("event_type_id"), "1");
  assert.equal(list.searchParams.get("weekdays"), "6,7");
  assert.equal(page.baselineFound.textContent, "2 baselines match the filters");
});

test("TestU3_25_04_NoMatchSaysNoBaselinesWereFound", async () => {
  fakePage();
  respond({ rows: [] });
  page.baselineObject.value = "bike";

  await loadBaselines(0);

  assert.equal(page.baselineNoMatches.hidden, false);
  assert.equal(page.baselineEmpty.hidden, true);
  assert.equal(page.baselineTable.hidden, true);
  assert.equal(page.baselinePager.hidden, true);
});

test("TestU3_25_01_NoBaselinesAtAllHasItsOwnMessage", async () => {
  fakePage();
  respond({ rows: [] });

  await loadBaselines(0);

  assert.equal(page.baselineEmpty.hidden, false);
  assert.equal(page.baselineNoMatches.hidden, true);
});

test("An invalid time range explains itself and loads nothing", async () => {
  fakePage();
  respond();
  page.baselineFrom.value = "14:00";
  page.baselineTo.value = "13:00";

  await loadBaselines(0);

  assert.equal(requests.length, 0);
  assert.equal(page.baselineFilterValidation.hidden, false);
  assert.match(page.baselineFilterValidation.textContent, /end time/);
});

test("A failed load shows the error with Retry", async () => {
  fakePage();
  respond({ fail: true });

  await loadBaselines(0);

  assert.equal(page.baselineError.hidden, false);
  assert.equal(page.baselineTable.hidden, true);
});

test("Next is enabled only when there is another page", async () => {
  fakePage();
  respond({ rows: Array(BASELINE_PAGE_SIZE + 1).fill(baseline) });

  await loadBaselines(0);

  assert.equal(page.baselineRows.innerHTML.match(/<tr /g).length, 50);
  assert.equal(page.baselineNext.disabled, false);
  assert.equal(page.baselinePrev.disabled, true);
});

test("TestU3_25_05_ClearingTheFiltersListsEverythingAgain", async () => {
  fakePage();
  respond();
  page.baselineCamera.value = "cam-1";
  page.baselineDays.value = "3";

  await clearBaselineFilters();

  const list = requests.find((url) => url.pathname === "/api/baselines");
  assert.equal(page.baselineCamera.value, "");
  assert.equal(page.baselineDays.value, "");
  assert.deepEqual([...list.searchParams.keys()].sort(), ["limit", "offset"]);
});

test("TestU3_25_02_FilterOptionsComeFromTheApi", async () => {
  fakePage();
  respond();

  await loadBaselineFilterOptions();

  const labels = (control) =>
    control.options.slice(1).map((o) => o.textContent);
  assert.deepEqual(labels(page.baselineCamera), ["Entrance camera"]);
  assert.deepEqual(labels(page.baselineZone), [
    "Outside zones",
    "Checkout (Entrance camera)",
  ]);
  assert.deepEqual(labels(page.baselineEventType), ["Loitering"]);
  assert.deepEqual(labels(page.baselineObject), ["Car", "Human"]);
});

// A rule for the filters starts at the event type's default
// severity from the options, also before any baseline exists.
test("A rule for the filters gets the event type's default severity", async () => {
  fakePage();
  respond({
    options: {
      ...filterOptions,
      event_types: [
        { id: 1, name: "Loitering", is_boolean: false },
        {
          id: 22,
          name: "Possible fall",
          is_boolean: true,
          default_severity: "high",
        },
      ],
    },
  });

  await loadBaselineFilterOptions();
  page.baselineEventType.value = "22";
  assert.equal(changeAllContext().defaultSeverity, "high");
  page.baselineEventType.value = "1";
  assert.equal(changeAllContext().defaultSeverity, null);
});

test("TestU3_25_02_AZoneChoiceNamesAnUnnamedCameraByItsUuidEnd", async () => {
  const id = "00000000-0000-0000-0000-0000000000c1";
  fakePage();
  respond({
    options: {
      ...filterOptions,
      cameras: [{ id, name: `Camera ${id}`, location: "Staging" }],
      zones: [
        // Part 2's placeholder name, and no name.
        {
          id: "zone-1",
          name: "Checkout",
          camera_id: id,
          camera_name: `Camera ${id}`,
        },
        { id: "zone-2", name: "Dock", camera_id: id, camera_name: null },
      ],
    },
  });

  await loadBaselineFilterOptions();

  const labels = (control) =>
    control.options.slice(1).map((o) => o.textContent);
  assert.deepEqual(labels(page.baselineCamera), ["Camera …00c1 (Staging)"]);
  assert.deepEqual(labels(page.baselineZone), [
    "Outside zones",
    "Checkout (Camera …00c1)",
    "Dock (Camera …00c1)",
  ]);
});

test("TestU3_25_02_AChosenCameraNarrowsTheOptions", async () => {
  fakePage();
  respond();
  page.baselineCamera.value = "cam-1";
  page.baselineZone.value = "outside";

  await loadBaselineFilterOptions();

  const options = requests[0];
  assert.equal(options.searchParams.get("camera_id"), "cam-1");
  // Outside zones is not a zone id, but it narrows the event types:
  // a sound's rule is for the whole camera.
  assert.equal(options.searchParams.get("zone_id"), null);
  assert.equal(options.searchParams.get("outside_zones"), "true");
  assert.equal(page.baselineZone.value, "outside");
});

test("TestU3_25_02_ChangingAFilterReloadsFromTheFirstPage", async () => {
  fakePage();
  respond();
  initBaselines();

  page.baselineObject.value = "human";
  await page.baselineObject.change();

  const list = requests.find((url) => url.pathname === "/api/baselines");
  assert.equal(list.searchParams.get("object_type"), "human");
  assert.equal(list.searchParams.get("offset"), "0");
  // From and To offer every half hour of the day.
  assert.equal(page.baselineFrom.options.length, 48);
});

// A window for the router: its path, history and Back or Forward.
function fakeWindow(pathname) {
  const win = {
    location: { pathname, search: "" },
    history: {
      pushState(_state, _title, path) {
        win.location.pathname = path;
      },
    },
    addEventListener(type, listener) {
      this[type] = listener;
    },
  };
  return win;
}

test("Leaving Baselines clears its filters and page without requests and opens page one on return", async () => {
  fakePage();
  page.baselineChangedOnly = { checked: false };
  respond({ rows: Array(BASELINE_PAGE_SIZE + 1).fill(baseline) });
  const win = fakeWindow("/baselines");
  let canLeave = true;
  const navigate = initRouter(onBaselinesViewChange, win, () => canLeave);
  for (const leave of [
    () => navigate("anomalies"),
    () => {
      win.location.pathname = "/startpage";
      win.popstate();
    },
  ]) {
    navigate("baselines");
    page.baselineCamera.value = "cam-1";
    page.baselineDays.value = "weekend";
    page.baselineFrom.value = "10:00";
    page.baselineChangedOnly.checked = true;
    await loadBaselines(2);
    page.baselineFilterValidation.hidden = false;
    // A cancelled leave keeps them.
    canLeave = false;
    navigate("anomalies");
    assert.equal(page.baselineCamera.value, "cam-1");
    canLeave = true;
    await settle();
    const count = requests.length;
    leave();
    await settle();
    assert.equal(requests.length, count);
    for (const id of ["Camera", "Zone", "EventType", "Object", "Days"])
      assert.equal(page[`baseline${id}`].value, "", id);
    assert.equal(page.baselineFrom.value, "");
    assert.equal(page.baselineTo.value, "");
    assert.equal(page.baselineChangedOnly.checked, false);
    assert.equal(page.baselineFilterValidation.hidden, true);
    navigate("baselines");
    await openBaselines();
    const list = requests.filter((url) => url.pathname === "/api/baselines");
    assert.deepEqual([...list.at(-1).searchParams.keys()].sort(), [
      "limit",
      "offset",
    ]);
    assert.equal(list.at(-1).searchParams.get("offset"), "0");
    assert.equal(page.baselinePrev.disabled, true);
  }
});

test("A list that arrives after leaving Baselines is not shown", async () => {
  fakePage();
  respond();
  const win = fakeWindow("/baselines");
  const navigate = initRouter(onBaselinesViewChange, win);
  const loading = loadBaselines(0);
  navigate("anomalies");
  await loading;
  assert.equal(page.baselineRows.innerHTML, "");
});

test("Filters set after opening Baselines are kept", async () => {
  fakePage();
  respond();
  const win = fakeWindow("/startpage");
  const navigate = initRouter(onBaselinesViewChange, win);
  navigate("baselines");
  page.baselineCamera.value = "cam-1";
  navigate("anomalies");
  // A link that opens Baselines filtered switches first, then filters.
  navigate("baselines");
  await applyBaselineFilters({ eventType: "1" });
  assert.equal(page.baselineEventType.value, "1");
  assert.equal(page.baselineCamera.value, "");
  const list = requests.filter((url) => url.pathname === "/api/baselines");
  assert.equal(list.at(-1).searchParams.get("event_type_id"), "1");
});

test("Leaving while a rule's Show is applying keeps no filters", async () => {
  fakePage();
  page.baselineChangedOnly = { checked: false };
  respond();
  const applying = applyBaselineFilters({
    camera: "cam-1",
    days: "weekend",
    from: "10:00",
  });
  onBaselinesViewChange("startpage", "baselines");
  await applying;
  await settle();
  assert.equal(page.baselineCamera.value, "");
  assert.equal(page.baselineDays.value, "");
  assert.equal(page.baselineFrom.value, "");
  assert.equal(
    requests.filter((url) => url.pathname === "/api/baselines").length,
    0,
  );
});

test("A second Show replaces one still applying", async () => {
  fakePage();
  page.baselineChangedOnly = { checked: false };
  respond();
  const first = applyBaselineFilters({
    camera: "cam-1",
    days: "weekend",
    from: "10:00",
  });
  const second = applyBaselineFilters({ eventType: "1" });
  await Promise.all([first, second]);
  await settle();
  assert.equal(page.baselineEventType.value, "1");
  assert.equal(page.baselineCamera.value, "");
  assert.equal(page.baselineDays.value, "");
  assert.equal(page.baselineFrom.value, "");
  const list = requests.filter((url) => url.pathname === "/api/baselines");
  assert.equal(list.length, 1);
  assert.deepEqual([...list[0].searchParams.keys()].sort(), [
    "event_type_id",
    "limit",
    "offset",
  ]);
});

test("Clearing while a rule's Show is applying keeps no filters", async () => {
  fakePage();
  page.baselineChangedOnly = { checked: false };
  respond();
  const applying = applyBaselineFilters({ camera: "cam-1", days: "weekend" });
  const clearing = clearBaselineFilters();
  await Promise.all([applying, clearing]);
  await settle();
  assert.equal(page.baselineCamera.value, "");
  assert.equal(page.baselineDays.value, "");
  const list = requests.filter((url) => url.pathname === "/api/baselines");
  assert.equal(list.length, 1);
  assert.deepEqual([...list[0].searchParams.keys()].sort(), [
    "limit",
    "offset",
  ]);
});

test("Opening Baselines from its own nav button keeps its filters", () => {
  fakePage();
  page.baselineChangedOnly = { checked: false };
  respond();
  const navigate = initRouter(onBaselinesViewChange, fakeWindow("/baselines"));
  page.baselineCamera.value = "cam-1";
  page.baselineDays.value = "weekend";
  navigate("baselines");
  assert.equal(page.baselineCamera.value, "cam-1");
  assert.equal(page.baselineDays.value, "weekend");
});

test("A rule's Show empties the filters it does not set", async () => {
  fakePage();
  page.baselineChangedOnly = { checked: true };
  respond();
  page.baselineCamera.value = "cam-1";
  page.baselineDays.value = "weekend";
  await applyBaselineFilters({ eventType: "1" });
  assert.equal(page.baselineEventType.value, "1");
  assert.equal(page.baselineCamera.value, "");
  assert.equal(page.baselineDays.value, "");
  assert.equal(page.baselineChangedOnly.checked, false);
});

test("Leaving Saved or Baselines clears them in main.js", () => {
  const main = readFileSync(new URL("../js/main.js", import.meta.url), "utf8");
  assert.match(main, /onSavedViewChange\(view, previousView\)/);
  assert.match(main, /onBaselinesViewChange\(view, previousView\)/);
  // "Your rules" opens at its first page with the cleared filters.
  assert.match(main, /if \(view === "baselines"\) \{[^}]*loadRules\(0\)/);
});

test("The Baselines view has its own URL and nginx serves it", () => {
  assert.equal(ROUTES["/baselines"], "baselines");
  for (const file of [
    new URL("../nginx-shared.conf", import.meta.url),
    new URL("../../../scripts/customer-nginx.conf", import.meta.url),
  ]) {
    assert.match(readFileSync(file, "utf8"), /\|baselines\)\$/);
  }
});

test("TestU3_24_01_SelectingARowOpensItsThreshold", async () => {
  fakePage();
  page.baselineRows.addEventListener = (type, listener) => {
    page.baselineRows[type] = listener;
  };
  respond();
  const opened = [];
  initBaselines((row) => opened.push(row.baseline_id));
  await loadBaselines(0);

  const row = { dataset: { baselineId: baseline.baseline_id } };
  const target = { closest: () => row };
  page.baselineRows.click({ target });
  const enter = { key: "Enter", target, preventDefault() {} };
  page.baselineRows.keydown(enter);
  page.baselineRows.click({ target: { closest: () => null } });

  assert.deepEqual(opened, [baseline.baseline_id, baseline.baseline_id]);
});

test("TestU3_24_01_ShowOnlyChangedAsksForChangedBaselines", () => {
  assert.equal(params({ changed: true }).changed, "true");
  assert.equal(params({ changed: false }).changed, undefined);
});
