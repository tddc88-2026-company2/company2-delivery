// Detail panel: the core fields of one anomaly, opened from the start
// page, Saved and the event log.
import {
  addAnomalyComment,
  addEventComment,
  getJson,
  setEventNormal,
  API_BASE,
} from "./api.js";
import {
  anomalyHeadline,
  comparisonValues,
  eventRows,
  hasMeasuredValue,
  isUserLimit,
  isUserThreshold,
  measuredValue,
  metricText,
  normalEventHeadline,
  whatHappened,
} from "./anomaly-content.js";
import {
  anomalyTypeLabel,
  cameraName,
  esc,
  fmtDateTime,
  metricLabel,
  objectLabel,
  severityLabel,
} from "./format.js";
import { starButton } from "./render.js";
import { itemAttribute, starItem } from "./star.js";
import { mountOverlay } from "./video-overlay.js";

// Only the latest request may fill the panel, so a slow response for a
// previously selected anomaly never replaces the current one.
let latestRequest = 0;
let previousFocus = null;
// Whose notes the panel shows, { kind: "anomaly" | "event", id }: the
// anomaly's, or a normal event's own; null while none.
let notesTarget = null;
let activeKind = "anomaly";
// The anomaly or event the panel shows, as opened, or null when closed.
let shown = null;
let sendingNote = false;
let currentNotes = [];
let locallyAddedNotes = [];
let notesLoadFailed = false;
// Told the open item's ID, or null on close, so main.js can keep it in the URL.
let onAnomalyChange = () => {};
let onEventChange = () => {};
// Told after an event is marked as normal or as an anomaly again, so the
// lists that show it can reload.
let onNormalChange = () => {};
// What the "Mark as normal" button changes: { eventId, normal }, where
// normal is what a click sets; null while it is hidden.
let normalTarget = null;
let markingNormal = false;
// Removes the markings over the video (T3-34) when another item opens.
let removeVideoMarkings = () => {};

const el = (id) => document.getElementById(id);

function setNotesMessage(message) {
  el("detailNotes").textContent = message;
}

// HTML escaping follows the same approach as factsTable().
export function notesHtml(notes) {
  if (notes.length === 0) {
    return "<p>No notes yet</p>";
  }

  return notes
    .map(
      (note) => `
      <div class="note">
        <p>${esc(note.text)}</p>
        <small class="meta">${esc(fmtDateTime(new Date(note.created_at)))}</small>
      </div>
    `,
    )
    .join("");
}

export function updateNoteButton() {
  el("detailNoteSubmit").disabled =
    sendingNote || !el("detailNoteInput").value.trim();
}

function renderCurrentNotes() {
  el("detailNotes").innerHTML =
    notesHtml(currentNotes) +
    (notesLoadFailed
      ? '<p role="status">Could not load existing notes. Some notes may be missing.</p>'
      : "");
}

// Where target's notes are, under the API.
function notesPath({ kind, id }) {
  const items = kind === "event" ? "events" : "anomalies";
  return `/${items}/${encodeURIComponent(id)}/comments`;
}

export async function submitNote() {
  const input = el("detailNoteInput");
  const text = input.value.trim();

  if (!text || sendingNote || notesTarget === null) return;

  const target = notesTarget;
  const request = latestRequest;

  // Lock immediately, before the first await, to prevent double submissions.
  sendingNote = true;
  input.disabled = true;
  el("detailNoteError").hidden = true;
  updateNoteButton();

  try {
    const add = target.kind === "event" ? addEventComment : addAnomalyComment;
    const note = await add(target.id, text);

    // The operator may have opened another item while POST was pending.
    if (request !== latestRequest) return;

    // Use the server's response, including its recorded timestamp.
    locallyAddedNotes.push(note);
    currentNotes.push(note);
    renderCurrentNotes();

    input.value = "";
  } catch (err) {
    if (request !== latestRequest) return;

    console.warn(`Failed to add ${target.kind} note`, target.id, err);
    el("detailNoteError").hidden = false;
    // Do not clear input: the operator must be able to retry.
  } finally {
    if (request === latestRequest) {
      sendingNote = false;
      input.disabled = false;
      updateNoteButton();
      input.focus();
    }
  }
}

export async function loadNotes(target, request = latestRequest) {
  setNotesMessage("Loading notes...");

  try {
    const notes = await getJson(notesPath(target));

    if (request !== latestRequest) return;

    notesLoadFailed = false;

    // A GET started before a successful POST may finish afterwards.
    // Keep newly submitted notes and avoid displaying duplicates.
    const ids = new Set(notes.map((note) => note.comment_id));

    currentNotes = [
      ...notes,
      ...locallyAddedNotes.filter((note) => !ids.has(note.comment_id)),
    ];

    renderCurrentNotes();
  } catch (err) {
    if (request !== latestRequest) return;

    notesLoadFailed = true;

    console.warn(`Failed to load ${target.kind} notes`, target.id, err);

    if (locallyAddedNotes.length > 0) {
      currentNotes = [...locallyAddedNotes];
      renderCurrentNotes();
    } else {
      setNotesMessage("Could not load notes.");
    }
  }
}

// Title and meta line of the panel head, as in the event explorer draft.
// The title is the card's headline ("Human stayed 1 min 22 s"), so card and
// panel match; the meta line carries the event type (or normal event status),
// date and time, camera and location: "Loitering · 20 Sept 2026, 22:09:15 ·
// Entrance camera · Main entrance". The date and time come from
// fmtDateTime: Stockholm's clock, en-GB style, year included. Plain text, set with
// textContent. Zones are not in the schema yet, so location falls back to
// the camera's. The severity is the card's pill label (Low, Medium, High);
// a normal event has none.
export function detailHead(a) {
  const isNormal = !a.anomaly_type && !a.anomaly_id;
  const timestamp =
    a.detected_at ?? a.occurred_at ?? a.event_end ?? a.event_start;
  return {
    title: isNormal ? normalEventHeadline(a) : anomalyHeadline(a),
    severity: isNormal ? null : severityLabel(a),
    meta: [
      isNormal
        ? a.marked_normal
          ? "Normal event (marked as normal)"
          : "Normal event"
        : a.event_type || anomalyTypeLabel(a.anomaly_type, a.anomaly_type_name),
      fmtDateTime(new Date(timestamp)),
      cameraName(a.camera_name, a.camera_id),
      a.location || "–",
    ].join(" · "),
  };
}

// At most `decimals` decimals, trailing zeros dropped:
// 82.00021 -> "82", 47.5601 -> "47.56".
const fmtValue = (v, decimals = 2) => String(Number(v.toFixed(decimals)));

const isMissing = (v) => v === null || v === undefined || v === "";

// What the threshold row is called: a user's own limit or threshold, or
// the usual maximum that What happened compares with.
function thresholdLabel(a, value) {
  if (isUserLimit(a)) return "Your limit";
  if (isUserThreshold(a)) return "Your threshold";
  return value ? "Usual maximum" : "Threshold";
}

// The observed value and threshold rows, labelled and in the unit of the
// anomaly type ("Top speed", "1.7 image units/s"); plain numbers for other
// types. A threshold that a user chose also gets the usual maximum beside
// it. Bag events get none: their observed value only says that they
// happened.
function valueRows(a) {
  if (!hasMeasuredValue(a.anomaly_type)) return [];
  const value = measuredValue(a);
  const format = value?.format ?? fmtValue;
  const show = (v) => (isMissing(v) ? null : format(v));
  return [
    [value?.label ?? "Observed value", show(a.observed_value)],
    [thresholdLabel(a, value), show(a.threshold_value)],
    ["Usual maximum", isUserThreshold(a) ? show(a.default_threshold) : null],
  ];
}

// Part 2 also stores the observed value as a metric (e.g. top_speed); that
// metric is left out while the observed value has its own row.
function metricRows(a) {
  const shown = isMissing(a.observed_value) ? null : measuredValue(a)?.metric;
  return (a.metrics ?? [])
    .filter((m) => m.name !== shown)
    .map((m) => [metricLabel(m.name), metricText(m.value, m.unit)]);
}

// Label/value pairs for "Show more detailed data". The explanation is not
// here: it is the lede of What happened. Missing fields get no row, so
// nothing is shown as blank (U3-02-03).
export function factRows(a) {
  const rows = [
    ...valueRows(a),
    // Bag events: where and when, and who was involved.
    ...eventRows(a),
    // Three decimals, so a score just under the cap (0.999) is not
    // rounded up to the cap itself (1).
    ["Score", isMissing(a.score) ? null : fmtValue(a.score, 3)],
    ["Score method", a.score_method],
    ["Event start", a.event_start && fmtDateTime(new Date(a.event_start))],
    ["Event end", a.event_end && fmtDateTime(new Date(a.event_end))],
    ...metricRows(a),
    ["Objects involved", (a.object_types ?? []).map(objectLabel).join(", ")],
    // Channel and track are kept off the cards to keep them short.
    ["Channel", a.channel_id],
    ["Track", a.track_id],
    // Part 2's own text, when the lede is the readable text instead.
    ["Technical explanation", whatHappened(a) ? a.explanation : null],
  ];
  return rows.filter(([, value]) => !isMissing(value));
}

// The observed value as a bar with a line at the threshold, or "" when
// there is nothing to compare (see comparisonValues). The bar's length is
// the observed value, and the part of it past the line stands out.
// A dashed line marks the usual maximum beside a user's own threshold.
// The key under the bar names the value, with its unit, and each line,
// always in the same place, so no text stands on the bar.
export function comparisonHtml(values) {
  if (!values) return "";
  const width = (percent) => `${percent.toFixed(1)}%`;
  const within = Math.min(values.observedPercent, values.usualPercent);
  const over = values.above
    ? `<span class="compare-over" style="left: ${width(values.usualPercent)}; width: ${width(values.observedPercent - values.usualPercent)}"></span>`
    : "";
  const learned = values.learned
    ? `<span class="compare-mark learned" style="left: ${width(values.learnedPercent)}"></span>`
    : "";
  const capitalised = (text) => text.charAt(0).toUpperCase() + text.slice(1);
  const learnedKey = values.learned
    ? `<li class="learned">Usual max ${esc(values.learned)}</li>`
    : "";
  return `<div class="compare${values.above ? " above" : ""}">
      <div class="compare-track" aria-hidden="true"><span class="compare-value" style="width: ${width(within)}"></span>${over}${learned}<span class="compare-mark" style="left: ${width(values.usualPercent)}"></span></div>
      <ul class="compare-key"><li class="observed">${esc(values.label)} ${esc(values.observed)}</li><li class="threshold">${esc(capitalised(values.usualLabel ?? "usual max"))} ${esc(values.usual)}</li>${learnedKey}</ul>
    </div>`;
}

export function factsTable(rows) {
  return rows
    .map(
      ([label, value]) =>
        `<tr><td>${esc(label)}</td><td>${esc(value)}</td></tr>`,
    )
    .join("");
}

function setMoreOpen(open) {
  el("detailRaw").hidden = !open;
  el("detailMoreToggle").setAttribute("aria-expanded", String(open));
  el("detailMoreToggle").textContent = open
    ? "Hide detailed data"
    : "Show more detailed data";
}

function showSupportingData(anomaly) {
  // The readable text leads; without one, Part 2's text does, or normal status.
  const explanation = el("detailExplanation");
  const isNormal = !anomaly.anomaly_id && !anomaly.is_anomaly;
  const lede =
    whatHappened(anomaly) ??
    anomaly.explanation ??
    (isNormal
      ? anomaly.marked_normal
        ? "Marked as normal by a user."
        : "Normal event (no anomaly detected)."
      : "");
  explanation.textContent = lede;
  explanation.hidden = isMissing(lede);

  const comparison = el("detailComparison");
  comparison.innerHTML = comparisonHtml(comparisonValues(anomaly));
  comparison.hidden = comparison.innerHTML === "";

  const rows = factRows(anomaly);
  el("detailFacts").innerHTML = factsTable(rows);
  // With no detailed data at all, the button is hidden too.
  el("detailMore").hidden = rows.length === 0;
  // Each anomaly opens with the detailed data collapsed, as in the draft.
  setMoreOpen(false);
}

// Where the clip is served: an anomaly's own, or a regular event's
// (T3-33). Its video is under /video and what to mark in it under
// /overlay, so the two always belong to the same clip.
function clipPath(item, kind, id) {
  const anomalyId = kind === "anomaly" ? id : item.anomaly_id;
  if (anomalyId) return `/anomalies/${encodeURIComponent(anomalyId)}`;
  return `/events/${encodeURIComponent(id)}`;
}

// clip is the path from clipPath. A regular event's video is marked as
// an anomaly's is (U3-34-11).
async function renderVideoArea(clip, request) {
  const path = `${clip}/video`;
  const area = el("videoArea");
  if (!area) return;
  area.className = "placeholder snapshot";
  area.textContent = "Loading video\u2026";

  try {
    const info = await getJson(`${path}/info`);
    if (request !== latestRequest) return;
    if (info && info.available) {
      area.className = "snapshot";
      area.innerHTML = `
    <video class="anomaly-video-player" controls preload="metadata">
      <source src="${API_BASE}${path}" type="video/mp4">
      Your browser does not support video playback.
    </video>
  `;
      void loadVideoMarkings(clip, request);
    } else {
      area.className = "placeholder snapshot";
      area.textContent = "No Media Available";
    }
  } catch {
    if (request !== latestRequest) return;
    area.className = "placeholder snapshot";
    area.textContent = "No Media Available";
  }
}

// Marks the event's objects in its video (T3-34). The markings are an
// extra: when they cannot be loaded, or there is nothing to mark, the
// video plays as before and the control stays hidden (U3-34-08).
async function loadVideoMarkings(clip, request) {
  let overlay;
  try {
    overlay = await getJson(`${clip}/overlay`);
  } catch {
    return;
  }
  if (request !== latestRequest) return;
  const area = el("videoArea");
  removeVideoMarkings();
  removeVideoMarkings = mountOverlay({
    area,
    video: area?.querySelector("video"),
    bar: el("videoMarkingsBar"),
    toggle: el("videoMarkingsToggle"),
    placesToggle: el("videoPlacesToggle"),
    legend: el("videoMarkingsLegend"),
    overlay,
  });
}

function clearVideoArea() {
  removeVideoMarkings();
  removeVideoMarkings = () => {};
  const area = el("videoArea");
  if (!area) return;
  const video = area.querySelector("video");
  if (video) {
    video.pause();
    if (typeof video.querySelectorAll === "function") {
      video.querySelectorAll("source").forEach((s) => s.remove());
    }
    video.removeAttribute("src");
    video.load();
  }
  area.className = "placeholder snapshot";
  area.textContent = "No Media Available";
}

function showHead({ title, meta, severity }) {
  el("detailTitle").textContent = title;
  el("detailMeta").textContent = meta;
  el("detailSeverity").innerHTML = severity
    ? `<span class="pill ${severity.toLowerCase()}">${severity}</span>`
    : "";
}

// The star by the title saves the shown anomaly, or the shown event's
// anomaly, as the star on its card does; a normal event's star
// saves the event itself. item is { anomaly_id } or { event_id },
// or null for no star. Each item gets a star of its own: a save still on
// its way when another opens lands on the old star, which keeps its item.
function showSaveButton(item, saved = false) {
  el("detailSave").innerHTML = item ? starButton({ ...item, saved }) : "";
}

// The button marks an anomaly's event as normal, and an event a user
// marked as normal as an anomaly again; a normal event Part 2 found
// normal has none. item is the opened anomaly or event.
export function normalToggle(item, kind, id) {
  if (kind === "anomaly") return { eventId: item.event_id, normal: true };
  if (item.anomaly_id) return { eventId: id, normal: true };
  if (item.marked_normal) return { eventId: id, normal: false };
  return null;
}

function showNormalToggle(target) {
  normalTarget = target;
  const button = el("detailNormalToggle");
  if (!button) return;
  button.hidden = target === null;
  button.disabled = markingNormal;
  if (target) {
    button.textContent = target.normal ? "Mark as normal" : "Mark as anomaly";
    button.title = target.normal
      ? "Show this as a normal event: it leaves the anomaly lists"
      : "Show this as an anomaly again";
  }
}

function showNormalError(message) {
  const error = el("detailNormalError");
  if (error) error.textContent = message;
}

// Marks the shown event, then shows it again as it now is: a marked
// anomaly opens as its normal event. The panel stays open.
export async function toggleNormal() {
  const target = normalTarget;
  if (!target || markingNormal) return;
  markingNormal = true;
  showNormalError("");
  el("detailNormalToggle").disabled = true;
  try {
    await setEventNormal(target.eventId, target.normal);
  } catch (err) {
    console.warn("Failed to mark event", target.eventId, err);
    showNormalError(
      target.normal
        ? "Could not mark the event as normal. Try again."
        : "Could not mark the event as an anomaly. Try again.",
    );
    return;
  } finally {
    markingNormal = false;
    const button = el("detailNormalToggle");
    if (button) button.disabled = false;
  }
  onNormalChange(target);
  await openEventDetail(target.eventId, { replace: true });
  const button = el("detailNormalToggle");
  if (button && !button.hidden) button.focus();
}

function setOpen(open) {
  el("detailPanel").hidden = !open;
  el("detailScrim").hidden = !open;
}

function setDetailStatusText(kind) {
  const noun = kind === "event" ? "event" : "anomaly";
  const cap = kind === "event" ? "Event" : "Anomaly";
  if (el("detailNotFoundTitle")) {
    el("detailNotFoundTitle").textContent = `${cap} not found.`;
  }
  if (el("detailErrorText")) {
    el("detailErrorText").textContent = `Could not load this ${noun}.`;
  }
}

function resetDetailPanel(id, kind, { replace = false } = {}) {
  shown = { kind, id };
  activeKind = kind;
  notesTarget = null;
  sendingNote = false;
  currentNotes = [];
  locallyAddedNotes = [];
  notesLoadFailed = false;

  el("detailNoteInput").value = "";
  el("detailNoteInput").disabled = false;
  el("detailNoteError").hidden = true;
  updateNoteButton();
  // An event's are shown once it is loaded, when it is known whose notes
  // they are.
  const notesSection = el("detailNotesSection");
  if (notesSection) notesSection.hidden = kind !== "anomaly";
  setDetailStatusText(kind);

  setNotesMessage("Loading notes...");
  if (el("detailPanel").hidden) previousFocus = document.activeElement;
  setOpen(true);
  if (!replace) el("detailClose").focus();
  showHead({ title: "Event detail", meta: "" });
  showSaveButton(null);
  showNormalToggle(null);
  showNormalError("");
  clearVideoArea();
  el("detailContent").hidden = true;
  el("detailError").hidden = true;
  el("detailNotFound").hidden = true;
}

async function openDetail({ id, endpoint, kind, onSelect, replace = false }) {
  const request = ++latestRequest;
  onSelect(id);
  resetDetailPanel(id, kind, { replace });
  let item;
  try {
    item = await getJson(endpoint);
  } catch (err) {
    if (request !== latestRequest) return;
    // An unknown ID is an expected answer, not a failure: no Retry, no warning.
    // A malformed ID, as in a mistyped ?anomaly= link, is answered with 422.
    if (err.status === 404 || err.status === 422) {
      el("detailNotFound").hidden = false;
      return;
    }
    console.warn(`Failed to load ${kind}`, id, err);
    el("detailError").hidden = false;
    return;
  }
  if (request !== latestRequest) return;

  showHead(detailHead(item));
  showSupportingData(item);
  el("detailContent").hidden = false;

  const itemAnomalyId = kind === "anomaly" ? id : item.anomaly_id;
  renderVideoArea(clipPath(item, kind, id), request);
  showSaveButton(
    itemAnomalyId ? { anomaly_id: itemAnomalyId } : { event_id: id },
    Boolean(item.saved),
  );
  showNormalToggle(normalToggle(item, kind, id));
  // An event with an anomaly has its anomaly's notes; a normal event has
  // its own.
  notesTarget = itemAnomalyId
    ? { kind: "anomaly", id: itemAnomalyId }
    : { kind: "event", id };
  const notesSection = el("detailNotesSection");
  if (notesSection) notesSection.hidden = false;
  // Do not await: notes should load independently of the main panel.
  void loadNotes(notesTarget, request);
}

export function openAnomalyDetail(anomalyId) {
  return openDetail({
    id: anomalyId,
    endpoint: `/anomalies/${encodeURIComponent(anomalyId)}`,
    kind: "anomaly",
    onSelect: onAnomalyChange,
  });
}

// replace: the panel already shows this event's anomaly or the event, so
// focus is not taken from the panel's own controls.
export function openEventDetail(eventId, { replace = false } = {}) {
  return openDetail({
    id: eventId,
    endpoint: `/events/${encodeURIComponent(eventId)}`,
    kind: "event",
    onSelect: onEventChange,
    replace,
  });
}

export function closeAnomalyDetail() {
  // A response still on its way must not reopen or refill the panel.
  latestRequest++;
  const previousKind = activeKind;
  shown = null;
  notesTarget = null;
  activeKind = "anomaly";
  if (previousKind === "event") onEventChange(null);
  else onAnomalyChange(null);
  clearVideoArea();
  setOpen(false);
  restoreFocus(previousFocus);
  previousFocus = null;
}

// Focus goes back to where it was. A save over Saved reloads the list while
// the panel is open: then to the same anomaly's or event's card in the
// shown view, or to the view's nav button when the card is gone.
function restoreFocus(target) {
  if (!target) return;
  if (target.isConnected) {
    target.focus();
    return;
  }
  const item = starItem(target);
  const card = item.id
    ? [...document.querySelectorAll(`.card[${itemAttribute(item)}]`)].find(
        (c) => c.getClientRects().length > 0,
      )
    : null;
  (card ?? document.querySelector('.nav button[aria-current="true"]'))?.focus();
}

// What the panel shows, { kind: "anomaly" | "event", id }, or null.
export function shownDetail() {
  return shown;
}

export function initAnomalyDetail(
  onChange = () => {},
  onEvent = () => {},
  onNormal = () => {},
) {
  onAnomalyChange = onChange;
  onEventChange = onEvent;
  onNormalChange = onNormal;
  el("detailNormalToggle")?.addEventListener(
    "click",
    () => void toggleNormal(),
  );
  el("detailClose").addEventListener("click", closeAnomalyDetail);
  el("detailScrim").addEventListener("click", closeAnomalyDetail);
  el("detailMoreToggle").addEventListener("click", () =>
    setMoreOpen(el("detailRaw").hidden),
  );
  el("detailNoteInput").addEventListener("input", () => {
    el("detailNoteError").hidden = true;
    updateNoteButton();
  });

  el("detailNoteForm").addEventListener("submit", (event) => {
    event.preventDefault();
    void submitNote();
  });
  document.addEventListener("keydown", (e) => {
    const panel = el("detailPanel");
    if (panel.hidden) return;
    if (e.key === "Escape") closeAnomalyDetail();
    if (e.key !== "Tab") return;
    const controls = [
      ...panel.querySelectorAll(
        "a[href], button, input, select, textarea, [tabindex]",
      ),
    ].filter(
      (control) =>
        control.tabIndex >= 0 &&
        !control.matches(":disabled") &&
        control.getClientRects().length > 0,
    );
    const first = controls[0] || panel;
    const last = controls[controls.length - 1] || panel;
    const active = document.activeElement;
    if (
      !controls.includes(active) ||
      (e.shiftKey ? active === first : active === last)
    ) {
      e.preventDefault();
      (e.shiftKey ? last : first).focus();
    }
  });
}
