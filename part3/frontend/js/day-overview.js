// Start page: one day at a time. Fetches the chosen day's anomalies
// and shows the day's numbers, a bar per hour and the anomalies grouped
// per hour. The helpers in js/day-view.js do the work that needs no DOM.
import { getJson } from "./api.js";
import { showSummaryDay } from "./day-summary.js";
import { highlight } from "./live-anomalies.js";
import {
  addDays,
  DAY_LIMIT,
  dayHeading,
  dayListHtml,
  dayLogFilters,
  dayQuery,
  followedDay,
  groupByHour,
  hourBounds,
  hourAxisHtml,
  hourBarsHtml,
  hourCounts,
  hourFilterText,
  hourIsIncomplete,
  hourStacks,
  isOnDay,
  SEVERITIES,
  severityCounts,
  splitHtml,
  stockholmDate,
  stockholmHour,
  summedSeverityCounts,
  visibleGroups,
} from "./day-view.js";

const element = (id) => document.getElementById(id);

const state = {
  date: stockholmDate(),
  anomalies: [],
  // Set when the day has more anomalies than one request lists.
  truncated: null,
  // Hours the user opened (true) or folded (false) on this day.
  toggled: new Map(),
  // The hour whose bar was clicked: only its anomalies are listed.
  selectedHour: null,
  // The hour whose own anomalies were last fetched on this day, and the
  // hour whose fetch failed.
  fetchedHour: null,
  failedHour: null,
  loaded: false,
  // Set when the last load of the shown day failed; cleared when one
  // succeeds. The day then loads again by itself.
  failed: false,
};

// Only the latest request may fill the page, so a slow answer for a day
// the user has left never replaces the current one.
let latestRequest = 0;

// Buffer live anomalies while the day's data is loading.
let pendingLoad = null;

// Coalesce count refreshes for the currently loaded day.
let totalsRefresh = null;

// Today and the hour as last seen, so a page left open on today moves on
// to the next day after midnight and its bars mark the current hour.
const CLOCK_MS = 60000;
let lastToday = stockholmDate();
let lastHour = stockholmHour(new Date());

const isToday = () => state.date === stockholmDate();

// "See all in Event log" opens the shown day, or its selected hour.
export const shownDayFilters = () =>
  dayLogFilters(state.date, state.selectedHour);

// The star of an anomaly can change in any list (js/saved.js keeps them
// in step); the cards are rebuilt from state, so state takes it over.
function keepStars() {
  const saved = new Map();
  for (const star of element("anomalyList").querySelectorAll(".star")) {
    saved.set(star.dataset.anomalyId, star.getAttribute("aria-pressed"));
  }
  for (const a of state.anomalies) {
    if (saved.has(a.anomaly_id)) a.saved = saved.get(a.anomaly_id) === "true";
  }
}

function renderHeading() {
  const { weekday, day } = dayHeading(state.date);
  element("dayWeekday").textContent = isToday() ? `Today, ${weekday}` : weekday;
  element("dayDate").textContent = day;
  // After a failed load, today can be chosen again to reload it.
  element("dayNext").disabled = isToday() && !state.failed;
  element("dayToday").disabled = isToday() && !state.failed;
}

function renderNumbers() {
  // Until the day is loaded, no numbers of another day or of a failed
  // load are shown: "–", no split and empty bars, or none after a
  // failure.
  if (!state.loaded) {
    element("dayTotal").textContent = "–";
    element("dayTotalLabel").textContent = "anomalies";
    element("daySplit").innerHTML = "";
    element("dayNote").textContent = "";
    element("dayNote").hidden = true;
    element("dayBars").innerHTML = state.failed
      ? ""
      : hourBarsHtml(hourStacks([]));
    return;
  }
  const counts = severityCounts(state.anomalies);
  const total = state.truncated?.total ?? counts.total;
  element("dayTotal").textContent = String(total);
  element("dayTotalLabel").textContent = total === 1 ? "anomaly" : "anomalies";
  // The split above the bars, also their colour key. A day the list holds
  // whole is split by its anomalies. A longer day is split by the sum of
  // its hours' counts, the same counts as its bars, and has no
  // split when those do not make up its total. A day without anomalies
  // has none.
  const split = state.truncated
    ? summedSeverityCounts(state.truncated)
    : counts.total
      ? counts
      : null;
  element("daySplit").innerHTML = split ? splitHtml(split) : "";
  const note = element("dayNote");
  note.textContent = state.truncated
    ? `The list shows the newest ${DAY_LIMIT}.`
    : "";
  note.hidden = !state.truncated;
  element("dayBars").innerHTML = hourBarsHtml(
    state.truncated?.hours ?? hourStacks(state.anomalies),
    {
      currentHour: isToday() ? stockholmHour(new Date()) : null,
      selectedHour: state.selectedHour,
    },
  );
}

function renderList() {
  keepStars();
  const has = state.anomalies.length > 0;
  const hour = state.selectedHour;
  // The selected hour is always open.
  const toggled =
    hour === null ? state.toggled : new Map([...state.toggled, [hour, true]]);
  element("anomalyList").innerHTML = dayListHtml(
    visibleGroups(groupByHour(state.anomalies), hour),
    toggled,
    state.truncated?.hours,
  );
  const filter = element("dayHourFilter");
  filter.hidden = hour === null;
  if (hour !== null) {
    // Once the hour's own anomalies are fetched, say if some are still
    // missing; before that, the fetch may still bring them.
    const cut =
      state.truncated && state.fetchedHour === hour
        ? hourCounts(state.anomalies, state.truncated.hours, hour)
        : null;
    element("dayHourFilterText").textContent = hourFilterText(hour, cut, {
      failed: state.failedHour === hour,
    });
  }
  // Only a loaded day is said to be empty, whoever renders the list
  // while a day loads.
  element("emptyState").hidden = has || !state.loaded;
  element("seeAllEventsLink").hidden = !has;
}

function render() {
  renderHeading();
  renderNumbers();
  renderList();
}

// Use one authoritative response for both daily and hourly totals. Each
// hour also has its anomalies per severity, counted over all of them,
// so its bar keeps its colours beyond the listed ones.
async function fetchTotals(date) {
  const counts = await getJson(`/anomalies/hourly-counts?date=${date}`);
  const hours = counts.map(({ hour, count, high, medium, low }) => ({
    hour,
    total: count,
    high,
    medium,
    low,
  }));

  return {
    total: hours.reduce((sum, hour) => sum + hour.total, 0),
    hours,
  };
}

// The totals cannot be lower than the unique anomalies already listed,
// in all and per severity. This provides an immediate, safe lower bound
// while a refresh is pending.
function applyCountLowerBounds(totals, anomalies) {
  const listed = hourStacks(anomalies);
  const hours = totals.hours.map((counted) => {
    const hour = { hour: counted.hour };
    for (const s of SEVERITIES) {
      hour[s] = Math.max(counted[s] || 0, listed[counted.hour][s]);
    }
    hour.total = Math.max(
      counted.total,
      listed[counted.hour].total,
      hour.high + hour.medium + hour.low,
    );
    return hour;
  });

  return {
    total: hours.reduce((sum, hour) => sum + hour.total, 0),
    hours,
  };
}

// Whether two per-hour totals would draw different bars or headings.
function totalsDiffer(hours, previous) {
  return hours.some((hour) => {
    const before = previous.find((h) => h.hour === hour.hour);
    return ["total", ...SEVERITIES].some((key) => hour[key] !== before?.[key]);
  });
}

// A pushed anomaly may already be included in the database's totals.
// Refresh those totals rather than blindly incrementing them.
function refreshLiveTotals() {
  const request = latestRequest;

  if (totalsRefresh?.request === request) {
    totalsRefresh.dirty = true;
    return totalsRefresh.promise;
  }

  const refresh = { request, dirty: true, promise: null };
  totalsRefresh = refresh;
  refresh.promise = runTotalsRefresh(refresh, state.date);

  return refresh.promise;
}

async function runTotalsRefresh(refresh, date) {
  try {
    while (refresh.dirty && refresh.request === latestRequest) {
      refresh.dirty = false;

      try {
        const totals = await fetchTotals(date);

        if (refresh.request !== latestRequest) return;

        const updated = applyCountLowerBounds(totals, state.anomalies);

        const changed = totalsDiffer(updated.hours, state.truncated.hours);

        state.truncated = updated;

        if (changed) {
          renderNumbers();
          renderList();
        }
      } catch (err) {
        if (refresh.request !== latestRequest) return;

        console.warn("Failed to refresh anomaly totals of", date, err);
      }
    }
  } finally {
    if (totalsRefresh === refresh) totalsRefresh = null;
  }
}

// Loads the chosen day. Also called after the live feed reconnects, since
// anomalies stored in between were not pushed. A quiet load keeps the
// error of a failed load shown until it succeeds.
export async function loadDay({ quiet = false } = {}) {
  followToday();

  const request = ++latestRequest;
  const date = state.date;
  const pending = new Map();

  pendingLoad = pending;

  renderHeading();
  renderNumbers();
  element("dayOverview").setAttribute("aria-busy", "true");
  void showSummaryDay(date, isToday());
  if (!quiet) element("anomalyError").hidden = true;

  try {
    const query = dayQuery(date);
    const anomalies = await getJson(`/anomalies?${query}`);
    const truncated =
      anomalies.length >= DAY_LIMIT ? await fetchTotals(date) : null;

    if (request !== latestRequest) return;

    // Retain live anomalies received during loading, without duplicates.
    const shown = new Set(anomalies.map((a) => a.anomaly_id));
    let addedLiveAnomaly = false;

    for (const anomaly of pending.values()) {
      if (!shown.has(anomaly.anomaly_id)) {
        anomalies.push(anomaly);
        shown.add(anomaly.anomaly_id);
        addedLiveAnomaly = true;
      }
    }

    pendingLoad = null;
    state.anomalies = anomalies;
    state.truncated = truncated
      ? applyCountLowerBounds(truncated, anomalies)
      : null;

    // A reload replaces what an hour's own fetch brought.
    state.fetchedHour = null;
    state.failedHour = null;
    state.loaded = true;
    state.failed = false;

    element("dayOverview").setAttribute("aria-busy", "false");
    element("anomalyError").hidden = true;
    render();
    completeSelectedHour();

    if (truncated && addedLiveAnomaly) {
      await refreshLiveTotals();
    }
  } catch (err) {
    if (request !== latestRequest) return;

    pendingLoad = null;
    console.warn("Failed to load anomalies of", date, err);
    state.anomalies = [];
    state.truncated = null;
    state.loaded = false;
    state.failed = true;

    element("dayOverview").setAttribute("aria-busy", "false");
    render();

    element("emptyState").hidden = true;
    element("anomalyError").hidden = false;
  }
}

// A page on today follows the date past midnight. Returns whether the
// shown day changed.
function followToday() {
  const today = stockholmDate();
  const next = followedDay(state.date, lastToday, today);
  lastToday = today;
  if (next === state.date) return false;
  resetDay(next);
  return true;
}

function resetDay(date) {
  state.date = date;
  state.loaded = false;
  state.failed = false;
  state.toggled = new Map();
  state.selectedHour = null;
  state.fetchedHour = null;
  state.failedHour = null;
  state.anomalies = [];
  state.truncated = null;
  element("anomalyList").innerHTML = "";
  // The previous day's empty state and hour filter are not this day's.
  element("emptyState").hidden = true;
  element("dayHourFilter").hidden = true;
}

// A load that is under way keeps the pushes it buffers, so the failed
// day loads again only when none is.
const canRetry = () => state.failed && !pendingLoad;

function showDay(date) {
  if (date === state.date) {
    // Choosing the shown day again reloads it after a failed load.
    if (canRetry()) void loadDay();
    return;
  }
  resetDay(date);
  void loadDay();
}

// Every minute: move on to a new day, or mark the new current hour. A day
// whose load failed is quietly loaded again.
function tick() {
  const hour = stockholmHour(new Date());
  if (followToday()) void loadDay();
  else if (canRetry()) void loadDay({ quiet: true });
  else if (hour !== lastHour && isToday() && state.loaded) renderNumbers();
  lastHour = hour;
}

// An anomaly pushed over the WebSocket joins the day it belongs to, if
// that day is shown, and is highlighted for a moment.
export function addLiveAnomaly(anomaly) {
  if (!isOnDay(anomaly, state.date)) return;

  // The last load failed: load the day again, and keep the anomaly
  // through that load's merge below.
  const reloading = canRetry() ? loadDay() : undefined;

  // A load is in progress: merge the anomaly into its result later.
  // (A reload just after midnight may have moved on to the next day.)
  if (pendingLoad) {
    if (isOnDay(anomaly, state.date))
      pendingLoad.set(anomaly.anomaly_id, anomaly);
    return reloading;
  }

  if (!state.loaded) return;

  const duplicate = state.anomalies.some(
    (a) => a.anomaly_id === anomaly.anomaly_id,
  );

  if (!duplicate) {
    state.anomalies.push(anomaly);

    if (state.truncated) {
      state.truncated = applyCountLowerBounds(state.truncated, state.anomalies);
    }

    renderNumbers();
    renderList();

    const card = [...element("anomalyList").querySelectorAll(".card")].find(
      (c) => c.dataset.anomalyId === anomaly.anomaly_id,
    );

    if (card) highlight(card);
  }

  if (state.truncated) return refreshLiveTotals();
}

function toggleHour(event) {
  const button = event.target.closest(".hour-toggle");
  if (!button) return;
  const open = button.getAttribute("aria-expanded") !== "true";
  state.toggled.set(Number(button.dataset.hour), open);
  button.setAttribute("aria-expanded", String(open));
  button.querySelector(".hour-open").textContent = open ? "Hide" : "Show";
  button.closest(".hour-group").classList.toggle("open", open);
  element(button.getAttribute("aria-controls")).hidden = !open;
}

// A bar shows only its hour's anomalies; clicking it again shows all.
// On a day with more anomalies than one request lists, an older hour may
// be only partly among them, or not at all; its own anomalies are then
// fetched.
async function fetchHour(hour) {
  const date = state.date;
  const request = latestRequest;
  const bounds = hourBounds(date, hour);
  if (!bounds) return;
  const query = new globalThis.URLSearchParams({
    start_time: bounds.start,
    end_time: bounds.end,
    limit: String(DAY_LIMIT),
  });
  try {
    const found = await getJson(`/anomalies?${query}`);
    if (
      request !== latestRequest ||
      state.date !== date ||
      state.selectedHour !== hour
    )
      return;
    const shown = new Set(state.anomalies.map((a) => a.anomaly_id));
    state.anomalies.push(...found.filter((a) => !shown.has(a.anomaly_id)));
    if (state.truncated) {
      state.truncated = applyCountLowerBounds(state.truncated, state.anomalies);
      renderNumbers();
    }
    state.fetchedHour = hour;
    state.failedHour = null;
    renderList();
  } catch (err) {
    console.warn("Failed to load the anomalies of hour", hour, err);
    // The line above the list says that part of the hour is missing.
    if (
      request !== latestRequest ||
      state.date !== date ||
      state.selectedHour !== hour
    )
      return;
    state.failedHour = hour;
    renderList();
  }
}

// An hour the list holds only part of, or none of, is completed.
function completeSelectedHour() {
  const hour = state.selectedHour;
  if (
    state.truncated &&
    hour !== null &&
    hourIsIncomplete(state.anomalies, state.truncated.hours, hour)
  )
    void fetchHour(hour);
}

function selectHour(hour) {
  state.selectedHour = state.selectedHour === hour ? null : hour;
  renderNumbers();
  renderList();
  completeSelectedHour();
  // The bars are rebuilt, so the clicked one gets the focus back.
  if (hour !== null)
    element("dayBars").querySelector(`[data-hour="${hour}"]`)?.focus();
}

export function initDayOverview() {
  element("dayAxis").innerHTML = hourAxisHtml();
  globalThis.setInterval(tick, CLOCK_MS);
  element("dayPrev").addEventListener("click", () =>
    showDay(addDays(state.date, -1)),
  );
  // On today, Next is usable only after a failed load: it loads today again.
  element("dayNext").addEventListener("click", () =>
    showDay(isToday() ? state.date : addDays(state.date, 1)),
  );
  element("dayToday").addEventListener("click", () => showDay(stockholmDate()));
  element("anomalyList").addEventListener("click", toggleHour);
  element("dayBars").addEventListener("click", (event) => {
    const bar = event.target.closest(".day-bar");
    if (bar) selectHour(Number(bar.dataset.hour));
  });
  element("dayHourClear").addEventListener("click", () => selectHour(null));
  return loadDay();
}
