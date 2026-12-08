import { getJson } from "./api.js";
import { esc } from "./format.js";

// Developer tab: cameras on developers' computers, forwarded to
// staging by ingestion/developer_sender.py. The tab shows each camera's
// metadata, video, image health, sound and zoom and focus sessions
// and can stop them. Starting is done by
// running the sender. The tab only appears where the developer receiver
// answers, so it stays hidden where it is not deployed or
// DEVELOPER_CAMERA_STREAMING_ENABLED is false.
export const SESSIONS_URL = "/developer/sessions";
const REFRESH_MS = 5000;

let rows;
let refreshTimer = null;
let visible = false;
let refreshing = false;

async function requestJson(url, options, fetchFn) {
  const res = await fetchFn(url, options);
  if (!res.ok) {
    const err = new Error(`${url} returned ${res.status}`);
    err.status = res.status;
    throw err;
  }
  return res.json();
}

export function fetchSessions(fetchFn = globalThis.fetch) {
  return requestJson(SESSIONS_URL, undefined, fetchFn);
}

export function stopCamera(cameraId, fetchFn = globalThis.fetch) {
  const url = `${SESSIONS_URL}/${encodeURIComponent(cameraId)}/stop`;
  return requestJson(url, { method: "POST" }, fetchFn);
}

// The sessions that follow a camera's image health, sound level and zoom
// and focus, with the names the tab shows them by.
export const FEATURES = [
  ["health", "Image health"],
  ["sound", "Sound"],
  ["optics", "Zoom and focus"],
];

// One row per camera, with its sessions if open.
export function mergeSessions(body) {
  const byCamera = new Map();
  const row = (id) => {
    if (!byCamera.has(id)) {
      byCamera.set(id, {
        camera_id: id,
        metadata: null,
        video: null,
        health: null,
        sound: null,
        optics: null,
      });
    }
    return byCamera.get(id);
  };
  for (const s of body.metadata ?? []) row(s.camera_id).metadata = s;
  for (const s of body.video ?? []) row(s.camera_id).video = s;
  for (const [kind] of FEATURES) {
    for (const s of body[kind] ?? []) row(s.camera_id)[kind] = s;
  }
  for (const id of body.snapshots ?? []) row(id).snapshots = true;
  return [...byCamera.values()].sort((a, b) =>
    a.camera_id.localeCompare(b.camera_id),
  );
}

// Seconds since a receiver timestamp (seconds since the epoch).
export function ago(timestamp, nowMs = Date.now()) {
  if (timestamp == null) return "never";
  const seconds = Math.max(0, Math.round(nowMs / 1000 - timestamp));
  return seconds < 120
    ? `${seconds} s ago`
    : `${Math.round(seconds / 60)} min ago`;
}

function metadataCell(session, nowMs) {
  if (!session) return `<span class="badge">Not connected</span>`;
  return `<span class="badge">Running</span>
    <small>${esc(session.received)} received · ${esc(session.accepted)} accepted · ${esc(session.rejected)} rejected · ${esc(session.malformed)} malformed</small>
    <small>Last message ${esc(ago(session.last_message_at, nowMs))}</small>`;
}

function videoCell(session, nowMs) {
  if (!session) return `<span class="badge">Not connected</span>`;
  const mb = (session.bytes / 1e6).toFixed(1);
  return `<span class="badge">Running</span>
    <small>${esc(session.chunks)} chunks · ${esc(mb)} MB</small>
    <small>Last chunk ${esc(ago(session.last_chunk_at, nowMs))}</small>`;
}

function featureLine(label, session, nowMs) {
  if (!session) return `<small>${esc(label)}: not connected</small>`;
  const problems =
    session.rejected || session.malformed
      ? ` · ${esc(session.rejected)} rejected · ${esc(session.malformed)} malformed`
      : "";
  // A sound Part 1 could not take yet is sent again, so it is not a
  // rejection: it points at Part 1 being down.
  const retry = session.retry ? ` · ${esc(session.retry)} retry attempts` : "";
  return `<small>${esc(label)}: ${esc(session.received)} received${retry}${problems} · last ${esc(ago(session.last_message_at, nowMs))}</small>`;
}

function featuresCell(row, nowMs) {
  return FEATURES.map(([kind, label]) =>
    featureLine(label, row[kind], nowMs),
  ).join("");
}

export function rowMarkup(row, names = new Map(), nowMs = Date.now()) {
  const name = names.get(row.camera_id) ?? "Unregistered camera";
  return `<tr data-camera="${esc(row.camera_id)}">
    <td><b>${esc(name)}</b><small><code>${esc(row.camera_id)}</code></small>${row.snapshots ? "<small>Snapshots connected</small>" : ""}</td>
    <td>${metadataCell(row.metadata, nowMs)}</td>
    <td>${videoCell(row.video, nowMs)}</td>
    <td>${featuresCell(row, nowMs)}</td>
    <td><button type="button" class="control" data-stop="${esc(row.camera_id)}">Stop</button></td>
  </tr>`;
}

// Dashboard names by camera UUID, so rows show "Camera 1", not only the ID.
async function cameraNames() {
  try {
    const cameras = await getJson("/cameras");
    return new Map(
      cameras.filter((c) => c.camera_id).map((c) => [c.camera_id, c.name]),
    );
  } catch {
    return new Map();
  }
}

function el(id) {
  return document.getElementById(id);
}

async function refresh() {
  if (refreshing) return;
  refreshing = true;
  refreshTimer = null;
  try {
    const [body, names] = await Promise.all([fetchSessions(), cameraNames()]);
    const merged = mergeSessions(body);
    rows.innerHTML = merged.map((r) => rowMarkup(r, names)).join("");
    el("developerTable").hidden = merged.length === 0;
    el("developerEmpty").hidden = merged.length !== 0;
    el("developerError").hidden = true;
  } catch {
    el("developerTable").hidden = true;
    el("developerEmpty").hidden = true;
    el("developerError").hidden = false;
  }
  refreshing = false;
  // The next refresh starts after this one ends, so they never overlap.
  if (visible) refreshTimer = globalThis.setTimeout(refresh, REFRESH_MS);
}

export function loadDeveloper() {
  visible = true;
  if (refreshTimer === null) refresh();
}

export function resetDeveloper() {
  visible = false;
  globalThis.clearTimeout(refreshTimer);
  refreshTimer = null;
}

// Shows the nav button only when the developer receiver answers.
export async function showDeveloperTab(button, fetchFn = globalThis.fetch) {
  try {
    await fetchSessions(fetchFn);
    button.hidden = false;
  } catch {
    button.hidden = true;
  }
  return !button.hidden;
}

export function initDeveloper() {
  rows = el("developerRows");
  showDeveloperTab(
    document.querySelector('.nav button[data-view="developer"]'),
  );
  rows.addEventListener("click", async (e) => {
    const button = e.target.closest("button[data-stop]");
    if (!button) return;
    button.disabled = true;
    button.textContent = "Stopping…";
    try {
      await stopCamera(button.dataset.stop);
    } catch {
      // A 404 means the sessions ended meanwhile; the refresh shows it.
    }
    if (visible) {
      globalThis.clearTimeout(refreshTimer);
      refresh();
    }
  });
}
