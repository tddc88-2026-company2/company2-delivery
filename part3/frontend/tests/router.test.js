import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  anomalyIdFromUrl,
  eventIdFromUrl,
  initHeaderLinks,
  initRouter,
  pathForView,
  setAnomalyIdInUrl,
  setCameraIdInUrl,
  setEventIdInUrl,
  setStatisticsQueryInUrl,
  START_PATH,
  statisticsQueryFromUrl,
  viewForPath,
} from "../js/router.js";

test("Each route opens its view", () => {
  assert.equal(viewForPath("/startpage"), "anomalies");
  assert.equal(viewForPath("/saved"), "saved");
  assert.equal(viewForPath("/event-log"), "eventLog");
  assert.equal(viewForPath("/cameras"), "cameras");
  assert.equal(viewForPath("/zones-lines"), "zonesLines");
});

test("/ and unknown paths open the start page", () => {
  assert.equal(START_PATH, "/startpage");
  assert.equal(viewForPath("/"), "anomalies");
  assert.equal(viewForPath("/index.html"), "anomalies");
});

test("Each view has its route", () => {
  assert.equal(pathForView("anomalies"), "/startpage");
  assert.equal(pathForView("saved"), "/saved");
  assert.equal(pathForView("eventLog"), "/event-log");
  assert.equal(pathForView("cameras"), "/cameras");
  assert.equal(pathForView("zonesLines"), "/zones-lines");
});

// Splits a URL into location.pathname and location.search like a browser.
function setLocation(win, url) {
  const [pathname, query] = url.split("?");
  win.location = { pathname, search: query ? `?${query}` : "" };
}

// A window whose history updates its location like a browser.
function fakeWindow(url) {
  const win = {
    calls: [],
    history: {
      pushState(state, title, next) {
        win.calls.push(["push", next]);
        setLocation(win, next);
      },
      replaceState(state, title, next) {
        win.calls.push(["replace", next]);
        setLocation(win, next);
      },
    },
    addEventListener(type, listener) {
      win[type] = listener;
    },
  };
  setLocation(win, url);
  return win;
}

test("/ is replaced by /startpage", () => {
  const win = fakeWindow("/");
  const shown = [];

  initRouter((view) => shown.push(view), win);

  assert.deepEqual(win.calls, [["replace", "/startpage"]]);
  assert.deepEqual(shown, ["anomalies"]);
});

test("Reloading /event-log opens the event log", () => {
  const win = fakeWindow("/event-log");
  const shown = [];

  initRouter((view) => shown.push(view), win);

  assert.deepEqual(win.calls, []);
  assert.deepEqual(shown, ["eventLog"]);
});

test("Reloading /startpage opens the start page", () => {
  const win = fakeWindow("/startpage");
  const shown = [];

  initRouter((view) => shown.push(view), win);

  assert.deepEqual(win.calls, []);
  assert.deepEqual(shown, ["anomalies"]);
});

test("Navigating adds the view's route to history", () => {
  const win = fakeWindow("/startpage");
  const shown = [];
  const navigate = initRouter((view) => shown.push(view), win);

  navigate("eventLog");
  // Clicking the current view again adds no entry.
  navigate("eventLog");

  assert.deepEqual(win.calls, [["push", "/event-log"]]);
  assert.equal(win.location.pathname, "/event-log");
  assert.deepEqual(shown, ["anomalies", "eventLog", "eventLog"]);
});

test("Navigating can carry a query, such as the camera to show", () => {
  const win = fakeWindow("/cameras");
  const shown = [];
  const navigate = initRouter((view) => shown.push(view), win);

  navigate("zonesLines", "camera=camera1");
  // The same view and query again adds no entry.
  navigate("zonesLines", "camera=camera1");
  // Without the query it is another entry.
  navigate("zonesLines");

  assert.deepEqual(win.calls, [
    ["push", "/zones-lines?camera=camera1"],
    ["push", "/zones-lines"],
  ]);
  assert.deepEqual(shown, [
    "cameras",
    "zonesLines",
    "zonesLines",
    "zonesLines",
  ]);
});

// The header's links as in index.html: the logo and the cameras
// count. querySelectorAll matches the class and id selectors that
// the header uses, so a link left out of the selector gets no handler.
function fakeHeader() {
  const link = (id, className, view) => {
    const el = { id, className, dataset: { view }, clicks: [] };
    el.addEventListener = (type, listener) => {
      if (type === "click") el.clicks.push(listener);
    };
    return el;
  };
  const links = {
    logo: link("", "brand", "anomalies"),
    cameras: link("liveStatus", "live", "cameras"),
  };
  const matches = (el, selector) =>
    selector === `#${el.id}` || selector === `.${el.className}`;
  return {
    links,
    querySelectorAll: (selectors) =>
      Object.values(links).filter((el) =>
        selectors.split(",").some((s) => matches(el, s.trim())),
      ),
  };
}

// Clicks a header link as the browser does; keys such as { metaKey: true }
// or { button: 1 } for a middle click.
function click(el, keys = {}) {
  const event = {
    button: 0,
    metaKey: false,
    ctrlKey: false,
    shiftKey: false,
    altKey: false,
    ...keys,
    currentTarget: el,
    prevented: false,
    preventDefault() {
      event.prevented = true;
    },
  };
  for (const listener of el.clicks) listener(event);
  return event;
}

function routedHeader(url) {
  const win = fakeWindow(url);
  const shown = [];
  const header = fakeHeader();
  initHeaderLinks(
    initRouter((view) => shown.push(view), win),
    header,
  );
  return { win, shown, links: header.links };
}

test("Clicking the header's cameras count opens /cameras in the page", () => {
  const { win, shown, links } = routedHeader("/event-log");

  const event = click(links.cameras);

  assert.equal(event.prevented, true);
  assert.deepEqual(win.calls, [["push", "/cameras"]]);
  assert.deepEqual(shown, ["eventLog", "cameras"]);
});

test("Clicking the header's logo opens /startpage in the page", () => {
  const { win, shown, links } = routedHeader("/event-log");

  const event = click(links.logo);

  assert.equal(event.prevented, true);
  assert.deepEqual(win.calls, [["push", "/startpage"]]);
  assert.deepEqual(shown, ["eventLog", "anomalies"]);
});

test("main.js wires the header's links to the router", () => {
  const main = readFileSync(new URL("../js/main.js", import.meta.url), "utf8");
  assert.match(main, /^initHeaderLinks\(navigate\);$/m);
});

test("A middle click or a click with a modifier key is left to the browser", () => {
  for (const keys of [
    { button: 1 },
    { metaKey: true },
    { ctrlKey: true },
    { shiftKey: true },
    { altKey: true },
  ]) {
    for (const name of ["cameras", "logo"]) {
      const { win, shown, links } = routedHeader("/event-log");
      const what = `${name} ${JSON.stringify(keys)}`;

      const event = click(links[name], keys);

      assert.equal(event.prevented, false, what);
      assert.deepEqual(win.calls, [], what);
      assert.deepEqual(shown, ["eventLog"], what);
    }
  }
});

test("Back and Forward show the view of the new URL", () => {
  const win = fakeWindow("/event-log");
  const shown = [];
  initRouter((view) => shown.push(view), win);

  win.location.pathname = "/startpage";
  win.popstate();

  assert.deepEqual(shown, ["eventLog", "anomalies"]);
});

test("TestU3_02_05_OpeningAnAnomalyPutsItInTheURL", () => {
  const win = fakeWindow("/event-log");

  setAnomalyIdInUrl("00000000-0000-0000-0000-000000000401", win);

  // Its own history entry, so Back closes it (T3-17).
  assert.deepEqual(win.calls, [
    ["push", "/event-log?anomaly=00000000-0000-0000-0000-000000000401"],
  ]);
});

test("TestU3_02_05_ReloadingTheURLGivesTheOpenAnomaly", () => {
  const win = fakeWindow(
    "/event-log?anomaly=00000000-0000-0000-0000-000000000401",
  );

  initRouter(() => {}, win);

  assert.equal(anomalyIdFromUrl(win), "00000000-0000-0000-0000-000000000401");
});

test("TestU3_02_05_ClosingTheAnomalyRemovesItFromTheURL", () => {
  const win = fakeWindow("/saved?anomaly=a");

  setAnomalyIdInUrl(null, win);

  assert.deepEqual(win.calls, [["replace", "/saved"]]);
  assert.equal(anomalyIdFromUrl(win), null);
});

test("A URL without an anomaly opens no detail panel", () => {
  assert.equal(anomalyIdFromUrl(fakeWindow("/event-log")), null);
});

test("Clicking the current navigation tab clears query parameters", () => {
  for (const [url, view, expectedPath] of [
    ["/zones-lines?camera=camera1", "zonesLines", "/zones-lines"],
    ["/event-log?anomaly=some-id", "eventLog", "/event-log"],
  ]) {
    const win = fakeWindow(url);
    const shown = [];
    const navigate = initRouter(
      (selectedView) => shown.push(selectedView),
      win,
    );

    navigate(view);

    assert.equal(win.location.pathname, expectedPath);
    assert.equal(win.location.search, "");
    assert.deepEqual(win.calls, [["push", expectedPath]]);
    assert.deepEqual(shown, [view, view]);

    // Clicking the same tab again must not create another history entry.
    navigate(view);
    assert.deepEqual(win.calls, [["push", expectedPath]]);
  }
});

test("TestU3_26_01_EventUrlRoundTripsAndClearsAnomaly", () => {
  const win = fakeWindow("/event-log?anomaly=old-anomaly");

  setEventIdInUrl("evt-123", win);

  assert.equal(eventIdFromUrl(win), "evt-123");
  assert.equal(anomalyIdFromUrl(win), null);
  assert.deepEqual(win.calls, [["replace", "/event-log?event=evt-123"]]);

  setEventIdInUrl(null, win);
  assert.equal(eventIdFromUrl(win), null);
  assert.deepEqual(win.calls, [
    ["replace", "/event-log?event=evt-123"],
    ["replace", "/event-log"],
  ]);
});

// A window with a browser's history: entries with their state, and Back,
// Forward and go(), each followed by a popstate.
function historyWindow(url) {
  const win = {
    entries: [{ state: null, url }],
    index: 0,
    addEventListener(type, listener) {
      win[type] = listener;
    },
  };
  const at = (index) => {
    win.index = index;
    setLocation(win, win.entries[index].url);
    win.history.state = win.entries[index].state;
  };
  win.history = {
    state: null,
    pushState(state, title, next) {
      win.entries.splice(win.index + 1, Infinity, { state, url: next });
      at(win.index + 1);
    },
    replaceState(state, title, next) {
      win.entries[win.index] = { state, url: next };
      at(win.index);
    },
    go(delta) {
      at(win.index + delta);
      win.popstate();
    },
    back() {
      win.history.go(-1);
    },
    forward() {
      win.history.go(1);
    },
  };
  setLocation(win, url);
  return win;
}

// The router on win, recording each view shown and each panel change.
function routed(win, canLeave) {
  const shown = [];
  let panelChanges = 0;
  const navigate = initRouter(
    (view, previousView, options) => shown.push([view, options]),
    win,
    canLeave,
    () => panelChanges++,
  );
  return { navigate, shown, panelChanges: () => panelChanges };
}

test("TestU3_17_02_BackClosesTheDetailPanelAndKeepsThePage", () => {
  const win = historyWindow("/startpage");
  const { navigate, shown, panelChanges } = routed(win);
  navigate("eventLog");
  setAnomalyIdInUrl("a1", win);
  assert.equal(win.location.search, "?anomaly=a1");

  win.history.back();

  // The Event log, without the panel, and it is not shown again.
  assert.equal(win.location.pathname + win.location.search, "/event-log");
  assert.equal(panelChanges(), 1);
  assert.deepEqual(
    shown.map(([view]) => view),
    ["anomalies", "eventLog"],
  );
});

test("TestU3_17_03_ForwardOpensTheDetailPanelAgain", () => {
  const win = historyWindow("/event-log");
  const { shown, panelChanges } = routed(win);
  setEventIdInUrl("e1", win);
  win.history.back();

  win.history.forward();

  assert.equal(eventIdFromUrl(win), "e1");
  assert.equal(panelChanges(), 2);
  assert.equal(shown.length, 1);
});

test("TestU3_17_02_ClosingThePanelLeavesNoEntryThatOpensIt", () => {
  const win = historyWindow("/startpage");
  const { navigate, shown } = routed(win);
  navigate("eventLog");
  setAnomalyIdInUrl("a1", win);

  // ×, Escape or the scrim: back to the entry under the panel.
  setAnomalyIdInUrl(null, win);
  assert.equal(win.location.pathname + win.location.search, "/event-log");
  assert.equal(win.index, 1);

  // The next Back leaves the Event log instead of opening the panel.
  win.history.back();
  assert.equal(win.location.pathname, "/startpage");
  assert.deepEqual(shown.at(-1), ["anomalies", { popstate: true }]);
});

test("TestU3_17_01_APanelOpenedByAReloadClosesWithoutLeavingThePage", () => {
  // A link or reload has no entry under the panel to go back to.
  const win = historyWindow("/saved?anomaly=a1");
  routed(win);

  setAnomalyIdInUrl(null, win);

  assert.deepEqual(win.entries, [{ state: null, url: "/saved" }]);
});

test("Another item in an open panel replaces its entry", () => {
  const win = historyWindow("/event-log");
  routed(win);
  setEventIdInUrl("e1", win);

  setAnomalyIdInUrl("a1", win);

  assert.equal(win.entries.length, 2);
  assert.equal(win.location.search, "?anomaly=a1");
  win.history.back();
  assert.equal(win.location.search, "");
});

test("TestU3_17_02_BackFromACameraShowsAllCameras", () => {
  const win = historyWindow("/cameras");
  const { shown } = routed(win);
  setCameraIdInUrl("camera2", win);
  assert.equal(win.location.search, "?camera=camera2");

  win.history.back();

  assert.equal(win.location.search, "");
  assert.deepEqual(shown.at(-1), ["cameras", { popstate: true }]);
});

test("TestU3_17_03_ForwardShowsTheCameraAgain", () => {
  const win = historyWindow("/cameras");
  const { shown } = routed(win);
  setCameraIdInUrl("camera2", win);
  win.history.back();

  win.history.forward();

  assert.equal(win.location.search, "?camera=camera2");
  assert.equal(shown.length, 3);
});

test("TestU3_17_01_AnUnknownCameraIsDroppedWithoutAnEntry", () => {
  const win = historyWindow("/cameras?camera=nope");
  routed(win);

  setCameraIdInUrl(null, win, true);

  assert.deepEqual(win.entries, [{ state: null, url: "/cameras" }]);
});

test("Back that only closes the panel does not ask to leave", () => {
  const win = historyWindow("/cameras");
  let asked = 0;
  routed(win, () => {
    asked++;
    return false;
  });
  setAnomalyIdInUrl("a1", win);

  win.history.back();

  assert.equal(asked, 0);
  assert.equal(win.location.search, "");
});

test("Back that changes the page still asks to leave", () => {
  const win = historyWindow("/zones-lines?camera=camera1");
  let leave = false;
  const { shown } = routed(win, () => leave);
  setCameraIdInUrl("camera2", win);

  win.history.back();

  // Kept on camera2: the router goes forward again.
  assert.equal(win.location.search, "?camera=camera2");
  assert.equal(shown.length, 1);
});

test("TestU3_35_07_StatisticsHasItsRoute", () => {
  assert.equal(viewForPath("/statistics"), "statistics");
  assert.equal(pathForView("statistics"), "/statistics");
});

test("TestU3_35_16_AStatisticsChangeAddsAHistoryEntry", () => {
  const win = fakeWindow("/statistics");
  initRouter(() => {}, win);

  setStatisticsQueryInUrl("from=2026-11-17&to=2026-11-23&type=1", win);

  assert.deepEqual(win.calls.at(-1), [
    "push",
    "/statistics?from=2026-11-17&to=2026-11-23&type=1",
  ]);
  assert.equal(
    statisticsQueryFromUrl(win),
    "?from=2026-11-17&to=2026-11-23&type=1",
  );
});

test("TestU3_35_16_TheSameStatisticsStateAddsNoEntry", () => {
  const win = fakeWindow("/statistics?from=2026-11-17&to=2026-11-23");
  initRouter(() => {}, win);
  const before = win.calls.length;

  setStatisticsQueryInUrl("from=2026-11-17&to=2026-11-23", win);

  assert.equal(win.calls.length, before);
});

test("TestU3_35_16_BackShowsStatisticsAgainForTheEarlierState", () => {
  const win = fakeWindow("/statistics");
  const shown = [];
  initRouter((view, previous, options) => shown.push([view, options]), win);
  setStatisticsQueryInUrl("from=2026-11-19&to=2026-11-19", win);

  setLocation(win, "/statistics");
  win.popstate();

  assert.deepEqual(shown.at(-1), ["statistics", { popstate: true }]);
});
