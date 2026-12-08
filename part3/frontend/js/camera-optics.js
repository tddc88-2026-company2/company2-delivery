// Zoom and focus of the open camera (story T1-21). The "Zoom and focus"
// button above the open camera's video opens these controls. Part 3
// stores what is set and sends it through Part 1 to ingestion, which
// moves the lens; the controls show what the camera reports back. A zoom
// changes what the camera sees, so it is asked for only after the
// operator confirms that zones, lines and baselines are affected
// (U1-21-07).
import { getJson, postJson, putJson } from "./api.js";
import { esc } from "./format.js";

// How often the open controls read the camera's optics (U1-21-14).
export const POLL_MS = 1000;

// How long a zoom or focus sent from this dashboard is shown at most
// while the camera has not done it. The camera usually gets there within
// a few seconds, and ingestion waits at most 10 s for a zoom to stop, so
// the slider does not jump back on the way. A change the camera
// never carries out shows the camera's own value after this time
// (U1-21-11).
export const TARGET_MS = 10000;

// How long a change that Part 3 refused or could not store is shown in the
// status line at most, while readings go on, unless a later change is
// stored before (U1-21-11).
export const WRITE_ERROR_MS = 10000;

const enc = (id) => encodeURIComponent(id);

// The focus position as the camera's own web interface shows it, 0–100.
export function focusPercent(position) {
  return position === null || position === undefined
    ? null
    : Math.round(position * 100);
}

// The zoom as shown: two decimals, as the camera's web interface.
export function zoomText(magnification) {
  return magnification === null || magnification === undefined
    ? "–"
    : magnification.toFixed(2);
}

// Why the controls cannot be used now, or "" when they can (U1-21-10).
export function unavailableReason(optics) {
  if (!optics) return "Loading zoom and focus…";
  if (!optics.enabled) return "Zoom and focus are turned off.";
  if (!optics.connected) return "Zoom and focus are not known right now.";
  if (!optics.available)
    return optics.error ? optics.error : "The camera cannot be reached.";
  if (!optics.zoom_supported) return "This camera has no zoom lens.";
  return "";
}

// What the camera is doing, for the status line (U1-21-05, U1-21-11).
// writeError is a change from this dashboard that Part 3 refused or could
// not store ({ text, at }), or null: it is shown first, for WRITE_ERROR_MS,
// whatever the readings say.
export function opticsStatus(optics, writeError = null, now = Date.now()) {
  if (writeError && now - writeError.at < WRITE_ERROR_MS)
    return {
      text: `Could not send the change: ${writeError.text}`,
      kind: "error",
    };
  if (!optics || unavailableReason(optics)) return { text: "", kind: "" };
  if (optics.zoom_moving) return { text: "Zooming…", kind: "busy" };
  if (optics.focus_moving) return { text: "Focusing…", kind: "busy" };
  if (optics.error)
    return { text: `The camera could not: ${optics.error}`, kind: "error" };
  if (optics.pending) return { text: "Sending to the camera…", kind: "busy" };
  return { text: "Ready", kind: "ok" };
}

// The zoom range of a camera: 1.0 to its maximum.
export function zoomRange(optics) {
  return { min: 1, max: optics?.max_magnification ?? 1 };
}

// The number in a value field, or null when it holds none. A number field
// gives "" when it is empty or holds text it cannot read, such as "-",
// and Number("") is 0.
export function parseNumberField(value) {
  if (typeof value !== "string" && typeof value !== "number") return null;
  if (String(value).trim() === "") return null;
  const number = Number(value);
  return Number.isFinite(number) ? number : null;
}

// A zoom entered by hand, kept within the camera's range; null when it is
// not a number.
export function clampZoom(value, optics) {
  const number = parseNumberField(value);
  if (number === null) return null;
  const { min, max } = zoomRange(optics);
  return Math.min(max, Math.max(min, Math.round(number * 100) / 100));
}

// Whether a zoom equals the camera's zoom and the zoom last set from the
// dashboard, as far as they are known: it changes nothing, so it is not
// asked about or sent (U1-21-07). Within 0.01, as ingestion and Part 3.
export function zoomUnchanged(zoom, optics) {
  const known = [optics?.magnification, optics?.desired_magnification].filter(
    (value) => value !== null && value !== undefined,
  );
  return (
    known.length > 0 &&
    known.every((value) => Math.abs(zoom - value) <= 0.01 + 1e-9)
  );
}

// Whether the camera is still busy with a zoom or focus sent to it. A zoom
// is on its way while pending, since zoom_moving alone may be someone
// else moving the lens (05-c). A focus also while the lens still moves
// after the camera took it.
const BUSY = {
  zoom: (optics) => Boolean(optics?.pending),
  focus: (optics) => Boolean(optics?.pending || optics?.focus_moving),
};

// A value sent from this dashboard ({ value, at, answered }), as long as
// it is shown: until the API has answered, and then while the camera is
// busy with it, for at most TARGET_MS after it was sent; otherwise null.
function sentValue(sent, busy, now) {
  if (!sent) return null;
  return !sent.answered || (busy && now - sent.at < TARGET_MS)
    ? sent.value
    : null;
}

// Where the sliders and values stand: the camera's zoom and focus, but a
// zoom waiting for the operator's confirmation, or a zoom or focus sent
// from this dashboard that the camera is still on its way to, is shown as
// that value. Otherwise a slider would jump back to the camera's old value
// when let go. sent holds the zoom and focus last sent, or null. An
// autofocus sends no value: the focus slider follows the camera.
export function controlValues(
  optics,
  confirmZoom = null,
  sent = {},
  now = Date.now(),
) {
  return {
    zoom:
      confirmZoom ??
      sentValue(sent.zoom, BUSY.zoom(optics), now) ??
      optics?.magnification ??
      null,
    focus:
      sentValue(sent.focus, BUSY.focus(optics), now) ??
      optics?.focus_position ??
      null,
  };
}

export function confirmZoomText(magnification) {
  return `Zoom to ${zoomText(magnification)}×? This changes what the camera sees: its zones and lines must be checked, and its baselines are learned again from now.`;
}

// The controls for one camera. confirmZoom is the zoom waiting for the
// operator's confirmation, or null; sent as in controlValues; writeError
// as in opticsStatus.
export function opticsPanelHtml(
  optics,
  confirmZoom = null,
  sent = {},
  writeError = null,
) {
  const reason = unavailableReason(optics);
  const status = opticsStatus(optics, writeError);
  const disabled = reason ? " disabled" : "";
  const { min, max } = zoomRange(optics);
  const shown = controlValues(optics, confirmZoom, sent);
  const zoom = shown.zoom ?? 1;
  const focus = focusPercent(shown.focus) ?? 0;
  const check = optics?.zones_need_check
    ? `<div class="optics-check" role="status"><p>The zoom changed. Check that the zones and lines still fit.</p><div class="optics-row"><button type="button" class="control" data-optics-action="open-zones">Check zones &amp; lines →</button><button type="button" class="control" data-optics-action="zones-fit">They all still fit</button></div></div>`
    : "";
  const confirm =
    confirmZoom === null
      ? ""
      : `<div class="optics-confirm" role="alertdialog" aria-label="Confirm zoom"><p>${esc(confirmZoomText(confirmZoom))}</p><div class="optics-row"><button type="button" class="control primary" data-optics-action="confirm-zoom">Zoom to ${zoomText(confirmZoom)}×</button><button type="button" class="control" data-optics-action="cancel-zoom">Cancel</button></div></div>`;
  return `<div class="optics-head"><b>Zoom and focus</b><span class="optics-status ${status.kind}" role="status">${esc(status.text)}</span></div>
    ${reason ? `<p class="optics-reason">${esc(reason)}</p>` : ""}
    <div class="optics-control">
      <label for="opticsZoom">Zoom</label>
      <div class="optics-slider"><input type="range" id="opticsZoom" data-optics="zoom" min="${min}" max="${max}" step="0.01" value="${zoom}"${disabled}><input type="number" class="optics-value" id="opticsZoomValue" data-optics="zoom-value" min="${min}" max="${max}" step="0.01" value="${shown.zoom === null ? "" : zoomText(zoom)}" aria-label="Zoom value"${disabled}></div>
      <div class="optics-ends"><span>Wide</span><span>Tele</span></div>
    </div>
    ${confirm}
    <div class="optics-row"><button type="button" class="control" data-optics-action="autofocus"${disabled}>Autofocus</button></div>
    <div class="optics-control">
      <label for="opticsFocus">Focus</label>
      <div class="optics-slider"><input type="range" id="opticsFocus" data-optics="focus" min="0" max="100" step="1" value="${focus}"${disabled}><input type="number" class="optics-value" id="opticsFocusValue" data-optics="focus-value" min="0" max="100" step="1" value="${focusPercent(shown.focus) ?? ""}" aria-label="Focus value"${disabled}></div>
      <div class="optics-ends"><span>Near</span><span>Far</span></div>
    </div>
    <div class="optics-row"><button type="button" class="control" data-optics-action="reset-focus"${disabled}>Reset focus</button></div>
    ${check}`;
}

// ------------------------------------------------------------------
// The open camera's controls in the page
// ------------------------------------------------------------------

const state = {
  // The camera UUID whose controls are open, or null.
  cameraId: null,
  optics: null,
  confirmZoom: null,
  timer: null,
  request: 0,
  // Whether the operator holds a slider down with the mouse or a finger.
  holding: false,
  // The zoom and focus last sent from here, each { value, at, answered }
  // or null (controlValues).
  sent: { zoom: null, focus: null },
  // The last change Part 3 refused or could not store, { text, at }, until
  // a change is stored (opticsStatus).
  writeError: null,
  onOpenZones: () => {},
};

function panel() {
  return globalThis.document?.querySelector?.(".optics-panel") ?? null;
}

// Whether the controls are open for this camera, for cameras.js.
export function isOpticsOpen(cameraId) {
  return Boolean(cameraId) && state.cameraId === cameraId;
}

// The open controls of this camera, so a rebuilt card keeps them; "" when
// they are closed.
export function opticsPanelMarkup(cameraId) {
  return isOpticsOpen(cameraId)
    ? `<div class="optics-panel" id="opticsPanel">${opticsPanelHtml(state.optics, state.confirmZoom, state.sent, state.writeError)}</div>`
    : "";
}

// Whether the controls are in use, so that redrawing them would move a
// slider or value under the operator: a slider held down (a dragged slider
// does not get focus in every browser, Safari for one), or a focused field.
export function controlsInUse(holding, active, node) {
  return (
    holding ||
    Boolean(active && node?.contains?.(active) && active.matches?.("input"))
  );
}

function render() {
  const node = panel();
  if (!node) return;
  // Do not move a slider or value the operator is using.
  if (controlsInUse(state.holding, globalThis.document?.activeElement, node)) {
    const status = node.querySelector(".optics-status");
    const { text, kind } = opticsStatus(state.optics, state.writeError);
    if (status) {
      status.textContent = text;
      status.className = `optics-status ${kind}`;
    }
    return;
  }
  node.innerHTML = opticsPanelHtml(
    state.optics,
    state.confirmZoom,
    state.sent,
    state.writeError,
  );
}

// What was sent is done once the camera, after the answer, is no longer
// busy with it: a later move is someone else's, and shown as the camera
// reports it.
function forgetDone() {
  for (const kind of ["zoom", "focus"])
    if (state.sent[kind]?.answered && !BUSY[kind](state.optics))
      state.sent[kind] = null;
}

async function load() {
  const cameraId = state.cameraId;
  if (!cameraId) return;
  const request = ++state.request;
  try {
    const optics = await getJson(`/cameras/${enc(cameraId)}/optics`);
    if (request !== state.request || cameraId !== state.cameraId) return;
    state.optics = optics;
    forgetDone();
  } catch (err) {
    console.warn("Could not load zoom and focus", err);
    if (request !== state.request) return;
    state.optics = {
      enabled: true,
      connected: false,
      available: false,
    };
  }
  render();
}

// Opens the controls of the camera with this UUID in host, the actions
// above its video.
export function openOptics(cameraId, host) {
  closeOptics();
  state.cameraId = cameraId;
  state.optics = null;
  host?.insertAdjacentHTML?.("beforeend", opticsPanelMarkup(cameraId));
  render();
  void load();
  state.timer = globalThis.setInterval(() => {
    if (!globalThis.document?.hidden) void load();
  }, POLL_MS);
}

export function closeOptics() {
  panel()?.remove?.();
  if (state.timer) globalThis.clearInterval(state.timer);
  state.timer = null;
  state.cameraId = null;
  state.optics = null;
  state.confirmZoom = null;
  state.holding = false;
  state.sent = { zoom: null, focus: null };
  state.writeError = null;
  state.request += 1;
}

// Sends a change. kind ("zoom" or "focus") and value are what its slider
// shows until the camera is there (controlValues); an autofocus sends a
// focus of null.
async function send(write, kind = null, value = null) {
  const cameraId = state.cameraId;
  const sent = { value, at: Date.now(), answered: false };
  if (kind) state.sent[kind] = sent;
  try {
    const optics = await write();
    if (cameraId !== state.cameraId) return;
    state.optics = optics;
    state.writeError = null;
    sent.answered = true;
    forgetDone();
  } catch (err) {
    if (cameraId !== state.cameraId) return;
    console.warn("Could not change zoom or focus", err);
    // Kept apart from the readings, which would replace it within a
    // second.
    state.writeError = {
      text: err.message || "The change could not be sent.",
      at: Date.now(),
    };
    // Not sent: the slider shows the camera's value.
    if (kind && state.sent[kind] === sent) state.sent[kind] = null;
  }
  // A reading already on its way may be older than this answer.
  state.request += 1;
  render();
}

// Puts the sliders and values back as they were drawn, after a value
// field was left without a number: a field still focused after Enter is
// let go first, or it would not be redrawn (controlsInUse).
function restoreControls() {
  const active = globalThis.document?.activeElement;
  if (active?.matches?.("input") && panel()?.contains?.(active))
    active.blur?.();
  render();
}

function askZoom(value) {
  state.holding = false;
  const zoom = clampZoom(value, state.optics);
  if (zoom === null) {
    restoreControls();
    return;
  }
  globalThis.document?.activeElement?.blur?.();
  if (zoomUnchanged(zoom, state.optics)) {
    // Put the slider and value back as the camera has them.
    render();
    return;
  }
  state.confirmZoom = zoom;
  render();
  panel()?.querySelector('[data-optics-action="confirm-zoom"]')?.focus?.();
}

// A focus entered by hand (0 to 100) as a position from 0 to 1; null when
// it is not a number.
export function focusPosition(value) {
  const percent = parseNumberField(value);
  if (percent === null) return null;
  return Math.min(100, Math.max(0, Math.round(percent))) / 100;
}

function setFocus(value) {
  state.holding = false;
  const position = focusPosition(value);
  if (position === null) {
    restoreControls();
    return;
  }
  const cameraId = state.cameraId;
  void send(
    () => putJson(`/cameras/${enc(cameraId)}/optics/focus`, { position }),
    "focus",
    position,
  );
}

async function act(action) {
  const cameraId = state.cameraId;
  if (!cameraId) return;
  const base = `/cameras/${enc(cameraId)}`;
  if (action === "confirm-zoom") {
    const magnification = state.confirmZoom;
    state.confirmZoom = null;
    // The camera's autofocus runs after the zoom.
    state.sent.focus = null;
    await send(
      () => putJson(`${base}/optics/zoom`, { magnification, confirmed: true }),
      "zoom",
      magnification,
    );
  } else if (action === "cancel-zoom") {
    state.confirmZoom = null;
    render();
  } else if (action === "autofocus") {
    await send(() => postJson(`${base}/optics/autofocus`, {}), "focus");
  } else if (action === "reset-focus") {
    await send(() => postJson(`${base}/optics/reset-focus`, {}), "focus");
  } else if (action === "zones-fit") {
    await send(() => postJson(`${base}/zones/checked`, {}));
  } else if (action === "open-zones") {
    state.onOpenZones();
  }
}

// What a Zoom or Focus value field shows when it is drawn, from the values
// of controlValues.
const FIELDS = {
  "zoom-value": (shown) => (shown.zoom === null ? "" : zoomText(shown.zoom)),
  "focus-value": (shown) => String(focusPercent(shown.focus) ?? ""),
};

// Escape in the open controls: it cancels a zoom waiting for the
// operator's confirmation, wherever the focus is, as Cancel does, and puts
// a Zoom or Focus value being typed back to the value shown. Returns
// whether it did, so that cameras.js keeps the camera open; any other
// Escape closes the camera.
export function opticsHandlesEscape(event) {
  if (event?.key !== "Escape" || !state.cameraId) return false;
  const target = event.target;
  const field = target?.closest?.(".optics-panel")
    ? FIELDS[target.dataset?.optics]
    : undefined;
  const confirming = state.confirmZoom !== null;
  if (!confirming && !field) return false;
  event.preventDefault?.();
  state.confirmZoom = null;
  if (field)
    target.value = field(controlValues(state.optics, null, state.sent));
  if (confirming) {
    // A focused slider or value is not redrawn, and the confirmation
    // would stay (render). Its value is back, so leaving it sends nothing.
    const active = globalThis.document?.activeElement;
    if (panel()?.contains?.(active)) active.blur?.();
    render();
  }
  return true;
}

// container holds the camera cards; onOpenZones opens the open camera's
// zones and lines.
export function initCameraOptics(container, onOpenZones = () => {}) {
  state.onOpenZones = onOpenZones;
  container.addEventListener("click", (event) => {
    const button = event.target.closest?.("[data-optics-action]");
    if (button && !button.disabled) void act(button.dataset.opticsAction);
  });
  // A slider or value is sent when it is let go or entered, not on
  // every step.
  container.addEventListener("change", (event) => {
    const kind = event.target.dataset?.optics;
    if (kind === "zoom" || kind === "zoom-value") askZoom(event.target.value);
    else if (kind === "focus" || kind === "focus-value")
      setFocus(event.target.value);
  });
  // A held slider is not redrawn until it is let go. A release without a
  // change (no "change" event) redraws it on the next reading.
  container.addEventListener("pointerdown", (event) => {
    if (event.target.matches?.('.optics-panel input[type="range"]'))
      state.holding = true;
  });
  const release = () => {
    state.holding = false;
  };
  globalThis.document?.addEventListener?.("pointerup", release);
  globalThis.document?.addEventListener?.("pointercancel", release);
  // Moving one shows its value in the other.
  container.addEventListener("input", (event) => {
    const kind = event.target.dataset?.optics;
    const pair = { zoom: "zoom-value", focus: "focus-value" }[kind];
    if (!pair) return;
    const other = panel()?.querySelector(`[data-optics="${pair}"]`);
    if (other)
      other.value =
        kind === "zoom"
          ? Number(event.target.value).toFixed(2)
          : event.target.value;
  });
}
