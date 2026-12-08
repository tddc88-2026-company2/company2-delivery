import { initPagePicker, pageCount, showPage } from "./page-picker.js";
import { getJson } from "./api.js";
import { onEventLogSelect } from "./anomaly-select.js";
import {
  anomalyFilterParams,
  applyFilters,
  clearFilters,
  listenToFilters,
  loadFilterOptions,
} from "./anomaly-filters.js";
import {
  dayHeading,
  hourCountText,
  stockholmDate,
  stockholmHour,
} from "./day-view.js";
import {
  anomalyTypeLabel,
  esc,
  foundText,
  pageLabel,
  twoDigits,
} from "./format.js";
import { anomalyCard, normalEventCard } from "./render.js";

const EVENT_LOG_PAGE_SIZE = 50;
let eventLogPage = 0;
let latestRequest = 0;
let latestOptionsRequest = 0;
let showAllEvents = false;
let resetOnOpen = false;

export function isShowingAllEvents() {
  return showAllEvents;
}

// The Event log's filter controls (index.html); js/anomaly-filters.js
// reads them.
const FILTER_IDS = {
  camera: "eventLogCamera",
  zone: "eventLogZone",
  eventType: "eventLogEventType",
  anomalyType: "eventLogAnomalyType",
  anomalyContext: "eventLogAnomalyContext",
  startDate: "eventLogStartDate",
  endDate: "eventLogEndDate",
  startTime: "eventLogStartTime",
  endTime: "eventLogEndTime",
};

function element(id) {
  return document.getElementById(id);
}

// refresh asks the backend to read the options again instead of reusing
// them for up to a minute, as a link does (see applyFilters).
export function loadEventLogFilterOptions(refresh = false) {
  const request = ++latestOptionsRequest;
  return loadFilterOptions(
    FILTER_IDS,
    showAllEvents ? "/events/filter-options" : "/anomalies/filter-options",
    refresh ? { refresh: "true" } : {},
    () => request === latestOptionsRequest,
  );
}

// U3-04-04: Combine all active controls into API query parameters.
export function eventLogFilterParams() {
  return anomalyFilterParams(FILTER_IDS);
}

function showValidation(message) {
  const validation = element("eventLogFilterValidation");
  if (!validation) return;

  validation.textContent = message;
  validation.hidden = !message;
}

function hasActiveFilters(params) {
  return [...params.keys()].length > 0;
}

// When an item happened, by the field its list is sorted by: GET /events
// sorts by when an event occurred, GET /anomalies by when an anomaly was
// detected. The hour groups and the cards' times use the same field, so
// an hour is never split in two and a card's time matches its heading.
// events: the list holds all events, not only anomalies.
export function itemTime(a, { events = false } = {}) {
  return events
    ? (a.occurred_at ?? a.detected_at ?? a.event_end ?? a.event_start)
    : (a.detected_at ?? a.occurred_at);
}

// Anomalies and normal events use the same event classification.
// Anomaly-specific headlines still explain what happened.
export function eventLogCard(a, { events = false } = {}) {
  const at = itemTime(a, { events });

  if (!a.anomaly_id) return normalEventCard(a, at);

  return anomalyCard(a, {
    details: [
      a.event_type || anomalyTypeLabel(a.anomaly_type, a.anomaly_type_name),
    ],
    at,
  });
}

// The items per Stockholm day and hour, in the order the API lists them
// (newest first), so a group never splits a page's order.
export function hourGroups(items, { events = false } = {}) {
  const groups = [];
  for (const item of items) {
    const moment = new Date(itemTime(item, { events }));
    const date = stockholmDate(moment);
    const hour = stockholmHour(moment);
    const last = groups.at(-1);
    if (last && last.date === date && last.hour === hour) last.items.push(item);
    else groups.push({ date, hour, items: [item] });
  }
  return groups;
}

// The hours that may go on beyond the page: the first one on a
// later page, and the last one when the next page starts in the same
// hour. next is the next page's first row, which the list loads with this
// page (it asks for one row more than a page holds). The list is sorted by
// the time the hours are taken from, so every other hour is whole.
export function cutHours(groups, { page, next = null, events = false }) {
  const cut = new Set();
  if (page > 0 && groups.length) cut.add(groups[0]);
  const last = groups.at(-1);
  if (next && last) {
    const [after] = hourGroups([next], { events });
    if (after.date === last.date && after.hour === last.hour) cut.add(last);
  }
  return [...cut];
}

// The page's items per hour, with headings like the start page's.
// When the page spans more than one day, each heading also has its date.
// events: the list holds all events, not only anomalies.
// cut: the groups from cutHours. Their headings say they count only this
// page until showHourTotal gives the whole hour's count.
export function eventLogListHtml(items, { events = false, cut = [] } = {}) {
  const groups = hourGroups(items, { events });
  const severalDays = new Set(groups.map((g) => g.date)).size > 1;
  const isCut = (g) => cut.some((c) => c.date === g.date && c.hour === g.hour);
  return groups
    .map((g) => {
      const { weekday, day } = dayHeading(g.date);
      const date = severalDays
        ? `<span class="hour-date">${esc(`${weekday.slice(0, 3)} ${day}`)}</span>`
        : "";
      const listed = hourCountText(g.items.length, { events });
      const count = isCut(g) ? `${listed} on this page` : listed;
      return `<section class="hour-group open" data-date="${g.date}" data-hour="${g.hour}">
        <h3 class="hour-head hour-label"><b>${twoDigits(g.hour)}:00</b>${date}<span class="hour-count">${count}</span></h3>
        <div class="cardlist hour-cards">${g.items.map((item) => eventLogCard(item, { events })).join("")}</div>
      </section>`;
    })
    .join("");
}

function showFilterError(message) {
  ++latestRequest;
  showValidation(message);
  element("eventLogRows").innerHTML = "";
  for (const id of [
    "eventLogTable",
    "eventLogEmpty",
    "eventLogNoMatches",
    "eventLogError",
    "eventLogPager",
    "eventLogFound",
  ]) {
    const node = element(id);
    if (node) node.hidden = true;
  }
}

// Reloads the shown page, as after an event is marked as normal.
export function reloadEventLog() {
  return loadEventLog(eventLogPage);
}

export async function loadEventLog(page) {
  const rows = element("eventLogRows");
  const empty = element("eventLogEmpty");
  const noMatches = element("eventLogNoMatches");
  const error = element("eventLogError");
  const table = element("eventLogTable");
  const pager = element("eventLogPager");

  const request = ++latestRequest;
  // The mode the list is asked in. A switch to All events changes
  // showAllEvents at once but starts its own load only after the filter
  // options, so this load can still answer after the switch. Its
  // list, total and hour headings keep the mode it was asked in.
  const events = showAllEvents;

  let filters;

  try {
    filters = eventLogFilterParams();
    showValidation("");
  } catch (err) {
    if (request !== latestRequest) return;

    showFilterError(err.message);
    return;
  }

  const params = new globalThis.URLSearchParams({
    limit: String(EVENT_LOG_PAGE_SIZE + 1),
    offset: String(page * EVENT_LOG_PAGE_SIZE),
  });

  for (const [key, value] of filters) {
    params.set(key, value);
  }

  let anomalies;

  try {
    const listEndpoint = events ? "/events" : "/anomalies";
    anomalies = await getJson(`${listEndpoint}?${params}`);
  } catch (err) {
    if (request !== latestRequest) return;

    console.warn("Failed to load event log", err);
    rows.innerHTML = "";
    table.hidden = true;
    empty.hidden = true;
    if (noMatches) noMatches.hidden = true;
    error.hidden = false;
    pager.hidden = true;
    // No count next to "Could not load…", as on the filter error.
    showFound(null);
    return;
  }

  // An older response must not replace the latest filtered results.
  if (request !== latestRequest) return;

  eventLogPage = page;

  const shown = anomalies.slice(0, EVENT_LOG_PAGE_SIZE);
  const isEmpty = shown.length === 0;
  const filtered = hasActiveFilters(filters);
  const cut = cutHours(hourGroups(shown, { events }), {
    page,
    next: anomalies[EVENT_LOG_PAGE_SIZE],
    events,
  });

  rows.innerHTML = eventLogListHtml(shown, { events, cut });
  table.hidden = isEmpty;

  // Distinguish an empty database from an empty filtered result.
  empty.hidden = !isEmpty || filtered;
  if (noMatches) {
    noMatches.hidden = !isEmpty || !filtered;
  }

  // Preserve the pager on empty later pages.
  pager.hidden = isEmpty && page === 0;
  error.hidden = true;

  element("eventLogPageLabel").textContent = pageLabel(
    page,
    null,
    EVENT_LOG_PAGE_SIZE,
  );
  showPage("eventLog", page, null);
  element("eventLogPrev").disabled = page === 0;
  element("eventLogNext").disabled = anomalies.length <= EVENT_LOG_PAGE_SIZE;
  showFound(null);
  void loadTotal(request, page, filters, { events, filtered });
  if (cut.length) void loadHourTotals(request, cut, filters, events);
}

// The whole hour's count for each hour cut by the page, from the
// hourly counts of its date with the same filters as the list: "50 of
// 600 anomalies". Loaded after the list, like the total; until then, or
// if its date's count fails, the heading says "50 anomalies on this page".
// Each date stands alone: its headings change as soon as its own answer
// arrives, so a slow or failed date never holds back the other.
// events is the mode the list was asked in (see loadEventLog).
async function loadHourTotals(request, cut, filters, events) {
  const dates = [...new Set(cut.map((g) => g.date))];
  await Promise.all(
    dates.map(async (date) => {
      const query = new globalThis.URLSearchParams(filters);
      query.set("date", date);
      let hours;
      try {
        hours = await getJson(
          `${events ? "/events" : "/anomalies"}/hourly-counts?${query}`,
        );
      } catch (err) {
        console.warn("Failed to count the event log's hours", err);
        return;
      }
      if (request !== latestRequest || !Array.isArray(hours)) return;
      for (const g of cut.filter((c) => c.date === date)) {
        const total = hours.find((h) => h.hour === g.hour)?.count;
        if (typeof total === "number") showHourTotal(g, total, events);
      }
    }),
  );
}

function showHourTotal({ date, hour, items }, total, events) {
  const counts = element("eventLogRows").querySelectorAll(
    `.hour-group[data-date="${date}"][data-hour="${hour}"] .hour-count`,
  );
  for (const count of counts)
    count.textContent = hourCountText(items.length, { total, events });
}

function showFound(text) {
  const found = element("eventLogFound");
  if (!found) return;
  found.textContent = text ?? "";
  found.hidden = !text;
}

// The total for the same filters, on all pages: "Page 1 of 3" and how many
// were found. Loaded after the list, so the list never waits for it; a
// failed count only leaves the total out. events is the mode the list was
// asked in (see loadEventLog).
async function loadTotal(request, page, filters, { events, filtered }) {
  let total;
  try {
    total = (
      await getJson(
        `${events ? "/events/count" : "/anomalies/count"}?${filters}`,
      )
    )?.total;
  } catch (err) {
    console.warn("Failed to count the event log", err);
    return;
  }
  if (request !== latestRequest || typeof total !== "number") return;
  element("eventLogPageLabel").textContent = pageLabel(
    page,
    total,
    EVENT_LOG_PAGE_SIZE,
  );
  showPage("eventLog", page, pageCount(total, EVENT_LOG_PAGE_SIZE));
  showFound(foundText(total, { events, filtered }));
}

function reloadAfterFilterChange() {
  // A new filter combination always begins at the first page.
  return loadEventLog(0);
}

export function onEventLogViewChange(view, previousView) {
  if (previousView !== "eventLog" || view === "eventLog") return;
  clearFilters(FILTER_IDS);
  showValidation("");
  ++latestRequest;
  ++latestOptionsRequest;
  resetOnOpen = true;
}

function clearEventLogFilters() {
  clearFilters(FILTER_IDS);
  // Without selections, every option is offered again.
  void loadEventLogFilterOptions();

  showValidation("");
  return loadEventLog(0);
}

function initEventLogFilters() {
  listenToFilters(
    FILTER_IDS,
    loadEventLogFilterOptions,
    reloadAfterFilterChange,
    showValidation,
  );

  element("eventLogClearFilters")?.addEventListener(
    "click",
    clearEventLogFilters,
  );

  // Filter options are independent of the initial anomaly request.
  void loadEventLogFilterOptions();
}

const MODE_TEXT = [
  ["eventLogListTitle", "All events", "Anomalies"],
  ["eventLogEmptyTitle", "No events found.", "No anomalies found."],
  [
    "eventLogNoMatchesTitle",
    "No events match the filters.",
    "No anomalies match the filters.",
  ],
  ["eventLogErrorText", "Could not load events.", "Could not load anomalies."],
];

function syncModeUi() {
  element("eventLogAllEvents")?.setAttribute?.(
    "aria-pressed",
    String(showAllEvents),
  );
  for (const [id, allText, anomalyText] of MODE_TEXT) {
    const node = element(id);
    if (node) node.textContent = showAllEvents ? allText : anomalyText;
  }
  const emptyHint = element("eventLogEmptyHint");
  if (emptyHint) emptyHint.hidden = showAllEvents;
}

async function setShowAllEvents(next, reloadOptions = false) {
  const changed = showAllEvents !== next;
  showAllEvents = next;
  if (changed && next) {
    const anomalyType = element(FILTER_IDS.anomalyType);
    if (anomalyType) anomalyType.value = "";
  }
  syncModeUi();
  if (changed || reloadOptions) {
    await loadEventLogFilterOptions();
  }
  return loadEventLog(0);
}

export function openEventLog() {
  const reloadOptions = resetOnOpen;
  resetOnOpen = false;
  return setShowAllEvents(false, reloadOptions);
}

// Opens the anomalies that match values, such as a day summary's point
// (T3-30); see applyFilters in js/anomaly-filters.js.
export async function openEventLogWith(values) {
  ++latestRequest;
  resetOnOpen = false;
  showAllEvents = false;
  syncModeUi();
  try {
    const applied = await applyFilters(
      FILTER_IDS,
      values,
      loadEventLogFilterOptions,
    );
    if (!applied) return;
  } catch (err) {
    showFilterError(err.message);
    return;
  }
  showValidation("");
  return loadEventLog(0);
}

// The event log does not update live. Refresh reloads the current page
// while preserving the active mode.
function refreshEventLog() {
  return loadEventLog(eventLogPage);
}

// onSelect(anomalyId) is called when an anomaly row is selected;
// onSelectEvent(eventId) when a non-anomaly event row is selected.
export function initEventLog(onSelect = () => {}, onSelectEvent = () => {}) {
  resetOnOpen = false;
  showAllEvents = false;
  syncModeUi();
  const rows = element("eventLogRows");
  onEventLogSelect(rows, onSelect, onSelectEvent);

  element("eventLogPrev").addEventListener("click", () =>
    loadEventLog(eventLogPage - 1),
  );

  element("eventLogNext").addEventListener("click", () =>
    loadEventLog(eventLogPage + 1),
  );

  element("eventLogRetry").addEventListener("click", () =>
    loadEventLog(eventLogPage),
  );

  element("eventLogAllEvents")?.addEventListener("click", () =>
    setShowAllEvents(!showAllEvents),
  );

  element("eventLogRefresh").addEventListener("click", refreshEventLog);

  // U3-19-04: go straight to a page.
  initPagePicker("eventLog", (page) => loadEventLog(page));

  // Opening the log always starts in Anomalies only mode (U3-26-04).
  // "See all in Event log" on the start page opens it through
  // openEventLogWith instead, with the shown day.
  document
    .querySelector('.nav button[data-view="eventLog"]')
    .addEventListener("click", openEventLog);

  initEventLogFilters();

  return loadEventLog(0);
}
