// T3-20: filters and undo on the Saved page.
import { afterEach, beforeEach, mock, test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  clearSavedFilters,
  initSaved,
  loadSaved,
  onSavedViewChange,
  onStarToggled,
  openSaved,
  openSavedWith,
  savedFoundText,
  undoUnsave,
  UNDO_SECONDS,
} from "../js/saved.js";
import { initRouter } from "../js/router.js";

const realFetch = globalThis.fetch;
const ID = "00000000-0000-0000-0000-000000000401";
const anomaly = {
  anomaly_id: ID,
  anomaly_type: "unusually_long_duration",
  score_method: "percentile",
  object_type: "vehicle",
  observed_value: 121,
  score: 0.82,
  detected_at: "2026-09-20T20:09:15Z",
  camera_name: "Entrance camera",
  saved: true,
};

const FILTER_IDS = [
  "savedCamera",
  "savedZone",
  "savedEventType",
  "savedAnomalyType",
  "savedStartDate",
  "savedEndDate",
  "savedStartTime",
  "savedEndTime",
];

let page;
let requests;
let rows;

function control(extra = {}) {
  return {
    value: "",
    hidden: true,
    textContent: "",
    options: [{ value: "", textContent: "All" }],
    listeners: {},
    addEventListener(type, listener) {
      this.listeners[type] = listener;
    },
    appendChild(option) {
      this.options.push(option);
    },
    remove(index) {
      this.options.splice(index, 1);
    },
    focus() {
      page.focused = this;
    },
    ...extra,
  };
}

function star(id = ID) {
  const attributes = { "aria-pressed": "false" };
  return {
    dataset: { anomalyId: id },
    getAttribute: (name) => attributes[name],
    setAttribute: (name, value) => {
      attributes[name] = value;
    },
  };
}

beforeEach(() => {
  // Undo's 5 seconds run on mocked timers; setImmediate stays real, so
  // the fake API's answers still arrive.
  mock.timers.enable({ apis: ["setTimeout", "Date"] });
  rows = [anomaly];
  page = {};
  for (const id of [
    ...FILTER_IDS,
    "savedAnomalyContext",
    "savedView",
    "savedHead",
    "savedEmpty",
    "savedNoMatches",
    "savedError",
    "savedPager",
    "savedPageLabel",
    "savedPrev",
    "savedNext",
    "savedRetry",
    "savedFound",
    "savedFilterValidation",
    "savedClearFilters",
    "savedUndo",
    "savedUndoText",
    "savedUndoButton",
  ]) {
    page[id] = control();
  }
  page.savedView.hidden = false;
  page.savedList = control({
    innerHTML: "",
    // The anomaly's card is on the Saved page until it is unsaved.
    querySelector: (selector) =>
      selector.startsWith(".card") ? { remove() {} } : null,
    querySelectorAll: () => [],
  });
  globalThis.document = {
    body: {},
    activeElement: null,
    getElementById: (id) => page[id],
    querySelector: () => null,
    querySelectorAll: () => [],
    createElement: () => ({}),
  };
  requests = [];
  globalThis.fetch = async (url, options) => {
    const parsed = new URL(url, "http://localhost");
    requests.push({ url: parsed, method: options?.method ?? "GET" });
    if (options?.method) return new Response(null, { status: 204 });
    if (parsed.pathname === "/api/events/count") {
      return new Response(JSON.stringify({ total: rows.length }));
    }
    if (parsed.pathname === "/api/anomalies/filter-options") {
      return new Response(
        JSON.stringify({
          cameras: [{ id: "cam-1", name: "Entrance camera" }],
          zones: [{ id: "zone-1", camera_id: "cam-1", name: "Gate" }],
          event_types: [{ id: 1, name: "Loitering" }],
          anomaly_types: ["unusually_long_duration"],
        }),
      );
    }
    return new Response(JSON.stringify(rows));
  };
  initSaved(() => {});
});

afterEach(async () => {
  // Let an open Undo expire, so the next test starts without one: the
  // mocked timer ids start over after reset().
  mock.timers.tick(60000);
  // The count and the filter options load after the list; let those
  // requests finish before the fake page goes away.
  for (let i = 0; i < 20; i++) await new Promise(setImmediate);
  mock.timers.reset();
  globalThis.fetch = realFetch;
  delete globalThis.document;
});

const lists = () => requests.filter((r) => r.url.pathname === "/api/events");
const settle = () => new Promise((resolve) => setImmediate(resolve));

// ------------------------------------------------------------------
// Filters
// ------------------------------------------------------------------

test("TestU3_20_06_FiltersAskOnlyForMatchingSavedAnomalies", async () => {
  page.savedCamera.value = "cam-1";
  page.savedAnomalyType.value = "unusually_long_duration";

  await loadSaved(0);

  const list = lists().at(-1).url.searchParams;
  assert.equal(list.get("saved"), "true");
  assert.equal(list.get("camera_id"), "cam-1");
  assert.equal(list.get("anomaly_type"), "unusually_long_duration");
  // Newest first, as the API does by default (U3-20-02, U3-20-07).
  assert.equal(list.get("order"), null);
});

test("TestU3_20_06_FilterOptionsComeFromSavedAnomaliesOnly", async () => {
  await openSaved();
  await settle();

  const options = requests.find(
    (r) => r.url.pathname === "/api/anomalies/filter-options",
  );
  assert.equal(options.url.searchParams.get("saved"), "true");
  assert.deepEqual(
    page.savedEventType.options.slice(1).map((o) => o.textContent),
    ["Loitering"],
  );
});

test("TestU3_20_07_ChangingAFilterReloadsFromTheFirstPage", async () => {
  await loadSaved(0);
  page.savedEventType.value = "1";

  await page.savedEventType.listeners.change();

  const list = lists().at(-1).url.searchParams;
  assert.equal(list.get("event_type_id"), "1");
  assert.equal(list.get("offset"), "0");
});

test("TestU3_20_06_TheCountUsesTheSameFilters", async () => {
  page.savedZone.value = "zone-1";

  await loadSaved(0);
  await settle();

  const count = requests.find((r) => r.url.pathname === "/api/events/count").url
    .searchParams;
  assert.equal(count.get("saved"), "true");
  assert.equal(count.get("zone_id"), "zone-1");
  assert.equal(
    page.savedFound.textContent,
    "1 saved matches the filters · 1 page",
  );
});

test("TestU3_20_06_NoMatchIsNotTheSameAsNothingSaved", async () => {
  rows = [];
  page.savedCamera.value = "cam-1";
  await loadSaved(0);
  assert.equal(page.savedNoMatches.hidden, false);
  assert.equal(page.savedEmpty.hidden, true);

  page.savedCamera.value = "";
  await loadSaved(0);
  assert.equal(page.savedEmpty.hidden, false);
  assert.equal(page.savedNoMatches.hidden, true);
});

test("TestU3_20_08_ClearAllShowsEverySavedAnomalyAgain", async () => {
  page.savedCamera.value = "cam-1";
  page.savedStartTime.value = "22:00";
  page.savedEndTime.value = "06:00";

  await clearSavedFilters();

  const list = lists().at(-1).url.searchParams;
  assert.deepEqual([...list.keys()].sort(), ["limit", "offset", "saved"]);
  assert.equal(page.savedCamera.value, "");
  assert.equal(page.savedStartTime.value, "");
});

test("An invalid time range explains itself and loads nothing", async () => {
  page.savedStartTime.value = "10:00";

  await loadSaved(0);

  assert.equal(lists().length, 0);
  assert.equal(page.savedFilterValidation.hidden, false);
});

test("The found text says whether filters are on", () => {
  assert.equal(savedFoundText(12, false), "12 saved · 1 page");
  assert.equal(
    savedFoundText(51, true),
    "51 saved match the filters · 2 pages",
  );
});

// ------------------------------------------------------------------
// Undo
// ------------------------------------------------------------------

test("TestU3_20_03_UnsavingOffersUndo", async () => {
  await onStarToggled(star());

  assert.equal(page.savedUndo.hidden, false);
  assert.equal(page.savedUndoText.textContent, "Removed from Saved.");
});

test("TestU3_20_06_UnsavingReloadsTheFilterOptions", async () => {
  const options = () =>
    requests.filter((r) => r.url.pathname === "/api/anomalies/filter-options");
  const before = options().length;

  await onStarToggled(star());

  assert.equal(options().length, before + 1);
  assert.equal(options().at(-1).url.searchParams.get("saved"), "true");
});

test("TestU3_20_05_UndoDisappearsAfterFiveSeconds", async () => {
  await onStarToggled(star());

  mock.timers.tick(UNDO_SECONDS * 1000 - 1);
  assert.equal(page.savedUndo.hidden, false);
  mock.timers.tick(1);
  assert.equal(page.savedUndo.hidden, true);
  // The anomaly stays unsaved: nothing saved it again.
  assert.equal(requests.filter((r) => r.method === "PUT").length, 0);
});

test("TestU3_20_04_UndoSavesTheAnomalyAgainAndReloads", async () => {
  await onStarToggled(star());
  const before = lists().length;

  await undoUnsave();

  const put = requests.find((r) => r.method === "PUT");
  assert.equal(put.url.pathname, `/api/anomalies/${ID}/saved`);
  assert.equal(page.savedUndo.hidden, true);
  // Reloaded, so it is back in its place, newest first.
  assert.ok(lists().length > before);
});

test("A newer unsave replaces the Undo of the earlier one", async () => {
  await onStarToggled(star("first"));
  mock.timers.tick(3000);
  await onStarToggled(star("second"));

  // The new Undo has its own 5 seconds.
  mock.timers.tick(3000);
  assert.equal(page.savedUndo.hidden, false);

  await undoUnsave();
  const put = requests.find((r) => r.method === "PUT");
  assert.equal(put.url.pathname, "/api/anomalies/second/saved");
});

test("Pointing at or focusing Undo stops the time", async () => {
  await onStarToggled(star());

  mock.timers.tick(4000);
  page.savedUndo.listeners.focusin();
  mock.timers.tick(10000);
  assert.equal(page.savedUndo.hidden, false);

  page.savedUndo.listeners.focusout();
  mock.timers.tick(999);
  assert.equal(page.savedUndo.hidden, false);
  mock.timers.tick(1);
  assert.equal(page.savedUndo.hidden, true);
});

test("Undo is only offered on the Saved page", async () => {
  page.savedView.hidden = true;

  await onStarToggled(star());

  assert.equal(page.savedUndo.hidden, true);
});

// 03-f: the PM's exception for the detail panel's star.
test("TestU3_20_03_ThePanelStarOffersNoUndo", async () => {
  const before = lists().length;

  await onStarToggled(star(), { withUndo: false });

  // The list still loses it; only the message under the panel is left out.
  assert.ok(lists().length > before);
  assert.equal(page.savedUndo.hidden, true);
});

// 03-g, as 03-c: a newer unsave takes over Undo, and the first stays unsaved.
test("TestU3_20_03_ThePanelStarEndsAnEarlierUndo", async () => {
  await onStarToggled(star("earlier"));
  assert.equal(page.savedUndo.hidden, false);

  await onStarToggled(star(), { withUndo: false });
  assert.equal(page.savedUndo.hidden, true);

  const saves = () => requests.filter((r) => r.method === "PUT").length;
  const before = saves();
  await undoUnsave();
  assert.equal(saves(), before, "the earlier anomaly stays unsaved");
});

// The panel can show an anomaly that is not on this page, as after Back.
test("the panel's star ends an earlier Undo also for an anomaly not listed", async () => {
  await onStarToggled(star("earlier"));
  page.savedList.querySelector = () => null;

  await onStarToggled(star(), { withUndo: false });

  assert.equal(page.savedUndo.hidden, true);
});

test("Unsaving an anomaly not listed on the Saved page offers no Undo", async () => {
  page.savedList.querySelector = () => null;

  await onStarToggled(star());

  assert.equal(page.savedUndo.hidden, true);
});

test("A failed Undo says so and can be tried again", async () => {
  await onStarToggled(star());
  globalThis.fetch = async () => new Response(null, { status: 503 });

  await undoUnsave();

  assert.equal(page.savedUndo.hidden, false);
  assert.equal(page.savedUndoText.textContent, "Could not save it again.");
});

test("The Saved page has the Event log's filters and an Undo option", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  for (const id of FILTER_IDS) {
    assert.match(html, new RegExp(`id="${id}"`), id);
  }
  assert.match(html, /data-date-for="savedStartDate"/);
  assert.match(
    html,
    /data-time-for="savedStartTime"\s+data-date="savedStartDate"/,
  );
  assert.match(html, /When <small>Local time<\/small>/);
  assert.match(html, /id="savedUndo"[^>]*role="status"/);
  // No choice of sort order (U3-20-01 was dropped).
  assert.doesNotMatch(html, /id="savedOrder"/);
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

test("Leaving Saved clears its filters and page without requests and opens page one on return", async () => {
  rows = Array(51).fill(anomaly);
  const win = fakeWindow("/saved");
  let canLeave = true;
  const navigate = initRouter(onSavedViewChange, win, () => canLeave);
  for (const leave of [
    () => navigate("anomalies"),
    () => {
      win.location.pathname = "/startpage";
      win.popstate();
    },
  ]) {
    navigate("saved");
    page.savedCamera.value = "cam-1";
    page.savedEventType.value = "1";
    page.savedStartDate.value = "2026-11-09";
    page.savedEndDate.value = "2026-11-09";
    await loadSaved(1);
    page.savedFilterValidation.hidden = false;
    // A cancelled leave keeps them.
    canLeave = false;
    navigate("anomalies");
    assert.equal(page.savedCamera.value, "cam-1");
    canLeave = true;
    await settle();
    const count = requests.length;
    leave();
    await settle();
    assert.equal(requests.length, count);
    assert.deepEqual(
      FILTER_IDS.map((id) => page[id].value),
      Array(8).fill(""),
    );
    assert.equal(page.savedFilterValidation.hidden, true);
    navigate("saved");
    await openSaved();
    const list = lists().at(-1).url.searchParams;
    assert.deepEqual([...list.keys()].sort(), ["limit", "offset", "saved"]);
    assert.equal(list.get("offset"), "0");
    assert.equal(page.savedPageLabel.textContent, "Page 1");
  }
});

test("Opening Saved from its own nav button keeps its filters", () => {
  const navigate = initRouter(onSavedViewChange, fakeWindow("/saved"));
  page.savedCamera.value = "cam-1";
  page.savedStartDate.value = "2026-11-09";
  navigate("saved");
  assert.equal(page.savedCamera.value, "cam-1");
  assert.equal(page.savedStartDate.value, "2026-11-09");
});

test("A list that arrives after leaving Saved is not shown", async () => {
  const win = fakeWindow("/saved");
  const navigate = initRouter(onSavedViewChange, win);
  page.savedCamera.value = "cam-1";
  const loading = loadSaved(0);
  navigate("anomalies");
  await loading;
  assert.equal(page.savedList.innerHTML, "");
});

test("A day summary's point still opens Saved with its date (T3-30)", async () => {
  const win = fakeWindow("/startpage");
  const navigate = initRouter(onSavedViewChange, win);
  navigate("saved");
  page.savedCamera.value = "cam-1";
  navigate("anomalies");
  // As main.js does: switch to Saved, then set the point's filters.
  navigate("saved");
  await openSavedWith({ date: "2026-11-09" });
  assert.equal(page.savedStartDate.value, "2026-11-09");
  assert.equal(page.savedEndDate.value, "2026-11-09");
  assert.equal(page.savedCamera.value, "");
  const list = lists().at(-1).url.searchParams;
  assert.equal(list.get("offset"), "0");
  assert.notEqual(list.get("start_time"), null);
});

test("Saved zone links select a camera and Clear all disables Zone", async () => {
  await openSavedWith({ zone_id: "zone-1" });
  assert.equal(page.savedCamera.value, "cam-1");
  assert.equal(page.savedZone.value, "zone-1");
  assert.equal(page.savedZone.disabled, false);
  await clearSavedFilters();
  assert.equal(page.savedZone.value, "");
  assert.equal(page.savedZone.disabled, true);
});

test("A failed Saved zone link clears old results and hides their controls", async () => {
  await openSaved();
  await settle();
  assert.notEqual(page.savedList.innerHTML, "");
  await openSavedWith({ zone_id: "missing-zone" });
  assert.equal(page.savedList.innerHTML, "");
  assert.equal(page.savedHead.hidden, true);
  assert.equal(page.savedPager.hidden, true);
  assert.equal(page.savedFound.hidden, true);
  assert.equal(page.savedFilterValidation.hidden, false);
});

for (const zone of ["zone-1", "missing-zone"]) {
  test(`Refreshing Saved during a delayed link preserves ${zone}`, async () => {
    await openSaved();
    await settle();
    let release;
    let first = true;
    globalThis.fetch = async (url) => {
      const parsed = new URL(url, "http://localhost");
      requests.push({ url: parsed });
      if (parsed.pathname.endsWith("filter-options")) {
        if (first) {
          first = false;
          await new Promise((resolve) => {
            release = resolve;
          });
        }
        return new Response(
          JSON.stringify({
            cameras: [{ id: "cam-1", name: "Entrance" }],
            zones: [{ id: "zone-1", camera_id: "cam-1", name: "Gate" }],
          }),
        );
      }
      return new Response(
        JSON.stringify(parsed.pathname.endsWith("count") ? {} : rows),
      );
    };
    const applying = openSavedWith({ zone_id: zone });
    await openSaved();
    release();
    await applying;
    if (zone === "zone-1") {
      assert.equal(lists().at(-1).url.searchParams.get("zone_id"), zone);
      assert.equal(page.savedFilterValidation.hidden, true);
    } else {
      assert.equal(page.savedList.innerHTML, "");
      assert.equal(
        page.savedFilterValidation.textContent,
        "No saved anomalies or events in this zone.",
      );
    }
  });
}

test("Failed Saved options keep filtering working and explain the failure", async () => {
  await openSaved();
  await settle();
  globalThis.fetch = async (url) => {
    const parsed = new URL(url, "http://localhost");
    requests.push({ url: parsed });
    return parsed.pathname.endsWith("filter-options")
      ? new Response("Unavailable", { status: 503 })
      : new Response(
          JSON.stringify(parsed.pathname.endsWith("count") ? {} : rows),
        );
  };
  page.savedEventType.value = "1";
  await page.savedEventType.listeners.change();
  assert.equal(lists().at(-1).url.searchParams.get("event_type_id"), "1");
  assert.notEqual(page.savedList.innerHTML, "");
  assert.match(
    page.savedFilterValidation.textContent,
    /Could not load filter options/,
  );
});

// ------------------------------------------------------------------
// The detail panel's star
// ------------------------------------------------------------------

function pressed(id = ID) {
  const s = star(id);
  s.setAttribute("aria-pressed", "true");
  return s;
}

test("saving again over the Saved page lists it and ends its Undo", async () => {
  await onStarToggled(star());
  assert.equal(page.savedUndo.hidden, false);
  const before = lists().length;
  const options = () =>
    requests.filter((r) => r.url.pathname === "/api/anomalies/filter-options");
  const optionsBefore = options().length;

  await onStarToggled(pressed());

  assert.ok(lists().length > before);
  // U3-20-06: its values are offered again.
  assert.ok(options().length > optionsBefore);
  assert.equal(page.savedUndo.hidden, true);
});

test("saving another anomaly keeps the Undo it does not end", async () => {
  await onStarToggled(star());

  await onStarToggled(pressed("other"));

  assert.equal(page.savedUndo.hidden, false);
});

test("saving while Saved is not shown does not reload it", async () => {
  page.savedView.hidden = true;
  const before = lists().length;

  await onStarToggled(pressed());

  assert.equal(lists().length, before);
});

test("A Saved summary link preserves its anomaly restriction", async () => {
  await openSavedWith({
    event_type_id: "1",
    anomaly_type: "unusually_long_duration",
  });

  const filters = lists().at(-1).url.searchParams;

  assert.equal(filters.get("saved"), "true");
  assert.equal(filters.get("event_type_id"), "1");
  assert.equal(filters.get("anomaly_type"), "unusually_long_duration");
  assert.equal(page.savedAnomalyContext.hidden, false);
  assert.equal(
    page.savedAnomalyContext.textContent,
    "Summary filter: Unusually long duration. Clear all to remove.",
  );
  assert.equal(page.savedFilterValidation.hidden, true);
});

test("An unavailable Saved summary type explains why no results are shown", async () => {
  await openSaved();
  await settle();

  assert.notEqual(page.savedList.innerHTML, "");

  const before = lists().length;

  await openSavedWith({
    anomaly_type: "missing-anomaly-type",
  });

  assert.equal(lists().length, before);
  assert.equal(page.savedList.innerHTML, "");
  assert.equal(page.savedHead.hidden, true);
  assert.equal(page.savedPager.hidden, true);
  assert.equal(page.savedFound.hidden, true);
  assert.equal(page.savedFilterValidation.hidden, false);
  assert.equal(
    page.savedFilterValidation.textContent,
    "No saved anomalies of this type.",
  );
  assert.equal(page.savedAnomalyContext.hidden, true);
});

test("A Saved link without saved items for its camera, zone or event type says so", async () => {
  // The link's filter is not dropped without a word. Saved also
  // lists saved normal events.
  for (const [values, message] of [
    [
      { event_type_id: "999" },
      "No saved anomalies or events of this event type.",
    ],
    [
      { camera_id: "missing-camera" },
      "No saved anomalies or events for this camera.",
    ],
    [
      // A zone with a camera is checked after the camera is set.
      { camera_id: "cam-1", zone_id: "missing-zone" },
      "No saved anomalies or events in this zone.",
    ],
  ]) {
    await openSaved();
    await settle();
    const before = lists().length;

    await openSavedWith(values);

    assert.equal(lists().length, before);
    assert.equal(page.savedList.innerHTML, "");
    assert.equal(page.savedFilterValidation.hidden, false);
    assert.equal(page.savedFilterValidation.textContent, message);
  }
});

test("A Saved link whose options fail to load says so, not that nothing is saved", async () => {
  // A failed GET /anomalies/filter-options is not a camera or event
  // type without saved items.
  globalThis.fetch = async (url) => {
    const parsed = new URL(url, "http://localhost");
    requests.push({ url: parsed });
    return parsed.pathname.endsWith("filter-options")
      ? new Response("Unavailable", { status: 503 })
      : new Response(JSON.stringify(rows));
  };
  for (const values of [{ camera_id: "cam-1" }, { event_type_id: "1" }]) {
    const before = lists().length;

    await openSavedWith(values);

    assert.equal(lists().length, before);
    assert.equal(page.savedFilterValidation.hidden, false);
    assert.equal(
      page.savedFilterValidation.textContent,
      "Could not load filter options. Please try again.",
    );
  }
});

test("Clear all removes the Saved summary restriction", async () => {
  await openSavedWith({
    anomaly_type: "unusually_long_duration",
  });

  assert.equal(page.savedAnomalyContext.hidden, false);

  await clearSavedFilters();

  const filters = lists().at(-1).url.searchParams;

  assert.equal(filters.get("saved"), "true");
  assert.equal(filters.has("anomaly_type"), false);
  assert.equal(page.savedAnomalyType.value, "");
  assert.equal(page.savedAnomalyContext.hidden, true);
  assert.equal(page.savedAnomalyContext.textContent, "");
});

// A saved normal event is unsaved and saved again like an anomaly.
function eventStar(id = "e-1") {
  return { ...star(), dataset: { eventId: id } };
}

test("unsaving a normal event on Saved removes it and offers Undo", async () => {
  const selectors = [];
  page.savedList.querySelector = (selector) => {
    selectors.push(selector);
    return selector.startsWith(".card") ? { remove() {} } : null;
  };

  await onStarToggled(eventStar());

  assert.equal(selectors[0], '.card[data-event-id="e-1"]');
  assert.equal(page.savedUndo.hidden, false);

  await undoUnsave();

  const put = requests.find((r) => r.method === "PUT");
  assert.equal(put.url.pathname, "/api/events/e-1/saved");
  assert.equal(page.savedUndo.hidden, true);
});

test("saving the event again ends its Undo, not another item's", async () => {
  await onStarToggled(eventStar("e-1"));
  assert.equal(page.savedUndo.hidden, false);

  // An anomaly with the same id is another item.
  const anomalyStar = star("e-1");
  anomalyStar.setAttribute("aria-pressed", "true");
  await onStarToggled(anomalyStar);
  assert.equal(page.savedUndo.hidden, false);

  const saved = eventStar("e-1");
  saved.setAttribute("aria-pressed", "true");
  await onStarToggled(saved);
  assert.equal(page.savedUndo.hidden, true);
});
