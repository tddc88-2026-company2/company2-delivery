// Saved page: the saved anomalies and saved normal events, newest
// first, one page at a time, with the Event log's filters (T3-20) and its
// Events shown toggle, which starts at All events here.
// Unsaving one here removes it and offers Undo for 5 seconds.
import { initPagePicker, pageCount, showPage } from "./page-picker.js";
import { getJson } from "./api.js";
import { onEventLogSelect } from "./anomaly-select.js";
import {
  anomalyFilterParams,
  applyFilters,
  clearFilters,
  listenToFilters,
  loadFilterOptions,
  NOT_APPLIED,
  ZONE_NOT_FOUND,
} from "./anomaly-filters.js";
import { pageLabel } from "./format.js";
import { itemTime } from "./event-log.js";
import { anomalyCard, normalEventCard } from "./render.js";
import {
  initStars,
  itemAttribute,
  setItemSaved,
  showStar,
  starItem,
} from "./star.js";

const SAVED_PAGE_SIZE = 50;
// How long Undo is offered after unsaving (U3-20-03).
export const UNDO_SECONDS = 5;

// The Saved page's filter controls (index.html).
const FILTER_IDS = {
  camera: "savedCamera",
  zone: "savedZone",
  eventType: "savedEventType",
  anomalyType: "savedAnomalyType",
  anomalyContext: "savedAnomalyContext",
  startDate: "savedStartDate",
  endDate: "savedEndDate",
  startTime: "savedStartTime",
  endTime: "savedEndTime",
};

// Saved's wording for why a link's filter was not applied. Saved
// lists saved anomalies and saved normal events; only anomalies
// have an anomaly type.
const SAVED_NOT_APPLIED = new Map([
  [ZONE_NOT_FOUND, "No saved anomalies or events in this zone."],
  [NOT_APPLIED.camera, "No saved anomalies or events for this camera."],
  [NOT_APPLIED.zone, "No saved anomalies or events in this zone."],
  [NOT_APPLIED.eventType, "No saved anomalies or events of this event type."],
  [NOT_APPLIED.anomalyType, "No saved anomalies of this type."],
]);

let savedPage = 0;
// Events shown, as in the Event log: every saved item (the default), or
// only the saved anomalies (false).
let showAllEvents = true;
let latestRequest = 0;
let latestOptionsRequest = 0;
// The anomaly or event that Undo saves again ({ kind, id }, see starItem
// in js/star.js), and its timer; one at a time.
let undo = null;

function element(id) {
  return document.getElementById(id);
}

// "12 saved · 1 page", or "3 saved match the filters · 1 page".
export function savedFoundText(total, filtered) {
  const pages = Math.max(1, Math.ceil(total / SAVED_PAGE_SIZE));
  const count = filtered
    ? `${total} saved ${total === 1 ? "matches" : "match"} the filters`
    : `${total} saved`;
  return `${count} · ${pages} ${pages === 1 ? "page" : "pages"}`;
}

// U3-20-06: Only values of saved anomalies and saved events are offered.
export function loadSavedFilterOptions() {
  const request = ++latestOptionsRequest;
  return loadFilterOptions(
    FILTER_IDS,
    "/anomalies/filter-options",
    { saved: "true" },
    () => request === latestOptionsRequest,
  );
}

export function isShowingAllSaved() {
  return showAllEvents;
}

// The list and its count: GET /events holds saved anomalies and saved
// normal events, GET /anomalies only the anomalies.
function listPath() {
  return showAllEvents ? "/events" : "/anomalies";
}

// [id, text for all events, text for anomalies only]
const MODE_TEXT = [
  ["savedEmptyTitle", "No saved anomalies or events.", "No saved anomalies."],
  [
    "savedNoMatchesTitle",
    "No saved anomalies or events match the filters.",
    "No saved anomalies match the filters.",
  ],
  [
    "savedErrorText",
    "Could not load saved anomalies and events.",
    "Could not load saved anomalies.",
  ],
];

function syncModeUi() {
  element("savedAllEvents")?.setAttribute?.(
    "aria-pressed",
    String(showAllEvents),
  );
  for (const [id, allText, anomalyText] of MODE_TEXT) {
    const node = element(id);
    if (node) node.textContent = showAllEvents ? allText : anomalyText;
  }
}

// Switching keeps the filters and starts at the first page.
export function setShowAllSaved(next) {
  showAllEvents = next;
  syncModeUi();
  return loadSaved(0);
}

function showValidation(message) {
  const validation = element("savedFilterValidation");
  if (!validation) return;
  validation.textContent = message;
  validation.hidden = !message;
}

function showOnly(shownId) {
  for (const id of ["savedEmpty", "savedNoMatches", "savedError"]) {
    const node = element(id);
    if (node) node.hidden = id !== shownId;
  }
}

function showFilterError(message) {
  ++latestRequest;
  showValidation(message);
  element("savedList").innerHTML = "";
  element("savedHead").hidden = true;
  element("savedPager").hidden = true;
  element("savedFound").hidden = true;
  showOnly(null);
}

// A saved anomaly shows when it was detected, as in the anomaly list
// (U3-05-02, 02-b); a saved normal event when it happened. The list is
// sorted by when the events happened (GET /events), which for most
// anomalies is the same minute.
export function savedCard(item) {
  return item.anomaly_id
    ? anomalyCard(item)
    : normalEventCard(item, itemTime(item, { events: true }));
}

// Called each time the page opens, so items saved elsewhere show up.
// U3-20-06 to U3-20-08: only the saved items that match every active
// filter, newest first (U3-20-02).
export async function loadSaved(page = savedPage) {
  const request = ++latestRequest;
  let filters;
  try {
    filters = anomalyFilterParams(FILTER_IDS);
    showValidation("");
  } catch (err) {
    showFilterError(err.message);
    return;
  }
  const params = new globalThis.URLSearchParams(filters);
  params.set("saved", "true");
  params.set("limit", String(SAVED_PAGE_SIZE + 1));
  params.set("offset", String(page * SAVED_PAGE_SIZE));
  let items;

  try {
    // One extra row tells whether there is a next page.
    items = await getJson(`${listPath()}?${params}`);
  } catch (err) {
    if (request !== latestRequest) return;

    console.warn("Failed to load saved items", err);
    element("savedList").innerHTML = "";
    element("savedHead").hidden = true;
    element("savedPager").hidden = true;
    // No count next to "Could not load…", as on the filter error.
    const found = element("savedFound");
    if (found) found.hidden = true;
    showOnly("savedError");
    return;
  }

  // An older response must not replace the latest one.
  if (request !== latestRequest) return;

  // Unsaving the only item on the last page leaves that page empty.
  if (items.length === 0 && page > 0) {
    await loadSaved(page - 1);
    return;
  }

  savedPage = page;
  const isEmpty = items.length === 0;
  const filtered = filters.size > 0;

  element("savedList").innerHTML = items
    .slice(0, SAVED_PAGE_SIZE)
    .map(savedCard)
    .join("");
  element("savedHead").hidden = isEmpty;
  element("savedPager").hidden = isEmpty;
  // An empty filtered result is not the same as nothing saved.
  showOnly(isEmpty ? (filtered ? "savedNoMatches" : "savedEmpty") : null);

  element("savedPageLabel").textContent = pageLabel(
    page,
    null,
    SAVED_PAGE_SIZE,
  );
  showPage("saved", page, null);
  element("savedPrev").disabled = page === 0;
  element("savedNext").disabled = items.length <= SAVED_PAGE_SIZE;
  const found = element("savedFound");
  if (found && isEmpty) found.hidden = true;
  if (!isEmpty) void loadTotal(request, page, filters);
}

// How many match, for "Page 1 of 3". Loaded after the list, so the list
// never waits for it; a failed count only leaves out "of 3".
async function loadTotal(request, page, filters) {
  const params = new globalThis.URLSearchParams(filters);
  params.set("saved", "true");
  let total;
  try {
    total = (await getJson(`${listPath()}/count?${params}`))?.total;
  } catch (err) {
    console.warn("Failed to count saved items", err);
    return;
  }
  if (request !== latestRequest || typeof total !== "number") return;
  element("savedPageLabel").textContent = pageLabel(
    page,
    total,
    SAVED_PAGE_SIZE,
  );
  showPage("saved", page, pageCount(total, SAVED_PAGE_SIZE));
  const found = element("savedFound");
  if (found) {
    found.textContent = savedFoundText(total, filters.size > 0);
    found.hidden = false;
  }
}

// U3-20-08: Clear all shows every saved item again.
export function clearSavedFilters() {
  clearFilters(FILTER_IDS);
  showValidation("");
  void loadSavedFilterOptions();
  return loadSaved(0);
}

// Leaving Saved clears its filters and goes back to the first page, as
// leaving the Event log does. Nothing loads until Saved is
// opened again; a link that opens it filtered, such as a day summary's
// point, sets its filters after this (openSavedWith).
export function onSavedViewChange(view, previousView) {
  if (previousView !== "saved" || view === "saved") return;
  clearFilters(FILTER_IDS);
  showAllEvents = true;
  syncModeUi();
  showValidation("");
  ++latestRequest;
  ++latestOptionsRequest;
  savedPage = 0;
}

// ---------- Undo (U3-20-03 to U3-20-05) ----------

function hideUndo() {
  if (undo) globalThis.clearTimeout(undo.timer);
  undo = null;
  const toast = element("savedUndo");
  if (toast) toast.hidden = true;
}

function startUndoTimer(ms) {
  undo.started = Date.now();
  undo.left = ms;
  undo.timer = globalThis.setTimeout(hideUndo, ms);
}

// U3-20-03: Offer Undo for item ({ kind, id }) for 5 seconds. A newer
// unsave replaces it, and the earlier item stays unsaved.
export function offerUndo(item) {
  if (!element("savedUndo")) return;
  if (undo) globalThis.clearTimeout(undo.timer);
  undo = { item, paused: false };
  element("savedUndoText").textContent = "Removed from Saved.";
  element("savedUndo").hidden = false;
  startUndoTimer(UNDO_SECONDS * 1000);
}

// The time stops while the user points at or focuses the Undo option, so
// keyboard and screen-reader users can reach it in time.
function pauseUndo() {
  if (!undo || undo.paused) return;
  globalThis.clearTimeout(undo.timer);
  undo.left -= Date.now() - undo.started;
  undo.paused = true;
}

function resumeUndo() {
  if (!undo || !undo.paused) return;
  undo.paused = false;
  startUndoTimer(Math.max(undo.left, 1000));
}

// U3-20-04: Save the item again; it comes back in its place.
export async function undoUnsave() {
  if (!undo) return;
  const { item } = undo;
  const attribute = itemAttribute(item);
  globalThis.clearTimeout(undo.timer);
  try {
    await setItemSaved(item, true);
  } catch (err) {
    console.warn(`Failed to save the ${item.kind} again`, err);
    // Undo stays offered, so the user can try again.
    element("savedUndoText").textContent = "Could not save it again.";
    undo.paused = false;
    startUndoTimer(UNDO_SECONDS * 1000);
    return;
  }
  hideUndo();
  document
    .querySelectorAll(`.star[${attribute}]`)
    .forEach((star) => showStar(star, true));
  void loadSavedFilterOptions();
  await loadSaved();
  element("savedList").querySelector(`.star[${attribute}]`)?.focus();
}

// A keyboard user keeps their place: focus goes to the star now where the
// removed one was, or somewhere useful when no stars are left.
function refocusSaved(index) {
  const stars = element("savedList").querySelectorAll(".star");
  const target =
    stars[Math.min(index, stars.length - 1)] ??
    (element("savedError").hidden
      ? document.querySelector('.nav button[data-view="saved"]')
      : element("savedRetry"));
  target.focus();
}

// After a successful star click in any list. withUndo: false for the detail
// panel's star while the panel is open: it covers Undo, and the star
// itself saves again.
export async function onStarToggled(star, { withUndo = true } = {}) {
  const saved = star.getAttribute("aria-pressed") === "true";
  const item = starItem(star);
  const attribute = itemAttribute(item);

  // The same item may be in several lists; all its stars must agree.
  document
    .querySelectorAll(`.star[${attribute}]`)
    .forEach((other) => showStar(other, saved));

  if (saved) {
    // Saved again by the detail panel's star over the Saved page:
    // its Undo has nothing left to undo, and the list shows it again.
    if (undo && itemAttribute(undo.item) === attribute) hideUndo();
    if (element("savedView").hidden) return;
    void loadSavedFilterOptions();
    await loadSaved();
    return;
  }

  const list = element("savedList");
  const card = list.querySelector(`.card[${attribute}]`);
  // Undo is only offered on the Saved page: the item
  // was listed there and the page is shown.
  const onSavedPage = Boolean(card) && !element("savedView").hidden;
  const index =
    document.activeElement === star
      ? [...list.querySelectorAll(".star")].indexOf(star)
      : -1;

  card?.remove();

  if (element("savedView").hidden) return;
  // Without an Undo of its own, a newer unsave still ends the earlier one,
  // which would otherwise save the wrong item (U3-20-03, 03-c), also
  // when the panel shows an item not listed on this page.
  if (!withUndo) hideUndo();
  else if (onSavedPage) offerUndo(item);

  // U3-20-06: a value whose last saved item this was is no longer offered.
  void loadSavedFilterOptions();
  // The next page's first item moves up into the free place.
  await loadSaved();

  // Leave focus alone if the user has moved on during the reload.
  if (index >= 0 && document.activeElement === document.body) {
    refocusSaved(index);
  }
}

// onSelect(anomalyId) is called when an anomaly's card is selected, and
// onSelectEvent(eventId) when a normal event's card is.
export function initSaved(onSelect, onSelectEvent = () => {}) {
  const list = element("savedList");
  onEventLogSelect(list, onSelect, onSelectEvent);
  initStars(list, onStarToggled);

  element("savedPrev").addEventListener("click", () =>
    loadSaved(savedPage - 1),
  );
  element("savedNext").addEventListener("click", () =>
    loadSaved(savedPage + 1),
  );
  element("savedRetry").addEventListener("click", () => loadSaved());
  // U3-19-04: go straight to a page.
  initPagePicker("saved", (page) => loadSaved(page));

  // A new filter combination always begins at the first page.
  listenToFilters(
    FILTER_IDS,
    loadSavedFilterOptions,
    () => loadSaved(0),
    showValidation,
  );
  element("savedClearFilters")?.addEventListener("click", clearSavedFilters);
  showAllEvents = true;
  syncModeUi();
  element("savedAllEvents")?.addEventListener("click", () =>
    setShowAllSaved(!showAllEvents),
  );

  const toast = element("savedUndo");
  if (toast) {
    element("savedUndoButton").addEventListener("click", () => {
      void undoUnsave();
    });
    toast.addEventListener("mouseenter", pauseUndo);
    toast.addEventListener("mouseleave", resumeUndo);
    toast.addEventListener("focusin", pauseUndo);
    toast.addEventListener("focusout", resumeUndo);
  }
}

// Opening the page reloads the options too: items may have been saved
// elsewhere since.
export function openSaved() {
  void loadSavedFilterOptions();
  return loadSaved();
}

// Opens the saved items that match values, such as a day summary's
// point (T3-30); see applyFilters in js/anomaly-filters.js.
export async function openSavedWith(values) {
  ++latestRequest;
  try {
    const applied = await applyFilters(
      FILTER_IDS,
      values,
      loadSavedFilterOptions,
    );
    if (!applied) return;
  } catch (err) {
    showFilterError(SAVED_NOT_APPLIED.get(err.message) ?? err.message);
    return;
  }
  showValidation("");
  return loadSaved(0);
}
