// Baselines view (T3-25): the active baselines Part 2 has learned,
// filtered by camera, zone, weekday, time, event type and object, and
// paged. The API filters and counts, so the view stays fast with any
// number of baselines. Each row shows the threshold that applies now;
// selecting a row, or "Change all filtered", opens the threshold panel
// of T3-24 (js/baseline-threshold.js).
import { syncSelects } from "./filter-select.js";
import { initPagePicker, pageCount, showPage } from "./page-picker.js";
import { getJson } from "./api.js";
import {
  RATE_UNIT,
  cameraWithLocation,
  esc,
  measureText,
  metricLabel,
  objectLabel,
  pageLabel,
  timeSlotLabel,
  zoneWithCamera,
} from "./format.js";

export const BASELINE_PAGE_SIZE = 50;

const WEEKDAYS = [
  "Monday",
  "Tuesday",
  "Wednesday",
  "Thursday",
  "Friday",
  "Saturday",
  "Sunday",
];

// The Day filter's choices that cover several weekdays.
const DAY_SETS = { weekdays: "1,2,3,4,5", weekend: "6,7" };

// The Zone filter's choice for the camera image outside every zone.
export const OUTSIDE_ZONES = "outside";

// Unexpected object class in zone (T2-22) has no baselines of its own: it
// reads the zone occupancy baseline of T2-20. Below a P99 of 1 an object
// entering the zone is unexpected; from 1 up a count above the P99 is
// unusual zone occupancy.
export const UNEXPECTED_CLASS_EVENT_TYPE = "12";
export const ZONE_OCCUPANCY_EVENT_TYPE = "13";
export const SHARED_BASELINE_METRIC = "max_zone_occupancy";
export const SHARED_BASELINE_TEXT =
  "Also used by Unexpected object class in zone";

const FILTER_IDS = {
  camera: "baselineCamera",
  zone: "baselineZone",
  eventType: "baselineEventType",
  object: "baselineObject",
  days: "baselineDays",
  from: "baselineFrom",
  to: "baselineTo",
};

// The "Show only changed" checkbox (T3-24).
const CHANGED_ID = "baselineChangedOnly";

// The selections that narrow the options after them, as in the Event
// log: camera narrows zones, event types and objects, and so on.
const NARROWING = ["camera", "zone", "eventType"];

let page = 0;
let latestRequest = 0;
let latestOptionsRequest = 0;
// The latest applyBaselineFilters; leaving the view, Clear filters or
// another Show cancels one still waiting for options, as
// clearFilters cancels applyFilters in Saved and the Event log.
let latestApply = 0;
// The rows shown, by baseline_id, for the threshold panel.
let shownRows = new Map();
// Whether each event type in the filter options is boolean.
let booleanTypes = new Map();
// Each boolean event type's default severity, from the options.
let severityDefaults = new Map();
// Per event type id: the unit of its own limit and whether the limit
// applies before a baseline exists (T3-31), from the filter options.
let limitTypes = new Map();
// The total for the filters, once counted; null while unknown.
let shownTotal = null;
let onSelectRow = () => {};
let onChangeAll = () => {};
// Called when the filters change, so "Your rules" follows them (T3-31).
let onFiltersChange = () => {};

export function setFiltersListener(listener) {
  onFiltersChange = listener;
}

function element(id) {
  return document.getElementById(id);
}

// ISO weekday 1-7 -> "Monday".
export function weekdayName(day) {
  return WEEKDAYS[day - 1] ?? "–";
}

// Half-hour slot 0-48 -> "10:30"; 48 is the end of the day, "24:00".
export function slotTime(slot) {
  const hours = String(Math.floor(slot / 2)).padStart(2, "0");
  return `${hours}:${slot % 2 ? "30" : "00"}`;
}

// "10:30" -> 21, the slot that starts then.
export function slotOf(time) {
  const [hours, minutes] = time.split(":").map(Number);
  return hours * 2 + (minutes >= 30 ? 1 : 0);
}

// U3-25-02: The filters as API query parameters. values holds the
// controls' values; "" means all. From and To are the start of the
// first and the end of the last half hour, so 10:00 to 13:00 is the
// slots 20 to 25. Throws an Error with a message for the user when the
// time range is empty.
export function baselineFilterParams(values) {
  const params = new globalThis.URLSearchParams();
  if (values.camera) params.set("camera_id", values.camera);
  if (values.zone === OUTSIDE_ZONES) params.set("outside_zones", "true");
  else if (values.zone) params.set("zone_id", values.zone);
  if (values.eventType) params.set("event_type_id", values.eventType);
  if (values.object) params.set("object_type", values.object);
  if (values.changed) params.set("changed", "true");
  if (values.days) params.set("weekdays", DAY_SETS[values.days] ?? values.days);
  if (values.from || values.to) {
    const first = values.from ? slotOf(values.from) : 0;
    const end = values.to ? slotOf(values.to) : 48;
    if (end <= first) {
      throw new Error("The end time must be after the start time.");
    }
    // The whole day is no time filter.
    if (first > 0 || end < 48) {
      params.set("slot_from", String(first));
      params.set("slot_to", String(end - 1));
    }
  }
  return params;
}

// A baseline value in its unit: "45 s", "12°", "0.05 image units/s". The
// anomaly texts use the same rule.
export function formatMeasure(value, unit) {
  return measureText(value, unit);
}

export function isRateBaseline(baseline) {
  return baseline.unit === RATE_UNIT;
}

// What is usual: P95 and P99, or for a boolean event how often it
// usually happens.
export function usualValues(baseline) {
  const stats = baseline.statistics ?? {};
  if (isRateBaseline(baseline)) {
    return `About ${formatMeasure(stats.avg, RATE_UNIT)}`;
  }
  return (
    `P95 ${formatMeasure(stats.p95, baseline.unit)} · ` +
    `P99 ${formatMeasure(stats.p99, baseline.unit)}`
  );
}

export function zoneLabel(baseline) {
  return baseline.zone_name ?? (baseline.zone_id ? "Zone" : "Outside zones");
}

// Which threshold a rule mode stands for, as in "P99" or "your value".
const MODE_NAMES = { p95: "P95", p99: "P99", value: "your value" };

// U3-24-01: The threshold that applies now: "1 min 10 s (P99)", or
// for a boolean event Not flagged, or Flagged with its severity:
// the Flag rule's, else the event type's default, else low.
export function thresholdNow(baseline) {
  if (baseline.is_boolean || isRateBaseline(baseline)) {
    if (baseline.flagged === false) return "Not flagged";
    return `Flagged as ${flagSeverity(baseline)} severity`;
  }
  if (baseline.flagged === false) return "Not flagged";
  if (!isAdjustable(baseline)) return "Not adjustable";
  if (typeof baseline.threshold !== "number") return "Default";
  const mode = baseline.rule?.mode;
  const name =
    MODE_NAMES[mode] ?? defaultPercentile(baseline) ?? "the rule's own";
  return `${formatMeasure(baseline.threshold, baseline.unit)} (${name})`;
}

// The severity a boolean baseline's events are flagged with now:
// the Flag rule's, else the event type's default, else low.
export function flagSeverity(baseline, defaultSeverity = null) {
  const rule = baseline?.rule;
  return (
    (rule?.mode === "flag" && rule.severity) ||
    baseline?.default_severity ||
    defaultSeverity ||
    "low"
  );
}

// Whether a user can adjust the threshold Part 2 compares this baseline's
// observations with. It cannot where Part 2 has no default threshold:
// its rule does not evaluate the baseline yet, such as an unusual
// direction without a usual direction, or a zone occupancy whose P99 is 0,
// which only the unexpected class detector uses. A user's threshold would
// then not apply.
export function isAdjustable(baseline) {
  return baseline.is_boolean || baseline.default_threshold != null;
}

// "P99" when the default threshold is the baseline's P99, and so on.
export function defaultPercentile(baseline) {
  const stats = baseline.statistics ?? {};
  if (baseline.default_threshold == null) return null;
  if (baseline.default_threshold === stats.p99) return "P99";
  if (baseline.default_threshold === stats.p95) return "P95";
  return null;
}

// "Changed" when a user's rule changes what the default would do.
export function statusPill(baseline) {
  return baseline.changed
    ? '<span class="pill changed">Changed</span>'
    : '<span class="pill normal">Default</span>';
}

// One row: where, when, what, the usual values (U3-25-01), and the
// threshold that applies now (U3-24-01). Selecting it opens the panel.
export function baselineRow(baseline) {
  // A long camera name is cut with "…" and shown in full on hover.
  const camera = esc(
    cameraWithLocation(
      baseline.camera_name,
      baseline.camera_id,
      baseline.location,
    ),
  );
  const zone = esc(zoneLabel(baseline));
  return `<tr data-baseline-id="${esc(baseline.baseline_id)}" tabindex="0">
          <td class="camera" data-label="Camera"><span class="clip" title="${camera}">${camera}</span></td>
          <td class="zone" data-label="Zone"><span class="clip" title="${zone}">${zone}</span></td>
          <td data-label="When">${esc(weekdayName(baseline.weekday))}<small class="slot">${esc(timeSlotLabel(baseline.time_slot))}</small></td>
          <td data-label="Event type">${esc(baseline.event_type ?? `Type ${baseline.event_type_id}`)}<small>${esc(metricLabel(baseline.metric_name))}</small>${baseline.metric_name === SHARED_BASELINE_METRIC ? `<small class="shared">${SHARED_BASELINE_TEXT}</small>` : ""}</td>
          <td data-label="Object">${esc(objectLabel(baseline.object_type))}</td>
          <td class="usual" data-label="Usual values">${esc(usualValues(baseline))}</td>
          <td class="threshold" data-label="Threshold now">${esc(thresholdNow(baseline))}</td>
          <td class="status" data-label="Status">${statusPill(baseline)}</td></tr>`;
}

// "48 baselines match the filters", or "361 baselines" without filters.
export function baselineFoundText(total, filtered) {
  const noun = total === 1 ? "baseline" : "baselines";
  if (!filtered) return `${total} ${noun}`;
  return `${total} ${noun} ${total === 1 ? "matches" : "match"} the filters`;
}

function filterValues() {
  return {
    ...Object.fromEntries(
      Object.entries(FILTER_IDS).map(([key, id]) => [key, element(id)?.value]),
    ),
    changed: Boolean(element(CHANGED_ID)?.checked),
  };
}

// U3-25-02: Fill a select with options, keeping its first "All ..."
// option and any number of fixed ones before the loaded ones. A value
// that is no longer offered goes back to "All ...".
function fillSelect(id, options, fixed = []) {
  const select = element(id);
  if (!select) return;
  const selected = select.value;
  while (select.options.length > 1) select.remove(1);
  for (const item of [...fixed, ...options]) {
    const option = document.createElement("option");
    option.value = String(item.value);
    option.textContent = item.label;
    select.appendChild(option);
  }
  const all = [...fixed, ...options];
  select.value = all.some((item) => String(item.value) === selected)
    ? selected
    : "";
}

// From is the start of the first half hour and To the end of the last,
// both 00:30 to 23:30. Their first options, 00:00 and 24:00, are the
// start and end of the day.
function fillTimeSelects() {
  const starts = [];
  for (let slot = 1; slot < 48; slot += 1) {
    starts.push({ value: slotTime(slot), label: slotTime(slot) });
  }
  fillSelect("baselineFrom", starts);
  fillSelect("baselineTo", starts);
}

export async function loadBaselineFilterOptions() {
  const values = filterValues();
  const params = new globalThis.URLSearchParams();
  if (values.camera) params.set("camera_id", values.camera);
  // Outside zones narrows too: it leaves out sound, whose rule is for
  // the whole camera.
  if (values.zone === OUTSIDE_ZONES) params.set("outside_zones", "true");
  else if (values.zone) params.set("zone_id", values.zone);
  if (values.eventType) params.set("event_type_id", values.eventType);
  const request = ++latestOptionsRequest;
  try {
    const options = await getJson(
      `/baselines/filter-options${params.size ? `?${params}` : ""}`,
    );
    if (request !== latestOptionsRequest) return;
    fillSelect(
      "baselineCamera",
      (options.cameras ?? []).map((camera) => ({
        value: camera.id,
        label: cameraWithLocation(camera.name, camera.id, camera.location),
      })),
    );
    fillSelect(
      "baselineZone",
      (options.zones ?? []).map((zone) => ({
        value: zone.id,
        label: zoneWithCamera(zone),
      })),
      options.outside_zones === false
        ? []
        : [{ value: OUTSIDE_ZONES, label: "Outside zones" }],
    );
    booleanTypes = new Map(
      (options.event_types ?? []).map((type) => [
        String(type.id),
        Boolean(type.is_boolean),
      ]),
    );
    severityDefaults = new Map(
      (options.event_types ?? [])
        .filter((type) => type.default_severity)
        .map((type) => [String(type.id), type.default_severity]),
    );
    limitTypes = new Map(
      (options.event_types ?? [])
        .filter((type) => "limit_without_baseline" in type)
        .map((type) => [
          String(type.id),
          {
            unit: type.unit ?? null,
            limitWithoutBaseline: type.limit_without_baseline,
          },
        ]),
    );
    fillSelect(
      "baselineEventType",
      (options.event_types ?? []).map((type) => ({
        value: type.id,
        label: type.name ?? `Type ${type.id}`,
      })),
    );
    fillSelect(
      "baselineObject",
      (options.object_types ?? []).map((type) => ({
        value: type,
        label: objectLabel(type),
      })),
    );
  } catch (err) {
    console.warn("Failed to load baseline filter options", err);
  }
}

function showValidation(message) {
  const validation = element("baselineFilterValidation");
  if (!validation) return;
  validation.textContent = message;
  validation.hidden = !message;
}

function showOnly(shownId) {
  for (const id of [
    "baselineTable",
    "baselineEmpty",
    "baselineNoMatches",
    "baselineError",
  ]) {
    const node = element(id);
    if (node) node.hidden = id !== shownId;
  }
}

function showFound(text) {
  const found = element("baselineFound");
  if (!found) return;
  found.textContent = text ?? "";
  found.hidden = !text;
}

// The filters as the API's parameters, for the threshold panel (T3-24).
export function currentBaselineFilters() {
  return baselineFilterParams(filterValues());
}

// U3-24: "Change all filtered" needs exactly one event type, since units
// and choices differ between event types, and every matching baseline,
// not only the changed ones. Returns why it cannot, or "".
// With no matching baselines (T3-31), settable says whether the event
// type can get a rule anyway: it is boolean or has a limit to set.
export function changeAllBlocker(values, { noBaselines, settable } = {}) {
  if (!values.eventType) {
    return "Choose an event type to change all filtered baselines at once.";
  }
  if (values.changed) {
    return "Turn off Show only changed to change all filtered baselines.";
  }
  if (noBaselines && settable === false) {
    return "This event type has no limit that can be set before it has baselines.";
  }
  return "";
}

// The label of "Change all filtered", with the number once it is known.
// With none, it sets a rule for the filters before any baseline (T3-31).
export function changeAllLabel(total) {
  if (total === 0) return "Set a rule for these filters";
  return typeof total === "number"
    ? `Change all ${total} filtered`
    : "Change all filtered";
}

function noBaselinesShown() {
  return page === 0 && shownRows.size === 0;
}

function updateChangeAll() {
  const button = element("baselineChangeAll");
  if (!button) return;
  const values = filterValues();
  const type = String(values.eventType);
  const blocker = changeAllBlocker(values, {
    noBaselines: noBaselinesShown(),
    settable: booleanTypes.get(type) === true || limitTypes.has(type),
  });
  button.disabled = Boolean(blocker);
  button.title = blocker;
  button.textContent = changeAllLabel(
    blocker ? null : noBaselinesShown() ? 0 : shownTotal,
  );
}

// What "Change all filtered" changes: the filters, whether the event
// type is boolean, the unit of the rows shown, and how many match.
export function changeAllContext() {
  const values = filterValues();
  const first = shownRows.values().next().value;
  const limit = limitTypes.get(String(values.eventType));
  return {
    params: baselineFilterParams(values),
    isBoolean: booleanTypes.get(String(values.eventType)) ?? false,
    defaultSeverity: severityDefaults.get(String(values.eventType)) ?? null,
    unit: first?.unit ?? limit?.unit ?? null,
    total: shownTotal,
    // T3-31: nothing matches yet, so the rule is set before a baseline.
    noBaselines: noBaselinesShown(),
    limitWithoutBaseline: limit?.limitWithoutBaseline,
    eventType:
      element(FILTER_IDS.eventType)?.selectedOptions?.[0]?.textContent ?? "",
  };
}

// U3-25-01, U3-25-03, U3-25-04: Load one page of the baselines that
// match the filters, then their total.
export async function loadBaselines(requestedPage = 0) {
  const request = ++latestRequest;
  let filters;
  try {
    filters = baselineFilterParams(filterValues());
    showValidation("");
  } catch (err) {
    showValidation(err.message);
    showOnly(null);
    element("baselinePager").hidden = true;
    showFound(null);
    return;
  }
  const sharedNote = element("baselineSharedNote");
  if (sharedNote) {
    sharedNote.hidden =
      filterValues().eventType !== UNEXPECTED_CLASS_EVENT_TYPE;
  }
  const params = new globalThis.URLSearchParams(filters);
  params.set("limit", String(BASELINE_PAGE_SIZE + 1));
  params.set("offset", String(requestedPage * BASELINE_PAGE_SIZE));

  let baselines;
  try {
    baselines = await getJson(`/baselines?${params}`);
  } catch (err) {
    if (request !== latestRequest) return;
    console.warn("Failed to load baselines", err);
    element("baselineRows").innerHTML = "";
    showOnly("baselineError");
    element("baselinePager").hidden = true;
    showFound(null);
    return;
  }
  // An older response must not replace the latest filtered results.
  if (request !== latestRequest) return;

  page = requestedPage;
  const shown = baselines.slice(0, BASELINE_PAGE_SIZE);
  shownRows = new Map(shown.map((row) => [row.baseline_id, row]));
  shownTotal = null;
  const filtered = filters.size > 0;
  element("baselineRows").innerHTML = shown.map(baselineRow).join("");
  if (shown.length) showOnly("baselineTable");
  else showOnly(filtered ? "baselineNoMatches" : "baselineEmpty");
  // The note on the shared baseline says where its rows are instead.
  if (sharedNote && !sharedNote.hidden && !shown.length) {
    element("baselineNoMatches").hidden = true;
  }
  element("baselinePager").hidden = shown.length === 0 && page === 0;
  element("baselinePageLabel").textContent = pageLabel(
    page,
    null,
    BASELINE_PAGE_SIZE,
  );
  showPage("baseline", page, null);
  element("baselinePrev").disabled = page === 0;
  element("baselineNext").disabled = baselines.length <= BASELINE_PAGE_SIZE;
  showFound(null);
  updateChangeAll();
  void loadTotal(request, filters);
}

// "Page 1 of 8" and how many match, loaded after the list so that the
// list never waits for the count.
async function loadTotal(request, filters) {
  let total;
  try {
    total = (await getJson(`/baselines/count?${filters}`))?.total;
  } catch (err) {
    console.warn("Failed to count baselines", err);
    return;
  }
  if (request !== latestRequest || typeof total !== "number") return;
  shownTotal = total;
  updateChangeAll();
  element("baselinePageLabel").textContent = pageLabel(
    page,
    total,
    BASELINE_PAGE_SIZE,
  );
  showPage("baseline", page, pageCount(total, BASELINE_PAGE_SIZE));
  showFound(baselineFoundText(total, filters.size > 0));
}

// Empties every filter, "Show only changed" too.
function emptyFilters() {
  for (const id of Object.values(FILTER_IDS)) {
    const control = element(id);
    if (control) control.value = "";
  }
  const changed = element(CHANGED_ID);
  if (changed) changed.checked = false;
}

// U3-25-05: Clearing the filters lists every active baseline again.
export function clearBaselineFilters() {
  ++latestApply;
  emptyFilters();
  // The dropdowns show the emptied selects (T3-18).
  syncSelects();
  showValidation("");
  void loadBaselineFilterOptions();
  onFiltersChange();
  return loadBaselines(0);
}

// Sets the filters to values, such as a rule's from "Your rules" (T3-31),
// and lists the baselines they match. The options are loaded after each
// narrowing filter, so each select offers the value it is set to.
export async function applyBaselineFilters(values) {
  const apply = ++latestApply;
  emptyFilters();
  for (const key of [...NARROWING, "object", "days", "from", "to"]) {
    if (NARROWING.includes(key) || key === "object") {
      await loadBaselineFilterOptions();
      // Cancelled while the options loaded: its filters are not set.
      if (apply !== latestApply) return;
    }
    const control = element(FILTER_IDS[key]);
    if (control && values[key]) control.value = String(values[key]);
  }
  syncSelects();
  showValidation("");
  onFiltersChange();
  return loadBaselines(0);
}

// Reload the shown page, for example when the view is opened again.
export function refreshBaselines() {
  return loadBaselines(page);
}

// The baseline of a row the user selects, by click or Enter.
function selectedRow(event) {
  const row = event.target.closest?.("tr[data-baseline-id]");
  return row ? shownRows.get(row.dataset.baselineId) : undefined;
}

// selectRow(baseline) opens the threshold panel for one row, and
// changeAll(context) for every filtered baseline (T3-24).
export function initBaselines(selectRow = () => {}, changeAll = () => {}) {
  onSelectRow = selectRow;
  onChangeAll = changeAll;
  fillTimeSelects();
  for (const [key, id] of Object.entries(FILTER_IDS)) {
    const control = element(id);
    if (!control) continue;
    // A narrowed option list can reset a later selection, so the list
    // loads after it. A new filter always starts at the first page.
    control.addEventListener(
      "change",
      NARROWING.includes(key)
        ? async () => {
            await loadBaselineFilterOptions();
            onFiltersChange();
            return loadBaselines(0);
          }
        : () => {
            onFiltersChange();
            return loadBaselines(0);
          },
    );
  }
  element(CHANGED_ID)?.addEventListener("change", () => loadBaselines(0));
  // The baselines unexpected object class in zone reads (T2-22).
  element("baselineShowShared")?.addEventListener("click", () =>
    applyBaselineFilters({
      ...filterValues(),
      eventType: ZONE_OCCUPANCY_EVENT_TYPE,
    }),
  );
  const rows = element("baselineRows");
  rows.addEventListener?.("click", (event) => {
    const baseline = selectedRow(event);
    if (baseline) onSelectRow(baseline);
  });
  rows.addEventListener?.("keydown", (event) => {
    if (event.key !== "Enter") return;
    const baseline = selectedRow(event);
    if (!baseline) return;
    event.preventDefault();
    onSelectRow(baseline);
  });
  element("baselineChangeAll")?.addEventListener("click", () =>
    onChangeAll(changeAllContext()),
  );
  element("baselineClearFilters").addEventListener(
    "click",
    clearBaselineFilters,
  );
  element("baselineRefresh").addEventListener("click", refreshBaselines);
  element("baselineRetry").addEventListener("click", refreshBaselines);
  initPagePicker("baseline", (requested) => loadBaselines(requested));
  element("baselinePrev").addEventListener("click", () =>
    loadBaselines(page - 1),
  );
  element("baselineNext").addEventListener("click", () =>
    loadBaselines(page + 1),
  );
}

// Leaving Baselines clears its filters and goes back to the first page,
// as leaving the Event log does. Nothing loads until the
// view is opened again; a link that opens it filtered sets its filters
// after this (applyBaselineFilters).
export function onBaselinesViewChange(view, previousView) {
  if (previousView !== "baselines" || view === "baselines") return;
  ++latestApply;
  emptyFilters();
  syncSelects();
  showValidation("");
  ++latestRequest;
  ++latestOptionsRequest;
  page = 0;
}

// Called each time the view is shown: new baselines may have been
// calculated since.
export function openBaselines() {
  void loadBaselineFilterOptions();
  return loadBaselines(page);
}
