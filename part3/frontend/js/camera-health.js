// Camera image health (story T1-19): pure helpers that turn the API's
// answers into status rows and HTML. No DOM access, so they can be unit
// tested in Node. js/health-store.js fetches the data, js/health-header.js
// shows the header symbols and js/cameras.js the camera view.
import { cameraName, esc, fmtDate, fmtTime } from "./format.js";
import { stockholmDate } from "./day-view.js";

// In the order they are shown; the same as HEALTH_TYPES in the backend.
export const HEALTH_TYPES = [
  "block",
  "redirect",
  "blur",
  "underexposure",
  "unsuitability",
];

export const HEALTH_LABELS = {
  block: "Blocked image",
  redirect: "Redirected image",
  blur: "Blurred image",
  underexposure: "Underexposed image",
  unsuitability: "Scene unsuitable",
};

// While the scene is unsuitable, AXIS Image Health Analytics cannot
// detect these, so they are not shown as OK.
const NEEDS_SUITABLE_SCENE = new Set(["block", "redirect", "blur"]);

export function healthLabel(type) {
  return HEALTH_LABELS[type] ?? type;
}

// The health of one camera (its UUID) in GET /camera-health, or null when
// it is not known: no answer, no stream from Part 1, or a camera that
// Part 1 has not heard from.
export function healthFor(overview, cameraId) {
  if (!overview?.connected || !cameraId) return null;
  return overview.cameras.find((c) => c.camera_id === cameraId) ?? null;
}

export function activeTypes(health) {
  if (!health?.available) return [];
  return HEALTH_TYPES.filter((type) =>
    health.conditions.some((c) => c.type === type && c.active),
  );
}

// When an active problem began: "10:30" today, "18 Nov 10:30" on an
// earlier day and "18 Nov 2025 10:30" in an earlier year. Days and
// years are Stockholm's, like fmtDate and fmtTime. A missing or invalid
// time shows as "–".
function sinceText(since, now) {
  if (Number.isNaN(since.getTime())) return fmtTime(since);
  const sinceDay = stockholmDate(since);
  const today = stockholmDate(now);
  if (sinceDay === today) return fmtTime(since);
  const year = sinceDay.slice(0, 4);
  const date =
    year === today.slice(0, 4) ? fmtDate(since) : `${fmtDate(since)} ${year}`;
  return `${date} ${fmtTime(since)}`;
}

// One row per type: status is "ok", "active" or "unknown". `now` is the
// current time, for tests.
export function statusRows(health, now = new Date()) {
  const conditions = new Map(
    health?.available ? health.conditions.map((c) => [c.type, c]) : [],
  );
  const unsuitable = conditions.get("unsuitability")?.active === true;
  return HEALTH_TYPES.map((type) => {
    const condition = conditions.get(type);
    const row = { type, label: healthLabel(type) };
    if (!condition) return { ...row, status: "unknown", text: "Unknown" };
    if (condition.active) {
      const since = new Date(condition.changed_at);
      return {
        ...row,
        status: "active",
        text: `Problem since ${sinceText(since, now)}`,
      };
    }
    if (unsuitable && NEEDS_SUITABLE_SCENE.has(type)) {
      return { ...row, status: "unknown", text: "Not monitored" };
    }
    return { ...row, status: "ok", text: "OK" };
  });
}

// Cameras with at least one active type; the header bell warns while
// this list is nonempty.
export function affectedCameras(overview) {
  if (!overview?.connected) return [];
  return overview.cameras
    .map((camera) => ({ ...camera, types: activeTypes(camera) }))
    .filter((camera) => camera.types.length > 0);
}

export function cameraTitle(camera) {
  return cameraName(camera.camera_name, camera.camera_id);
}

// "18 Nov 10:30–11:00", "18 Nov 23:50 – 19 Nov 00:10" or
// "18 Nov 10:30 – ongoing".
export function periodTimes(period) {
  const start = new Date(period.started_at);
  const startText = `${fmtDate(start)} ${fmtTime(start)}`;
  if (!period.ended_at) return `${startText} – ongoing`;
  const end = new Date(period.ended_at);
  if (fmtDate(end) === fmtDate(start)) {
    return `${startText}–${fmtTime(end)}`;
  }
  return `${startText} – ${fmtDate(end)} ${fmtTime(end)}`;
}

export const WARNING_ICON = `<svg class="warn-icon" viewBox="0 0 24 24" width="16" height="16" aria-hidden="true"><path class="warn-triangle" d="M12 2 1 21h22z"/><path class="warn-mark" d="M11 9h2v6h-2zm0 8h2v2h-2z"/></svg>`;

// The triangle on a camera card while the camera has a problem.
export function healthFlag(health) {
  const types = activeTypes(health);
  if (!types.length) return "";
  const text = types.map(healthLabel).join(", ");
  return `<span class="health-flag" title="${esc(text)}" role="img" aria-label="Image problem: ${esc(text)}">${WARNING_ICON}</span>`;
}

function statusIcon(status) {
  return { ok: "✓", active: "!", unknown: "?" }[status];
}

function statusList(health) {
  return `<ul class="health-status">${statusRows(health)
    .map(
      (row) =>
        `<li data-status="${row.status}"><span class="health-dot" aria-hidden="true">${statusIcon(row.status)}</span><span class="health-type">${esc(row.label)}</span><span class="health-text">${esc(row.text)}</span></li>`,
    )
    .join("")}</ul>`;
}

function periodRow(period) {
  const unseen = !period.seen;
  return `<li><button type="button" class="health-period${unseen ? " unseen" : ""}" data-period="${esc(period.period_id)}" data-camera="${esc(period.camera_id)}"${unseen ? "" : " disabled"}><span class="health-type">${esc(healthLabel(period.health_type))}</span><span class="health-when">${esc(periodTimes(period))}</span>${unseen ? '<span class="health-new">New</span>' : ""}</button></li>`;
}

function periodLog(periods) {
  if (periods === null)
    return `<p class="health-note">Could not load the log.</p>`;
  if (periods === undefined) return `<p class="health-note">Loading…</p>`;
  if (!periods.length) {
    return `<p class="health-note">No image problems in the last 30 days.</p>`;
  }
  return `<ul class="health-log">${periods.map(periodRow).join("")}</ul>`;
}

// The camera view's panel: the current status of each type, and the log of
// stored periods (undefined while loading, null if it could not be loaded).
export function healthPanel(health, periods) {
  const note = health
    ? health.available
      ? ""
      : `<p class="health-note">The camera's image health is not available right now.</p>`
    : // "right now", not "yet": the log beside it may list earlier
      // problems.
      `<p class="health-note">No image health from this camera right now.</p>`;
  return `<section class="health-panel" aria-label="Image health">
    <div><h3>Image health now</h3>${note}${statusList(health)}</div>
    <div><h3>Image problems, last 30 days</h3>${periodLog(periods)}</div>
  </section>`;
}

// One row in the bell's list.
export function notificationItem(period) {
  const unseen = !period.seen;
  return `<li><button type="button" class="health-period${unseen ? " unseen" : ""}" data-period="${esc(period.period_id)}" data-camera="${esc(period.camera_id)}" data-seen="${unseen ? "false" : "true"}"><b>${esc(cameraTitle(period))}</b><span class="health-type">${esc(healthLabel(period.health_type))}</span><span class="health-when">${esc(periodTimes(period))}</span>${unseen ? '<span class="health-new">New</span>' : ""}</button></li>`;
}
