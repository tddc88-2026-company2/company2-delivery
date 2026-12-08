import { getJson, postJson, putJson } from "./api.js";
import {
  duplicateNameProblems,
  lineProblems,
  zoneProblems,
} from "./zone-checks.js";
import { esc } from "./format.js";
import {
  discardGeometryEdits,
  draggedImagePoint,
  dropStaleSelection,
  editedItems,
  finishTypingPoint,
  hasGeometryEdits,
  insertSelectedCorner,
  isDraftSelected,
  moveSelectedPoint,
  removeDraftShape,
  removeSelectedCorner,
  renameSelected,
  renderEditableHandles,
  setSelectedTailgating,
  renderSavedSelection,
  selectDraftShape,
  selectedShape,
  selectSavedShape,
  startTypingPoint,
  stopTypingPoint,
} from "./zone-editing.js";
import { cameraIdFromUrl, setCameraIdInUrl } from "./router.js";
import { snapshotMarkup } from "./cameras.js";
import {
  handleSnapshotError,
  handleSnapshotLoad,
  SNAPSHOT_REFRESH_MS,
  refreshSnapshotImage,
} from "./camera-snapshot.js";
import {
  addPoint,
  cancelDraft,
  finishDraft,
  formatPoint,
  hasUnsavedChanges,
  normalisedPoint,
  renderCaption,
  renderDraftList,
  renderDrawPanel,
  renderLineDescriptions,
  renderLineDirections,
  renderPointList,
  renderZoneOverlay,
  renameDraft,
  setDraftTailgating,
  startDraft,
  undoPoint,
} from "./zone-drawing.js";
import {
  addSuggestions,
  hasSuggestions,
  rejectSuggestions,
  removeSuggestion,
  requestZoneSuggestions,
  suggestionMessage,
  SUGGESTING_MESSAGE,
} from "./zone-suggestions.js";

// Saved zones and lines use normalised (0–1) image coordinates mapped to a
// 0–100 SVG viewBox. HTML labels keep their font size and shape when the
// image resizes.
const onImage = (point) =>
  Number.isFinite(point?.x) &&
  Number.isFinite(point?.y) &&
  point.x >= 0 &&
  point.x <= 1 &&
  point.y >= 0 &&
  point.y <= 1;

const label = (name, x, y, attribute) =>
  `<span class="zone-shape-label" ${attribute} style="left: ${Number((x * 100).toFixed(4))}%; top: ${Number((y * 100).toFixed(4))}%">${esc(name)}</span>`;

function savedId(item, type) {
  const id = item?.[`${type}_id`];
  return id == null ? null : String(id);
}

function isSelected(selected, type, id) {
  return selected?.type === type && selected.id === String(id);
}

// Zones are named at their centre, lines at their midpoint, and lines
// show their direction and sides A and B.
export function renderSavedGeometry(zones = [], lines = [], selected) {
  const current = (type, id) =>
    isSelected(selected, type, id) ? ' aria-current="true"' : "";
  const validZones = (Array.isArray(zones) ? zones : []).filter(
    (zone) =>
      Array.isArray(zone?.polygon) &&
      zone.polygon.length >= 3 &&
      zone.polygon.every(onImage),
  );
  const validLines = (Array.isArray(lines) ? lines : []).filter(
    (line) =>
      Array.isArray(line?.points) &&
      line.points.length === 2 &&
      line.points.every(onImage),
  );
  if (validZones.length === 0 && validLines.length === 0) return "";

  const polygons = validZones
    .map((zone) => {
      const points = zone.polygon
        .map((point) => `${point.x * 100},${point.y * 100}`)
        .join(" ");
      return `<polygon class="zone-overlay-polygon" data-zone-id="${esc(zone.zone_id)}" points="${points}"${current("zone", zone.zone_id)} />`;
    })
    .join("");

  const segments = validLines
    .map(
      ({ line_id, points: [start, end] }) =>
        `<line class="zone-overlay-line" data-line-id="${esc(line_id)}" x1="${start.x * 100}" y1="${start.y * 100}" x2="${end.x * 100}" y2="${end.y * 100}"${current("line", line_id)} />`,
    )
    .join("");

  const zoneLabels = validZones
    .map((zone) => {
      const centreX =
        zone.polygon.reduce((sum, point) => sum + point.x, 0) /
        zone.polygon.length;
      const centreY =
        zone.polygon.reduce((sum, point) => sum + point.y, 0) /
        zone.polygon.length;
      return label(
        zone.name,
        centreX,
        centreY,
        `data-zone-id="${esc(zone.zone_id)}"`,
      );
    })
    .join("");

  // A line that detects tailgating says so in its label (T3-32).
  const lineLabels = validLines
    .map(({ line_id, name, tailgating_enabled, points: [start, end] }) =>
      label(
        tailgating_enabled ? `${name} · Tailgating` : name,
        (start.x + end.x) / 2,
        (start.y + end.y) / 2,
        `data-line-id="${esc(line_id)}"`,
      ),
    )
    .join("");

  const directions = renderLineDirections(
    validLines.map((line) => line.points),
  );
  const descriptions = renderLineDescriptions(validLines);

  return `<svg class="zone-camera-overlay" viewBox="0 0 100 100" preserveAspectRatio="none" aria-label="Configured camera zones and lines">${polygons}${segments}</svg>${directions}${descriptions}${zoneLabels}${lineLabels}`;
}

function renderSavedLists(
  zones,
  lines,
  editing = false,
  selected,
  locked = false,
  toCheck = new Set(),
) {
  return [
    ["zone", Array.isArray(zones) ? zones : [], "Saved zones"],
    ["line", Array.isArray(lines) ? lines : [], "Saved lines"],
  ]
    .map(([type, items, title]) => {
      if (!items.length) return "";
      const entries = items
        .map((item) => {
          const id = savedId(item, type);
          if (id == null) return "";
          const name = esc(item.name);
          const pressed = isSelected(selected, type, id);
          // The coordinates as saved, also outside Edit mode.
          const points = renderPointList(
            type,
            item.name,
            type === "zone" ? item.polygon : item.points,
          );
          // Marked after a zoom until it is confirmed or redrawn.
          const mark = toCheck.has(`${type}:${id}`)
            ? '<span class="zone-check-mark">Check after zoom</span>'
            : "";
          return editing
            ? `<li class="zone-saved-item"><button type="button" class="control" data-${type}-id="${esc(id)}" aria-pressed="${pressed}">${name}</button>${mark}<button type="button" class="control zone-remove-item" data-zone-action="remove-${type}" data-item-id="${esc(id)}" aria-label="Remove ${type}: ${name}" title="Remove ${type}: ${name}"${locked ? " disabled" : ""}><svg aria-hidden="true" viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M3 6h18M8 6V4h8v2m3 0-1 14H6L5 6m5 4v6m4-6v6" /></svg></button>${points}</li>`
            : `<li>${name}${mark}${points}</li>`;
        })
        .join("");
      return entries
        ? `<ul class="zone-saved-list" aria-label="${title}">${entries}</ul>`
        : "";
    })
    .join("");
}

// Camera overview for the Zones & lines page.
// Links use dashboard IDs, independently of nullable database camera_id values.
export function renderZonesLinesCameras(cameras) {
  if (cameras.length === 0) {
    return "<p>No cameras registered.</p>";
  }

  return cameras
    .map((camera) => {
      const name = esc(camera.name);
      const preview = snapshotMarkup(camera);

      const zones = camera.zone_count ?? "–";
      const lines = camera.line_count ?? "–";

      return `<a class="zone-camera-card" data-cam="${esc(camera.id)}" href="/zones-lines?camera=${esc(encodeURIComponent(camera.id))}">
        <div class="zone-camera-preview">
          ${preview}
        </div>
        <div class="zone-camera-info">
          <div class="zone-camera-description">
            <h3>${name}</h3>
            <p>${esc(camera.location || "Location not specified")}</p>
          </div>
          <span class="zone-camera-counts">${esc(zones)} ${zones === 1 ? "zone" : "zones"} · ${esc(lines)} ${lines === 1 ? "line" : "lines"}</span>
        </div>
      </a>`;
    })
    .join("");
}

const requests = new WeakMap();
const snapshotEventGrids = new WeakSet();
const snapshotTimers = new WeakMap();

function stopSnapshotRefresh(grid) {
  const active = snapshotTimers.get(grid);
  if (!active) return;

  active.win.clearInterval(active.timer);
  snapshotTimers.delete(grid);
}

function updateCameraSnapshot(root, selector, previous, camera, win) {
  const image = root.querySelector(`${selector} img`);
  if (image && hasSnapshot(camera)) {
    if (previous.snapshot_url !== camera.snapshot_url) {
      refreshSnapshotImage(image, camera.snapshot_url, win);
    }
    return;
  }

  const markup = snapshotMarkup(camera);
  if (markup === snapshotMarkup(previous)) return;
  const media =
    image ?? root.querySelector(`${selector} > .camera-placeholder`);
  if (!media) return;
  if (image) handleSnapshotLoad({ target: image });
  media.outerHTML = markup;
}

function startSnapshotRefresh(grid, cameras, cameraId, fetchCameras, win) {
  if (
    typeof win.setInterval !== "function" ||
    win.location?.pathname !== "/zones-lines"
  )
    return;

  const request = requests.get(grid);
  const current = new Map(cameras.map((camera) => [String(camera.id), camera]));
  const isActive = () =>
    requests.get(grid) === request &&
    win.location.pathname === "/zones-lines" &&
    cameraIdFromUrl(win) === cameraId &&
    !grid.ownerDocument?.hidden &&
    !grid.closest?.("[hidden]");
  const forEachPreview = (visit) => {
    if (cameraId !== null) {
      visit(grid, ".zone-camera-frame", cameraId);
      return;
    }
    for (const card of grid.querySelectorAll(".zone-camera-card")) {
      visit(card, ".zone-camera-preview", card.dataset.cam);
    }
  };
  let polling = false;

  const timer = win.setInterval(async () => {
    if (!isActive()) return;
    forEachPreview((root, selector, id) => {
      const camera = current.get(id);
      if (camera && hasSnapshot(camera)) {
        refreshSnapshotImage(
          root.querySelector(`${selector} img`),
          camera.snapshot_url,
          win,
        );
      }
    });

    if (polling) return;
    polling = true;
    try {
      const records = await fetchCameras("/cameras");
      if (!isActive()) return;
      if (!Array.isArray(records)) throw new Error("Invalid camera response");

      const latest = new Map(
        records.map((camera) => [String(camera.id), camera]),
      );
      forEachPreview((root, selector, id) => {
        const previous = current.get(id);
        if (!previous) return;
        const camera = latest.get(id) ?? {
          ...previous,
          status: "offline",
          snapshot_url: null,
          zone_suggestions: false,
        };
        updateCameraSnapshot(root, selector, previous, camera, win);
        current.set(id, camera);
      });

      if (cameraId !== null) {
        const editor = editors.get(grid);
        const previous = editor.camera;
        const camera = current.get(cameraId);
        if (
          previous.status === camera.status &&
          previous.snapshot_url === camera.snapshot_url &&
          previous.zone_suggestions === camera.zone_suggestions
        )
          return;
        if (previous.snapshot_url !== camera.snapshot_url)
          editor.snapshotUnavailable = false;
        editor.camera = {
          ...previous,
          status: camera.status,
          snapshot_url: camera.snapshot_url,
          zone_suggestions: camera.zone_suggestions,
        };
        refreshSnapshotTools(grid, editor);
        if (snapshotNote(previous) !== snapshotNote(camera)) {
          grid.querySelector(".zone-camera-snapshot-note")?.remove();
          grid
            .querySelector(".zone-camera-frame")
            ?.insertAdjacentHTML("afterend", snapshotNote(camera));
        }
      }
    } catch (error) {
      if (isActive()) console.warn("Could not refresh camera statuses", error);
    } finally {
      polling = false;
    }
  }, SNAPSHOT_REFRESH_MS);

  snapshotTimers.set(grid, { timer, win });
}

// Edit mode of the selected camera (T3-14). Changes stay in drafts until
// Save changes sends them; tools such as Draw zone and Draw
// line add them.
const editors = new WeakMap();

// The tools Edit mode shows. Redraw and remove add theirs here.
export const EDIT_TOOLS = [
  { action: "draw-zone", label: "+ Draw zone" },
  { action: "draw-line", label: "+ Draw line" },
];

export const LEAVE_MESSAGE =
  "You have unsaved changes to the zones and lines. Leave without saving them?";

export function zoneEditor(grid = document.getElementById("zonesLinesGrid")) {
  return editors.get(grid) ?? null;
}

export function resetZonesLines(
  grid = document.getElementById("zonesLinesGrid"),
) {
  stopSnapshotRefresh(grid);
  requests.delete(grid);
  editors.delete(grid);
}

// The way back: to all cameras here, or to the camera in the Cameras view
// when initZonesLines is given onLeave.
// Its href leads there too, for a middle-click or a new tab.
let handsBack = false;
const allCameras = (cameraId = null) =>
  handsBack
    ? `<a class="zone-camera-back" href="${cameraId ? `/cameras?camera=${esc(encodeURIComponent(cameraId))}` : "/cameras"}" data-all-cameras>← Back to camera</a>`
    : '<a class="zone-camera-back" href="/zones-lines" data-all-cameras>← All cameras</a>';

function refreshSnapshotTools(grid, editor) {
  if (!editor.editing) return;
  const toolbar = grid.querySelector(".zone-toolbar");
  if (toolbar) toolbar.innerHTML = renderEditTools(editor.camera, editor);
}

// Zones are drawn on the snapshot, so drawing needs one.
const hasSnapshot = (camera, editor) =>
  Boolean(camera.snapshot_url) && !editor?.snapshotUnavailable;

// The saved lists that could not be loaded. Saving replaces a full list,
// so editing waits until Retry has loaded them.
const LOAD_KINDS = ["zones", "lines"];
const failedKinds = (editor) =>
  LOAD_KINDS.filter((kind) => editor?.[`${kind}Error`]);

// Zones are saved by the camera's database UUID, so a camera without one
// cannot be edited. The bar holds Edit, or what has changed, Discard and
// Save changes.
export function renderEditBar(camera, editor = { editing: false }) {
  if (!camera.camera_id) {
    return '<p class="zone-edit-note">This camera has no camera ID in the camera configuration, so its zones and lines cannot be edited.</p>';
  }
  if (!editor.editing) {
    const failed = failedKinds(editor);
    if (failed.length)
      return `<span class="zone-edit-note">Saved ${failed.join(" and ")} could not be loaded, so they cannot be edited.</span>
    <button type="button" class="control zone-primary" data-zone-action="edit" disabled>Edit zones &amp; lines</button>`;
    return '<button type="button" class="control zone-primary" data-zone-action="edit">Edit zones &amp; lines</button>';
  }
  const unsaved =
    editor.drafts.length > 0 ||
    editor.lineDrafts.length > 0 ||
    hasGeometryEdits(editor) ||
    hasRemovals(editor);
  // Without changes nothing is discarded, so the button only ends editing.
  const discard = hasPendingChanges(editor) ? "Discard" : "Done";
  const busy = editor.saving || editor.suggesting;
  const status = editor.saving
    ? "Saving…"
    : editor.suggesting
      ? '<span class="zone-busy" aria-hidden="true"></span>Generating zone suggestions…'
      : editor.draft
        ? `Drawing a ${editor.draft.kind}. Finish or cancel the drawing to save.`
        : unsaved
          ? "Unsaved changes"
          : "No changes yet";
  // Rejecting removes every AI suggestion and keeps zones drawn by hand.
  const reject = hasSuggestions(editor)
    ? `<button type="button" class="control" data-zone-action="reject-suggestions"${busy ? " disabled" : ""}>Reject suggestions</button>`
    : "";

  return `<span class="zone-edit-status" role="status">${status}</span>
    ${reject}
    <button type="button" class="control" data-zone-action="discard"${busy ? " disabled" : ""}>${discard}</button>
    <button type="button" class="control zone-primary" data-zone-action="save"${unsaved && !editor.draft && !editor.drag && !busy ? "" : " disabled"}>Save changes</button>`;
}

const DRAW_HINTS = {
  zone: "Click each corner on the image, then click corner 1 or Finish polygon.",
  line: "Click the start and then the end of the line on the image.",
};

// Whether the tool can be used now. A draft with points is not dropped by
// starting the other kind: finish or cancel it first.
const toolLocked = (editor, action) =>
  Boolean(editor.draft?.points.length) && editor.tool !== action;

// "Suggest with AI" (T3-12), shown when Part 3 has an API key and the
// camera has a snapshot to send. It works from the image, so it waits
// while a zone or line with points is being drawn.
function suggestTool(camera, editor, drawable) {
  if (!camera.zone_suggestions) return "";
  const usable =
    drawable &&
    !editor.saving &&
    !editor.suggesting &&
    !editor.draft?.points.length;
  return `<button type="button" class="control zone-suggest" data-zone-action="suggest-zones" aria-busy="${Boolean(editor.suggesting)}"${usable ? "" : " disabled"}>${editor.suggesting ? "Suggesting…" : "Suggest with AI"}</button>`;
}

// The tools above the image in Edit mode, with a hint on the right. What
// to correct shows there too, as the draw panel may be below the screen.
export function renderEditTools(camera, editor) {
  const drawable = hasSnapshot(camera) && !editor.snapshotUnavailable;
  const busy = editor.saving || editor.suggesting;
  const tools =
    EDIT_TOOLS.map(
      ({ action, label }) =>
        `<button type="button" class="control" data-zone-action="${action}" aria-pressed="${editor.tool === action}"${drawable && !busy && !toolLocked(editor, action) ? "" : " disabled"}>${esc(label)}</button>`,
    ).join("") + suggestTool(camera, editor, drawable);
  const problems = editor.draft?.problems ?? [];
  if (drawable && problems.length)
    return `<div class="zone-edit-tools" role="toolbar" aria-label="Edit tools">${tools}</div>
    <span class="zone-edit-note zone-edit-problem">${problems.map(esc).join(" · ")}</span>`;
  const hint = editor.suggesting
    ? SUGGESTING_MESSAGE
    : !drawable
      ? "Drawing needs the camera image."
      : editor.draft
        ? DRAW_HINTS[editor.draft.kind]
        : editor.selected
          ? "Drag the numbered points to adjust the selected shape, change its name below, or press Delete or Backspace to remove it. Click elsewhere on the image to deselect it."
          : "Draw a new zone or line on the camera image.";
  return `<div class="zone-edit-tools" role="toolbar" aria-label="Edit tools">${tools}</div>
    <span class="zone-edit-note">${hint}</span>`;
}

// The saved zones and lines are drawn on the snapshot, with
// the overlay for the zones and lines drawn in Edit mode on top. The
// information panel stays visible on errors. The toolbar, caption and draw
// panel fill in while editing.
function snapshotNote(camera) {
  return !camera.snapshot_url && camera.status !== "offline"
    ? '<p class="zone-camera-snapshot-note">Snapshot unavailable</p>'
    : "";
}

function configuredCounts(camera) {
  const zones = camera.zone_count ?? "–";
  const lines = camera.line_count ?? "–";
  return `${zones} ${zones === 1 ? "zone" : "zones"} · ${lines} ${lines === 1 ? "line" : "lines"} configured`;
}

// "Could not load saved zones." with a Retry that loads that list again
// without leaving the camera.
export function renderLoadErrors(editor) {
  return failedKinds(editor)
    .map((kind) => {
      const busy = Boolean(editor.reloading?.[kind]);
      return `<p role="alert">Could not load saved ${kind}. <button type="button" class="control" data-zone-action="reload-saved" data-kind="${kind}" aria-busy="${busy}"${busy ? " disabled" : ""}>${busy ? "Retrying…" : "Retry"}</button></p>`;
    })
    .join("");
}

export function renderSelectedCamera(
  camera,
  { zones = [], lines = [], zoneError = false, lineError = false } = {},
) {
  const loaded = {
    editing: false,
    zonesError: Boolean(zoneError),
    linesError: Boolean(lineError),
  };
  return `<div class="zone-camera-detail" data-cam="${esc(camera.id)}">
    ${allCameras(camera.id)}
    <h3>${esc(camera.name)} <span class="zone-camera-location">/ ${esc(camera.location || "Location not specified")}</span></h3>
    <p class="zone-camera-counts">${esc(configuredCounts(camera))}</p>
    <div class="zone-edit-bar">${renderEditBar(camera, loaded)}</div>
    <div class="zone-save-message" role="status" hidden></div>
    <div class="zone-check-notice" role="status" hidden></div>
    <div class="zone-camera-workspace">
      <div class="zone-toolbar" hidden></div>
      <div class="zone-camera-image-area">
        <div class="zone-camera-frame zone-camera-preview">${snapshotMarkup(camera)}<div class="zone-saved-shapes zone-saved-geometry">${renderSavedGeometry(zones, lines)}</div><div class="zone-overlay" hidden></div><div class="zone-edit-handles"></div></div>
        ${snapshotNote(camera)}
      </div>
      <div class="zone-caption" hidden></div>
      <section class="zone-camera-labels" aria-label="Zone and line information">
        <h4>Zones &amp; lines</h4>
        <div class="zone-edit-selection" hidden></div>
        ${zoneError || lineError ? `<div class="zone-load-errors">${renderLoadErrors(loaded)}</div>` : ""}
        <div>
          <div class="zone-saved-lists">${renderSavedLists(zones, lines)}</div>
          <ul class="zone-draft-list"></ul>
        </div>
        <div class="zone-draw-panel" hidden></div>
      </section>
    </div>
  </div>`;
}

// Removals are staged locally; Save changes uses the full-list PUT, not DELETE.
function hasRemovals(editor) {
  return Boolean(editor?.removed?.zone?.size || editor?.removed?.line?.size);
}

function hasPendingChanges(editor) {
  return (
    hasUnsavedChanges(editor) || hasGeometryEdits(editor) || hasRemovals(editor)
  );
}

// Leaving the camera or page drops unsaved changes; the router undoes a
// cancelled Back or Forward.
export function confirmLeaveZonesLines({
  grid = document.getElementById("zonesLinesGrid"),
  win = globalThis,
} = {}) {
  const editor = editors.get(grid);
  if (editor?.saving) {
    editor.saveMessage = "Saving…, wait for it to finish before leaving.";
    const message = grid.querySelector(".zone-save-message");
    if (message) {
      message.textContent = editor.saveMessage;
      message.hidden = false;
    }
    return false;
  }
  if (!hasPendingChanges(editor)) return true;
  return win.confirm(LEAVE_MESSAGE);
}

export function confirmRemoveZoneLine(type, dialog, name) {
  if (type !== "zone" && type !== "line") {
    return Promise.resolve(false);
  }

  if (!dialog || dialog.open) {
    return Promise.resolve(false);
  }

  const title = dialog.querySelector("[data-remove-title]");
  const message = dialog.querySelector("[data-remove-message]");
  const confirmButton = dialog.querySelector("[data-remove-confirm]");

  title.textContent = `Remove ${type}?`;
  message.textContent = name
    ? `Remove ${type} "${name}"?`
    : `Are you sure you want to remove the selected ${type}?`;
  confirmButton.textContent = `Remove ${type}`;

  return new Promise((resolve) => {
    const onClose = () => {
      dialog.removeEventListener("close", onClose);
      resolve(dialog.returnValue === "confirm");
    };

    dialog.addEventListener("close", onClose, { once: true });
    dialog.returnValue = "cancel";
    dialog.showModal();
  });
}

// What Discard and Escape ask before dropping unsaved work.
const DISCARD_PROMPTS = {
  changes: () => ({
    title: "Discard changes?",
    message: "Discard your unsaved changes to the zones and lines?",
    confirm: "Discard changes",
    cancel: "Keep editing",
  }),
  zone: (corners) => ({
    title: "Discard this zone?",
    message: `Discard the zone you are drawing and its ${corners} corners?`,
    confirm: "Discard zone",
    cancel: "Keep drawing",
  }),
};

// Resolves true only when the user confirms. Without the dialog, nothing
// is dropped.
export function confirmDiscardZonesLines(dialog, kind = "changes", corners) {
  if (!DISCARD_PROMPTS[kind] || !dialog || dialog.open) {
    return Promise.resolve(false);
  }

  const prompt = DISCARD_PROMPTS[kind](corners);
  dialog.querySelector("[data-discard-title]").textContent = prompt.title;
  dialog.querySelector("[data-discard-message]").textContent = prompt.message;
  dialog.querySelector("[data-discard-confirm]").textContent = prompt.confirm;
  dialog.querySelector("[data-discard-cancel]").textContent = prompt.cancel;

  return new Promise((resolve) => {
    const onClose = () => {
      dialog.removeEventListener("close", onClose);
      resolve(dialog.returnValue === "confirm");
    };

    dialog.addEventListener("close", onClose, { once: true });
    dialog.returnValue = "cancel";
    dialog.showModal();
  });
}

const discardDialog = (grid) =>
  grid.ownerDocument.getElementById?.("discardZonesLinesDialog");

// Whether one of the editor's own dialogs is open.
const editorDialogOpen = (grid) =>
  Boolean(
    grid.ownerDocument.getElementById?.("removeZoneLineDialog")?.open ||
    discardDialog(grid)?.open,
  );

function visibleSavedItems(editor, type) {
  const kind = type === "zone" ? "zones" : "lines";
  return (Array.isArray(editor[kind]) ? editor[kind] : []).filter(
    (item) => !editor.removed[type].has(savedId(item, type)),
  );
}

function refreshCameraCounts(grid, editor) {
  const counts = grid.querySelector(".zone-camera-counts");
  if (counts) counts.textContent = configuredCounts(editor.camera);
}

function refreshSavedItems(grid, editor) {
  const zones = editedItems(editor, "zone").filter(
    (item) => !editor.removed.zone.has(savedId(item, "zone")),
  );
  const lines = editedItems(editor, "line").filter(
    (item) => !editor.removed.line.has(savedId(item, "line")),
  );
  const geometry = grid.querySelector(".zone-saved-geometry");
  if (geometry) {
    geometry.innerHTML = renderSavedGeometry(zones, lines, editor.selected);
  }
  const lists = grid.querySelector(".zone-saved-lists");
  if (lists) {
    lists.innerHTML = renderSavedLists(
      zones,
      lines,
      editor.editing,
      editor.selected,
      Boolean(editor.draft || editor.saving || editor.suggesting),
      editor.toCheck,
    );
  }

  refreshCameraCounts(grid, editor);
}

function refreshEditBar(grid, editor) {
  const bar = grid.querySelector(".zone-edit-bar");
  if (bar) bar.innerHTML = renderEditBar(editor.camera, editor);
}

function refreshSelection(grid, editor) {
  // Update selection indicators on existing shapes.
  for (const shape of grid.querySelectorAll(
    ".zone-saved-geometry [data-zone-id], .zone-saved-geometry [data-line-id]",
  )) {
    const type = shape.hasAttribute("data-zone-id") ? "zone" : "line";
    const id = shape.getAttribute(`data-${type}-id`);

    if (isSelected(editor.selected, type, id)) {
      shape.setAttribute("aria-current", "true");
    } else {
      shape.removeAttribute("aria-current");
    }
  }

  // Update existing saved-list buttons.
  for (const button of grid.querySelectorAll(
    ".zone-saved-lists button[data-zone-id], .zone-saved-lists button[data-line-id]",
  )) {
    const type = button.hasAttribute("data-zone-id") ? "zone" : "line";
    button.setAttribute(
      "aria-pressed",
      String(
        isSelected(
          editor.selected,
          type,
          button.getAttribute(`data-${type}-id`),
        ),
      ),
    );
  }

  const handles = grid.querySelector(".zone-edit-handles");
  if (handles) {
    handles.innerHTML =
      editor.editing && hasSnapshot(editor.camera, editor)
        ? renderEditableHandles(editor)
        : "";
  }
  // The unsaved zones and lines show which of them is selected.
  refreshOverlay(grid, editor);
  const list = grid.querySelector(".zone-draft-list");
  if (list) list.innerHTML = renderDraftList(editor);

  const selection = grid.querySelector(".zone-edit-selection");
  if (selection) {
    selection.innerHTML = renderSavedSelection(editor);
    selection.hidden = !editor.editing || !editor.selected;
  }

  const toolbar = grid.querySelector(".zone-toolbar");
  if (toolbar) {
    toolbar.innerHTML = editor.editing
      ? renderEditTools(editor.camera, editor)
      : "";
  }

  refreshEditBar(grid, editor);
}

// The layer with the zones and lines drawn in Edit mode. Outside drawing,
// a finished one can be clicked to select it.
function refreshOverlay(grid, editor) {
  const overlay = grid.querySelector(".zone-overlay");
  if (!overlay) return;
  overlay.innerHTML = renderZoneOverlay(editor);
  overlay.hidden =
    !editor.draft &&
    editor.drafts.length === 0 &&
    editor.lineDrafts.length === 0;
  const selectable =
    editor.editing &&
    !editor.draft &&
    !editor.saving &&
    !editor.suggesting &&
    !editor.drag &&
    hasSnapshot(editor.camera, editor);
  overlay.className =
    "zone-overlay" +
    (editor.draft ? " is-drawing" : "") +
    (selectable ? " is-selectable" : "");
}

// Redraws what editing changes, but not the snapshot, so it does not load
// again. focus selects the control to focus afterwards, for keyboard users,
// without scrolling the image away.
function refreshGeometry(grid, editor) {
  dropStaleSelection(editor);
  refreshSavedItems(grid, editor);
  const geometry = grid.querySelector(".zone-saved-geometry");
  if (geometry) {
    const selectable =
      editor.editing &&
      !editor.draft &&
      !editor.saving &&
      !editor.suggesting &&
      !editor.drag &&
      hasSnapshot(editor.camera, editor);
    geometry.className =
      "zone-saved-shapes zone-saved-geometry" +
      (selectable ? " is-editing is-selectable" : "");
  }
  const handles = grid.querySelector(".zone-edit-handles");
  if (handles) {
    handles.innerHTML =
      editor.editing && hasSnapshot(editor.camera, editor)
        ? renderEditableHandles(editor)
        : "";
  }
  refreshOverlay(grid, editor);
}

function refresh(grid, editor, focus) {
  refreshGeometry(grid, editor);
  refreshEditBar(grid, editor);
  const loadErrors = grid.querySelector(".zone-load-errors");
  if (loadErrors) loadErrors.innerHTML = renderLoadErrors(editor);
  const toolbar = grid.querySelector(".zone-toolbar");
  if (toolbar) {
    toolbar.innerHTML = editor.editing
      ? renderEditTools(editor.camera, editor)
      : "";
    toolbar.hidden = !editor.editing;
  }
  const caption = grid.querySelector(".zone-caption");
  if (caption) {
    caption.innerHTML = editor.editing ? renderCaption() : "";
    caption.hidden = !editor.editing;
  }
  const panel = grid.querySelector(".zone-draw-panel");
  if (panel) {
    panel.innerHTML = renderDrawPanel(editor.draft);
    panel.hidden = !editor.draft;
  }
  const list = grid.querySelector(".zone-draft-list");
  if (list) list.innerHTML = renderDraftList(editor);
  const selection = grid.querySelector(".zone-edit-selection");
  if (selection) {
    selection.innerHTML = renderSavedSelection(editor);
    selection.hidden = !editor.editing || !editor.selected;
  }
  const message = grid.querySelector(".zone-save-message");
  if (message) {
    message.textContent = editor.saveMessage ?? "";
    message.hidden = !editor.saveMessage;
  }
  if (editor.saving || editor.suggesting) {
    for (const control of grid.querySelectorAll(
      ".zone-edit-bar button, .zone-toolbar button, .zone-draw-panel button, .zone-draw-panel input, .zone-draft-list input, .zone-draft-list button, .zone-edit-selection button, .zone-edit-selection input",
    ))
      control.disabled = true;
  }
  if (focus) grid.querySelector(focus)?.focus({ preventScroll: true });
}

const SAVE_KINDS = [
  {
    kind: "zones",
    drafts: "drafts",
    edits: "zoneEdits",
    type: "zone",
    id: "zone_id",
    shape: "polygon",
    check: zoneProblems,
  },
  {
    kind: "lines",
    drafts: "lineDrafts",
    edits: "lineEdits",
    type: "line",
    id: "line_id",
    shape: "points",
    check: lineProblems,
  },
];

// Both endpoints replace a full list. Never send a list that failed to load,
// and retain only the failed part's drafts after a partial save.
export async function saveZonesLines(grid, put = putJson) {
  const editor = editors.get(grid);
  if (
    !editor?.editing ||
    editor.saving ||
    editor.suggesting ||
    editor.draft ||
    editor.drag
  )
    return;
  const changed = SAVE_KINDS.filter(
    ({ type, drafts, edits }) =>
      editor[drafts].length ||
      Object.keys(editor[edits] ?? {}).length ||
      editor.removed[type].size,
  );
  if (!changed.length) return;
  const problems = [];
  const payloads = changed.map((config) => {
    const { kind, type, drafts, id, shape, check } = config;
    if (editor[`${kind}Error`])
      problems.push(`Reload the saved ${kind} before saving changes.`);
    const items = [
      ...editedItems(editor, type).filter(
        (item) => !editor.removed[type].has(String(item[id])),
      ),
      ...editor[drafts],
    ].map((item) => ({
      ...(item[id] ? { [id]: item[id] } : {}),
      name: item.name,
      // Known limitation: /cameras does not yet expose channel_id.
      // New shapes default to 1; saved items keep their original channel.
      channel_id: item.channel_id ?? editor.camera.channel_id ?? "1",
      [shape]: item[shape],
      // Preserve the tailgating setting when replacing the full line list.
      ...(type === "line"
        ? { tailgating_enabled: Boolean(item.tailgating_enabled) }
        : {}),
    }));
    for (const [index, item] of items.entries()) {
      const originalName = editor[kind].find(
        (saved) => saved[id] === item[id],
      )?.name;
      const label =
        item.name?.trim() ||
        originalName?.trim() ||
        `${type === "zone" ? "Zone" : "Line"} ${index + 1}`;
      problems.push(...check(item).map((problem) => `${label}: ${problem}`));
    }
    // Saved, unsaved and AI-suggested ones, not those staged for removal.
    problems.push(...duplicateNameProblems(type, items));

    return { ...config, items };
  });
  if (problems.length) {
    editor.saveMessage = problems.join(" · ");
    refresh(grid, editor);
    return;
  }
  editor.saving = true;
  editor.saveMessage = "";
  refresh(grid, editor);
  const results = await Promise.all(
    payloads.map(async ({ kind, type, drafts, edits, items }) => {
      try {
        const saved = await put(
          `/cameras/${encodeURIComponent(editor.camera.camera_id)}/${kind}`,
          items,
        );
        if (!Array.isArray(saved)) throw new Error("Invalid save response");
        editor[kind] = saved;
        editor[drafts] = [];
        editor[edits] = {};
        editor.removed[type].clear();

        editor.camera = {
          ...editor.camera,
          [kind === "zones" ? "zone_count" : "line_count"]: saved.length,
        };
        return { kind, saved: true };
      } catch (error) {
        return {
          kind,
          saved: false,
          message: error.status
            ? error.message
            : `Could not reach the API or read its response. ${error.message}`,
        };
      }
    }),
  );
  editor.saving = false;
  // A response for a camera that has since been closed must not redraw it.
  if (editors.get(grid) !== editor) return;
  const failed = results.filter((result) => !result.saved);
  editor.editing = failed.length > 0;
  if (!editor.editing) {
    editor.selected = null;
    editor.removed.zone.clear();
    editor.removed.line.clear();
  }
  editor.saveMessage = results
    .map((result) =>
      result.saved
        ? `${result.kind === "zones" ? "Zones" : "Lines"} saved.`
        : `Could not save ${result.kind}: ${result.message}`,
    )
    .join(" ");
  // refresh() renders saved items and counts from the canonical API arrays.
  refresh(
    grid,
    editor,
    failed.length ? '[data-zone-action="save"]' : '[data-zone-action="edit"]',
  );
  // A redrawn zone or line no longer needs a check after a zoom.
  if (results.some((result) => result.saved)) {
    const notice = grid.querySelector(".zone-check-notice");
    if (notice && !notice.hidden) void showZoneCheck(grid, editor.camera);
  }
}

// Asks for AI zone suggestions (T3-12) and adds them to the unsaved
// zones, marked as suggestions. Saved zones are not touched, and nothing
// is saved until Save changes.
export async function suggestZones(grid, post = postJson) {
  const editor = editors.get(grid);
  if (
    !editor?.editing ||
    editor.saving ||
    editor.suggesting ||
    editor.draft?.points.length ||
    !editor.camera.zone_suggestions ||
    !hasSnapshot(editor.camera) ||
    editor.snapshotUnavailable
  )
    return;
  // An empty draft has nothing to lose.
  if (editor.draft) cancelDraft(editor);
  editor.suggesting = true;
  editor.saveMessage = "";
  refresh(grid, editor);
  let message;
  try {
    const { zones, discarded } = await requestZoneSuggestions(
      editor.camera.camera_id,
      post,
    );
    const added = addSuggestions(editor, zones);
    message = suggestionMessage({
      added: added.added,
      discarded: discarded + added.discarded,
    });
  } catch (error) {
    message = `Could not suggest zones: ${
      error.status
        ? error.message
        : `Could not reach the API or read its response. ${error.message}`
    }`;
  }
  editor.suggesting = false;
  // A camera that has since been closed must not be redrawn.
  if (editors.get(grid) !== editor) return;
  editor.saveMessage = message;
  refresh(grid, editor, '.zone-toolbar [data-zone-action="suggest-zones"]');
}

const toolButton = (kind) => `.zone-toolbar [data-zone-action="draw-${kind}"]`;
const panelControl = (action) =>
  `.zone-draw-panel [data-zone-action="${action}"]`;

// The inline trash and Delete/Backspace paths share the same confirmation.
// Never mutate selection simply to ask a question about another item.
async function removeSelected(grid, editor, type, id) {
  if (
    !editor.editing ||
    editor.saving ||
    editor.suggesting ||
    editor.draft ||
    editor.drag
  )
    return;

  const item = visibleSavedItems(editor, type).find(
    (saved) => savedId(saved, type) === id,
  );
  if (!item) return;

  const editedItem = editedItems(editor, type).find(
    (saved) => savedId(saved, type) === id,
  );

  const selectedBefore = editor.selected;
  const dialog = grid.ownerDocument.getElementById("removeZoneLineDialog");
  if (
    !(await confirmRemoveZoneLine(type, dialog, editedItem?.name ?? item.name))
  )
    return;
  if (
    editors.get(grid) !== editor ||
    !editor.editing ||
    editor.saving ||
    editor.suggesting ||
    editor.draft ||
    editor.selected !== selectedBefore ||
    !visibleSavedItems(editor, type).includes(item)
  )
    return;

  editor.removed[type].add(id);
  if (isSelected(editor.selected, type, id)) editor.selected = null;
  // Save changes is the next step; a stray Enter must not reach Discard.
  refresh(grid, editor, '.zone-edit-bar [data-zone-action="save"]');
}

// Discard asks first when there is something to lose: unsaved zones or
// lines, edits, removals or a drawing with points. Without changes it
// leaves Edit mode at once.
async function discardChanges(grid, editor) {
  if (hasPendingChanges(editor)) {
    if (!(await confirmDiscardZonesLines(discardDialog(grid)))) return;
    if (
      editors.get(grid) !== editor ||
      !editor.editing ||
      editor.saving ||
      editor.suggesting ||
      editor.drag
    )
      return;
  }
  editor.saveMessage = "";
  editor.editing = false;
  editor.selected = null;
  discardGeometryEdits(editor);
  editor.drafts = [];
  editor.lineDrafts = [];
  editor.removed.zone.clear();
  editor.removed.line.clear();
  cancelDraft(editor);
  refresh(grid, editor, '[data-zone-action="edit"]');
}

// Escape drops a line, or a zone with one or two corners, at once. A zone
// with more corners is dropped only once the user confirms.
async function cancelDrawing(grid, editor) {
  const draft = editor.draft;
  if (draft.kind === "zone" && draft.points.length >= 3) {
    const confirmed = await confirmDiscardZonesLines(
      discardDialog(grid),
      "zone",
      draft.points.length,
    );
    if (
      !confirmed ||
      editors.get(grid) !== editor ||
      editor.draft !== draft ||
      editor.saving ||
      editor.suggesting
    )
      return;
  }
  cancelDraft(editor);
  refresh(grid, editor, toolButton(draft.kind));
}

function selectSavedItem(grid, type, id) {
  const editor = editors.get(grid);
  if (!editor?.editing || editor.saving || editor.suggesting || editor.draft)
    return;
  if (
    !visibleSavedItems(editor, type).some((item) => savedId(item, type) === id)
  ) {
    return;
  }

  if (isSelected(editor.selected, type, id)) {
    editor.selected = null;
  } else if (!selectSavedShape(editor, type, id)) {
    return;
  }

  refreshSelection(grid, editor);

  if (editor.selected) {
    grid
      .querySelector('.zone-saved-lists button[aria-pressed="true"]')
      ?.focus({ preventScroll: true });
  }
}

// Selects an unsaved zone or line, from the image or the list, or
// deselects it when it is selected.
function selectDraftItem(grid, type, index, focusList = false) {
  const editor = editors.get(grid);
  if (
    !editor?.editing ||
    editor.saving ||
    editor.suggesting ||
    editor.draft ||
    editor.drag
  )
    return;
  const item = (type === "zone" ? editor.drafts : editor.lineDrafts)[index];
  if (!item) return;
  if (isDraftSelected(editor.selected, type, item)) editor.selected = null;
  else if (!selectDraftShape(editor, type, index)) return;
  refreshSelection(grid, editor);
  if (focusList)
    grid
      .querySelector(
        `[data-draft-select][data-kind="${type}"][data-index="${index}"]`,
      )
      ?.focus({ preventScroll: true });
}

// Removes the selected unsaved zone or line, as Delete does.
function removeSelectedDraft(grid, editor) {
  const { type, draft } = editor.selected ?? {};
  const list = type === "zone" ? editor.drafts : editor.lineDrafts;
  const index = draft ? list.indexOf(draft) : -1;
  if (index < 0 || !removeDraftShape(editor, type, index)) return false;
  refresh(grid, editor, toolButton(type));
  return true;
}

// Loads a saved list that failed to load again. Drafts, geometry edits and
// staged removals are kept; an answer for a camera that was left is ignored.
export async function reloadSaved(grid, kind) {
  const editor = editors.get(grid);
  if (!editor || !editor[`${kind}Error`] || editor.reloading?.[kind]) return;
  editor.reloading = { ...editor.reloading, [kind]: true };
  refresh(grid, editor);
  const result = await loadSaved(
    editor.fetchJson ?? getJson,
    editor.camera,
    kind,
  );
  if (editors.get(grid) !== editor) return;
  editor.reloading = { ...editor.reloading, [kind]: false };
  if (!result.error) {
    editor[kind] = result.items;
    editor[`${kind}Error`] = false;
  }
  const focus = failedKinds(editor).length
    ? '[data-zone-action="reload-saved"]'
    : editor.editing
      ? undefined
      : '[data-zone-action="edit"]';
  refresh(grid, editor, focus);
}

function runEditAction(grid, action, data = {}) {
  const editor = editors.get(grid);
  if (!editor || editor.saving || editor.suggesting || editor.drag) return;
  if (action === "reload-saved") {
    if (LOAD_KINDS.includes(data.kind)) return reloadSaved(grid, data.kind);
    return;
  }
  if (action === "save") return saveZonesLines(grid);
  if (action === "suggest-zones") return suggestZones(grid);
  if (action === "reject-suggestions" || action === "remove-suggestion") {
    if (!editor.editing) return;
    if (action === "reject-suggestions") {
      if (!rejectSuggestions(editor)) return;
      editor.saveMessage = "Suggestions removed. Nothing was saved.";
    } else if (!removeSuggestion(editor, Number(data.index))) return;
    refresh(
      grid,
      editor,
      hasSuggestions(editor)
        ? '[data-zone-action="reject-suggestions"]'
        : toolButton("zone"),
    );
    return;
  }
  if (action === "remove-zone" || action === "remove-line") {
    const type = action === "remove-zone" ? "zone" : "line";
    // Inline buttons identify their own item. A selection is not required.
    if (data.itemId === undefined || !editor.editing || editor.draft) return;
    const dialog = grid.ownerDocument.getElementById("removeZoneLineDialog");
    if (dialog?.open) return;
    void removeSelected(grid, editor, type, data.itemId);
    return;
  }
  if (action === "remove-draft") {
    if (!editor.editing || editor.draft) return;
    const kind = data.kind === "line" ? "line" : "zone";
    if (!removeDraftShape(editor, kind, Number(data.index))) return;
    refresh(grid, editor, toolButton(kind));
    return;
  }
  if (action === "discard") {
    if (editorDialogOpen(grid)) return;
    void discardChanges(grid, editor);
    return;
  }
  let focus;
  if (action === "edit") {
    if (failedKinds(editor).length) return;
    editor.editing = true;
    focus = toolButton("zone");
  } else if (!editor.editing) {
    return;
  } else if (action === "draw-zone" || action === "draw-line") {
    // Pressing the tool again stops drawing. The other tool starts anew,
    // but only while the draft has no points.
    const kind = action === "draw-zone" ? "zone" : "line";
    if (toolLocked(editor, action)) return;
    if (!hasSnapshot(editor.camera, editor) && editor.tool !== action) return;
    if (editor.tool === action) {
      cancelDraft(editor);
      focus = toolButton(kind);
    } else {
      startDraft(editor, kind);
      focus = "[data-zone-name]";
    }
  } else if (!editor.draft) {
    return;
  } else if (action === "undo-point") {
    undoPoint(editor.draft);
    focus = editor.draft.points.length
      ? panelControl("undo-point")
      : "[data-zone-name]";
  } else if (action === `finish-${editor.draft.kind}`) {
    const kind = editor.draft.kind;
    focus = finishDraft(editor) ? toolButton(kind) : panelControl(action);
  } else if (action === "cancel-drawing") {
    focus = toolButton(editor.draft.kind);
    cancelDraft(editor);
  } else {
    return;
  }
  refresh(grid, editor, focus);
}

function pointOnImage(grid, event) {
  const image = grid.querySelector(".zone-camera-frame img");
  return normalisedPoint(
    event.clientX,
    event.clientY,
    image?.getBoundingClientRect(),
  );
}

// A line is finished by its second point, the end.
function addPointAt(grid, event) {
  const editor = editors.get(grid);
  if (editor?.saving || !editor || !hasSnapshot(editor.camera, editor)) return;
  const point = editor.draft && pointOnImage(grid, event);
  if (!point || !addPoint(editor.draft, point)) return;
  // As with Finish line, focus moves to Draw line once the line is done.
  const finished =
    editor.draft.kind === "line" &&
    editor.draft.points.length === 2 &&
    finishDraft(editor);
  refresh(grid, editor, finished ? toolButton("line") : undefined);
}

// Two presses on the same corner within this time, at about the same
// place, are a double-click, which removes the corner. The
// browser sends no dblclick: each press re-renders the corners, so the
// pressed one is gone before the second click.
export const DOUBLE_PRESS_MS = 400;
const DOUBLE_PRESS_PX = 4;

// In a point's typed coordinates, Enter moves the point there and
// Escape keeps it where it was; both go back to the coordinates' label.
// Typing something else than 0 to 1 marks the field and stays.
function typedPointKey(grid, event, fields) {
  const editor = editors.get(grid);
  if (!editor || !["Enter", "Escape"].includes(event.key)) return;
  event.preventDefault();
  const label = `[data-coordinate-index="${fields.dataset.coordinateFields}"]`;
  if (event.key === "Escape") {
    stopTypingPoint(editor);
    refreshGeometry(grid, editor);
    grid.querySelector(label)?.focus({ preventScroll: true });
    return;
  }
  const field = (axis) =>
    fields.querySelector(`[data-coordinate-axis="${axis}"]`);
  const wrong = finishTypingPoint(editor, field("x")?.value, field("y")?.value);
  if (wrong.length) {
    for (const axis of ["x", "y"])
      field(axis)?.setAttribute("aria-invalid", String(wrong.includes(axis)));
    field(wrong[0])?.focus({ preventScroll: true });
    return;
  }
  refresh(grid, editor, label);
}

function initPointDragging(grid) {
  // The last press on a corner: { item, index, time, x, y }.
  let lastPress = null;
  const move = (event) => {
    const editor = editors.get(grid);
    if (
      !editor?.drag ||
      editor.drag.pointerId !== event.pointerId ||
      !hasSnapshot(editor.camera, editor)
    )
      return;
    const rect = grid
      .querySelector(".zone-camera-frame img")
      ?.getBoundingClientRect();
    const point = draggedImagePoint(event.clientX, event.clientY, rect);
    if (point && moveSelectedPoint(editor, editor.drag.index, point)) {
      refreshGeometry(grid, editor);
      const bar = grid.querySelector(".zone-edit-bar");
      if (bar) bar.innerHTML = renderEditBar(editor.camera, editor);
    }
  };
  grid.addEventListener("pointerdown", (event) => {
    const handle = event.target.closest("[data-point-index]");
    const midpoint = event.target.closest("[data-insert-after]");
    const editor = editors.get(grid);
    if (
      !(handle || midpoint) ||
      !editor?.editing ||
      editor.saving ||
      editor.suggesting ||
      editor.draft ||
      editor.drag ||
      event.isPrimary === false ||
      event.button > 0 ||
      !hasSnapshot(editor.camera, editor)
    )
      return;
    // A + adds a corner in the middle of its edge, which is then
    // dragged as any corner.
    const index = handle
      ? Number(handle.dataset.pointIndex)
      : insertSelectedCorner(editor, Number(midpoint.dataset.insertAfter));
    if (index < 0) return;
    event.preventDefault();
    // A moved saved item is a new copy, so the selection names it.
    const item =
      editor.selected?.draft ??
      `${editor.selected?.type}:${editor.selected?.id}`;
    const time = event.timeStamp ?? Date.now();
    const press = { item, index, time, x: event.clientX, y: event.clientY };
    const previous = lastPress;
    lastPress = handle ? press : null;
    // A double-click on a corner removes it, while the zone keeps three.
    // On a zone of three, the second press drags the corner as usual.
    if (
      handle &&
      previous &&
      previous.item === item &&
      previous.index === index &&
      time - previous.time <= DOUBLE_PRESS_MS &&
      Math.hypot(press.x - previous.x, press.y - previous.y) <= DOUBLE_PRESS_PX
    ) {
      lastPress = null;
      if (removeSelectedCorner(editor, index)) {
        refresh(grid, editor);
        return;
      }
    }
    editor.drag = { index, pointerId: event.pointerId };
    grid.setPointerCapture?.(event.pointerId);
    if (midpoint) refreshGeometry(grid, editor);
  });
  // One move listener also updates the pointer caption below.
  grid.addEventListener("pointermove", (event) => {
    move(event);
    const pointer =
      editors.get(grid)?.draft && grid.querySelector("[data-zone-pointer]");
    if (pointer) pointer.textContent = formatPoint(pointOnImage(grid, event));
  });
  const stop = (event) => {
    const editor = editors.get(grid);
    if (!editor?.drag || editor.drag.pointerId !== event.pointerId) return;
    if (event.type === "pointerup") move(event);
    editor.drag = null;
    if (grid.hasPointerCapture?.(event.pointerId))
      grid.releasePointerCapture(event.pointerId);
    refresh(grid, editor);
  };
  grid.addEventListener("pointerup", stop);
  grid.addEventListener("pointercancel", stop);
  grid.addEventListener("lostpointercapture", stop);
  // Leaving the typed coordinates keeps the point where it was,
  // but not when only the window loses focus.
  grid.addEventListener("focusout", (event) => {
    const editor = editors.get(grid);
    if (
      !editor ||
      !event.target.closest?.("[data-coordinate-fields]") ||
      event.relatedTarget?.closest?.("[data-coordinate-fields]") ||
      grid.ownerDocument?.hasFocus?.() === false
    )
      return;
    if (stopTypingPoint(editor)) refreshGeometry(grid, editor);
  });
  grid.addEventListener("keydown", (event) => {
    const fields = event.target.closest?.("[data-coordinate-fields]");
    if (fields?.dataset?.coordinateFields !== undefined) {
      typedPointKey(grid, event, fields);
      return;
    }
    const handle = event.target.closest("[data-point-index]");
    const editor = editors.get(grid);
    const item = selectedShape(editor);
    const delta = {
      ArrowLeft: [-1, 0],
      ArrowRight: [1, 0],
      ArrowUp: [0, -1],
      ArrowDown: [0, 1],
    }[event.key];
    // Delete or Backspace on a corner removes the corner, not the zone.
    if (handle && item && ["Delete", "Backspace"].includes(event.key)) {
      const index = Number(handle.dataset.pointIndex);
      event.preventDefault();
      if (removeSelectedCorner(editor, index)) {
        const corners = selectedShape(editor)?.polygon.length ?? 0;
        const next = Math.max(0, Math.min(index, corners - 1));
        refresh(grid, editor, `[data-point-index="${next}"]`);
      }
      return;
    }
    if (!handle || !item || !delta || !hasSnapshot(editor.camera, editor))
      return;
    const index = Number(handle.dataset.pointIndex);
    const point = (
      editor.selected.type === "zone" ? item.polygon : item.points
    )[index];
    if (!point) return;
    const step = event.shiftKey ? 0.01 : 0.001;
    const coordinate = (value, direction) =>
      Math.round(Math.max(0, Math.min(1, value + direction * step)) * 10000) /
      10000;
    if (
      moveSelectedPoint(editor, index, {
        x: coordinate(point.x, delta[0]),
        y: coordinate(point.y, delta[1]),
      })
    ) {
      event.preventDefault();
      refresh(grid, editor, `[data-point-index="${index}"]`);
    }
  });
}

// After a zoom the camera sees something else, so each of its zones and
// lines needs a check until it is redrawn or confirmed.
export function zoneCheckHtml(optics) {
  if (!optics?.zones_need_check) return "";
  const items = [
    ...(optics.zones_to_check ?? []).map((zone) => [
      "zone",
      zone.zone_id,
      zone.name,
    ]),
    ...(optics.lines_to_check ?? []).map((line) => [
      "line",
      line.line_id,
      line.name,
    ]),
  ]
    .map(
      ([type, id, name]) =>
        `<li>${type === "zone" ? "Zone" : "Line"}: ${esc(name)} <button type="button" class="control" data-zone-check="${type}" data-item-id="${esc(id)}" aria-label="${esc(name)} still fits">Still fits</button></li>`,
    )
    .join("");
  return `<p>The camera was zoomed. Check that these zones and lines still fit the picture, and redraw those that do not.</p>${items ? `<ul class="zone-check-list">${items}</ul>` : ""}<button type="button" class="control" data-zone-check="fit">They all still fit</button>`;
}

// "zone:<id>" and "line:<id>" for each zone and line to check.
function zonesToCheck(optics) {
  if (!optics?.zones_need_check) return new Set();
  return new Set([
    ...(optics.zones_to_check ?? []).map((zone) => `zone:${zone.zone_id}`),
    ...(optics.lines_to_check ?? []).map((line) => `line:${line.line_id}`),
  ]);
}

// Shows what optics says needs a check, in the notice and in the lists.
function applyZoneCheck(grid, notice, optics) {
  notice.innerHTML = zoneCheckHtml(optics);
  notice.hidden = !notice.innerHTML;
  const editor = editors.get(grid);
  if (editor?.camera?.camera_id === notice.dataset.camera) {
    editor.toCheck = zonesToCheck(optics);
    refreshSavedItems(grid, editor);
  }
}

export async function showZoneCheck(grid, camera, fetchJson = getJson) {
  const notice = grid.querySelector?.(".zone-check-notice");
  if (!notice || !camera?.camera_id) return;
  let optics = null;
  try {
    optics = await fetchJson(
      `/cameras/${encodeURIComponent(camera.camera_id)}/optics`,
    );
  } catch {
    // Without zoom and focus there is nothing to check.
  }
  notice.dataset.camera = camera.camera_id;
  applyZoneCheck(grid, notice, optics);
}

// Confirms that all zones and lines still fit ("fit"), or one zone or
// line ("zone" or "line" with its id).
async function confirmZonesFit(grid, check = "fit", id = "") {
  const notice = grid.querySelector(".zone-check-notice");
  if (!notice?.dataset.camera) return;
  const base = `/cameras/${encodeURIComponent(notice.dataset.camera)}`;
  const path =
    check === "fit"
      ? `${base}/zones/checked`
      : `${base}/${check}s/${encodeURIComponent(id)}/checked`;
  let optics;
  try {
    optics = await postJson(path, {});
  } catch (err) {
    console.warn("Could not mark the zones checked", err);
    return;
  }
  applyZoneCheck(grid, notice, optics);
}

// One delegated listener survives re-renders. Native links support keyboard Enter,
// modified clicks and opening in a new tab without custom keyboard handlers.
// onLeave(cameraId), when given, is called instead of showing all cameras
// here: the dashboard then goes back to that camera in the Cameras view.
export function initZonesLines(
  grid = document.getElementById("zonesLinesGrid"),
  fetchCameras = getJson,
  win = globalThis,
  onLeave = null,
) {
  handsBack = Boolean(onLeave);
  initPointDragging(grid);
  // Reloading or closing the tab asks too, with the browser's own message.
  win.addEventListener("beforeunload", (event) => {
    if (hasPendingChanges(editors.get(grid))) event.preventDefault();
  });
  // Shows camera id, or all cameras for null, unless leaving is cancelled.
  const showCamera = (id, keyboard) => {
    const previousId = cameraIdFromUrl(win);
    if (previousId === id) return;
    // The dashboard's own navigation asks about unsaved changes.
    if (id === null && onLeave) return onLeave(previousId);
    if (!confirmLeaveZonesLines({ grid, win })) return;
    setCameraIdInUrl(id, win);
    loadZonesLines(grid, fetchCameras, win, {
      focusNavigation: keyboard,
      returnCameraId: previousId,
    });
  };
  // A selected saved item can be removed using Delete or Backspace.
  // Escape drops an active drawing (a zone of three or more corners after a
  // question), or leaves a selected camera outside Edit mode.
  grid.ownerDocument?.addEventListener?.("keydown", (event) => {
    const editor = editors.get(grid);
    if (
      ["Delete", "Backspace"].includes(event.key) &&
      !event.defaultPrevented
    ) {
      const target = event.target ?? grid.ownerDocument.activeElement;
      if (
        editor?.editing &&
        editor.selected &&
        !editor.draft &&
        !editor.saving &&
        !editor.suggesting &&
        !grid.closest?.("[hidden]") &&
        !grid.ownerDocument.querySelector?.("dialog[open]") &&
        !target?.closest?.(
          'input, textarea, select, [contenteditable="true"]',
        ) &&
        (!target?.closest?.("button") ||
          target?.closest?.(
            ".zone-saved-lists button[data-zone-id], .zone-saved-lists button[data-line-id], .zone-draft-list button[data-draft-select]",
          ))
      ) {
        // An unsaved one is removed at once; it was never saved.
        if (editor.selected.draft) {
          if (removeSelectedDraft(grid, editor)) event.preventDefault();
          return;
        }
        const { type, id } = editor.selected;
        if (
          visibleSavedItems(editor, type).some(
            (item) => savedId(item, type) === id,
          )
        ) {
          event.preventDefault();
          void removeSelected(grid, editor, type, id);
        }
      }
      return;
    }
    if (event.key !== "Escape" || event.defaultPrevented) return;
    if (editor?.saving || editor?.suggesting) return;
    // The dialog's own Escape closes it and leaves the drawing alone.
    if (editorDialogOpen(grid)) return;
    if (editor?.draft) {
      event.preventDefault();
      void cancelDrawing(grid, editor);
      return;
    }
    if (editor?.editing || grid.closest?.("[hidden]")) return;
    if (grid.ownerDocument.querySelector?.("dialog[open]")) return;
    if (cameraIdFromUrl(win) === null) return;
    event.preventDefault();
    showCamera(null, true);
  });
  // While a zone or line is drawn, the pointer's position shows under the image.
  grid.addEventListener("input", (event) => {
    const editor = editors.get(grid);
    if (editor?.saving || editor?.suggesting) return;
    if (editor && event.target.matches?.("[data-selected-name]")) {
      if (renameSelected(editor, event.target.value)) {
        refreshGeometry(grid, editor);
        const bar = grid.querySelector(".zone-edit-bar");
        if (bar) bar.innerHTML = renderEditBar(editor.camera, editor);
      }
      return;
    }
    if (editor?.draft && event.target.matches?.("[data-zone-name]")) {
      editor.draft.name = event.target.value;
      // A line with both points describes its direction by name.
      if (editor.draft.kind === "line" && editor.draft.points.length === 2) {
        const overlay = grid.querySelector(".zone-overlay");
        if (overlay) overlay.innerHTML = renderZoneOverlay(editor);
      }
    }
    // An unsaved zone or line renamed in the list: its label follows.
    if (editor && event.target.matches?.("[data-draft-name]")) {
      const { kind, index } = event.target.dataset;
      renameDraft(editor, kind, Number(index), event.target.value);
      const overlay = grid.querySelector(".zone-overlay");
      if (overlay) overlay.innerHTML = renderZoneOverlay(editor);
      // The selection note names the selected unsaved one too.
      const selection = grid.querySelector(".zone-edit-selection");
      if (selection && editor.selected?.draft)
        selection.innerHTML = renderSavedSelection(editor);
    }
  });
  // Turning tailgating detection on or off for a line (U3-32-01): while
  // it is drawn, an unsaved line, or the selected saved line.
  grid.addEventListener("change", (event) => {
    const editor = editors.get(grid);
    if (!editor || editor.saving || editor.suggesting) return;
    const box = event.target;
    if (box.matches?.("[data-draft-tailgating]") && editor.draft) {
      editor.draft.tailgating_enabled = box.checked;
    } else if (box.matches?.("[data-draft-tailgating-index]")) {
      setDraftTailgating(
        editor,
        Number(box.dataset.draftTailgatingIndex),
        box.checked,
      );
    } else if (box.matches?.("[data-selected-tailgating]")) {
      if (setSelectedTailgating(editor, box.checked)) {
        refreshGeometry(grid, editor);
        const bar = grid.querySelector(".zone-edit-bar");
        if (bar) bar.innerHTML = renderEditBar(editor.camera, editor);
      }
    }
  });
  // Leaving a name field empty gives the zone or line its last name back.
  grid.addEventListener("change", (event) => {
    const editor = editors.get(grid);
    if (
      !editor ||
      editor.saving ||
      !event.target.matches?.("[data-draft-name]")
    )
      return;
    const { kind, index } = event.target.dataset;
    const name = renameDraft(editor, kind, Number(index), event.target.value);
    if (name !== null) event.target.value = name;
  });
  grid.addEventListener("click", (event) => {
    const check = event.target.closest("button[data-zone-check]")?.dataset;
    if (check?.zoneCheck) {
      void confirmZonesFit(grid, check.zoneCheck, check.itemId);
      return;
    }
    const button = event.target.closest("button[data-zone-action]");
    if (button?.disabled) return;
    const action = button?.dataset.zoneAction;
    if (action) {
      return runEditAction(grid, action, button.dataset);
    }
    // An unsaved zone or line, from its button in the list or on the
    // image.
    const draftButton = event.target.closest("button[data-draft-select]");
    if (draftButton?.dataset?.draftSelect !== undefined) {
      if (draftButton.disabled) return;
      selectDraftItem(
        grid,
        draftButton.dataset.kind === "line" ? "line" : "zone",
        Number(draftButton.dataset.index),
        true,
      );
      return;
    }
    const drawn = event.target.closest("[data-draft-zone], [data-draft-line]");
    const zone = drawn?.dataset?.draftZone !== undefined;
    if (
      (zone || drawn?.dataset?.draftLine !== undefined) &&
      !editors.get(grid)?.draft
    ) {
      selectDraftItem(
        grid,
        zone ? "zone" : "line",
        Number(zone ? drawn.dataset.draftZone : drawn.dataset.draftLine),
      );
      return;
    }
    // A + reached with the keyboard adds a corner; with the pointer it
    // was added when pressed.
    const midpoint = event.target.closest("button[data-insert-after]");
    if (midpoint?.dataset?.insertAfter !== undefined) {
      const editor = editors.get(grid);
      if (event.detail !== 0 || !editor || editor.drag) return;
      const index = insertSelectedCorner(
        editor,
        Number(midpoint.dataset.insertAfter),
      );
      if (index >= 0) refresh(grid, editor, `[data-point-index="${index}"]`);
      return;
    }
    // A click on a point's coordinates on the image types new ones.
    const coordinates = event.target.closest("button[data-coordinate-index]");
    if (coordinates?.dataset?.coordinateIndex !== undefined) {
      const editor = editors.get(grid);
      if (coordinates.disabled || !editor || editor.drag) return;
      if (
        startTypingPoint(editor, Number(coordinates.dataset.coordinateIndex))
      ) {
        refreshGeometry(grid, editor);
        const field = grid.querySelector('[data-coordinate-axis="x"]');
        field?.focus({ preventScroll: true });
        field?.select?.();
      }
      return;
    }
    const item = event.target.closest("[data-zone-id], [data-line-id]");
    if (item?.dataset.zoneId !== undefined) {
      selectSavedItem(grid, "zone", item.dataset.zoneId);
      return;
    }
    if (item?.dataset.lineId !== undefined) {
      selectSavedItem(grid, "line", item.dataset.lineId);
      return;
    }
    const link = event.target.closest("a[data-cam], a[data-all-cameras]");
    if (!link) {
      const editor = editors.get(grid);
      if (event.target.closest(".zone-overlay")) addPointAt(grid, event);
      // A click on the image beside the shapes deselects.
      else if (
        editor?.editing &&
        editor.selected &&
        !editor.draft &&
        !editor.drag &&
        event.target.matches?.(".zone-camera-frame, .zone-camera-frame img")
      ) {
        editor.selected = null;
        refreshSelection(grid, editor);
      }
      return;
    }
    if (
      event.button > 0 ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey
    )
      return;
    event.preventDefault();
    const id = link.hasAttribute("data-all-cameras") ? null : link.dataset.cam;
    showCamera(id, event.detail === 0);
  });
}

// A camera's saved zones or lines. A failed or invalid response gives an
// empty list and an error, so the camera is still shown.
async function loadSaved(fetchCameras, camera, kind) {
  try {
    const response = await fetchCameras(
      `/cameras/${encodeURIComponent(camera.camera_id)}/${kind}`,
    );
    if (!Array.isArray(response)) {
      throw new Error(`Invalid saved ${kind} response`);
    }
    return { items: response, error: false };
  } catch (error) {
    console.warn(`Could not load saved ${kind}`, error);
    return { items: [], error: true };
  }
}

export async function loadZonesLines(
  grid = document.getElementById("zonesLinesGrid"),
  fetchCameras = getJson,
  win = globalThis,
  { focusNavigation = false, returnCameraId = null } = {},
) {
  const request = {};
  stopSnapshotRefresh(grid);
  requests.set(grid, request);
  editors.delete(grid);
  const cameraId = cameraIdFromUrl(win);
  grid.classList?.toggle("has-selected-camera", cameraId !== null);
  if (grid.addEventListener && !snapshotEventGrids.has(grid)) {
    const updateSnapshot = (event, handle) => {
      handle(event);
      const editor = editors.get(grid);
      if (
        !editor ||
        event.target !== grid.querySelector(".zone-camera-frame img")
      )
        return;
      const unavailable = Boolean(event.target.hidden);
      if (Boolean(editor.snapshotUnavailable) === unavailable) return;
      editor.snapshotUnavailable = unavailable;
      refreshSnapshotTools(grid, editor);
    };
    grid.addEventListener(
      "error",
      (event) => updateSnapshot(event, handleSnapshotError),
      true,
    );
    grid.addEventListener(
      "load",
      (event) => updateSnapshot(event, handleSnapshotLoad),
      true,
    );
    snapshotEventGrids.add(grid);
  }
  grid.innerHTML = "<p>Loading cameras...</p>";
  // Do not steal focus if the user moves elsewhere while the request is pending.
  const loadingFocus = grid.ownerDocument?.activeElement;

  try {
    const cameras = await fetchCameras("/cameras");

    if (!Array.isArray(cameras)) {
      throw new Error("Invalid camera response");
    }

    if (requests.get(grid) !== request) return;
    if (cameraId === null) {
      grid.innerHTML = renderZonesLinesCameras(cameras);
      startSnapshotRefresh(grid, cameras, cameraId, fetchCameras, win);
    } else {
      const camera = cameras.find((item) => String(item.id) === cameraId);
      if (camera) {
        const [zones, lines] = camera.camera_id
          ? await Promise.all([
              loadSaved(fetchCameras, camera, "zones"),
              loadSaved(fetchCameras, camera, "lines"),
            ])
          : [{ items: [] }, { items: [] }];

        if (requests.get(grid) !== request) return;

        editors.set(grid, {
          camera,
          snapshotUnavailable: false,
          editing: false,
          tool: null,
          selected: null,
          drafts: [],
          lineDrafts: [],
          zoneEdits: {},
          lineEdits: {},
          zones: zones.items,
          lines: lines.items,
          zonesError: Boolean(zones.error),
          linesError: Boolean(lines.error),
          fetchJson: fetchCameras,
          removed: { zone: new Set(), line: new Set() },
        });

        grid.innerHTML = renderSelectedCamera(camera, {
          zones: zones.items,
          lines: lines.items,
          zoneError: zones.error,
          lineError: lines.error,
        });
        startSnapshotRefresh(grid, [camera], cameraId, fetchCameras, win);
        void showZoneCheck(grid, camera, fetchCameras);
      } else {
        grid.innerHTML = `<div>${allCameras()}<h3>Camera not found</h3><p>The selected camera is not available.</p></div>`;
      }
    }
  } catch (error) {
    if (requests.get(grid) !== request) return;
    console.warn("Could not load cameras for Zones & lines", error);
    grid.innerHTML = `${cameraId !== null ? allCameras() : ""}<p role="alert">Could not load cameras.</p>`;
  }

  if (focusNavigation && grid.ownerDocument?.activeElement === loadingFocus) {
    const target =
      cameraId !== null
        ? grid.querySelector("[data-all-cameras]")
        : [...grid.querySelectorAll("a.zone-camera-card")].find(
            (card) => card.dataset.cam === returnCameraId,
          );
    target?.focus({ preventScroll: true });
  }
}
