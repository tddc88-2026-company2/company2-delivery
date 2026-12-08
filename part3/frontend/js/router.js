// URL routes for the views. nginx serves index.html for each path
// (nginx-shared.conf), so a reload opens the same view.
export const ROUTES = {
  "/startpage": "anomalies",
  "/saved": "saved",
  "/event-log": "eventLog",
  "/cameras": "cameras",
  "/zones-lines": "zonesLines",
  "/statistics": "statistics",
  "/baselines": "baselines",
  "/developer": "developer",
};
export const START_PATH = "/startpage";

// The view for a path; any other path, such as "/", is the start page.
export function viewForPath(path) {
  return ROUTES[path] ?? ROUTES[START_PATH];
}

export function pathForView(view) {
  return (
    Object.keys(ROUTES).find((path) => ROUTES[path] === view) ?? START_PATH
  );
}

// The anomaly whose detail panel is open, as in /event-log?anomaly=<id>,
// so a reload opens the panel again.
export function anomalyIdFromUrl(win = globalThis) {
  return new globalThis.URLSearchParams(win.location.search).get("anomaly");
}

// The normal event whose detail panel is open, as in /event-log?event=<id>.
export function eventIdFromUrl(win = globalThis) {
  return new globalThis.URLSearchParams(win.location.search).get("event");
}

// Each history entry the dashboard adds carries its position, so a
// cancelled Back or Forward can be undone with history.go() instead of
// adding an entry, which would drop the entries after it.
const shownPositions = new WeakMap();

function positionOf(win) {
  return win.history.state?.position ?? 0;
}

// The page (see pageOf) of the entry shown, so a popstate can tell whether
// it changes the page or only the detail panel.
const shownPages = new WeakMap();

// extra is added to the entry's state, such as panel for a detail panel.
function pushUrl(url, win, extra = {}) {
  const position = positionOf(win) + 1;
  win.history.pushState({ ...extra, position }, "", url);
  shownPositions.set(win, position);
  shownPages.set(win, pageOf(win.location));
}

function replaceUrl(url, win) {
  win.history.replaceState(win.history.state ?? null, "", url);
  shownPages.set(win, pageOf(win.location));
}

// The detail panel's parameters. A Back or Forward that only changes them
// opens or closes the panel, not the page under it.
const PANEL_KEYS = ["anomaly", "event"];

// The URL without the detail panel's parameters: the page under the panel.
function pageOf(location) {
  const params = new globalThis.URLSearchParams(location.search);
  for (const key of PANEL_KEYS) params.delete(key);
  const query = params.toString();
  return location.pathname + (query ? `?${query}` : "");
}

// Opening the panel adds a history entry, so Back closes it and Forward
// opens it again (T3-17). Another item in an open panel replaces the
// entry. Closing goes back past the entry the panel added, so a later
// Back does not open it again; a panel the page was loaded with has no
// such entry, and closing it only drops it from the URL. Unlike a camera's
// view, the panel is not a page (T3-17), so closing it does not add one.
function setQueryIdInUrl(key, otherKey, id, win = globalThis) {
  const params = new globalThis.URLSearchParams(win.location.search);
  const open = PANEL_KEYS.some((name) => params.has(name));
  if (id) {
    if (params.get(key) === id) return;
    params.set(key, id);
    params.delete(otherKey);
  } else {
    if (!params.has(key)) return;
    if (win.history.state?.panel) {
      // back() finishes later, with a popstate. Opening another item in the
      // same task would be undone by it, so open only after that popstate.
      win.history.back();
      return;
    }
    params.delete(key);
  }
  const query = params.toString();
  const url = win.location.pathname + (query ? `?${query}` : "");
  if (id && !open) pushUrl(url, win, { panel: true });
  else replaceUrl(url, win);
}

export function setAnomalyIdInUrl(anomalyId, win = globalThis) {
  setQueryIdInUrl("anomaly", "event", anomalyId, win);
}

export function setEventIdInUrl(eventId, win = globalThis) {
  setQueryIdInUrl("event", "anomaly", eventId, win);
}

export function cameraIdFromUrl(win = globalThis) {
  return new globalThis.URLSearchParams(win.location?.search).get("camera");
}

// replace drops or changes the camera without a history entry, as for an
// unknown camera in the URL.
export function setCameraIdInUrl(cameraId, win = globalThis, replace = false) {
  const params = new globalThis.URLSearchParams(win.location.search);
  const currentId = params.get("camera");

  if (currentId === (cameraId || null)) return;

  if (cameraId) params.set("camera", cameraId);
  else params.delete("camera");

  const query = params.toString();
  const url = win.location.pathname + (query ? `?${query}` : "");
  if (replace) replaceUrl(url, win);
  else pushUrl(url, win);
}

// The Statistics view keeps its period, filters and measure in the query,
// as /statistics?from=2026-11-17&to=2026-11-23&camera=<id> (T3-35), so a
// reload or a copied link shows the same thing.
export function statisticsQueryFromUrl(win = globalThis) {
  return win.location?.search ?? "";
}

// Each change adds a history entry, so Back undoes the last change.
export function setStatisticsQueryInUrl(query, win = globalThis) {
  const url = win.location.pathname + (query ? `?${query}` : "");
  if (win.location.pathname + win.location.search === url) return;
  pushUrl(url, win);
}

// A click on a link with data-view opens its view without reloading the
// page. A click with a modifier key or another button keeps the link's own
// behaviour, such as opening it in a new tab.
function followLink(event, navigate) {
  if (
    event.button !== 0 ||
    event.metaKey ||
    event.ctrlKey ||
    event.shiftKey ||
    event.altKey
  ) {
    return;
  }
  event.preventDefault();
  navigate(event.currentTarget.dataset.view);
}

// The header's links: the logo opens the start page and the cameras
// count the Cameras page.
export function initHeaderLinks(navigate, doc = globalThis.document) {
  for (const link of doc.querySelectorAll(".brand, #liveStatus")) {
    link.addEventListener("click", (event) => followLink(event, navigate));
  }
}

// Shows the view for the current URL and keeps it in sync with Back and
// Forward. Returns navigate(view, query), which shows a view, with an
// optional query such as "camera=camera1", and adds it to history.
// canLeave can keep the user on the page, for example with unsaved changes.
// A cancelled Back or Forward goes back to the shown entry, and the
// popstate that this causes is skipped. showView gets { popstate: true }
// after Back or Forward. A Back or Forward that only opens or closes the
// detail panel calls onPanelChange instead.
export function initRouter(
  showView,
  win = globalThis,
  canLeave = () => true,
  onPanelChange = () => {},
) {
  let currentView;
  const show = (view, options = {}) => {
    const previousView = currentView;
    currentView = view;
    showView(view, previousView, options);
  };
  const path = win.location.pathname;
  if (!(path in ROUTES)) replaceUrl(START_PATH, win);
  shownPositions.set(win, positionOf(win));
  show(viewForPath(path));
  shownPages.set(win, pageOf(win.location));
  let undoing = false;
  win.addEventListener("popstate", () => {
    const position = positionOf(win);
    if (undoing) {
      undoing = false;
      return;
    }
    if (pageOf(win.location) === shownPages.get(win)) {
      shownPositions.set(win, position);
      onPanelChange();
      return;
    }
    if (!canLeave()) {
      const delta = shownPositions.get(win) - position;
      if (delta !== 0) {
        undoing = true;
        win.history.go(delta);
      }
      return;
    }
    shownPositions.set(win, position);
    show(viewForPath(win.location.pathname), { popstate: true });
    // After show, which may change the URL, as for Zones & lines without
    // a camera.
    shownPages.set(win, pageOf(win.location));
  });
  return (view, query = "") => {
    if (!canLeave()) return;
    const target = pathForView(view) + (query ? `?${query}` : "");
    if (win.location.pathname + win.location.search !== target)
      pushUrl(target, win);
    show(view);
    shownPages.set(win, pageOf(win.location));
  };
}
