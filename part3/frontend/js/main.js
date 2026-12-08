// Entry point: fetches data and writes it into the page.
import {
  addCameraAnomaly,
  initCameras,
  openCamera,
  openCameraByCameraId,
  reloadCameraAnomalies,
  resetCameraView,
} from "./cameras.js";
import { initHealthHeader } from "./health-header.js";
import { startHealthPolling } from "./health-store.js";
import {
  onEventLogViewChange,
  initEventLog,
  loadEventLogFilterOptions,
  reloadEventLog,
  openEventLog,
  openEventLogWith,
} from "./event-log.js";
import { initFilterControls } from "./filter-controls.js";
import { onAnomalySelect } from "./anomaly-select.js";
import {
  closeAnomalyDetail,
  initAnomalyDetail,
  openAnomalyDetail,
  openEventDetail,
  shownDetail,
} from "./anomaly-detail.js";
import { initStars } from "./star.js";
import {
  initSaved,
  loadSaved,
  loadSavedFilterOptions,
  onSavedViewChange,
  onStarToggled,
  openSaved,
  openSavedWith,
} from "./saved.js";
import { connectAnomalyFeed } from "./live-anomalies.js";
import {
  addLiveAnomaly,
  initDayOverview,
  loadDay,
  shownDayFilters,
} from "./day-overview.js";
import { initDaySummary } from "./day-summary.js";
import { initLiveStatus } from "./live-status.js";
import { initThemeControl } from "./theme.js";
import { enhanceFilterSelects } from "./filter-select.js";
import {
  anomalyIdFromUrl,
  cameraIdFromUrl,
  eventIdFromUrl,
  initHeaderLinks,
  initRouter,
  setAnomalyIdInUrl,
  setCameraIdInUrl,
  setEventIdInUrl,
  viewForPath,
} from "./router.js";
import {
  confirmLeaveZonesLines,
  initZonesLines,
  loadZonesLines,
  resetZonesLines,
} from "./zones-lines.js";
import { initDeveloper, loadDeveloper, resetDeveloper } from "./developer.js";
import {
  applyBaselineFilters,
  initBaselines,
  onBaselinesViewChange,
  openBaselines,
  refreshBaselines,
  setFiltersListener,
} from "./baselines.js";
import { initRules, loadRules } from "./baseline-rules.js";
import { initStatistics, loadStatistics } from "./statistics.js";
import { initAssistant } from "./baseline-assistant.js";
import {
  initThresholdPanel,
  openBaselineThreshold,
  onThresholdViewChange,
  openChangeAllThreshold,
} from "./baseline-threshold.js";

// Each view is the element with id "<view>View". Zones & lines has no nav
// button of its own: it is opened from a camera, so Cameras stays marked.
const VIEWS = [
  "anomalies",
  "saved",
  "cameras",
  "zonesLines",
  "eventLog",
  "statistics",
  "baselines",
  "developer",
];
const NAV_FOR_VIEW = { zonesLines: "cameras" };

function showView(view) {
  const navView = NAV_FOR_VIEW[view] ?? view;
  document.querySelectorAll(".nav button[data-view]").forEach((btn) => {
    if (btn.dataset.view === navView) btn.setAttribute("aria-current", "true");
    else btn.removeAttribute("aria-current");
  });
  for (const name of VIEWS)
    document.getElementById(name + "View").hidden = name !== view;
}

// A camera's "Zones & lines" button opens its zones; leaving them goes back
// to that camera in Cameras. The open camera is in the URL, as
// /cameras?camera=<id>, so Back, Forward and a reload keep it (T3-17).
// "See all in Event log" under the open camera's live anomalies opens the
// Event log with that camera's anomalies, on any day.
initCameras(
  (id) => navigate("zonesLines", `camera=${encodeURIComponent(id)}`),
  (anomalyId) => openAnomalyDetail(anomalyId),
  (id, replace) => setCameraIdInUrl(id, globalThis, replace),
  (cameraId) => {
    navigate("eventLog");
    if (viewForPath(globalThis.location.pathname) !== "eventLog") return;
    void openEventLogWith({ camera_id: cameraId });
    document.scrollingElement.scrollTop = 0;
  },
);
initZonesLines(undefined, undefined, undefined, (id) =>
  navigate("cameras", id ? `camera=${encodeURIComponent(id)}` : ""),
);
initDeveloper();
// Baselines reloads each time it is shown: Part 2 may have recalculated.
// A row, or "Change all filtered", opens the threshold panel (T3-24); a
// saved change reloads the list and says that it applies from now.
initBaselines(openBaselineThreshold, openChangeAllThreshold);
// "Your rules" lists every rule that applies now; Show sets the filters
// to one, and a removed rule reloads Baselines too (T3-31).
initRules(
  (values) => void applyBaselineFilters(values),
  () => void refreshBaselines(),
);
setFiltersListener(() => void loadRules(0));
// "✦ Ask or change with AI" (T3-29): a confirmed change reloads the lists,
// and Show sets the filters.
void initAssistant(
  () => {
    void refreshBaselines();
    void loadRules();
  },
  (values) => void applyBaselineFilters(values),
);
initThresholdPanel(() => {
  void refreshBaselines();
  void loadRules();
});
// Saved reloads each time it is shown, so items saved elsewhere appear.
// A day summary's point opens it with savedFilters instead (T3-30), so the
// unfiltered list is not loaded first. Leaving a camera with unsaved zone
// changes asks first (T3-14).
let savedFilters = null;
// Opens or closes the detail panel to match the URL, after Back or Forward
// (T3-17).
function showDetailOfUrl() {
  const anomalyId = anomalyIdFromUrl();
  const eventId = eventIdFromUrl();
  const shown = shownDetail();
  if (anomalyId) {
    if (shown?.kind !== "anomaly" || shown.id !== anomalyId)
      void openAnomalyDetail(anomalyId);
  } else if (eventId) {
    if (shown?.kind !== "event" || shown.id !== eventId)
      void openEventDetail(eventId);
  } else if (shown) {
    closeAnomalyDetail();
  }
}
const navigate = initRouter(
  (requested, previousView, { popstate = false } = {}) => {
    // Zones & lines without a camera has no way in any more: show Cameras.
    let view = requested;
    if (view === "zonesLines" && !cameraIdFromUrl()) {
      globalThis.history.replaceState(globalThis.history.state, "", "/cameras");
      view = "cameras";
    }
    // Leaving the Event log, Saved or Baselines clears its filters and
    // page.
    onEventLogViewChange(view, previousView);
    onSavedViewChange(view, previousView);
    onBaselinesViewChange(view, previousView);
    onThresholdViewChange(view);
    resetZonesLines();
    resetDeveloper();
    showView(view);
    resetCameraView();
    // /cameras?camera=<id> opens that camera.
    const cameraId = view === "cameras" ? cameraIdFromUrl() : null;
    if (cameraId) openCamera(cameraId);
    if (view === "saved")
      void (savedFilters ? openSavedWith(savedFilters) : openSaved());
    if (view === "zonesLines") loadZonesLines();
    // Statistics shows the period and filters its URL holds (T3-35).
    if (view === "statistics") loadStatistics();
    if (view === "baselines") {
      openBaselines();
      // "Your rules" follows the cleared filters from its first page.
      void loadRules(0);
    }
    // Refreshes every 5 seconds while the Developer tab is shown.
    if (view === "developer") loadDeveloper();
    if (popstate) {
      if (view === "eventLog") void openEventLog();
      showDetailOfUrl();
    }
  },
  globalThis,
  confirmLeaveZonesLines,
  showDetailOfUrl,
);

// "See all in Event log" opens the log filtered to the start page's day,
// and its selected hour, unless leaving the start page is cancelled.
document.getElementById("seeAllEvents").addEventListener("click", () => {
  navigate("eventLog");
  if (viewForPath(globalThis.location.pathname) !== "eventLog") return;
  void openEventLogWith(shownDayFilters());
  document.scrollingElement.scrollTop = 0;
});

document.querySelector(".nav").addEventListener("click", (e) => {
  const btn = e.target.closest("button[data-view]");
  if (btn) navigate(btn.dataset.view);
});

initHeaderLinks(navigate);

// Camera image health (T1-19): the header's bell opens a
// camera in the Cameras view, unless leaving the current view is cancelled.
// When Cameras is already shown, the camera opens without navigate, which
// would add an entry for the overview first.
initHealthHeader((cameraId) => {
  const camerasView = document.getElementById("camerasView");
  if (camerasView.hidden) navigate("cameras");
  if (!camerasView.hidden) openCameraByCameraId(cameraId);
});
startHealthPolling();
// An event marked as normal, or as an anomaly again, moves between the
// anomaly lists and the normal events, so every list that shows it reloads.
function reloadAfterNormalChange() {
  void loadDay({ quiet: true });
  reloadCameraAnomalies();
  if (!document.getElementById("eventLogView").hidden) {
    void loadEventLogFilterOptions();
    void reloadEventLog();
  }
  if (!document.getElementById("savedView").hidden) {
    void loadSavedFilterOptions();
    void loadSaved();
  }
}
initAnomalyDetail(setAnomalyIdInUrl, setEventIdInUrl, reloadAfterNormalChange);
// A reload keeps the open detail panel: the URL names its anomaly or event.
const openAnomalyId = anomalyIdFromUrl();
const openEventId = eventIdFromUrl();
if (openAnomalyId) openAnomalyDetail(openAnomalyId);
else if (openEventId) openEventDetail(openEventId);
initEventLog(openAnomalyDetail, openEventDetail);
initFilterControls();
// The select filters open our own scrolling dropdown (T3-18).
enhanceFilterSelects();
onAnomalySelect(document.getElementById("anomalyList"), openAnomalyDetail);
// The star listeners sit on the lists, so pushed cards' stars work too.
initStars(document.getElementById("anomalyList"), onStarToggled);
initStars(document.getElementById("eventLogRows"), onStarToggled);
// The detail panel's star by the title works as a card's star, but
// offers no Undo while the panel is open: the panel covers it, and the star
// itself saves again. Decided when the answer comes, so a slow unsave whose
// panel has closed still offers it.
initStars(document.getElementById("detailPanel"), (star) =>
  onStarToggled(star, {
    withUndo: document.getElementById("detailPanel").hidden,
  }),
);
initSaved(openAnomalyDetail, openEventDetail);
initLiveStatus(document.getElementById("liveStatus"));
// The header's light or dark theme choice.
initThemeControl();
// The start page shows one day at a time (js/day-overview.js), with an AI
// summary whose points open the matching anomalies (T3-30).
initDaySummary((filters) => {
  const view = filters.view === "saved" ? "saved" : "eventLog";
  if (view === "saved") {
    savedFilters = filters;
    navigate(view);
    savedFilters = null;
  } else {
    navigate(view);
  }
  if (viewForPath(globalThis.location.pathname) !== view) return;
  if (view === "eventLog") void openEventLogWith(filters);
  document.scrollingElement.scrollTop = 0;
});
initDayOverview();
// "View these anomalies in the Event log" opens it with the Statistics
// view's period and filters (T3-35).
initStatistics((values) => {
  navigate("eventLog");
  if (viewForPath(globalThis.location.pathname) !== "eventLog") return;
  void openEventLogWith(values);
  document.scrollingElement.scrollTop = 0;
});
// One feed for the start page and the open camera's live list (T3-28).
// After a reconnect both are reloaded, since pushes were missed meanwhile.
connectAnomalyFeed(
  (anomaly) => {
    addLiveAnomaly(anomaly);
    addCameraAnomaly(anomaly);
  },
  () => {
    loadDay();
    reloadCameraAnomalies();
  },
);
