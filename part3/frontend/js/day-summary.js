// Start page: the day's AI summary (T3-30). "✦ Summarize this day" asks
// Part 3, which counts the day's facts, has the AI put them into a few
// points and checks them against the facts. A finished day's summary is
// stored, so it is shown as soon as the day is; today's covers the day so
// far. Each point opens the Event log filtered to what it is about. The
// button is hidden when Part 3 has no AI key (U3-30-06).
import { getJson, postJson } from "./api.js";
import { esc } from "./format.js";

const element = (id) => document.getElementById(id);

const state = {
  date: null,
  today: false,
  available: false,
  summary: null,
  open: false,
  loading: false,
  error: "",
};

// Only the latest request may fill the card, so a slow answer for a day
// the user has left never shows.
let latestRequest = 0;
let openPoint = () => {};

// "Saturday 21 November 2026" -> "Saturday 21 November".
export function shortTitle(title) {
  return String(title ?? "").replace(/ \d{4}$/, "");
}

// The card's heading: the day, or today until when it covers.
export function summaryTitle(summary) {
  if (!summary) return "";
  return summary.so_far
    ? `Today so far, until ${summary.until}`
    : shortTitle(summary.title);
}

// When a stored summary was made, as "Made 22 Nov, 14:17".
export function summaryMeta(summary, timeZone = "Europe/Stockholm") {
  if (!summary) return "";
  if (summary.so_far) return `Covers the day until ${summary.until}`;
  if (!summary.created_at) return "";
  const made = new Date(summary.created_at);
  const day = made.toLocaleDateString("en-GB", {
    timeZone,
    day: "numeric",
    month: "short",
  });
  const time = made.toLocaleTimeString("en-GB", {
    timeZone,
    hour: "2-digit",
    minute: "2-digit",
  });
  return `Made ${day}, ${time}`;
}

// The points as a list of links; a quiet day's one sentence as text.
export function summaryPointsHtml(summary) {
  if (!summary?.points?.length) return "";
  if (summary.quiet)
    return `<p class="ai-summary-quiet">${esc(summary.points[0].text)}</p>`;
  const items = summary.points.map(
    (point, index) =>
      `<li><button type="button" class="ai-summary-point" data-point="${index}">${esc(point.text)}<span class="ai-summary-go" aria-hidden="true">→</span></button></li>`,
  );
  return `<ul class="ai-summary-points">${items.join("")}</ul>`;
}

// What a point opens: its filters on the summary's day.
export function pointTarget(summary, index) {
  const point = summary?.points?.[index];
  if (!point) return null;
  return { date: summary.date, ...point.filters };
}

function render() {
  const button = element("daySummarize");
  const card = element("daySummary");
  if (!button || !card) return;
  button.hidden = !state.available || state.open;
  button.disabled = state.loading;
  card.hidden = !state.available || !state.open;
  if (card.hidden) return;

  const summary = state.summary;
  element("daySummaryTitle").textContent = state.loading
    ? ""
    : summaryTitle(summary);
  const status = element("daySummaryStatus");
  status.textContent = state.loading ? "Summarizing…" : state.error;
  status.classList.toggle("error", !state.loading && Boolean(state.error));
  status.hidden = !state.loading && !state.error;
  card.setAttribute("aria-busy", String(state.loading));

  const shown = !state.loading && !state.error && summary;
  element("daySummaryBody").innerHTML = shown ? summaryPointsHtml(summary) : "";
  const foot = element("daySummaryFoot");
  foot.hidden = state.loading;
  element("daySummaryMeta").textContent = shown ? summaryMeta(summary) : "";
  element("daySummaryRegenerate").textContent =
    shown && summary.so_far ? "Update" : shown ? "Regenerate" : "Try again";
}

// The day the start page shows. A finished day's stored summary opens at
// once; on another day the card closes.
export async function showSummaryDay(date, today) {
  if (date === state.date && today === state.today) return;
  const request = ++latestRequest;
  Object.assign(state, {
    date,
    today,
    summary: null,
    open: false,
    loading: false,
    error: "",
  });
  render();
  try {
    const answer = await getJson(
      `/day-summary?date=${encodeURIComponent(date)}`,
    );
    if (request !== latestRequest) return;
    state.available = Boolean(answer.available);
    state.summary = answer.summary ?? null;
    state.open = Boolean(state.summary);
  } catch (err) {
    if (request !== latestRequest) return;
    console.warn("Failed to load the day summary of", date, err);
    state.available = false;
  }
  render();
}

export async function summarize() {
  const request = ++latestRequest;
  const date = state.date;
  Object.assign(state, { open: true, loading: true, error: "" });
  render();
  try {
    const summary = await postJson(
      `/day-summary?date=${encodeURIComponent(date)}`,
    );
    if (request !== latestRequest) return;
    state.summary = summary;
  } catch (err) {
    if (request !== latestRequest) return;
    console.warn("Failed to summarize", date, err);
    // Part 3's message, such as "The AI's text did not match the day's
    // data" (U3-30-05).
    state.error =
      err.status && err.message && !err.message.includes(" returned ")
        ? err.message
        : "The summary could not be made. Try again.";
  }
  state.loading = false;
  render();
}

function openSummary() {
  // A summary already made for this day is shown again without asking.
  if (state.summary && state.summary.date === state.date) {
    state.open = true;
    render();
    return;
  }
  void summarize();
}

function closeSummary() {
  state.open = false;
  if (state.loading) latestRequest += 1;
  state.loading = false;
  state.error = "";
  render();
}

// onOpen({ date, camera_id, zone_id, event_type_id, anomaly_type,
// start_time, end_time, view }) opens the Event log, or the Saved page for
// view "saved", filtered to a point.
export function initDaySummary(onOpen) {
  openPoint = onOpen;
  element("daySummarize")?.addEventListener("click", openSummary);
  element("daySummaryClose")?.addEventListener("click", closeSummary);
  element("daySummaryRegenerate")?.addEventListener("click", () => {
    void summarize();
  });
  element("daySummaryBody")?.addEventListener("click", (event) => {
    const button = event.target.closest(".ai-summary-point");
    if (!button) return;
    const target = pointTarget(state.summary, Number(button.dataset.point));
    if (target) openPoint(target);
  });
}
