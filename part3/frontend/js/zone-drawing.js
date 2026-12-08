import { esc } from "./format.js";
import {
  lineProblems,
  MAX_LINE_NAME_LENGTH,
  MAX_ZONE_CORNERS,
  MAX_ZONE_NAME_LENGTH,
  MIN_LINE_LENGTH,
  takenNameProblem,
  zoneProblems,
} from "./zone-checks.js";

// Drawing a new zone (T3-14) or line (T3-27) in Edit mode. The draft lives
// in the editor until it is finished; then the zone joins editor.drafts
// and the line editor.lineDrafts, the unsaved changes that Save changes
// sends. Nothing calls the API.

// What differs between drawing a zone and a line.
const KINDS = {
  zone: {
    maxPoints: MAX_ZONE_CORNERS,
    maxName: MAX_ZONE_NAME_LENGTH,
    savedCount: (camera) => camera.zone_count,
    // The camera's saved zones and their unsaved changes, as loaded.
    saved: (editor) => editor.zones,
    edits: (editor) => editor.zoneEdits,
    finished: (editor) => editor.drafts,
    shape: ({ name, points }) => ({ name, polygon: points }),
    problems: zoneProblems,
  },
  line: {
    maxPoints: 2,
    maxName: MAX_LINE_NAME_LENGTH,
    savedCount: (camera) => camera.line_count,
    saved: (editor) => editor.lines,
    edits: (editor) => editor.lineEdits,
    finished: (editor) => editor.lineDrafts,
    // Whether Part 2 detects tailgating on the line (T3-32), off unless
    // the user turns it on.
    shape: ({ name, points, tailgating_enabled }) => ({
      name,
      points,
      tailgating_enabled: Boolean(tailgating_enabled),
    }),
    problems: lineProblems,
  },
};

const savedItems = (editor, kind) => {
  const items = KINDS[kind].saved(editor);
  return Array.isArray(items) ? items : [];
};

// The camera's zones, or lines, that a new one must not share its name
// with: the saved ones, with any unsaved new name, except those
// staged for removal, and the unsaved and AI-suggested ones.
function namedItems(editor, kind) {
  const { edits, finished } = KINDS[kind];
  const removed = editor.removed?.[kind] ?? new Set();
  const idKey = `${kind}_id`;
  const saved = savedItems(editor, kind)
    .filter((item) => !removed.has(String(item[idKey])))
    .map((item) => edits(editor)?.[item[idKey]] ?? item);
  return [...saved, ...finished(editor)];
}

export function startDraft(editor, kind = "zone") {
  const { savedCount, finished } = KINDS[kind];
  const loaded = savedItems(editor, kind);
  const removed = editor.removed?.[kind] ?? new Set();

  const existingNames = new Set(
    namedItems(editor, kind).map((item) => item.name?.trim().toLowerCase()),
  );

  const remaining = Math.max(
    0,
    Math.max(savedCount(editor.camera) ?? 0, loaded.length) - removed.size,
  );

  let number = remaining + finished(editor).length + 1;
  while (existingNames.has(`new ${kind} ${number}`)) {
    number++;
  }

  editor.tool = `draw-${kind}`;
  editor.draft = {
    kind,
    name: `New ${kind} ${number}`,
    points: [],
    problems: [],
    ...(kind === "line" ? { tailgating_enabled: false } : {}),
  };
  if (kind === "zone")
    zoneDraftColors.set(editor.draft, zoneColor(editor, editor.drafts.length));
}

export function cancelDraft(editor) {
  editor.tool = null;
  editor.draft = null;
}

// A click's position on the displayed image, from (0, 0) at the top-left
// to (1, 1) at the bottom-right, so a scaled image gives the same point.
// Rounded to 4 decimals, finer than a pixel on a 4K image.
export function normalisedPoint(clientX, clientY, rect) {
  if (!rect || !rect.width || !rect.height) return null;
  const x = (clientX - rect.left) / rect.width;
  const y = (clientY - rect.top) / rect.height;
  if (x < 0 || x > 1 || y < 0 || y > 1) return null;
  const round = (value) => Math.round(value * 10000) / 10000;
  return { x: round(x), y: round(y) };
}

// Returns false when the draft already has every point. A zone says why;
// a line keeps its start and end, and what is left to correct.
export function addPoint(draft, point) {
  if (draft.points.length >= KINDS[draft.kind].maxPoints) {
    if (draft.kind === "zone")
      draft.problems = [`A zone can have at most ${MAX_ZONE_CORNERS} corners`];
    return false;
  }
  draft.problems = [];
  draft.points.push(point);
  return true;
}

export function undoPoint(draft) {
  draft.points.pop();
  draft.problems = [];
}

// Finishes the zone or line if it passes the checks. Otherwise drawing
// goes on and the draft lists what to correct.
export function finishDraft(editor) {
  const { kind, name, points, tailgating_enabled } = editor.draft;
  const { shape, problems: check, finished } = KINDS[kind];
  const item = shape({
    name: name.trim(),
    points: points.map(({ x, y }) => ({ x, y })),
    tailgating_enabled,
  });
  const problems = check(item);
  const taken = takenNameProblem(kind, item.name, namedItems(editor, kind));
  if (taken) problems.push(taken);
  if (problems.length > 0) {
    editor.draft.problems = problems;
    return false;
  }
  if (kind === "zone")
    zoneDraftColors.set(
      item,
      zoneDraftColors.get(editor.draft) ??
        zoneColor(editor, editor.drafts.length),
    );
  finished(editor).push(item);
  cancelDraft(editor);
  return true;
}

// Unsaved work: finished zones or lines, or a draft with points.
export function hasUnsavedChanges(editor) {
  return Boolean(
    editor?.drafts.length ||
    editor?.lineDrafts.length ||
    Object.keys(editor?.zoneEdits ?? {}).length ||
    Object.keys(editor?.lineEdits ?? {}).length ||
    editor?.draft?.points.length,
  );
}

// Renames an unsaved zone or line from the list. An empty name is not
// taken, so the zone or line keeps its last name. Returns the name it has.
export function renameDraft(editor, kind, index, value) {
  const item = KINDS[kind]?.finished(editor)[index];
  if (!item) return null;
  const name = value.trim();
  if (name) item.name = name.slice(0, KINDS[kind].maxName);
  return item.name;
}

// Turns tailgating detection on or off for an unsaved line (U3-32-01).
export function setDraftTailgating(editor, index, enabled) {
  const line = editor?.lineDrafts?.[index];
  if (!line) return false;
  line.tailgating_enabled = Boolean(enabled);
  return true;
}

// The checkbox that turns tailgating detection on for a line (T3-32).
// attrs are its data attributes; label names the line for screen
// readers when the visible text alone does not.
export function tailgatingCheckbox(attrs, checked, label = "") {
  const aria = label ? ` aria-label="${esc(label)}"` : "";
  return `<label class="zone-check"><input type="checkbox" ${attrs}${checked ? " checked" : ""}${aria} /> Detect tailgating</label>`;
}

// Zone colours, in the order zones are added, as in the UX draft.
export const ZONE_COLORS = [
  "#5f9eff",
  "#43ccad",
  "#ffb75d",
  "#e085e7",
  "#f67b8a",
  "#b5d55b",
];

// Lines have the colour of the saved lines, --zone-line in the CSS.
export const LINE_COLOR = "var(--zone-line)";

function remainingSavedZoneCount(editor) {
  const configured = editor.camera.zone_count ?? 0;
  const loaded = savedItems(editor, "zone").length;
  const removed = editor.removed?.zone?.size ?? 0;

  return Math.max(0, Math.max(configured, loaded) - removed);
}

// The colour of the camera's zone number i among the new ones, after the
// saved zones, so each zone keeps its colour while more are drawn.
export function zoneColor(editor, i) {
  const index = remainingSavedZoneCount(editor) + i;
  return ZONE_COLORS[index % ZONE_COLORS.length];
}

const zoneDraftColors = new WeakMap();
function draftZoneColor(editor, zone, index) {
  if (!zoneDraftColors.has(zone))
    zoneDraftColors.set(zone, zoneColor(editor, index));
  return zoneDraftColors.get(zone);
}

const percent = (value) => `${(value * 100).toFixed(2)}%`;
const place = ({ x, y }) => `left: ${percent(x)}; top: ${percent(y)}`;
const handleStyle = (point, color) =>
  `style="${place(point)}; border-color: ${color}"`;
const svgPoints = (corners) => corners.map(({ x, y }) => `${x},${y}`).join(" ");
const svgLine = ([start, end], className) =>
  `<line class="${className}" x1="${start.x}" y1="${start.y}" x2="${end.x}" y2="${end.y}" />`;
const shapeLabel = (name, point) =>
  `<span class="zone-shape-label" style="${place(point)}">${esc(name)}</span>`;

// Whether a line is long enough to draw. Safari draws the round ends of
// a segment of (almost) no length in the overlay's 0–1 units, over the
// whole page, and such a line has no direction.
const hasLength = ([start, end]) =>
  Math.hypot(start.x - end.x, start.y - end.y) >= MIN_LINE_LENGTH;

const round = (value) => Number(value.toFixed(4));

// The direction of lines given as [start, end]: an arrowhead at the
// end, and the sides A and B just after the start, clear of the name. Side A is to the
// left of start → end as seen in the image and side B to the right, as in
// line_crossed (a_to_b, b_to_a) from Part 1. The CSS turns them with the
// line's angle on the displayed image, from --dx and --dy.
export function renderLineDirections(lines) {
  const marks = lines
    .filter(hasLength)
    .map(([start, end]) => {
      const vector = `--dx: ${round(end.x - start.x)}; --dy: ${round(end.y - start.y)}`;
      return `<span class="line-arrow" style="${place(end)}; ${vector}"></span><span class="line-sides" style="${place(start)}; ${vector}"><span class="line-side">A</span><span class="line-side line-side-b">B</span></span>`;
    })
    .join("");
  return marks
    ? `<div class="line-directions" aria-hidden="true">${marks}</div>`
    : "";
}

// What the arrowhead and the A and B badges show, in words: the
// marks are hidden from screen readers, which need the sides to read
// line_crossed (a_to_b, b_to_a).
export function lineDescription(name, [start, end]) {
  return `${name}: from ${formatPoint(start)} to ${formatPoint(end)}. Side A is to the left of the direction, side B to the right.`;
}

// The same text for each line with a direction, given as { name, points },
// read by screen readers and not shown.
export function renderLineDescriptions(lines) {
  const items = lines
    .filter((line) => hasLength(line.points))
    .map((line) => `<li>${esc(lineDescription(line.name, line.points))}</li>`)
    .join("");
  return items
    ? `<ul class="visually-hidden" aria-label="Line directions">${items}</ul>`
    : "";
}

function middle(polygon) {
  const sum = polygon.reduce((a, p) => ({ x: a.x + p.x, y: a.y + p.y }), {
    x: 0,
    y: 0,
  });
  return { x: sum.x / polygon.length, y: sum.y / polygon.length };
}

// The zone or line being drawn: dashed, with numbered points.
function renderDraft(editor) {
  const { kind, points } = editor.draft ?? { points: [] };
  if (!points.length) return { shape: "", handles: "" };
  const color =
    kind === "line"
      ? LINE_COLOR
      : draftZoneColor(editor, editor.draft, editor.drafts.length);
  let shape = "";
  if (kind === "zone")
    shape = `<polyline class="zone-draft" points="${svgPoints(points)}" stroke="${color}" />`;
  // A line too short to draw still has handles at both points.
  else if (points.length === 2 && hasLength(points))
    shape = svgLine(points, "zone-overlay-line zone-draft");
  // Corner 1 closes a zone once there are three corners.
  const handles = points
    .map((point, i) =>
      kind === "zone" && i === 0 && points.length >= 3
        ? `<button type="button" class="zone-handle zone-handle-close" data-zone-action="finish-zone" ${handleStyle(point, color)} aria-label="Close the zone at corner 1"><span>1</span></button>`
        : `<span class="zone-handle" ${handleStyle(point, color)} aria-hidden="true"><span>${i + 1}</span></span>`,
    )
    .join("");
  return { shape, handles };
}

// The layer over the snapshot. The SVG stretches with the image, so its
// coordinates are the normalised ones; labels and handles are HTML on
// top, so they keep their size. Finished lines look like the saved ones,
// named at their midpoint and with their direction, as is the line being
// drawn once it has an end.
// Each finished one can be clicked to select it and move its points;
// the selected one is marked as a selected saved one is.
export function renderZoneOverlay(editor) {
  const { lineDrafts } = editor;
  const current = (item) =>
    editor.selected?.draft === item ? ' aria-current="true"' : "";
  const zones = editor.drafts
    .map((zone, i) => {
      const color = draftZoneColor(editor, zone, i);
      // Suggestions are dashed until they are saved.
      const shape = zone.suggested ? "zone-shape is-suggested" : "zone-shape";
      return `<polygon class="${shape}" data-draft-zone="${i}" points="${svgPoints(zone.polygon)}" fill="${color}" stroke="${color}"${current(zone)} />`;
    })
    .join("");
  const lines = lineDrafts
    .map((line, i) =>
      svgLine(line.points, "zone-overlay-line").replace(
        " />",
        ` data-draft-line="${i}"${current(line)} />`,
      ),
    )
    .join("");
  const labels = [
    ...editor.drafts.map((zone) => shapeLabel(zone.name, middle(zone.polygon))),
    ...lineDrafts.map((line) => shapeLabel(line.name, middle(line.points))),
  ].join("");
  const draft = renderDraft(editor);
  const directed = [
    ...lineDrafts,
    ...(editor.draft?.kind === "line" && editor.draft.points.length === 2
      ? [editor.draft]
      : []),
  ];
  const directions = renderLineDirections(directed.map((line) => line.points));
  const descriptions = renderLineDescriptions(directed);
  return `<svg class="zone-overlay-shapes" viewBox="0 0 1 1" preserveAspectRatio="none" aria-hidden="true">${zones}${lines}${draft.shape}</svg>${directions}${descriptions}${labels}${draft.handles}`;
}

export function formatPoint(point) {
  return point ? `[${point.x.toFixed(3)}, ${point.y.toFixed(3)}]` : "–";
}

// The coordinates of a finished zone or line, saved or not: the
// numbered corners of a zone, the start and end of a line.
export function renderPointList(kind, name, points) {
  if (
    !Array.isArray(points) ||
    !points.length ||
    !points.every(
      (point) => Number.isFinite(point?.x) && Number.isFinite(point?.y),
    )
  )
    return "";
  const mark = (i) =>
    kind === "line" && points.length === 2 ? ["Start", "End"][i] : i + 1;
  const items = points
    .map((point, i) => `<li>${mark(i)} · ${formatPoint(point)}</li>`)
    .join("");
  const what = kind === "line" ? "Points" : "Corners";
  return `<ol class="zone-corners" aria-label="${what} of ${esc(name)}">${items}</ol>`;
}

// The strip under the image in Edit mode.
export function renderCaption() {
  return `<span>Top-left [0, 0] · bottom-right [1, 1]</span><span>Pointer <span data-zone-pointer>–</span></span>`;
}

// What the draw panel says and does for each kind.
const PANEL = {
  zone: {
    name: "Zone name",
    finish: "Finish polygon",
    undo: "Undo corner",
    canFinish: (count) => count >= 3,
    count: (count) =>
      `${count} ${count === 1 ? "corner" : "corners"} of at most ${MAX_ZONE_CORNERS}`,
  },
  line: {
    name: "Line name",
    finish: "Finish line",
    undo: "Undo point",
    note: "The arrow points from the start to the end. Side A is to the left of it and side B to the right, as seen in the image.",
    canFinish: (count) => count === 2,
    count: (count) =>
      ["Click the start point", "Click the end point", "Start and end set"][
        count
      ],
  },
};

// Name, actions and points of the zone or line being drawn, next to the
// list.
export function renderDrawPanel(draft) {
  if (!draft) return "";
  const { kind } = draft;
  const panel = PANEL[kind];
  const count = draft.points.length;
  const points = draft.points
    .map((point, i) => `<span>${i + 1} · ${formatPoint(point)}</span>`)
    .join("");
  const problems = draft.problems.length
    ? `<div class="zone-status-error" role="alert"><ul>${draft.problems
        .map((problem) => `<li>${esc(problem)}</li>`)
        .join("")}</ul></div>`
    : "";
  const tailgating =
    kind === "line"
      ? tailgatingCheckbox(
          'id="zoneDraftTailgating" data-draft-tailgating',
          draft.tailgating_enabled,
        )
      : "";
  return `<label class="zone-field-label" for="zoneDraftName">${panel.name}</label>
    <input type="text" id="zoneDraftName" class="zone-input" data-zone-name maxlength="${KINDS[kind].maxName}" value="${esc(draft.name)}" />
    ${tailgating}
    <div class="zone-draw-actions">
      <button type="button" class="control zone-primary" data-zone-action="finish-${kind}"${panel.canFinish(count) ? "" : " disabled"}>${panel.finish}</button>
      <button type="button" class="control" data-zone-action="undo-point"${count ? "" : " disabled"}>${panel.undo}</button>
      <button type="button" class="control" data-zone-action="cancel-drawing">Cancel drawing</button>
    </div>
    <p class="zone-draw-count" role="status">${panel.count(count)}</p>
    ${panel.note && count ? `<p class="zone-draw-note">${panel.note}</p>` : ""}
    <div class="zone-points">${points}</div>
    ${problems}`;
}

// A zone suggested by AI (T3-12): marked as a suggestion, with a button
// that removes it.
function suggestionDetails(zone, i) {
  return ` <span class="zone-suggested-tag">AI suggestion</span> <button type="button" class="control zone-draft-remove" data-zone-action="remove-suggestion" data-index="${i}" aria-label="Remove suggested zone ${esc(zone.name)}">Remove</button>`;
}

// Finished zones and lines that Save changes has not sent yet. Their names
// can still be changed here, also after a line is finished by its end.
// Each can be selected to move its points, and removed; a
// suggestion has its own Remove. Each lists its coordinates.
export function renderDraftList(editor) {
  const locked = Boolean(
    editor.draft || editor.saving || editor.suggesting || editor.drag,
  );
  const disabled = locked ? " disabled" : "";
  const controls = (kind, i, name, selected, suggested) => {
    const label = esc(name || `${kind} ${i + 1}`);
    const remove = suggested
      ? ""
      : `<button type="button" class="control zone-draft-remove" data-zone-action="remove-draft" data-kind="${kind}" data-index="${i}" aria-label="Remove unsaved ${kind} ${label}"${disabled}>Remove</button>`;
    return ` <button type="button" class="control zone-draft-select" data-draft-select data-kind="${kind}" data-index="${i}" aria-pressed="${selected}" aria-label="Edit the points of ${label}"${disabled}>Edit points</button>${remove}`;
  };
  const item = (
    kind,
    i,
    color,
    name,
    detail,
    extra = "",
    suggested = false,
  ) => {
    const source = (kind === "zone" ? editor.drafts : editor.lineDrafts)[i];
    const selected = Boolean(source) && editor.selected?.draft === source;
    const classes = [suggested && "is-suggested", selected && "is-selected"]
      .filter(Boolean)
      .join(" ");
    return `<li${classes ? ` class="${classes}"` : ""}><span class="zone-dot" style="background: ${color}"></span><input type="text" class="zone-draft-name" data-draft-name data-kind="${kind}" data-index="${i}" maxlength="${KINDS[kind].maxName}" value="${esc(name)}" aria-label="Name of unsaved ${kind} ${i + 1}" /> <span class="zone-unsaved-tag">Unsaved</span> <span class="zone-draft-detail">${detail}</span>${controls(kind, i, name, selected, suggested)}${extra}${renderPointList(kind, name, kind === "zone" ? source?.polygon : source?.points)}</li>`;
  };
  return [
    ...editor.drafts.map((zone, i) =>
      item(
        "zone",
        i,
        draftZoneColor(editor, zone, i),
        zone.name,
        `${zone.polygon.length} corners`,
        zone.suggested ? suggestionDetails(zone, i) : "",
        Boolean(zone.suggested),
      ),
    ),
    ...editor.lineDrafts.map((line, i) =>
      item(
        "line",
        i,
        LINE_COLOR,
        line.name,
        "Line",
        ` ${tailgatingCheckbox(
          `data-draft-tailgating-index="${i}"`,
          line.tailgating_enabled,
          `Detect tailgating on unsaved line ${i + 1}`,
        )}`,
      ),
    ),
  ].join("");
}
