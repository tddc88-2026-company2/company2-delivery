// Start page: one day of anomalies. Pure helpers that work out the
// day's bounds, counts and hour groups and turn them into HTML. No DOM
// access, so they can be unit tested in Node; js/day-overview.js fetches
// the data and writes it into the page.
import { anomalyCard } from "./render.js";
import { esc, severityLabel, twoDigits } from "./format.js";

// Days and hours are Stockholm's, like the API's hourly counts.
export const TIME_ZONE = "Europe/Stockholm";
// The newest hour with anomalies is open; older ones are folded.
export const OPEN_HOURS = 1;
// The most anomalies one request lists (the API's own maximum).
export const DAY_LIMIT = 500;
// Severities from the most to the least severe, as format.js names them.
export const SEVERITIES = ["high", "medium", "low"];

// "YYYY-MM-DD" of a moment in Stockholm.
export function stockholmDate(moment = new Date()) {
  return moment.toLocaleDateString("sv-SE", { timeZone: TIME_ZONE });
}

// The hour, 0–23, of a moment in Stockholm.
export function stockholmHour(moment) {
  return Number(
    new Intl.DateTimeFormat("en-GB", {
      timeZone: TIME_ZONE,
      hour: "2-digit",
      hourCycle: "h23",
    }).format(moment),
  );
}

// How many minutes Stockholm's clock is ahead of UTC at a moment.
function offsetMinutes(moment) {
  const parts = Object.fromEntries(
    new Intl.DateTimeFormat("en-GB", {
      timeZone: TIME_ZONE,
      hourCycle: "h23",
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
    })
      .formatToParts(moment)
      .map((p) => [p.type, p.value]),
  );
  const clock = Date.UTC(
    Number(parts.year),
    Number(parts.month) - 1,
    Number(parts.day),
    Number(parts.hour),
    Number(parts.minute),
    Number(parts.second),
  );
  return Math.round((clock - moment.getTime()) / 60000);
}

// The moment Stockholm's day "YYYY-MM-DD" begins. Summer time starts and
// ends at night, never at midnight, so the offset at the guess is right
// after one correction.
export function stockholmMidnight(date) {
  const [y, m, d] = date.split("-").map(Number);
  const guess = Date.UTC(y, m - 1, d);
  const first = guess - offsetMinutes(new Date(guess)) * 60000;
  return new Date(guess - offsetMinutes(new Date(first)) * 60000);
}

// The first moment of hour (0–23) on Stockholm's day "YYYY-MM-DD", or
// null for the hour summer time skips. Stockholm is 1 or 2 hours ahead of
// UTC, so the hour starts at one of two moments; the earlier one that is
// that hour wins, which on the night summer time ends covers both 02:xx.
export function hourStart(date, hour) {
  const [y, m, d] = date.split("-").map(Number);
  const clock = Date.UTC(y, m - 1, d, hour);
  for (const ahead of [2, 1]) {
    const moment = new Date(clock - ahead * 3600000);
    if (stockholmDate(moment) === date && stockholmHour(moment) === hour)
      return moment;
  }
  return null;
}

// The first and last millisecond of an hour of a Stockholm day, for the
// API's start_time and end_time; null for the hour summer time skips.
export function hourBounds(date, hour) {
  const start = hourStart(date, hour);
  if (!start) return null;
  let next = null;
  for (let h = hour + 1; h < 24 && !next; h++) next = hourStart(date, h);
  next ??= stockholmMidnight(addDays(date, 1));
  return {
    start: start.toISOString(),
    end: new Date(next.getTime() - 1).toISOString(),
  };
}

// "HH:MM" of a moment on Stockholm's clock.
function stockholmClock(moment) {
  return new Intl.DateTimeFormat("en-GB", {
    timeZone: TIME_ZONE,
    hour: "2-digit",
    minute: "2-digit",
    hourCycle: "h23",
  }).format(moment);
}

// The first and last millisecond of the minute time ("HH:MM") of
// Stockholm's day "YYYY-MM-DD", for the API's start_time and end_time.
// On the night summer time ends, 02:xx comes twice: the minute starts at
// the first and ends with the second. A minute summer time skips has
// neither, so it starts where the clock jumps to 03:00 and ends just
// before. A range inside that hour, such as 02:30–02:45 on that date, is
// therefore empty, and the filters say the start is after the end.
export function minuteBounds(date, time) {
  const [y, m, d] = date.split("-").map(Number);
  const [hour, minute] = time.split(":").map(Number);
  const clock = Date.UTC(y, m - 1, d, hour, minute);
  const at = (ahead) => {
    const moment = new Date(clock - ahead * 3600000);
    return stockholmDate(moment) === date && stockholmClock(moment) === time
      ? moment
      : null;
  };
  const first = at(2) ?? at(1);
  if (!first) {
    const jump = hourStart(date, hour + 1);
    return {
      start: jump.toISOString(),
      end: new Date(jump.getTime() - 1).toISOString(),
    };
  }
  const last = at(1) ?? first;
  return {
    start: first.toISOString(),
    end: new Date(last.getTime() + 59999).toISOString(),
  };
}

// The day to show after the clock has moved on: a page that showed today
// moves on to the new today; one showing another day stays on it.
export function followedDay(shown, previousToday, today) {
  return shown === previousToday ? today : shown;
}

// The date n days after "YYYY-MM-DD" (n may be negative).
export function addDays(date, n) {
  const [y, m, d] = date.split("-").map(Number);
  return new Date(Date.UTC(y, m - 1, d + n)).toISOString().slice(0, 10);
}

// The first and last millisecond of a Stockholm day, as the API's
// start_time and end_time (both inclusive, like the Event log's dates).
export function dayBounds(date) {
  const start = stockholmMidnight(date);
  const end = new Date(stockholmMidnight(addDays(date, 1)).getTime() - 1);
  return { start: start.toISOString(), end: end.toISOString() };
}

// The query for one day's anomalies, newest first.
export function dayQuery(date, limit = DAY_LIMIT) {
  const { start, end } = dayBounds(date);
  return new globalThis.URLSearchParams({
    start_time: start,
    end_time: end,
    limit: String(limit),
  });
}

// "Thursday" and "20 Nov" for the heading.
export function dayHeading(date) {
  const [y, m, d] = date.split("-").map(Number);
  const noon = new Date(Date.UTC(y, m - 1, d, 12));
  const format = (options) =>
    noon.toLocaleDateString("en-GB", { timeZone: "UTC", ...options });
  return {
    weekday: format({ weekday: "long" }),
    day: format({ day: "numeric", month: "short" }),
  };
}

export function severityOf(anomaly) {
  return severityLabel(anomaly).toLowerCase();
}

// Is anomaly detected on Stockholm's day date?
export function isOnDay(anomaly, date) {
  return stockholmDate(new Date(anomaly.detected_at)) === date;
}

// How many anomalies of each severity, and in all.
export function severityCounts(anomalies) {
  const counts = { total: anomalies.length, high: 0, medium: 0, low: 0 };
  for (const a of anomalies) counts[severityOf(a)] += 1;
  return counts;
}

// A day's count of each severity summed over its hours' counts,
// as severityCounts gives them. null when the counts per severity do not
// make up the day's total (they are missing, or the day has none), so no
// split is shown rather than a wrong one.
export function summedSeverityCounts({ total, hours }) {
  const counts = { total, high: 0, medium: 0, low: 0 };
  for (const hour of hours) {
    for (const s of SEVERITIES) counts[s] += hour[s] || 0;
  }
  const known = counts.high + counts.medium + counts.low;
  return total > 0 && known === total ? counts : null;
}

// One entry per hour, 0–23, with the count of each severity.
export function hourStacks(anomalies) {
  const hours = Array.from({ length: 24 }, (_, hour) => ({
    hour,
    total: 0,
    high: 0,
    medium: 0,
    low: 0,
  }));
  for (const a of anomalies) {
    const entry = hours[stockholmHour(new Date(a.detected_at))];
    entry.total += 1;
    entry[severityOf(a)] += 1;
  }
  return hours;
}

// The hours with anomalies, newest hour first, each with its anomalies
// newest first.
export function groupByHour(anomalies) {
  const newestFirst = [...anomalies].sort(
    (a, b) => Date.parse(b.detected_at) - Date.parse(a.detected_at),
  );
  const groups = new Map();
  for (const a of newestFirst) {
    const hour = stockholmHour(new Date(a.detected_at));
    if (!groups.has(hour)) groups.set(hour, []);
    groups.get(hour).push(a);
  }
  return [...groups.entries()]
    .sort(([a], [b]) => b - a)
    .map(([hour, list]) => ({ hour, anomalies: list }));
}

// Is the group open? An hour the user opened or folded keeps that;
// otherwise only the newest hour is open (OPEN_HOURS).
export function isHourOpen(index, hour, toggled = new Map()) {
  return toggled.has(hour) ? toggled.get(hour) : index < OPEN_HOURS;
}

const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;

// An hour heading's count: "25 anomalies", or "25 of 150 anomalies" when
// the hour's total is more than the number listed. events: counts
// events.
export function hourCountText(listed, { total = listed, events = false } = {}) {
  const [one, many] = events ? ["event", "events"] : ["anomaly", "anomalies"];
  return total > listed
    ? `${listed} of ${total} ${many}`
    : plural(listed, one, many);
}

// The day's numbers, with what each severity means as its title.
// They say the rule of severityLabel in format.js and _severity in
// part3/backend/repositories/postgres_repo.py: a measured value's score
// is how far above its applied threshold it is (High from one scale above
// it, see part2/internal/processor/score.go), and an event without a
// measured value gets its Flag rule's severity, else its event type's
// default, else Low. Update the texts when that rule changes.
const SEVERITY_TITLES = {
  high:
    "Far above its threshold, by its usual spread or more. An event " +
    "without a measured value is High when its Flag rule or event type " +
    "says High",
  medium:
    "Clearly above its threshold. An event without a measured value is " +
    "Medium when its Flag rule or event type says Medium",
  low:
    "Just above its threshold. An event without a measured value is Low " +
    "unless its Flag rule or event type says otherwise",
};

export function splitHtml(counts) {
  return SEVERITIES.map(
    (s) =>
      `<span class="pill ${s}" title="${esc(SEVERITY_TITLES[s])}">${counts[s]} ${s}</span>`,
  ).join("");
}

// The part of an hour's bar each severity fills, in percent, from the
// bottom (low) up: the severity's share of the hour's anomalies whose
// severity is known. Empty for an hour without any.
export function severityShares(hour) {
  const known = SEVERITIES.reduce((sum, s) => sum + (hour[s] || 0), 0);
  if (!known) return [];
  return ["low", "medium", "high"]
    .filter((s) => hour[s] > 0)
    .map((s) => ({ severity: s, percent: (hour[s] / known) * 100 }));
}

// An hour bar's title and hidden text: its count, and the count of each
// severity when they make up all of it, e.g. "10:00: 1000
// anomalies (500 high, 250 medium, 250 low)". The split then also
// reaches screen readers and users who cannot tell the colours apart.
export function hourBarLabel(hour) {
  const label = `${twoDigits(hour.hour)}:00: ${plural(hour.total, "anomaly", "anomalies")}`;
  const counted = SEVERITIES.map((s) => hour[s] || 0);
  const known = counted.reduce((sum, n) => sum + n, 0);
  if (!hour.total || known !== hour.total) return label;
  return `${label} (${SEVERITIES.map((s, i) => `${counted[i]} ${s}`).join(", ")})`;
}

// One column per hour: its bar is measured against the busiest hour and
// split by severity (severityShares). On a day with more anomalies than
// one request lists, the counts per severity come from the API, so the
// split covers the anomalies the list leaves out too. An hour
// whose severities are not known is one colour. On today, the current
// hour is marked and later hours are faded. Each column's count, and its
// split when known (hourBarLabel), is in its title and its hidden text.
// An hour with anomalies is a button that shows only that hour's
// anomalies; the selected hour is pressed and the others are dimmed.
export function hourBarsHtml(
  stacks,
  { currentHour = null, selectedHour = null } = {},
) {
  const busiest = Math.max(1, ...stacks.map((h) => h.total));
  return stacks
    .map((h) => {
      const label = hourBarLabel(h);
      const height = (h.total / busiest) * 100;
      const shares = severityShares(h);
      const segments = !h.total
        ? ""
        : shares.length
          ? shares
              .map(
                ({ severity, percent }) =>
                  `<span class="day-seg ${severity}" style="height: ${(percent * height) / 100}%"></span>`,
              )
              .join("")
          : `<span class="day-seg all" style="height: ${height}%"></span>`;
      const state =
        currentHour === null
          ? ""
          : h.hour === currentHour
            ? " now"
            : h.hour > currentHour
              ? " later"
              : "";
      const selected =
        selectedHour === null
          ? ""
          : h.hour === selectedHour
            ? " selected"
            : " dimmed";
      const stack = `<span class="day-stack">${segments}</span><span class="visually-hidden">${label}</span>`;
      const column = h.total
        ? `<button type="button" class="day-bar" data-hour="${h.hour}" aria-pressed="${h.hour === selectedHour}">${stack}</button>`
        : stack;
      return `<li class="day-hour${h.total ? "" : " no-anomalies"}${state}${selected}" title="${label}">${column}</li>`;
    })
    .join("");
}

// The hour labels under the bars: every third hour.
export function hourAxisHtml() {
  return Array.from(
    { length: 24 },
    (_, hour) => `<span>${hour % 3 === 0 ? twoDigits(hour) : ""}</span>`,
  ).join("");
}

// The hour groups to list: all of them, or only the selected hour's.
export function visibleGroups(groups, selectedHour = null) {
  return selectedHour === null
    ? groups
    : groups.filter((g) => g.hour === selectedHour);
}

// How many of an hour's anomalies the list holds, and how many its bar
// counts (null without a bar). hours is the per-hour counts from
// /anomalies/hourly-counts ([{ hour, total, high, medium, low }]).
export function hourCounts(anomalies, hours, hour) {
  const bar = hours?.find((h) => h.hour === hour);
  const listed = anomalies.filter(
    (a) => stockholmHour(new Date(a.detected_at)) === hour,
  ).length;
  return { listed, total: bar ? bar.total : null };
}

// Whether the list holds fewer of an hour's anomalies than its bar counts.
// On a day with more anomalies than one request lists, the list
// holds the newest DAY_LIMIT, so the oldest hour in it can be only partly
// there, and older hours not at all.
export function hourIsIncomplete(anomalies, hours, hour) {
  const { listed, total } = hourCounts(anomalies, hours, hour);
  return total !== null && listed < total;
}

// The line above the list while an hour is selected. counts is given when
// the hour is still incomplete after its own anomalies were fetched: an
// hour with more than DAY_LIMIT of its own lists only its newest.
// failed: the hour's own anomalies could not be fetched.
export function hourFilterText(hour, counts = null, { failed = false } = {}) {
  const h = String(hour).padStart(2, "0");
  const range = `${h}:00–${h}:59`;
  if (failed) return `Could not load all of ${range}.`;
  if (!counts || counts.total === null || counts.listed >= counts.total)
    return `Showing ${range}`;
  return `Showing the newest ${counts.listed} of ${counts.total} at ${range}. The Event log lists them all.`;
}

// The Event log filters for what the start page shows: the day,
// and the selected hour when there is one. See applyFilters in
// js/anomaly-filters.js; the end time includes its whole minute.
export function dayLogFilters(date, hour = null) {
  if (hour === null) return { date };
  const h = String(hour).padStart(2, "0");
  return { date, start_time: `${h}:00`, end_time: `${h}:59` };
}

// The day's anomalies per hour. An open hour lists its cards; a folded one
// shows its count and a dot per anomaly, and opens with its button.
// hours: the per-hour totals ([{ hour, total }]) on a day with more
// anomalies than one request lists, so a heading that lists only part of
// its hour also gives the hour's total, as its bar does.
export function dayListHtml(groups, toggled = new Map(), hours = null) {
  return groups
    .map((group, index) => {
      const open = isHourOpen(index, group.hour, toggled);
      const listed = group.anomalies.length;
      const total = hours?.find((h) => h.hour === group.hour)?.total;
      const count = hourCountText(listed, { total });
      const dots = group.anomalies
        .map((a) => `<i class="${severityOf(a)}"></i>`)
        .join("");
      const id = `dayHour${twoDigits(group.hour)}`;
      return `<section class="hour-group${open ? " open" : ""}" data-hour="${group.hour}">
        <h3 class="hour-head"><button type="button" class="hour-toggle" data-hour="${group.hour}" aria-expanded="${open}" aria-controls="${id}"><b>${twoDigits(group.hour)}:00</b><span class="hour-count">${count}</span><span class="hour-dots" aria-hidden="true">${dots}</span><span class="hour-open">${open ? "Hide" : "Show"}</span></button></h3>
        <div class="cardlist hour-cards" id="${id}"${open ? "" : " hidden"}>${group.anomalies.map(anomalyCard).join("")}</div>
      </section>`;
    })
    .join("");
}
