// Statistics view (T3-35): the work that needs no DOM, so it can be unit
// tested in Node. js/statistics.js fetches GET /statistics and writes
// what these helpers return into the page.
//
// An event is one evaluated event and an anomaly an event that was
// flagged, so the numbers follow the Event log's "all events", not the
// anomaly rows. All dates, weekdays and hours are Europe/Stockholm.
import { formatMeasure } from "./baselines.js";
import { addDays, stockholmDate } from "./day-view.js";
import { cameraName, esc, objectLabel } from "./format.js";

// The longest period, as the API's limit and the Event log's date span.
export const MAX_PERIOD_DAYS = 90;
// What the charts draw: the anomalies, their share of the events, or
// all events.
export const MEASURES = ["anomalies", "rate", "events"];
// The period buttons: each ends today.
export const PERIOD_DAYS = [1, 7, 30, 90];
export const DEFAULT_DAYS = 7;
// A bar list shows this many rows and adds the rest together as Other.
export const TOP_ROWS = 8;
// The zone filter's value for the events without a zone, "No zone":
// zone=none in the URL and outside_zones=true in the API.
export const NO_ZONE = "none";
// The slider goes from the lowest to the highest value in this many steps.
export const SLIDER_STEPS = 200;

export const WEEKDAYS = [
  "Monday",
  "Tuesday",
  "Wednesday",
  "Thursday",
  "Friday",
  "Saturday",
  "Sunday",
];
const MONTHS = [
  "Jan",
  "Feb",
  "Mar",
  "Apr",
  "May",
  "Jun",
  "Jul",
  "Aug",
  "Sep",
  "Oct",
  "Nov",
  "Dec",
];
const SEVERITIES = ["low", "medium", "high"];
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

// ---------- Dates ----------

const utcDay = (date) => {
  const [year, month, day] = date.split("-").map(Number);
  return Date.UTC(year, month - 1, day);
};

// A real date written as YYYY-MM-DD.
export function isIsoDate(text) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(text ?? "")) return false;
  return new Date(utcDay(text)).toISOString().slice(0, 10) === text;
}

// The number of days from one date to another; 0 for the same day.
export function daysBetween(from, to) {
  return Math.round((utcDay(to) - utcDay(from)) / 86400000);
}

// "2026-11-17" -> "17 Nov", or "17 Nov 2026".
export function fmtDay(date, withYear = false) {
  const [year, month, day] = date.split("-").map(Number);
  return `${day} ${MONTHS[month - 1]}${withYear ? ` ${year}` : ""}`;
}

// "17 Nov – 23 Nov 2026"; one day is "17 Nov 2026".
export function fmtRange(from, to) {
  if (from === to) return fmtDay(from, true);
  const sameYear = from.slice(0, 4) === to.slice(0, 4);
  return `${fmtDay(from, !sameYear)} – ${fmtDay(to, true)}`;
}

// "17 Nov – 23 Nov 2026 compared with 10 Nov – 16 Nov 2026". A period
// that is not over is compared with the previous one only as far as it
// has come itself, and says so.
export function periodText(period) {
  const text = `${fmtRange(period.from, period.to)} compared with ${fmtRange(period.previous_from, period.previous_to)}`;
  return period.in_progress ? `${text}, up to the same time of day` : text;
}

// The weekday of a day, 1 Monday to 7 Sunday.
export function weekdayOf(day) {
  return new Date(`${day}T00:00:00Z`).getUTCDay() || 7;
}

// The period of a period button: this many days, ending today.
export function periodFor(days, today = stockholmDate()) {
  return { from: addDays(today, 1 - days), to: today };
}

// The period button whose dates are the state's, as its days, or null.
export function chosenPeriodDays(state, today = stockholmDate()) {
  return (
    PERIOD_DAYS.find((days) => {
      const period = periodFor(days, today);
      return period.from === state.from && period.to === state.to;
    }) ?? null
  );
}

// ---------- State ----------

// The view's state: the period, the filters (null when not set), the
// measure and the threshold tried in the what-if card.
export function defaultState(today = stockholmDate()) {
  return {
    ...periodFor(DEFAULT_DAYS, today),
    camera: null,
    zone: null,
    type: null,
    object: null,
    weekday: null,
    hour: null,
    measure: "anomalies",
    threshold: null,
  };
}

const wholeNumber = (text, lowest, highest) => {
  if (!/^\d+$/.test(text ?? "")) return null;
  const number = Number(text);
  return number >= lowest && number <= highest ? number : null;
};

const uuid = (text) => (UUID.test(text ?? "") ? text.toLowerCase() : null);

// The period a query names; the last 7 days unless it is 1 to 90 days.
function periodOf(params, today) {
  const from = params.get("from");
  const to = params.get("to");
  const valid =
    isIsoDate(from) &&
    isIsoDate(to) &&
    from <= to &&
    daysBetween(from, to) < MAX_PERIOD_DAYS;
  return valid ? { from, to } : periodFor(DEFAULT_DAYS, today);
}

// A cell is a weekday and an hour: one without the other is ignored.
function timeOf(params) {
  const weekday = wholeNumber(params.get("weekday"), 1, 7);
  const hour = wholeNumber(params.get("hour"), 0, 23);
  return weekday !== null && hour !== null
    ? { weekday, hour }
    : { weekday: null, hour: null };
}

// A tried threshold belongs to an event type.
function thresholdOf(params, type) {
  const threshold = Number(params.get("threshold") ?? "");
  const valid = type !== null && Number.isFinite(threshold) && threshold > 0;
  return valid ? threshold : null;
}

// The state a URL's query holds, as /statistics?from=2026-11-17&to=
// 2026-11-23&camera=<uuid>&zone=<uuid or none>&type=<id>&object=<text>
// &weekday=2&hour=2&measure=rate&threshold=120. A value that is not valid is
// ignored; without a period it is the last 7 days.
export function stateFromQuery(search, today = stockholmDate()) {
  const params = new globalThis.URLSearchParams(search);
  const type = wholeNumber(params.get("type"), 0, 32767);
  const object = params.get("object") ?? "";
  const measure = params.get("measure");
  return {
    ...periodOf(params, today),
    camera: uuid(params.get("camera")),
    zone: params.get("zone") === NO_ZONE ? NO_ZONE : uuid(params.get("zone")),
    type,
    object: object !== "" && object.length <= 100 ? object : null,
    ...timeOf(params),
    measure: MEASURES.includes(measure) ? measure : "anomalies",
    threshold: thresholdOf(params, type),
  };
}

// The query that holds the state. Values that are not set are left out,
// and so is the measure Anomalies.
export function queryFromState(state) {
  const params = new globalThis.URLSearchParams();
  params.set("from", state.from);
  params.set("to", state.to);
  for (const key of ["camera", "zone", "type", "object", "weekday", "hour"])
    if (state[key] !== null) params.set(key, String(state[key]));
  if (state.measure !== "anomalies") params.set("measure", state.measure);
  if (state.threshold !== null && state.type !== null)
    params.set("threshold", String(state.threshold));
  return params.toString();
}

// The query of GET /statistics for the state.
export function apiQuery(state) {
  const params = new globalThis.URLSearchParams();
  params.set("from", state.from);
  params.set("to", state.to);
  const names = {
    camera: "camera_id",
    zone: "zone_id",
    type: "event_type_id",
    object: "object_type",
    weekday: "weekday",
    hour: "hour",
  };
  for (const [key, name] of Object.entries(names))
    if (state[key] !== null && !(key === "zone" && state.zone === NO_ZONE))
      params.set(name, String(state[key]));
  if (state.zone === NO_ZONE) params.set("outside_zones", "true");
  return params.toString();
}

// The query of GET /statistics/what-if for a tried threshold.
export function whatIfQuery(state, threshold) {
  return `${apiQuery(state)}&threshold=${encodeURIComponent(threshold)}`;
}

// The filters a click can set. "time" is a weekday and an hour.
export const FILTERS = ["camera", "zone", "type", "object", "time"];

function filterValue(state, key) {
  if (key !== "time") return state[key];
  return state.weekday === null ? null : `${state.weekday}-${state.hour}`;
}

export function hasFilters(state) {
  return FILTERS.some((key) => filterValue(state, key) !== null);
}

// The state without one filter. The tried threshold belongs to the event
// type, whose unit and values it has, so it goes when the type changes.
export function withoutFilter(state, key) {
  if (key === "time") return { ...state, weekday: null, hour: null };
  const next = { ...state, [key]: null };
  if (key === "type") next.threshold = null;
  return next;
}

// The state after a click on a value: the filter is set to it, or
// removed when it was the chosen one. A time is written "weekday-hour".
export function toggledFilter(state, key, value) {
  if (String(filterValue(state, key)) === String(value))
    return withoutFilter(state, key);
  if (key === "time") {
    const [weekday, hour] = String(value).split("-").map(Number);
    return { ...state, weekday, hour };
  }
  const next = { ...state, [key]: key === "type" ? Number(value) : value };
  if (key === "type") next.threshold = null;
  return next;
}

// Clear filters: every filter goes, the period and the measure stay.
export function withoutFilters(state) {
  return FILTERS.reduce(withoutFilter, state);
}

// ---------- Numbers ----------

// 1204 -> "1 204", with a space that does not break.
export function fmtCount(count) {
  return String(Math.round(count)).replace(/\B(?=(\d{3})+(?!\d))/g, " ");
}

const plural = (count, one, many) =>
  `${fmtCount(count)} ${count === 1 ? one : many}`;

// Anomalies as a percentage of the events; null without events.
export function rate(anomalies, events) {
  return events > 0 ? (anomalies / events) * 100 : null;
}

// "4.2%", or "–" without a value.
export function fmtRate(value) {
  return value === null ? "–" : `${value.toFixed(1)}%`;
}

// A share as a whole percentage: "27%", or "–" without a value.
export function fmtShare(value) {
  return value === null ? "–" : `${Math.round(value)}%`;
}

// An entry's value in a measure. A rate without events is null.
export function measureValue(entry, measure) {
  if (measure === "rate") return rate(entry.anomalies, entry.events);
  return measure === "events" ? entry.events : entry.anomalies;
}

export function fmtMeasure(value, measure) {
  if (measure === "rate") return fmtRate(value);
  return fmtCount(value ?? 0);
}

// "12 anomalies of 240 events (5.0%)", as a chart mark's text.
export function countsText(entry) {
  const share = rate(entry.anomalies, entry.events);
  return (
    `${plural(entry.anomalies, "anomaly", "anomalies")} of ` +
    plural(entry.events, "event", "events") +
    (share === null ? "" : ` (${share.toFixed(1)}%)`)
  );
}

// ---------- Tiles ----------

const arrow = (direction) => (direction > 0 ? "▲" : "▼");

// A count against the previous period's: "▲ 18% (121)". direction is 1
// for higher, -1 for lower and 0 for equal.
export function countChange(current, previous) {
  if (current === previous) return { text: "No change", direction: 0 };
  if (previous === 0) return { text: "New (0)", direction: 1 };
  const direction = current > previous ? 1 : -1;
  const percent = Math.round((Math.abs(current - previous) / previous) * 100);
  return {
    text: `${arrow(direction)} ${percent === 0 ? "<1" : percent}% (${fmtCount(previous)})`,
    direction,
  };
}

// A percentage against the previous period's, in percentage points:
// "▲ 0.6 pts (3.6%)". Empty when either period has no value.
export function pointsChange(current, previous, decimals) {
  if (current === null || previous === null) return { text: "", direction: 0 };
  const difference =
    Number(current.toFixed(decimals)) - Number(previous.toFixed(decimals));
  if (Math.abs(difference) < 10 ** -decimals / 2)
    return { text: "No change", direction: 0 };
  const direction = difference > 0 ? 1 : -1;
  return {
    text: `${arrow(direction)} ${Math.abs(difference).toFixed(decimals)} pts (${previous.toFixed(decimals)}%)`,
    direction,
  };
}

// The four tiles. tone says how the change is coloured: a rise in
// anomalies is "worse" and a fall "better"; Followed up is never coloured.
export function tiles(totals, previous) {
  const toned = (change) => ({
    ...change,
    tone: { 1: "worse", [-1]: "better", 0: "neutral" }[change.direction],
  });
  const followed = (t) => rate(t.followed_up, t.anomalies);
  return [
    {
      label: "Anomalies",
      value: fmtCount(totals.anomalies),
      change: toned(countChange(totals.anomalies, previous.anomalies)),
    },
    {
      label: "Anomaly rate",
      value: fmtRate(rate(totals.anomalies, totals.events)),
      change: toned(
        pointsChange(
          rate(totals.anomalies, totals.events),
          rate(previous.anomalies, previous.events),
          1,
        ),
      ),
    },
    {
      label: "High severity",
      value: fmtCount(totals.high),
      change: toned(countChange(totals.high, previous.high)),
    },
    {
      label: "Followed up",
      value: fmtShare(followed(totals)),
      change: {
        ...pointsChange(followed(totals), followed(previous), 0),
        tone: "neutral",
      },
    },
  ];
}

const TILE_HELP = {
  Anomalies: "Events that were flagged in the period",
  "Anomaly rate": "Anomalies as a share of all evaluated events",
  "High severity":
    "Anomalies with high severity: from their score, or for a flagged event its event type's or rule's severity",
  "Followed up": "Anomalies that were saved or commented on",
};

export function tilesHtml(totals, previous) {
  return tiles(totals, previous)
    .map(
      (tile) =>
        `<div class="stats-tile" title="${esc(TILE_HELP[tile.label])}">` +
        `<span class="stats-tile-label">${esc(tile.label)}</span>` +
        `<b class="stats-tile-value">${esc(tile.value)}</b>` +
        `<span class="stats-tile-change ${tile.change.tone}">${esc(tile.change.text)}</span>` +
        `</div>`,
    )
    .join("");
}

// ---------- Over time ----------

// The top of an axis: the next round number at or above the highest
// value. A count's top is even, so the middle grid line is whole.
export function axisTop(highest, whole = true) {
  if (!(highest > 0)) return whole ? 2 : 1;
  const power = 10 ** Math.floor(Math.log10(highest));
  const top =
    [1, 2, 4, 5, 6, 8, 10]
      .map((step) => step * power)
      .find((candidate) => candidate >= highest * (1 - 1e-9)) ?? 10 * power;
  if (!whole) return top;
  const rounded = Math.max(2, Math.ceil(top));
  return rounded % 2 ? rounded + 1 : rounded;
}

// A bucket as text: "17 Nov 2026", or "14:00–15:00" for an hour.
export function bucketText(bucket, kind) {
  if (kind === "day") return fmtDay(bucket, true);
  const hour = Number(bucket);
  const two = (n) => String(n).padStart(2, "0");
  return `${two(hour)}:00–${two(hour + 1)}:00`;
}

// The label under a bucket. With more than 14 buckets only every
// seventh is written.
export function bucketLabel(bucket, kind, index, count) {
  if (count > 14 && index % 7 !== 0) return "";
  return kind === "day" ? fmtDay(bucket) : bucket;
}

const axisText = (value, measure) =>
  measure === "rate" ? `${Number(value.toFixed(1))}%` : fmtCount(value);

// One bar per bucket. In measure Anomalies a bar is stacked low, medium
// and high from the bottom; otherwise it is one colour. A dashed line
// shows the previous period. A day's bar is a button that opens the day.
export function trendHtml(trend, kind, measure) {
  const current = (bucket) => measureValue(bucket, measure) ?? 0;
  const before = (bucket) =>
    measureValue(
      { anomalies: bucket.previous_anomalies, events: bucket.previous_events },
      measure,
    ) ?? 0;
  const top = axisTop(
    Math.max(0, ...trend.map(current), ...trend.map(before)),
    measure !== "rate",
  );
  const height = (value) => Number(((value / top) * 100).toFixed(3));
  const bars = trend
    .map((bucket) => {
      const text = `${bucketText(bucket.bucket, kind)}: ${countsText(bucket)}`;
      const segments =
        measure === "anomalies"
          ? SEVERITIES.filter((severity) => bucket[severity])
              .map(
                (severity) =>
                  `<span class="stats-seg ${severity}" style="height: ${height(bucket[severity])}%"></span>`,
              )
              .join("")
          : `<span class="stats-seg all" style="height: ${height(current(bucket))}%"></span>`;
      const stack = `<span class="stats-stack">${segments}</span>`;
      const bar =
        kind === "day"
          ? `<button type="button" class="stats-bar" data-day="${esc(bucket.bucket)}" title="${esc(text)}" aria-label="${esc(text)}. Show this day by hour.">${stack}</button>`
          : `<span class="stats-bar" role="img" title="${esc(text)}" aria-label="${esc(text)}">${stack}</span>`;
      return `<li>${bar}</li>`;
    })
    .join("");
  const points = trend
    .map(
      (bucket, index) =>
        `${index + 0.5},${Number((100 - height(before(bucket))).toFixed(3))}`,
    )
    .join(" ");
  const labels = trend
    .map(
      (bucket, index) =>
        `<li>${esc(bucketLabel(bucket.bucket, kind, index, trend.length))}</li>`,
    )
    .join("");
  const axis = [top, top / 2, 0]
    .map((value) => `<span>${esc(axisText(value, measure))}</span>`)
    .join("");
  return (
    `<div class="stats-trend" style="--buckets: ${trend.length}">` +
    `<div class="stats-axis" aria-hidden="true">${axis}</div>` +
    `<div class="stats-plot">` +
    `<ol class="stats-bars">${bars}</ol>` +
    `<svg class="stats-previous" viewBox="0 0 ${trend.length} 100" preserveAspectRatio="none" aria-hidden="true"><polyline points="${points}" /></svg>` +
    `</div>` +
    `<ol class="stats-labels" aria-hidden="true">${labels}</ol>` +
    `</div>`
  );
}

// What the bars and the line of the chart over time mean.
export function trendLegendHtml(measure) {
  const marks =
    measure === "anomalies"
      ? [
          ["high", "High"],
          ["medium", "Medium"],
          ["low", "Low"],
        ]
      : [["all", measure === "rate" ? "Anomaly rate" : "All events"]];
  return (
    marks
      .map(
        ([mark, text]) =>
          `<span><i class="stats-seg ${mark}"></i>${text}</span>`,
      )
      .join("") + '<span><i class="stats-dash"></i>Previous period</span>'
  );
}

// What a click on the chart over time does, beside its title.
export function trendHint(kind) {
  return kind === "day"
    ? "per day; click a bar to open that day"
    : "per hour of the day";
}

// ---------- Weekday and hour ----------

// "Tuesday 02:00–03:00".
export function timeText(weekday, hour) {
  return `${WEEKDAYS[weekday - 1]} ${bucketText(String(hour), "hour")}`;
}

// 7 rows, Monday to Sunday, of 24 cells. A cell with a higher value in
// the measure has a stronger colour; the chosen cell is pressed.
export function heatmapHtml(cells, measure, chosen = {}) {
  const value = (cell) => measureValue(cell, measure) ?? 0;
  const highest = Math.max(0, ...cells.map(value));
  const rows = WEEKDAYS.map((name, index) => {
    const weekday = index + 1;
    const row = cells
      .filter((cell) => cell.weekday === weekday)
      .sort((a, b) => a.hour - b.hour)
      .map((cell) => {
        const strength = highest > 0 ? value(cell) / highest : 0;
        const pressed = chosen.weekday === weekday && chosen.hour === cell.hour;
        const text = `${timeText(weekday, cell.hour)}: ${countsText(cell)}`;
        return `<button type="button" class="stats-cell" data-filter="time" data-value="${weekday}-${cell.hour}" style="--strength: ${Number(strength.toFixed(3))}" aria-pressed="${pressed}" title="${esc(text)}" aria-label="${esc(text)}"></button>`;
      })
      .join("");
    return `<span class="stats-heat-day">${name.slice(0, 3)}</span>${row}`;
  }).join("");
  const hours = Array.from(
    { length: 24 },
    (_, hour) =>
      `<span class="stats-heat-hour">${hour % 3 ? "" : String(hour).padStart(2, "0")}</span>`,
  ).join("");
  return `<div class="stats-heat">${rows}<span></span>${hours}</div>`;
}

// ---------- Bar lists ----------

// The name of a list entry. A zone is named with its camera unless one
// camera is chosen, since two cameras can have a zone of the same name.
export function entryName(kind, entry, { withCamera = false } = {}) {
  if (kind === "camera") return cameraName(entry.name, entry.camera_id);
  if (kind === "object") return objectLabel(entry.object_type);
  if (kind === "type") return entry.name || `Event type ${entry.event_type_id}`;
  if (entry.zone_id === null) return "No zone";
  const name = entry.name || "Zone";
  return withCamera
    ? `${name} (${cameraName(entry.camera_name, entry.camera_id)})`
    : name;
}

// The value a click on an entry sets as filter; null cannot be chosen.
// The zones without an ID are "No zone".
export function entryKey(kind, entry) {
  return {
    camera: entry.camera_id,
    zone: entry.zone_id ?? NO_ZONE,
    object: entry.object_type,
    type: entry.event_type_id,
  }[kind];
}

// The entries sorted by the measure, highest first, then by anomalies,
// events and name.
export function sortedByMeasure(kind, entries, measure) {
  return [...entries].sort(
    (a, b) =>
      (measureValue(b, measure) ?? -1) - (measureValue(a, measure) ?? -1) ||
      b.anomalies - a.anomalies ||
      b.events - a.events ||
      entryName(kind, a).localeCompare(entryName(kind, b)),
  );
}

// The TOP_ROWS highest entries, and the rest added together as other
// (null when nothing is left). The chosen entry is always among the rows.
export function topRows(kind, entries, measure, chosen = null) {
  const sorted = sortedByMeasure(kind, entries, measure);
  const rows = sorted.slice(0, TOP_ROWS);
  const rest = sorted.slice(TOP_ROWS);
  const hidden = rest.findIndex(
    (entry) => chosen !== null && String(entryKey(kind, entry)) === chosen,
  );
  if (hidden !== -1) {
    const [entry] = rest.splice(hidden, 1);
    rest.unshift(rows.pop());
    rows.push(entry);
  }
  if (rest.length === 0) return { rows, other: null };
  return {
    rows,
    other: {
      count: rest.length,
      events: rest.reduce((sum, entry) => sum + entry.events, 0),
      anomalies: rest.reduce((sum, entry) => sum + entry.anomalies, 0),
    },
  };
}

// One row per entry: its name, a bar and its value in the measure. A row
// is a button that filters on it; Other is not. A long name is cut off
// with an ellipsis, and its tooltip holds the full name. While the
// list's own filter is set, the chosen row is pressed and the others
// are faded.
export function barListHtml(kind, entries, measure, state) {
  if (entries.length === 0)
    return '<p class="stats-none">Nothing in this period.</p>';
  const chosen = state[kind] === null ? null : String(state[kind]);
  const { rows, other } = topRows(kind, entries, measure, chosen);
  const all = other ? [...rows, other] : rows;
  const highest = Math.max(
    0,
    ...all.map((entry) => measureValue(entry, measure) ?? 0),
  );
  const line = (name, entry, key) => {
    const value = measureValue(entry, measure);
    const width = highest > 0 ? ((value ?? 0) / highest) * 100 : 0;
    const text = `${name}: ${countsText(entry)}`;
    const inner =
      `<span class="stats-row-name">${esc(name)}</span>` +
      `<span class="stats-row-track"><i style="width: ${Number(width.toFixed(2))}%"></i></span>` +
      `<span class="stats-row-value">${esc(fmtMeasure(value, measure))}</span>`;
    if (key === null || key === undefined)
      return `<li><span class="stats-row" title="${esc(text)}">${inner}</span></li>`;
    const pressed = chosen === String(key);
    const faded = chosen !== null && !pressed ? " faded" : "";
    return `<li><button type="button" class="stats-row${faded}" data-filter="${kind}" data-value="${esc(key)}" aria-pressed="${pressed}" title="${esc(text)}">${inner}</button></li>`;
  };
  const withCamera = kind === "zone" && state.camera === null;
  return (
    `<ol class="stats-rows">` +
    rows
      .map((entry) =>
        line(
          entryName(kind, entry, { withCamera }),
          entry,
          entryKey(kind, entry),
        ),
      )
      .join("") +
    (other ? line(`Other (${other.count})`, other, null) : "") +
    `</ol>`
  );
}

// ---------- Zones of the camera ----------

const onImage = (point) =>
  Number.isFinite(point?.x) &&
  Number.isFinite(point?.y) &&
  point.x >= 0 &&
  point.x <= 1 &&
  point.y >= 0 &&
  point.y <= 1;

// The camera's current zones on its image (imageHtml), each filled more
// strongly the higher its value in the measure and labelled with its
// name and value. A zone without events has its outline and the value 0.
// The label is a button that filters on the zone.
export function zoneMapHtml(zones, stats, measure, chosenZone, imageHtml) {
  const drawn = zones.filter(
    (zone) =>
      Array.isArray(zone?.polygon) &&
      zone.polygon.length >= 3 &&
      zone.polygon.every(onImage),
  );
  if (drawn.length === 0)
    return '<p class="stats-none">This camera has no zones.</p>';
  const counted = new Map(stats.map((entry) => [entry.zone_id, entry]));
  const entryOf = (zone) =>
    counted.get(zone.zone_id) ?? { events: 0, anomalies: 0 };
  const value = (zone) => measureValue(entryOf(zone), measure) ?? 0;
  const highest = Math.max(0, ...drawn.map(value));
  const percent = (number) => Number((number * 100).toFixed(3));
  const polygons = drawn
    .map((zone) => {
      const strength = highest > 0 ? value(zone) / highest : 0;
      const points = zone.polygon
        .map((point) => `${percent(point.x)},${percent(point.y)}`)
        .join(" ");
      const pressed = chosenZone === zone.zone_id ? ' class="chosen"' : "";
      return `<polygon data-filter="zone" data-value="${esc(zone.zone_id)}" points="${points}" style="fill-opacity: ${Number((strength * 0.7).toFixed(3))}"${pressed} />`;
    })
    .join("");
  const labels = drawn
    .map((zone) => {
      const x =
        zone.polygon.reduce((sum, point) => sum + point.x, 0) /
        zone.polygon.length;
      const y =
        zone.polygon.reduce((sum, point) => sum + point.y, 0) /
        zone.polygon.length;
      const entry = entryOf(zone);
      const shown = fmtMeasure(measureValue(entry, measure), measure);
      return `<button type="button" class="stats-zone" data-filter="zone" data-value="${esc(zone.zone_id)}" style="left: ${percent(x)}%; top: ${percent(y)}%" aria-pressed="${chosenZone === zone.zone_id}" title="${esc(`${zone.name}: ${countsText(entry)}`)}">${esc(zone.name)} <b>${esc(shown)}</b></button>`;
    })
    .join("");
  return (
    `<div class="stats-zone-map">${imageHtml}` +
    `<svg viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">${polygons}</svg>` +
    `${labels}</div>`
  );
}

// ---------- Event types ----------

// The table's columns: the value rows are sorted by, and whether the
// first click sorts highest first.
export const TYPE_COLUMNS = [
  { id: "name", label: "Event type", descending: false },
  { id: "events", label: "Events", descending: true },
  { id: "anomalies", label: "Anomalies", descending: true },
  { id: "rate", label: "Anomaly rate", descending: true },
  { id: "severity", label: "Severity", descending: true },
  { id: "followed", label: "Followed up", descending: true },
];
export const DEFAULT_SORT = { column: "anomalies", descending: true };

const followedShare = (entry) => rate(entry.followed_up, entry.anomalies);

const TYPE_VALUES = {
  events: (entry) => entry.events,
  anomalies: (entry) => entry.anomalies,
  rate: (entry) => rate(entry.anomalies, entry.events) ?? -1,
  // By the share of high anomalies, then of medium ones.
  severity: (entry) =>
    entry.anomalies ? (entry.high * 1000 + entry.medium) / entry.anomalies : -1,
  followed: (entry) => followedShare(entry) ?? -1,
};

// The event types in the table's order. Equal rows are in name order.
export function sortEventTypes(entries, sort = DEFAULT_SORT) {
  const name = (entry) => entryName("type", entry);
  const direction = sort.descending ? -1 : 1;
  return [...entries].sort((a, b) => {
    const byName = name(a).localeCompare(name(b));
    if (sort.column === "name") return direction * byName;
    const value = TYPE_VALUES[sort.column] ?? TYPE_VALUES.anomalies;
    return direction * (value(a) - value(b)) || byName;
  });
}

// The sort after a click on a column: its first direction, or the
// other direction when it was already the sorted one.
export function nextSort(sort, column) {
  if (sort.column === column) return { column, descending: !sort.descending };
  const known = TYPE_COLUMNS.find((item) => item.id === column);
  return known ? { column, descending: known.descending } : sort;
}

// "6 high, 17 medium, 35 low".
export function severityText(entry) {
  return `${fmtCount(entry.high)} high, ${fmtCount(entry.medium)} medium, ${fmtCount(entry.low)} low`;
}

function severityBarHtml(entry) {
  if (!entry.anomalies) return "–";
  const parts = ["high", "medium", "low"]
    .filter((severity) => entry[severity])
    .map(
      (severity) =>
        `<i class="${severity}" style="width: ${Number(((entry[severity] / entry.anomalies) * 100).toFixed(2))}%"></i>`,
    )
    .join("");
  const text = severityText(entry);
  return `<span class="stats-sev" role="img" title="${esc(text)}" aria-label="${esc(text)}">${parts}</span>`;
}

// A table of the event types. A heading is a button that sorts, and a
// row's name is a button that filters on the event type.
export function eventTypesHtml(entries, sort = DEFAULT_SORT, chosenType) {
  if (entries.length === 0)
    return '<p class="stats-none">Nothing in this period.</p>';
  const head = TYPE_COLUMNS.map((column) => {
    const sorted = sort.column === column.id;
    const order = sorted
      ? sort.descending
        ? "descending"
        : "ascending"
      : "none";
    const mark = sorted ? (sort.descending ? " ▼" : " ▲") : "";
    const numeric = !["name", "severity"].includes(column.id);
    return `<th scope="col" aria-sort="${order}"${numeric ? ' class="num"' : ""}><button type="button" data-sort="${column.id}">${esc(column.label)}${mark}</button></th>`;
  }).join("");
  const body = sortEventTypes(entries, sort)
    .map((entry) => {
      const pressed = chosenType === entry.event_type_id;
      const mark = pressed ? "chosen" : chosenType !== null ? "faded" : "";
      const name = entryName("type", entry);
      return (
        `<tr data-filter="type" data-value="${entry.event_type_id}"${mark ? ` class="${mark}"` : ""}>` +
        `<th scope="row"><button type="button" class="stats-type" data-filter="type" data-value="${entry.event_type_id}" aria-pressed="${pressed}">${esc(name)}</button></th>` +
        `<td class="num">${esc(fmtCount(entry.events))}</td>` +
        `<td class="num">${esc(fmtCount(entry.anomalies))}</td>` +
        `<td class="num">${esc(fmtRate(rate(entry.anomalies, entry.events)))}</td>` +
        `<td>${severityBarHtml(entry)}</td>` +
        `<td class="num">${esc(fmtShare(followedShare(entry)))}</td>` +
        `</tr>`
      );
    })
    .join("");
  return `<table class="facts stats-types"><thead><tr>${head}</tr></thead><tbody>${body}</tbody></table>`;
}

// ---------- Filter options and chips ----------

const found = (kind, entries, key) =>
  entries.find((entry) => String(entryKey(kind, entry)) === String(key));

// The options of the four dropdowns, from the latest answer: only values
// with events in the period. A chosen value that has none is still
// offered, so the dropdown can show it. "No zone" comes after the zones.
export function filterOptions(data, state) {
  const lists = {
    camera: data.cameras,
    zone: data.zones,
    object: data.object_types,
    type: data.event_types,
  };
  const options = {};
  for (const [kind, entries] of Object.entries(lists)) {
    options[kind] = entries
      .filter((entry) => entryKey(kind, entry) !== null)
      .map((entry) => ({
        value: String(entryKey(kind, entry)),
        label: entryName(kind, entry, { withCamera: true }),
      }))
      .sort(
        (a, b) =>
          (a.value === NO_ZONE) - (b.value === NO_ZONE) ||
          a.label.localeCompare(b.label),
      );
    const chosen = state[kind];
    if (
      chosen !== null &&
      !options[kind].some((option) => option.value === String(chosen))
    )
      options[kind].unshift({
        value: String(chosen),
        label: filterName(kind, chosen, data),
      });
  }
  return options;
}

// The name of a chosen filter value, from the answer's lists.
export function filterName(kind, key, data) {
  const lists = {
    camera: data.cameras,
    zone: data.zones,
    object: data.object_types,
    type: data.event_types,
  };
  const entry = found(kind, lists[kind] ?? [], key);
  if (entry) return entryName(kind, entry, { withCamera: true });
  if (kind === "camera") return cameraName(null, key);
  if (kind === "object") return objectLabel(key);
  if (kind === "zone" && key === NO_ZONE) return "No zone";
  return kind === "type" ? `Event type ${key}` : "Zone";
}

const CHIP_LABELS = {
  camera: "Camera",
  zone: "Zone",
  object: "Object type",
  type: "Event type",
};

// One chip per filter that is set: its key and its text, such as
// "Camera: Entrance" and "Tuesday 02:00–03:00".
export function chips(state, data) {
  const list = [];
  for (const kind of ["camera", "zone", "object", "type"])
    if (state[kind] !== null)
      list.push({
        key: kind,
        text: `${CHIP_LABELS[kind]}: ${filterName(kind, state[kind], data)}`,
      });
  if (state.weekday !== null)
    list.push({ key: "time", text: timeText(state.weekday, state.hour) });
  return list;
}

export function chipsHtml(list) {
  return list
    .map(
      (chip) =>
        `<button type="button" class="stats-chip" data-clear="${chip.key}" aria-label="Remove the filter ${esc(chip.text)}">${esc(chip.text)} <span aria-hidden="true">✕</span></button>`,
    )
    .join("");
}

// ---------- Event log link ----------

// What the Event log is opened with: the period and the camera, zone
// and event type that are set (applyFilters in js/anomaly-filters.js).
// The Event log filters one continuous time range, so an hour can only
// be carried over for a single day, and it has no filter for object
// type or weekday: missing names what could not be carried over. A
// single day that is not the chosen weekday has no events here, and
// its hour is not carried over either, so that the Event log does not
// look like the same selection.
export function eventLogValues(state) {
  const values = { start_date: state.from, end_date: state.to };
  if (state.camera !== null) values.camera_id = state.camera;
  if (state.zone !== null && state.zone !== NO_ZONE)
    values.zone_id = state.zone;
  if (state.type !== null) values.event_type_id = state.type;
  const missing = [];
  if (state.zone === NO_ZONE) missing.push("events without a zone");
  if (state.object !== null) missing.push("object type");
  if (state.weekday !== null) {
    if (state.from === state.to && weekdayOf(state.from) === state.weekday) {
      const hour = String(state.hour).padStart(2, "0");
      values.start_time = `${hour}:00`;
      values.end_time = `${hour}:59`;
    } else {
      missing.push("weekday", "hour of the day");
    }
  }
  return { values, missing };
}

// "The Event log does not filter on object type, weekday or hour of the
// day.", or "" when everything is carried over.
export function eventLogNote(missing) {
  if (missing.length === 0) return "";
  const list =
    missing.length === 1
      ? missing[0]
      : `${missing.slice(0, -1).join(", ")} or ${missing.at(-1)}`;
  return `The Event log does not filter on ${list}.`;
}

// Statistics places an event by when it occurred, while the Event log
// lists anomaly rows by detected_at, and an event can have more than one.
// The difference is accepted, so the link says so.
export const EVENT_LOG_DETECTED_NOTE =
  "The Event log lists each anomaly by when it was detected, and one event can have several, so its count can differ slightly.";

// The link to the Event log: off, with the reason, when the filters match
// no anomalies, since the Event log would drop a camera or event type it
// has no anomalies for; otherwise on, with eventLogNote and the
// detection-time note. With the link off there is no count to compare,
// so only the reason is shown.
export function eventLogLink(state, data) {
  if (data.totals.anomalies === 0)
    return {
      disabled: true,
      note: "No anomalies to show for these filters.",
    };
  const unfiltered = eventLogNote(eventLogValues(state).missing);
  return {
    disabled: false,
    note: unfiltered
      ? `${unfiltered} ${EVENT_LOG_DETECTED_NOTE}`
      : EVENT_LOG_DETECTED_NOTE,
  };
}

// ---------- What if the threshold were different? ----------

// What the what-if card shows: "none" without an event type, "fixed" for
// one whose threshold cannot be tried, "empty" for one without measured
// events, else "controls".
export function whatIfCase(state, data) {
  if (state.type === null) return "none";
  if (!data.what_if) return "fixed";
  return data.what_if.measured > 0 ? "controls" : "empty";
}

export function whatIfMessage(kind, typeName) {
  return {
    none: "Choose an event type to try another threshold.",
    fixed: `${typeName} has no threshold that can be tried here.`,
    empty: "No measured values in this period.",
  }[kind];
}

// The threshold the card starts at: the one in the address, else the
// typical threshold of the flagged events, else the highest value.
export function whatIfStart(state, whatIf) {
  return state.threshold ?? whatIf.typical_threshold ?? whatIf.max;
}

// The slider's step: the values' range in SLIDER_STEPS steps.
export function sliderStep(whatIf) {
  const range = whatIf.max - whatIf.min;
  return range > 0 ? range / SLIDER_STEPS : 0;
}

// A threshold as the number field shows it: 4 significant digits.
export function thresholdNumber(value) {
  return Number(Number(value).toPrecision(4));
}

// The threshold a number field's text gives; null unless it is a finite
// number above 0.
export function parseThreshold(text) {
  const trimmed = String(text ?? "")
    .trim()
    .replace(",", ".");
  if (trimmed === "") return null;
  const value = Number(trimmed);
  return Number.isFinite(value) && value > 0 ? value : null;
}

// Where a value is between the lowest and the highest, as a percentage.
export function histogramPosition(value, whatIf) {
  const range = whatIf.max - whatIf.min;
  if (!(range > 0)) return value < whatIf.min ? 0 : 100;
  const share = ((value - whatIf.min) / range) * 100;
  return Number(Math.min(100, Math.max(0, share)).toFixed(3));
}

// A histogram of the measured values: one bar per bin, its height the
// bin's events against the highest bin's. A line marks the tried
// threshold; the bars wholly above it are marked, the one it crosses is
// not. A dashed line marks the typical threshold when there is one.
export function histogramHtml(whatIf, threshold) {
  const bins = whatIf.distribution;
  const highest = Math.max(1, ...bins.map((bin) => bin.events));
  const measure = (value) => formatMeasure(value, whatIf.unit);
  const bars = bins
    .map((bin) => {
      const above = threshold !== null && bin.from >= threshold;
      const text = `${measure(bin.from)}–${measure(bin.to)}: ${plural(bin.events, "event", "events")}`;
      // A bin with events always shows, however small beside the highest.
      const height = bin.events
        ? Number(Math.max(1.5, (bin.events / highest) * 100).toFixed(2))
        : 0;
      return `<li${above ? ' class="above"' : ""} title="${esc(text)}"><i style="height: ${height}%"></i><span class="visually-hidden">${esc(text)}</span></li>`;
    })
    .join("");
  // A line's text is on its right, or on its left near the right edge.
  const line = (value, name, text) => {
    const position = histogramPosition(value, whatIf);
    return `<span class="stats-hist-line ${name}${position > 60 ? " flip" : ""}" style="left: ${position}%"><span>${esc(text)}</span></span>`;
  };
  const typical =
    whatIf.typical_threshold === null
      ? ""
      : line(
          whatIf.typical_threshold,
          "typical",
          `Typical now: ${measure(whatIf.typical_threshold)}`,
        );
  const tried =
    threshold === null
      ? ""
      : line(threshold, "tried", `Tried: ${measure(threshold)}`);
  return (
    `<div class="stats-hist"><ol class="stats-hist-bars" style="--bins: ${bins.length}">${bars}</ol>${typical}${tried}</div>` +
    `<div class="stats-hist-axis" aria-hidden="true"><span>${esc(measure(whatIf.min))}</span><span>${esc(measure(whatIf.max))}</span></div>`
  );
}

// The result of a tried threshold: the sentence and the difference from
// what was flagged, with the tone the difference is shown in.
export function whatIfResult(result) {
  const threshold = formatMeasure(result.threshold, result.unit);
  const difference = result.would_flag - result.flagged;
  return {
    text:
      `With a threshold of ${threshold}, ${fmtCount(result.would_flag)} of ` +
      `${plural(result.measured, "event", "events")} would have been flagged. ` +
      `${fmtCount(result.flagged)} ${result.flagged === 1 ? "was" : "were"} flagged.`,
    difference:
      difference === 0
        ? "the same number"
        : `${fmtCount(Math.abs(difference))} ${difference > 0 ? "more" : "fewer"}`,
    tone: difference > 0 ? "worse" : difference < 0 ? "better" : "neutral",
  };
}

// "3 events have no stored value and are left out.", or "" for none.
export function leftOutText(unmeasured) {
  if (!unmeasured) return "";
  return unmeasured === 1
    ? "1 event has no stored value and is left out."
    : `${fmtCount(unmeasured)} events have no stored value and are left out.`;
}

// ---------- Empty ----------

// What the view says instead of the charts when the period has no
// events; null when it has some.
export function emptyText(state, data) {
  if (data.totals.events > 0) return null;
  return hasFilters(state)
    ? "No events match the filters."
    : "No events in this period.";
}
