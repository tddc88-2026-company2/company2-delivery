import { esc } from "./format.js";
import { MAX_ZONE_CORNERS } from "./zone-checks.js";
import {
  formatPoint,
  normalisedPoint,
  tailgatingCheckbox,
} from "./zone-drawing.js";

const KINDS = {
  zone: {
    list: "zones",
    edits: "zoneEdits",
    id: "zone_id",
    shape: "polygon",
    drafts: "drafts",
  },
  line: {
    list: "lines",
    edits: "lineEdits",
    id: "line_id",
    shape: "points",
    drafts: "lineDrafts",
  },
};

// A zone needs three corners.
const MIN_ZONE_CORNERS = 3;

// An unsaved zone or line can be selected too: the selection then
// holds the drawn item itself, { type, draft }, rather than a saved ID,
// so it stays right when another unsaved one is removed.
export function isDraftSelected(selected, type, item) {
  return Boolean(item) && selected?.type === type && selected.draft === item;
}

const editable = (editor) =>
  editor?.editing && !editor.saving && !editor.suggesting && !editor.draft;

export function editedItems(editor, kind) {
  const { list, edits, id } = KINDS[kind];
  return (editor[list] ?? []).map((item) => editor[edits]?.[item[id]] ?? item);
}

export function hasGeometryEdits(editor) {
  return Boolean(
    Object.keys(editor?.zoneEdits ?? {}).length ||
    Object.keys(editor?.lineEdits ?? {}).length,
  );
}

export function selectedShape(editor) {
  const config = KINDS[editor?.selected?.type];
  if (!config) return null;
  if (editor.selected.draft) {
    const drafts = editor[config.drafts] ?? [];
    return drafts.includes(editor.selected.draft)
      ? editor.selected.draft
      : null;
  }
  if (editor.removed?.[editor.selected.type]?.has(editor.selected.id))
    return null;
  return (
    editedItems(editor, editor.selected.type).find(
      (item) => item[config.id] === editor.selected.id,
    ) ?? null
  );
}

export function selectSavedShape(editor, type, id) {
  if (
    !editor?.editing ||
    editor.saving ||
    editor.suggesting ||
    editor.draft ||
    editor.drag
  )
    return false;

  const config = KINDS[type];
  if (
    !config ||
    editor.removed?.[type]?.has(String(id)) ||
    !(editor[config.list] ?? []).some(
      (item) => String(item[config.id]) === String(id),
    )
  )
    return false;

  editor.selected = { type, id: String(id) };
  return true;
}

// Selects an unsaved zone or line, so its points can be moved before it
// is saved.
export function selectDraftShape(editor, type, index) {
  const config = KINDS[type];
  const item = config && editor?.[config.drafts]?.[index];
  if (!item || !editable(editor) || editor.drag) return false;
  editor.selected = { type, draft: item };
  return true;
}

// Removes an unsaved zone or line. It was never saved, so nothing asks
// first; Discard is not needed to get rid of it.
export function removeDraftShape(editor, type, index) {
  const config = KINDS[type];
  const drafts = config && editor?.[config.drafts];
  if (!drafts?.[index] || !editable(editor) || editor.drag) return false;
  const [item] = drafts.splice(index, 1);
  if (isDraftSelected(editor.selected, type, item)) editor.selected = null;
  return true;
}

// Forgets a selection whose zone or line is gone, such as an unsaved one
// that was saved or removed.
export function dropStaleSelection(editor) {
  if (editor?.selected && !selectedShape(editor)) editor.selected = null;
}

function changeSelected(editor, change) {
  const current = selectedShape(editor);
  if (!current || !editable(editor)) return false;
  // An unsaved zone or line changes in place: it is all unsaved anyway.
  if (editor.selected.draft) {
    change(current, KINDS[editor.selected.type].shape);
    return true;
  }
  const { list, edits, id, shape } = KINDS[editor.selected.type];
  const original = editor[list].find((item) => item[id] === editor.selected.id);
  const copy = {
    ...current,
    [shape]: current[shape].map((point) => ({ ...point })),
  };
  change(copy, shape);
  editor[edits] ??= {};
  const same =
    copy.name === original.name &&
    Boolean(copy.tailgating_enabled) === Boolean(original.tailgating_enabled) &&
    JSON.stringify(copy[shape]) === JSON.stringify(original[shape]);
  if (same) delete editor[edits][copy[id]];
  else editor[edits][copy[id]] = copy;
  return true;
}

export function renameSelected(editor, name) {
  // An unsaved one is named in the list of unsaved zones and lines.
  if (editor?.selected?.draft) return false;
  return changeSelected(editor, (copy) => {
    copy.name = name;
  });
}

// Turns tailgating detection on or off for the selected saved line
// (U3-32-01); a zone has no such setting.
export function setSelectedTailgating(editor, enabled) {
  if (editor?.selected?.type !== "line") return false;
  return changeSelected(editor, (copy) => {
    copy.tailgating_enabled = Boolean(enabled);
  });
}

export function moveSelectedPoint(editor, index, point) {
  const item = selectedShape(editor);
  const config = KINDS[editor?.selected?.type];
  if (
    !config ||
    !item ||
    !Number.isInteger(index) ||
    index < 0 ||
    index >= item[config.shape].length
  )
    return false;
  if (
    ![point?.x, point?.y].every(
      (value) => Number.isFinite(value) && value >= 0 && value <= 1,
    )
  )
    return false;
  return changeSelected(editor, (copy, shape) => {
    copy[shape][index] = { ...point };
  });
}

// Adds a corner to the selected zone, saved or unsaved, in the middle of
// the edge after corner `after`. Returns the new corner's index,
// or -1 when the zone has all the corners it can have.
export function insertSelectedCorner(editor, after) {
  const item = selectedShape(editor);
  if (editor?.selected?.type !== "zone" || !item) return -1;
  const polygon = item.polygon;
  if (
    !Number.isInteger(after) ||
    after < 0 ||
    after >= polygon.length ||
    polygon.length >= MAX_ZONE_CORNERS
  )
    return -1;
  const start = polygon[after];
  const end = polygon[(after + 1) % polygon.length];
  const round = (value) => Math.round(value * 10000) / 10000;
  const middle = {
    x: round((start.x + end.x) / 2),
    y: round((start.y + end.y) / 2),
  };
  const changed = changeSelected(editor, (copy, shape) => {
    copy[shape].splice(after + 1, 0, middle);
  });
  return changed ? after + 1 : -1;
}

// Removes a corner of the selected zone, saved or unsaved, as long as it
// keeps three. A line always keeps its two points.
export function removeSelectedCorner(editor, index) {
  const item = selectedShape(editor);
  if (
    editor?.selected?.type !== "zone" ||
    !item ||
    !Number.isInteger(index) ||
    index < 0 ||
    index >= item.polygon.length ||
    item.polygon.length <= MIN_ZONE_CORNERS
  )
    return false;
  return changeSelected(editor, (copy, shape) => {
    copy[shape].splice(index, 1);
  });
}

// Captured drags can leave the image: keep their point on the nearest edge.
export function draggedImagePoint(x, y, rect) {
  if (
    !rect ||
    !rect.width ||
    !rect.height ||
    !Number.isFinite(x) ||
    !Number.isFinite(y)
  )
    return null;
  return normalisedPoint(
    Math.max(rect.left, Math.min(rect.left + rect.width, x)),
    Math.max(rect.top, Math.min(rect.top + rect.height, y)),
    rect,
  );
}

export function discardGeometryEdits(editor) {
  editor.zoneEdits = {};
  editor.lineEdits = {};
  editor.selected = null;
  editor.drag = null;
}

// What the selected zone's points can do, under its name.
function pointsNote(type) {
  return type === "zone"
    ? "Drag the numbered corners on the image, or move a focused one with the arrow keys (Shift moves it further). Drag a + to add a corner; double-click a corner or press Delete on it to remove it. Click a corner's coordinates to type new ones."
    : "Drag the numbered points on the image. Arrow keys move a focused point; Shift moves it further. Click a point's coordinates to type new ones.";
}

export function renderSavedSelection(editor) {
  if (!editor?.editing) return "";

  const item = selectedShape(editor);
  if (!item) return "";

  // An unsaved one is named in the list below, so only how to edit it.
  if (editor.selected.draft) {
    return `<p class="zone-edit-note"><b>${esc(item.name)}</b> (unsaved). ${pointsNote(editor.selected.type)}</p>`;
  }

  const locked = editor.saving || editor.suggesting || Boolean(editor.draft);

  return `<label class="zone-field-label" for="selectedShapeName">${editor.selected.type === "zone" ? "Zone" : "Line"} name</label>
    <input id="selectedShapeName" class="zone-input" data-selected-name maxlength="60" value="${esc(item.name)}"${locked ? " disabled" : ""} />
    ${
      editor.selected.type === "line"
        ? tailgatingCheckbox(
            `id="selectedShapeTailgating" data-selected-tailgating${locked ? " disabled" : ""}`,
            item.tailgating_enabled,
          )
        : ""
    }
    <p class="zone-edit-note">${pointsNote(editor.selected.type)}</p>`;
}

export function renderEditableHandles(editor) {
  const item = selectedShape(editor);
  if (
    !editor.editing ||
    editor.draft ||
    !item ||
    !editor.camera.snapshot_url ||
    editor.snapshotUnavailable
  )
    return "";
  const points = item[KINDS[editor.selected.type].shape];
  const disabled = editor.saving || editor.suggesting ? " disabled" : "";
  const name = esc(item.name || editor.selected.type);
  // On a zone, a + in the middle of each edge adds a corner there. Each
  // + follows its corner, so Tab goes round the outline: 1, +, 2, +, ...
  const midpoints =
    editor.selected.type === "zone" && points.length < MAX_ZONE_CORNERS;
  const midpoint = (point, index) => {
    const next = points[(index + 1) % points.length];
    const x = ((point.x + next.x) / 2) * 100;
    const y = ((point.y + next.y) / 2) * 100;
    return `<button type="button" class="zone-edit-midpoint" data-insert-after="${index}" style="left: ${x}%; top: ${y}%" aria-label="Add a corner to ${name} between corners ${index + 1} and ${((index + 1) % points.length) + 1}"${disabled}>+</button>`;
  };
  const typing = typedPoint(editor);
  return points
    .map(
      (point, index) =>
        `<button type="button" class="zone-edit-handle" data-point-index="${index}" style="left: ${point.x * 100}%; top: ${point.y * 100}%" aria-label="Move ${name} point ${index + 1}"${disabled}>${index + 1}</button>` +
        (index === typing
          ? coordinateFields(point, index)
          : coordinateLabel(point, index, disabled)) +
        (midpoints ? midpoint(point, index) : ""),
    )
    .join("");
}

// Where a coordinate label goes from its point. Near the right or bottom
// edge it goes on the other side, to stay on the image.
function coordinatePlace(point) {
  const sides = [point.x > 0.8 && "is-left", point.y > 0.9 && "is-above"]
    .filter(Boolean)
    .map((side) => ` ${side}`)
    .join("");
  return { sides, style: `left: ${point.x * 100}%; top: ${point.y * 100}%` };
}

// The coordinates of each point of the selected zone or line, next to its
// handle on the image, so they can be read while moving it. A
// click on them types new ones.
function coordinateLabel(point, index, disabled) {
  const { sides, style } = coordinatePlace(point);
  return `<button type="button" class="zone-point-coordinate${sides}" data-coordinate-index="${index}" style="${style}" aria-label="Type the coordinates of point ${index + 1}, now ${formatPoint(point)}"${disabled}>${formatPoint(point)}</button>`;
}

// x and y of the point being typed in. Enter moves the point there,
// Escape or leaving the fields keeps it where it was.
function coordinateFields(point, index) {
  const { sides, style } = coordinatePlace(point);
  const field = (axis) =>
    `<input type="text" class="zone-coordinate-input" data-coordinate-axis="${axis}" inputmode="decimal" autocomplete="off" spellcheck="false" size="5" value="${point[axis].toFixed(3)}" aria-label="${axis} of point ${index + 1}, from 0 to 1" />`;
  return `<span class="zone-point-coordinate zone-coordinate-fields${sides}" role="group" data-coordinate-fields="${index}" style="${style}" aria-label="Coordinates of point ${index + 1}. Enter moves the point, Escape cancels.">[${field("x")}, ${field("y")}]</span>`;
}

// Which point of the selected zone or line has its coordinates typed in,
// or -1. It belongs to that selection only.
function typedPoint(editor) {
  const typing = editor.typingPoint;
  return typing &&
    typing.type === editor.selected?.type &&
    typing.id === editor.selected.id &&
    typing.draft === editor.selected.draft
    ? typing.index
    : -1;
}

export function startTypingPoint(editor, index) {
  const item = selectedShape(editor);
  if (
    !item ||
    !editable(editor) ||
    !Number.isInteger(index) ||
    !item[KINDS[editor.selected.type].shape][index]
  )
    return false;
  const { type, id, draft } = editor.selected;
  editor.typingPoint = { type, id, draft, index };
  return true;
}

export function stopTypingPoint(editor) {
  const typing = typedPoint(editor) >= 0;
  editor.typingPoint = null;
  return typing;
}

// A typed coordinate from 0 to 1, with a decimal point or comma, rounded
// as a moved point is; null if it is not one.
export function typedCoordinate(text) {
  const value = String(text ?? "")
    .trim()
    .replace(",", ".");
  if (!/^(\d+\.?\d*|\.\d+)$/.test(value)) return null;
  const number = Number(value);
  return number >= 0 && number <= 1 ? Math.round(number * 10000) / 10000 : null;
}

// Moves the point being typed in to x and y. Returns which of them are
// not coordinates, empty when the point moved or stayed.
export function finishTypingPoint(editor, x, y) {
  const index = typedPoint(editor);
  if (index < 0) return [];
  const point = { x: typedCoordinate(x), y: typedCoordinate(y) };
  const wrong = ["x", "y"].filter((axis) => point[axis] === null);
  if (wrong.length) return wrong;
  editor.typingPoint = null;
  moveSelectedPoint(editor, index, point);
  return [];
}
