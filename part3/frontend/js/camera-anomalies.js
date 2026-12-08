// The open camera's live anomalies, beside its video (story T3-28). Its
// most recent anomalies load when the camera opens; anomalies pushed over
// the WebSocket (js/live-anomalies.js) join at the top. Events that are
// not anomalies never come through either way.
import { anomalyHeadline } from "./anomaly-content.js";
import { esc, fmtDate, fmtTime, severityLabel } from "./format.js";

export const CAMERA_FEED_LIMIT = 20;

function sameCamera(a, b) {
  return Boolean(a && b) && String(a).toLowerCase() === String(b).toLowerCase();
}

export function liveAnomalyRow(a) {
  const d = new Date(a.detected_at);
  const severity = severityLabel(a);
  return `<li class="card live-card" data-anomaly-id="${esc(a.anomaly_id)}" tabindex="0">
      <span class="when"><b>${fmtTime(d)}</b><small>${fmtDate(d)}</small></span>
      <span class="what">${esc(anomalyHeadline(a))}</span>
      <span class="pill ${severity.toLowerCase()}">${severity}</span>
    </li>`;
}

// Beside the "Live anomalies" heading, above the list: the camera's older
// anomalies are in the Event log. Only with a list, since a camera
// with no anomalies is not among the Event log's camera options.
export function liveEventLogLink({ anomalies }) {
  return anomalies.length
    ? `<button type="button" class="linkish" data-camera-event-log>See all in Event log →</button>`
    : "";
}

// The list, or what to show instead of it.
export function liveAnomaliesHtml({ status, anomalies }) {
  const note =
    status === "error"
      ? `<p class="live-note">Could not load this camera's anomalies.</p>`
      : "";
  if (anomalies.length)
    return `${note}<ul class="live-list">${anomalies.map(liveAnomalyRow).join("")}</ul>`;
  if (status === "loading") return `<p class="live-note">Loading…</p>`;
  return note || `<p class="live-note">No anomalies from this camera yet.</p>`;
}

// Newest first, each anomaly once, at most `limit`.
export function mergeAnomalies(lists, limit = CAMERA_FEED_LIMIT) {
  const byId = new Map();
  for (const a of lists.flat())
    if (!byId.has(a.anomaly_id)) byId.set(a.anomaly_id, a);
  return [...byId.values()]
    .sort((a, b) => Date.parse(b.detected_at) - Date.parse(a.detected_at))
    .slice(0, limit);
}

// load(cameraId) resolves to that camera's most recent anomalies.
// render(state, newId) shows the state; newId names an anomaly just pushed.
export function createCameraFeed({ load, render }) {
  const state = { cameraId: null, status: "idle", anomalies: [] };
  // Only the latest request may change the list, so a slow answer for a
  // camera closed meanwhile is dropped.
  let request = 0;

  async function reload() {
    if (!state.cameraId) return;
    const mine = ++request;
    const cameraId = state.cameraId;
    if (!state.anomalies.length) state.status = "loading";
    render(state);
    try {
      const loaded = await load(cameraId);
      if (mine !== request) return;
      if (!Array.isArray(loaded)) throw new Error("Invalid anomaly response");
      // Anomalies pushed while loading are kept (U3-28-03).
      state.anomalies = mergeAnomalies([
        state.anomalies,
        loaded.filter((a) => sameCamera(a.camera_id, cameraId)),
      ]);
      state.status = "ready";
    } catch (err) {
      if (mine !== request) return;
      console.warn("Could not load the camera's anomalies", err);
      state.status = "error";
    }
    render(state);
  }

  return {
    state,
    // Shows the camera with this UUID, or none. The same camera again
    // keeps its list.
    show(cameraId) {
      const id = cameraId || null;
      if (sameCamera(id, state.cameraId)) return;
      request += 1;
      state.cameraId = id;
      state.anomalies = [];
      state.status = id ? "loading" : "idle";
      if (id) void reload();
    },
    // An anomaly pushed over the WebSocket, from any camera (U3-28-01).
    push(anomaly) {
      if (!anomaly || !sameCamera(anomaly.camera_id, state.cameraId)) return;
      if (state.anomalies.some((a) => a.anomaly_id === anomaly.anomaly_id))
        return;
      // At the top, even if Part 2 stored it late (U3-28-03).
      state.anomalies = [anomaly, ...state.anomalies].slice(
        0,
        CAMERA_FEED_LIMIT,
      );
      render(state, anomaly.anomaly_id);
    },
    // After a reconnect, since pushes were missed meanwhile (U3-28-05).
    reload,
  };
}
