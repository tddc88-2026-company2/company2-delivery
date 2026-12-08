import { readFileSync } from "node:fs";
import { test } from "node:test";
import { URL } from "node:url";
import assert from "node:assert/strict";
import {
  addPoint,
  cancelDraft,
  finishDraft,
  renameDraft,
  formatPoint,
  hasUnsavedChanges,
  normalisedPoint,
  renderCaption,
  renderDraftList,
  renderDrawPanel,
  lineDescription,
  renderLineDescriptions,
  renderLineDirections,
  renderZoneOverlay,
  startDraft,
  undoPoint,
} from "../js/zone-drawing.js";

const camera = { id: "camera1", camera_id: "database-uuid", zone_count: 2 };
const editor = () => ({
  camera: { ...camera, line_count: 1 },
  editing: true,
  tool: null,
  drafts: [],
  lineDrafts: [],
});
const triangle = [
  { x: 0.1, y: 0.1 },
  { x: 0.5, y: 0.1 },
  { x: 0.3, y: 0.5 },
];

function drawing(corners = []) {
  const e = editor();
  startDraft(e);
  corners.forEach((corner) => addPoint(e.draft, corner));
  return e;
}

test("TestU3_14_02_NewZoneIsNamedAfterTheCamerasZones", () => {
  const e = editor();
  startDraft(e);
  assert.equal(e.tool, "draw-zone");
  assert.deepEqual(e.draft, {
    kind: "zone",
    name: "New zone 3",
    points: [],
    problems: [],
  });
  e.drafts.push({ name: "Door", polygon: triangle });
  startDraft(e);
  assert.equal(e.draft.name, "New zone 4");
  const unknownCount = { ...editor(), camera: { id: "c" } };
  startDraft(unknownCount);
  assert.equal(unknownCount.draft.name, "New zone 1");
});

// The editor as zones-lines.js makes it, with the camera's saved zones
// and lines in zones and lines.
const loaded = () => ({
  ...editor(),
  zones: [
    { zone_id: "z1", name: "Dock", polygon: triangle },
    { zone_id: "z2", name: "New zone 3", polygon: triangle },
  ],
  lines: [{ line_id: "l1", name: "New line 2", points: [] }],
  zoneEdits: {},
  lineEdits: {},
  removed: { zone: new Set(), line: new Set() },
});

test("A new zone or line is not given the name of a saved one", () => {
  const e = loaded();
  startDraft(e);
  assert.equal(e.draft.name, "New zone 4");
  startDraft(e, "line");
  assert.equal(e.draft.name, "New line 3");

  // A saved one's unsaved new name counts, and its old name is free.
  e.zoneEdits.z2 = { ...e.zones[1], name: "Platform" };
  e.zoneEdits.z1 = { ...e.zones[0], name: "new zone 3" };
  startDraft(e);
  assert.equal(e.draft.name, "New zone 4");
  // One staged for removal gives its name back.
  e.removed.zone.add("z1");
  startDraft(e);
  assert.equal(e.draft.name, "New zone 2");
});

function finishNamed(e, name, kind = "zone") {
  startDraft(e, kind);
  e.draft.name = name;
  const points =
    kind === "zone"
      ? triangle
      : [
          { x: 0.1, y: 0.1 },
          { x: 0.1, y: 0.9 },
        ];
  points.forEach((point) => addPoint(e.draft, point));
  return finishDraft(e);
}

test("A zone or line cannot get the name of another on the camera", () => {
  const taken = (kind, name) =>
    `Another ${kind} on this camera is already named "${name}"; choose a different name`;

  // A saved zone, compared trimmed and ignoring case.
  const e = loaded();
  assert.equal(finishNamed(e, "  dOCK "), false);
  assert.deepEqual(e.draft.problems, [taken("zone", "Dock")]);
  assert.deepEqual(e.drafts, []);

  // An unsaved zone, and an AI suggestion.
  cancelDraft(e);
  assert.equal(finishNamed(e, "Walkway"), true);
  e.drafts.push({ name: "Parking", polygon: triangle, suggested: true });
  assert.equal(finishNamed(e, "walkway"), false);
  assert.deepEqual(e.draft.problems, [taken("zone", "Walkway")]);
  cancelDraft(e);
  assert.equal(finishNamed(e, "PARKING"), false);
  assert.deepEqual(e.draft.problems, [taken("zone", "Parking")]);
  cancelDraft(e);

  // Not one staged for removal, and not a line's name.
  e.removed.zone.add("z1");
  assert.equal(finishNamed(e, "Dock"), true);
  assert.equal(finishNamed(e, "New line 2"), true);

  // Lines are checked among the lines.
  assert.equal(finishNamed(e, "new line 2", "line"), false);
  assert.deepEqual(e.draft.problems, [taken("line", "New line 2")]);
});

test("Saved zones with the same name still let a new zone be drawn", () => {
  const e = loaded();
  e.zones[1].name = "Dock";
  assert.equal(finishNamed(e, "Gate"), true);
});

test("TestU3_14_02_DrawPanelHasANameFieldOfAtMost60Characters", () => {
  const e = drawing();
  e.draft.name = 'Door "A" <b>';
  const html = renderDrawPanel(e.draft);
  assert.match(
    html,
    /<input type="text" id="zoneDraftName" class="zone-input" data-zone-name maxlength="60" value="Door &quot;A&quot; &lt;b&gt;" \/>/,
  );
  assert.match(
    html,
    /<label class="zone-field-label" for="zoneDraftName">Zone name<\/label>/,
  );
  assert.equal(renderDrawPanel(null), "");
});

test("TestU3_14_13_ClicksBecomeNormalisedCoordinatesOnTheDisplayedImage", () => {
  // An image scaled to 800 × 450 at (100, 50) on the page.
  const rect = { left: 100, top: 50, width: 800, height: 450 };
  assert.deepEqual(normalisedPoint(100, 50, rect), { x: 0, y: 0 });
  assert.deepEqual(normalisedPoint(900, 500, rect), { x: 1, y: 1 });
  assert.deepEqual(normalisedPoint(500, 275, rect), { x: 0.5, y: 0.5 });
  // The same spot on the image shown at half the size gives the same point.
  const half = { left: 10, top: 20, width: 400, height: 225 };
  assert.deepEqual(
    normalisedPoint(210, 132.5, half),
    normalisedPoint(500, 275, rect),
  );
  assert.deepEqual(normalisedPoint(100 + 800 / 3, 50, rect), {
    x: 0.3333,
    y: 0,
  });
  // Outside the image, for example in a letterbox, there is no point.
  assert.equal(normalisedPoint(99, 275, rect), null);
  assert.equal(normalisedPoint(500, 501, rect), null);
  assert.equal(
    normalisedPoint(5, 5, { left: 0, top: 0, width: 0, height: 0 }),
    null,
  );
  assert.equal(normalisedPoint(5, 5, undefined), null);
});

test("TestU3_14_13_PointerCoordinatesAreShownWithThreeDecimals", () => {
  assert.equal(formatPoint({ x: 0.25, y: 0.3333 }), "[0.250, 0.333]");
  assert.equal(formatPoint(null), "–");
  assert.equal(
    renderCaption(),
    "<span>Top-left [0, 0] · bottom-right [1, 1]</span><span>Pointer <span data-zone-pointer>–</span></span>",
  );
  // The corners drawn so far are listed with their coordinates.
  const e = drawing(triangle.slice(0, 2));
  assert.match(
    renderDrawPanel(e.draft),
    /<div class="zone-points"><span>1 · \[0.100, 0.100\]<\/span><span>2 · \[0.500, 0.100\]<\/span><\/div>/,
  );
});

test("TestU3_14_10_EachCornerIsAddedAndTheDraftIsRedrawn", () => {
  const e = drawing();
  assert.doesNotMatch(renderZoneOverlay(e), /zone-draft|zone-handle/);
  addPoint(e.draft, { x: 0.1, y: 0.1 });
  addPoint(e.draft, { x: 0.5, y: 0.1 });
  let overlay = renderZoneOverlay(e);
  assert.match(
    overlay,
    /<polyline class="zone-draft" points="0.1,0.1 0.5,0.1" stroke="#ffb75d" \/>/,
  );
  // The handles take the zone's colour: the third zone's, after two saved.
  assert.match(
    overlay,
    /<span class="zone-handle" style="left: 10.00%; top: 10.00%; border-color: #ffb75d" aria-hidden="true"><span>1<\/span><\/span>/,
  );
  assert.match(
    overlay,
    /<span class="zone-handle" style="left: 50.00%; top: 10.00%; border-color: #ffb75d" aria-hidden="true"><span>2<\/span><\/span>/,
  );
  assert.match(overlay, /viewBox="0 0 1 1" preserveAspectRatio="none"/);
  assert.match(renderDrawPanel(e.draft), /2 corners of at most 24/);
  addPoint(e.draft, { x: 0.3, y: 0.5 });
  overlay = renderZoneOverlay(e);
  assert.match(overlay, /points="0.1,0.1 0.5,0.1 0.3,0.5"/);
  assert.match(overlay, />3<\/span>/);
});

test("TestU3_14_01_CornerOneClosesThePolygonOnceThereAreThreeCorners", () => {
  const e = drawing(triangle.slice(0, 2));
  assert.doesNotMatch(renderZoneOverlay(e), /data-zone-action="finish-zone"/);
  assert.match(
    renderDrawPanel(e.draft),
    /data-zone-action="finish-zone" disabled>Finish polygon/,
  );
  addPoint(e.draft, triangle[2]);
  assert.match(
    renderZoneOverlay(e),
    /<button type="button" class="zone-handle zone-handle-close" data-zone-action="finish-zone" style="left: 10.00%; top: 10.00%; border-color: #ffb75d" aria-label="Close the zone at corner 1"><span>1<\/span><\/button>/,
  );
  assert.match(
    renderDrawPanel(e.draft),
    /data-zone-action="finish-zone">Finish polygon/,
  );
});

test("TestU3_14_01_FinishingAddsAnOpenPolygonToTheUnsavedZones", () => {
  const e = drawing(triangle);
  e.draft.name = "  Entrance  ";
  assert.equal(finishDraft(e), true);
  // The first corner is not repeated at the end, as ZoneSave expects.
  assert.deepEqual(e.drafts, [{ name: "Entrance", polygon: triangle }]);
  assert.equal(e.draft, null);
  assert.equal(e.tool, null);
  const overlay = renderZoneOverlay(e);
  assert.match(
    overlay,
    /<polygon class="zone-shape" data-draft-zone="0" points="0.1,0.1 0.5,0.1 0.3,0.5" fill="#ffb75d" stroke="#ffb75d" \/>/,
  );
  assert.match(
    overlay,
    /<span class="zone-shape-label" style="left: 30.00%; top: 23.33%">Entrance<\/span>/,
  );
  assert.doesNotMatch(overlay, /zone-handle|zone-draft"/);
  assert.match(
    renderDraftList(e),
    /<li><span class="zone-dot" style="background: #ffb75d"><\/span><input type="text" class="zone-draft-name" data-draft-name data-kind="zone" data-index="0" maxlength="60" value="Entrance" aria-label="Name of unsaved zone 1" \/> <span class="zone-unsaved-tag">Unsaved<\/span> <span class="zone-draft-detail">3 corners<\/span> <button type="button" class="control zone-draft-select" data-draft-select data-kind="zone" data-index="0" aria-pressed="false" aria-label="Edit the points of Entrance">Edit points<\/button><button type="button" class="control zone-draft-remove" data-zone-action="remove-draft" data-kind="zone" data-index="0" aria-label="Remove unsaved zone Entrance">Remove<\/button><ol class="zone-corners" aria-label="Corners of Entrance"><li>1 · \[0\.100, 0\.100\]<\/li><li>2 · \[0\.500, 0\.100\]<\/li><li>3 · \[0\.300, 0\.500\]<\/li><\/ol><\/li>/,
  );
});

test("TestU3_14_05_InvalidZoneIsRefusedWithWhatToCorrect", () => {
  const sliver = [
    { x: 0.1, y: 0.1 },
    { x: 0.2, y: 0.1 },
    { x: 0.15, y: 0.1015 },
  ];
  const e = drawing(sliver);
  e.draft.name = " ";
  assert.equal(finishDraft(e), false);
  assert.deepEqual(e.drafts, []);
  assert.equal(e.tool, "draw-zone");
  assert.equal(e.draft.points.length, 3);
  const html = renderDrawPanel(e.draft);
  assert.match(
    html,
    /<div class="zone-status-error" role="alert"><ul><li>Give the zone a name<\/li><li>The zone is too small to see/,
  );
  // The next change clears the messages until the next try.
  undoPoint(e.draft);
  assert.doesNotMatch(renderDrawPanel(e.draft), /zone-draw-problems/);
});

test("Undo corner removes the last corner, and the 25th corner is refused", () => {
  const e = drawing(triangle);
  undoPoint(e.draft);
  assert.deepEqual(e.draft.points, triangle.slice(0, 2));
  undoPoint(e.draft);
  undoPoint(e.draft);
  undoPoint(e.draft);
  assert.deepEqual(e.draft.points, []);
  assert.match(
    renderDrawPanel(e.draft),
    /data-zone-action="undo-point" disabled>Undo corner/,
  );

  for (let i = 0; i < 24; i++)
    assert.equal(addPoint(e.draft, { x: i / 30, y: 0.5 }), true);
  assert.equal(addPoint(e.draft, { x: 0.9, y: 0.9 }), false);
  assert.equal(e.draft.points.length, 24);
  assert.match(
    renderDrawPanel(e.draft),
    /<li>A zone can have at most 24 corners<\/li>/,
  );
});

test("TestU3_14_08_CancellingDropsTheDraftAndKeepsTheSavedZones", () => {
  const e = drawing(triangle);
  e.drafts.push({ name: "Door", polygon: triangle });
  cancelDraft(e);
  assert.equal(e.draft, null);
  assert.equal(e.tool, null);
  assert.equal(e.drafts.length, 1);
  assert.equal(e.camera.zone_count, 2);
  assert.equal(renderDrawPanel(e.draft), "");
});

test("TestU3_14_03_DrawingDoesNotChangeTheSavedConfiguration", () => {
  const e = drawing(triangle);
  const before = structuredClone(e.camera);
  finishDraft(e);
  startDraft(e);
  addPoint(e.draft, { x: 0.7, y: 0.7 });
  assert.deepEqual(e.camera, before);
});

test("Unsaved zones are finished zones or a draft with corners", () => {
  assert.equal(hasUnsavedChanges(null), false);
  const e = drawing();
  assert.equal(hasUnsavedChanges(e), false);
  addPoint(e.draft, triangle[0]);
  assert.equal(hasUnsavedChanges(e), true);
  cancelDraft(e);
  e.drafts.push({ name: "Door", polygon: triangle });
  assert.equal(hasUnsavedChanges(e), true);
});

test("Names in the layer and the list are escaped", () => {
  const e = editor();
  e.drafts.push({ name: "<script>x</script>", polygon: triangle });
  assert.doesNotMatch(renderZoneOverlay(e) + renderDraftList(e), /<script>/);
  assert.match(renderDraftList(e), /&lt;script&gt;/);
});

// Lines (T3-27).
const start = { x: 0.2, y: 0.4 };
const end = { x: 0.6, y: 0.8 };

function drawingLine(points = []) {
  const e = editor();
  startDraft(e, "line");
  points.forEach((point) => addPoint(e.draft, point));
  return e;
}

test("TestU3_27_02_NewLineIsNamedAfterTheCamerasLines", () => {
  const e = drawingLine();
  assert.equal(e.tool, "draw-line");
  assert.deepEqual(e.draft, {
    kind: "line",
    name: "New line 2",
    points: [],
    problems: [],
    // Off until the user turns it on (U3-32-03).
    tailgating_enabled: false,
  });
  e.lineDrafts.push({ name: "Gate", points: [start, end] });
  startDraft(e, "line");
  assert.equal(e.draft.name, "New line 3");
  // Zones are counted apart from lines.
  startDraft(e, "zone");
  assert.equal(e.draft.name, "New zone 3");
  const html = renderDrawPanel(drawingLine().draft);
  assert.match(
    html,
    /<label class="zone-field-label" for="zoneDraftName">Line name<\/label>/,
  );
  assert.match(html, /data-zone-name maxlength="60" value="New line 2"/);
});

test("TestU3_27_10_StartPointThenDashedSegment", () => {
  const e = drawingLine([start]);
  let overlay = renderZoneOverlay(e);
  assert.match(
    overlay,
    /<span class="zone-handle" style="left: 20.00%; top: 40.00%; border-color: var\(--zone-line\)" aria-hidden="true"><span>1<\/span><\/span>/,
  );
  assert.doesNotMatch(overlay, /<line/);
  assert.match(renderDrawPanel(e.draft), /Click the end point/);
  addPoint(e.draft, end);
  overlay = renderZoneOverlay(e);
  assert.match(
    overlay,
    /<line class="zone-overlay-line zone-draft" x1="0.2" y1="0.4" x2="0.6" y2="0.8" \/>/,
  );
  assert.match(overlay, /><span>2<\/span><\/span>/);
  // A line has no handle that closes it.
  assert.doesNotMatch(overlay, /zone-handle-close/);
});

test("TestU3_27_01_AThirdClickKeepsTheEndpoints", () => {
  const e = drawingLine([start, end]);
  e.draft.problems = ["Give the line a name"];
  assert.equal(addPoint(e.draft, { x: 0.9, y: 0.1 }), false);
  assert.deepEqual(e.draft.points, [start, end]);
  // What is left to correct stays.
  assert.deepEqual(e.draft.problems, ["Give the line a name"]);
});

test("TestU3_27_13_LineIsStoredStartFirstInClickOrder", () => {
  const e = drawingLine([end, start]);
  e.draft.name = "  Gate  ";
  assert.equal(finishDraft(e), true);
  assert.deepEqual(e.lineDrafts, [
    { name: "Gate", points: [end, start], tailgating_enabled: false },
  ]);
  assert.match(
    renderDrawPanel(drawingLine([start]).draft),
    /<div class="zone-points"><span>1 · \[0.200, 0.400\]<\/span><\/div>/,
  );
});

test("TestU3_27_02_FinishedLineIsSolidNamedAndUnsaved", () => {
  const e = drawingLine([start, end]);
  e.draft.name = "Gate";
  finishDraft(e);
  assert.equal(e.draft, null);
  assert.equal(e.tool, null);
  const overlay = renderZoneOverlay(e);
  assert.match(
    overlay,
    /<line class="zone-overlay-line" x1="0.2" y1="0.4" x2="0.6" y2="0.8" data-draft-line="0" \/>/,
  );
  assert.doesNotMatch(overlay, /zone-draft|zone-handle/);
  // Named at its midpoint.
  assert.match(
    overlay,
    /<span class="zone-shape-label" style="left: 40.00%; top: 60.00%">Gate<\/span>/,
  );
  assert.match(
    renderDraftList(e),
    /<li><span class="zone-dot" style="background: var\(--zone-line\)"><\/span><input type="text" class="zone-draft-name" data-draft-name data-kind="line" data-index="0" maxlength="60" value="Gate" aria-label="Name of unsaved line 1" \/> <span class="zone-unsaved-tag">Unsaved<\/span> <span class="zone-draft-detail">Line<\/span> <button type="button" class="control zone-draft-select" data-draft-select data-kind="line" data-index="0" aria-pressed="false" aria-label="Edit the points of Gate">Edit points<\/button><button type="button" class="control zone-draft-remove" data-zone-action="remove-draft" data-kind="line" data-index="0" aria-label="Remove unsaved line Gate">Remove<\/button> <label class="zone-check"><input type="checkbox" data-draft-tailgating-index="0" aria-label="Detect tailgating on unsaved line 1" \/> Detect tailgating<\/label><ol class="zone-corners" aria-label="Points of Gate"><li>Start · \[0\.200, 0\.400\]<\/li><li>End · \[0\.600, 0\.800\]<\/li><\/ol><\/li>/,
  );
  assert.equal(hasUnsavedChanges(e), true);
});

test("TestU3_27_05_InvalidLineIsRefusedAndDrawingGoesOn", () => {
  const e = drawingLine([start, { x: 0.2005, y: 0.4 }]);
  e.draft.name = "";
  assert.equal(finishDraft(e), false);
  assert.deepEqual(e.lineDrafts, []);
  assert.equal(e.tool, "draw-line");
  assert.equal(e.draft.points.length, 2);
  const html = renderDrawPanel(e.draft);
  assert.match(
    html,
    /role="alert"><ul><li>Give the line a name<\/li><li>The start and end are too close together; keep them at least 0.001 apart<\/li><\/ul>/,
  );
  assert.match(html, /data-zone-action="finish-line">Finish line/);
  // A segment that short is not drawn (Safari would cover the page with
  // its ends), but both points have handles.
  const overlay = renderZoneOverlay(e);
  assert.doesNotMatch(overlay, /<line/);
  assert.match(overlay, /><span>2<\/span><\/span>/);
  // Undo point removes the end, then the start.
  undoPoint(e.draft);
  assert.deepEqual(e.draft.points, [start]);
  assert.doesNotMatch(renderDrawPanel(e.draft), /role="alert"/);
  assert.match(
    renderDrawPanel(e.draft),
    /data-zone-action="finish-line" disabled>Finish line/,
  );
  undoPoint(e.draft);
  assert.deepEqual(e.draft.points, []);
  assert.match(
    renderDrawPanel(e.draft),
    /data-zone-action="undo-point" disabled>Undo point/,
  );
});

test("TestU3_27_08_CancellingDropsTheLineAndKeepsTheSavedOnes", () => {
  const e = drawingLine([start]);
  e.lineDrafts.push({ name: "Gate", points: [start, end] });
  cancelDraft(e);
  assert.equal(e.draft, null);
  assert.equal(e.tool, null);
  assert.equal(e.lineDrafts.length, 1);
  assert.equal(e.camera.line_count, 1);
});

test("TestU3_27_03_DrawingALineDoesNotChangeTheSavedConfiguration", () => {
  const e = drawingLine([start, end]);
  const before = structuredClone(e.camera);
  finishDraft(e);
  startDraft(e, "line");
  addPoint(e.draft, start);
  assert.deepEqual(e.camera, before);
});

test("Line names in the layer and the list are escaped", () => {
  const e = editor();
  e.lineDrafts.push({ name: "<script>x</script>", points: [start, end] });
  assert.doesNotMatch(renderZoneOverlay(e) + renderDraftList(e), /<script>/);
  assert.match(renderDraftList(e), /&lt;script&gt;/);
});

test("renameDraft trims the name and keeps the last one when it is empty", () => {
  const e = drawingLine([start, end]);
  finishDraft(e);
  assert.equal(renameDraft(e, "line", 0, "  Gate  "), "Gate");
  assert.equal(e.lineDrafts[0].name, "Gate");
  assert.equal(renameDraft(e, "line", 0, "   "), "Gate");
  assert.equal(renameDraft(e, "line", 0, "x".repeat(70)), "x".repeat(60));
  // Unknown items are left alone.
  assert.equal(renameDraft(e, "line", 5, "Door"), null);
  assert.equal(renameDraft(e, "circle", 0, "Door"), null);
  assert.equal(e.drafts.length, 0);
});

test("TestU3_12_04_SuggestionsListTheirNumberedCornersAndAreUnsaved", () => {
  const e = editor();
  e.drafts.push({ name: "Parking", polygon: triangle, suggested: true });

  const list = renderDraftList(e);

  assert.match(
    list,
    /<li class="is-suggested">.*value="Parking" aria-label="Name of unsaved zone 1" \/> <span class="zone-unsaved-tag">Unsaved<\/span> <span class="zone-draft-detail">3 corners<\/span> <button[^>]*data-draft-select[^>]*>Edit points<\/button> <span class="zone-suggested-tag">AI suggestion<\/span>/,
  );
  assert.match(
    list,
    /<ol class="zone-corners" aria-label="Corners of Parking"><li>1 · \[0\.100, 0\.100\]<\/li><li>2 · \[0\.500, 0\.100\]<\/li><li>3 · \[0\.300, 0\.500\]<\/li><\/ol>/,
  );
  assert.match(
    list,
    /data-zone-action="remove-suggestion" data-index="0" aria-label="Remove suggested zone Parking">Remove<\/button>/,
  );
});

test("TestU3_12_03_SuggestionsAreDrawnDashedOnTheImage", () => {
  const e = editor();
  e.drafts.push({ name: "Drawn", polygon: triangle });
  e.drafts.push({ name: "Parking", polygon: triangle, suggested: true });

  const overlay = renderZoneOverlay(e);

  assert.match(
    overlay,
    /<polygon class="zone-shape" data-draft-zone="\d+" points="0.1,0.1/,
  );
  assert.match(
    overlay,
    /<polygon class="zone-shape is-suggested" data-draft-zone="\d+" points="0.1,0.1 0.5,0.1 0.3,0.5"/,
  );
  assert.match(overlay, />Parking<\/span>/);
});

test("Suggested zone names are escaped in the list", () => {
  const e = editor();
  e.drafts.push({ name: "<b>x</b>", polygon: triangle, suggested: true });

  const list = renderDraftList(e);

  assert.doesNotMatch(list, /<b>/);
  assert.match(list, /Corners of &lt;b&gt;x&lt;\/b&gt;/);
});

// Line direction.
test("Line direction is an arrowhead at the end and sides A and B by the start", () => {
  const html = renderLineDirections([[start, end]]);
  assert.equal(
    html,
    '<div class="line-directions" aria-hidden="true"><span class="line-arrow" style="left: 60.00%; top: 80.00%; --dx: 0.4; --dy: 0.4"></span><span class="line-sides" style="left: 20.00%; top: 40.00%; --dx: 0.4; --dy: 0.4"><span class="line-side">A</span><span class="line-side line-side-b">B</span></span></div>',
  );
  // The order of the points is the direction.
  assert.match(
    renderLineDirections([[end, start]]),
    /class="line-arrow" style="left: 20.00%; top: 40.00%; --dx: -0.4; --dy: -0.4"/,
  );
  // A line too short to draw has no direction.
  assert.equal(renderLineDirections([]), "");
  assert.equal(renderLineDirections([[start, { x: 0.2005, y: 0.4 }]]), "");
});

// Line direction for screen readers.
test("A line's direction is described in words with its points and sides", () => {
  assert.equal(
    lineDescription("Gate", [start, end]),
    "Gate: from [0.200, 0.400] to [0.600, 0.800]. Side A is to the left of the direction, side B to the right.",
  );
  // The order of the points is the direction.
  assert.match(
    lineDescription("Gate", [end, start]),
    /^Gate: from \[0\.600, 0\.800\] to \[0\.200, 0\.400\]\./,
  );
});

test("The line descriptions are a list read by screen readers and not shown", () => {
  const html = renderLineDescriptions([
    { name: "<b>Gate</b>", points: [start, end] },
    { name: "Exit", points: [end, start] },
  ]);
  assert.equal(
    html,
    '<ul class="visually-hidden" aria-label="Line directions"><li>&lt;b&gt;Gate&lt;/b&gt;: from [0.200, 0.400] to [0.600, 0.800]. Side A is to the left of the direction, side B to the right.</li><li>Exit: from [0.600, 0.800] to [0.200, 0.400]. Side A is to the left of the direction, side B to the right.</li></ul>',
  );
  // Not inside the hidden layer with the arrowheads and badges.
  assert.doesNotMatch(html, /aria-hidden/);
  // Only lines that are drawn with a direction are described.
  assert.equal(renderLineDescriptions([]), "");
  assert.equal(
    renderLineDescriptions([
      { name: "Dot", points: [start, { x: 0.2005, y: 0.4 }] },
    ]),
    "",
  );
});

test("Side A is drawn to the left of start → end and side B to the right", () => {
  // The sides turn with the line, so in the line's own frame (x along
  // start → end, y down) A is above it, which is its left as seen in the
  // image, as in line_crossed from Part 1.
  const css = readFileSync(
    new URL("../css/zones-lines.css", import.meta.url),
    "utf8",
  );
  const rule = (selector, property) =>
    css.match(
      new RegExp(`\\n${selector} \\{[^}]*\\n  ${property}: ([^;]*);`),
    )?.[1];
  assert.match(
    rule("\\.line-sides", "transform"),
    /^rotate\(var\(--angle\)\)$/,
  );
  assert.match(
    rule("\\.line-sides", "--along"),
    /^min\(\s*30px,\s*hypot\(calc\(var\(--dx\) \* 100cqw\), calc\(var\(--dy\) \* 100cqh\)\) \/ 4\s*\)$/,
  );
  // Where a badge's centre lands for a line at the given angle, from its
  // transform and transform-origin, as distances along the line and to its
  // right (negative is left). The badge is 18px and starts at the start.
  const centre = (selector, angle) => {
    const [, side] = rule(selector, "transform").match(
      /^translate\(var\(--along\), (-?\d+)px\) rotate\(calc\(-1 \* var\(--angle\)\)\)\s+translate\(-50%, -50%\)$/,
    ) ?? [null, null];
    assert.ok(side !== null, `${selector} has the expected transform`);
    const origin = (rule("\\.line-side", "transform-origin") ?? "50% 50%")
      .split(" ")
      .map((v) =>
        v.endsWith("%") ? (18 * parseFloat(v)) / 100 : parseFloat(v),
      );
    const turn = ([x, y], a) => [
      x * Math.cos(a) - y * Math.sin(a),
      x * Math.sin(a) + y * Math.cos(a),
    ];
    // translate(along, side) rotate(-angle) translate(-9px, -9px) around
    // the origin, applied to the centre (9, 9).
    let [x, y] = [9 - origin[0] - 9, 9 - origin[1] - 9];
    [x, y] = turn([x, y], -angle);
    [x, y] = [x + 30 + origin[0], y + Number(side) + origin[1]];
    // .line-sides turns around the start by the angle, which takes the
    // line's own frame to the image, and back again here.
    return { along: x, right: y };
  };
  for (const degrees of [0, 45, 90, 135, 180, -135, -90, -45]) {
    const angle = (degrees * Math.PI) / 180;
    const a = centre("\\.line-side", angle);
    const b = centre("\\.line-side-b", angle);
    assert.ok(
      Math.abs(a.along - 30) < 1e-9 && Math.abs(a.right + 16) < 1e-9,
      `A at ${degrees}°: ${JSON.stringify(a)}`,
    );
    assert.ok(
      Math.abs(b.along - 30) < 1e-9 && Math.abs(b.right - 16) < 1e-9,
      `B at ${degrees}°: ${JSON.stringify(b)}`,
    );
  }
  // The arrow's tip is at the end point.
  assert.match(
    rule("\\.line-arrow", "transform"),
    /^rotate\(var\(--angle\)\) translate\(-100%, -50%\)$/,
  );
  assert.match(
    css,
    /--angle: atan2\(calc\(var\(--dy\) \* 100cqh\), calc\(var\(--dx\) \* 100cqw\)\);/,
  );
});

test("The line being drawn shows its direction once it has an end", () => {
  const e = drawingLine([start]);
  assert.doesNotMatch(renderZoneOverlay(e), /line-directions/);
  addPoint(e.draft, end);
  e.draft.problems = ["Give the line a name"];
  assert.match(
    renderZoneOverlay(e),
    /<div class="line-directions" aria-hidden="true"><span class="line-arrow" style="left: 60.00%; top: 80.00%/,
  );
  // Its description says the same in words, with the name it has so far.
  assert.match(
    renderZoneOverlay(e),
    /<ul class="visually-hidden" aria-label="Line directions"><li>New line \d+: from \[0\.200, 0\.400\] to \[0\.600, 0\.800\]\. Side A is to the left of the direction, side B to the right\.<\/li><\/ul>/,
  );
  // And so does a finished line, with the draft of the next one.
  e.draft.name = "Gate";
  finishDraft(e);
  startDraft(e, "line");
  addPoint(e.draft, { x: 0.1, y: 0.1 });
  addPoint(e.draft, { x: 0.1, y: 0.9 });
  e.draft.name = "";
  finishDraft(e);
  assert.equal(
    (renderZoneOverlay(e).match(/class="line-arrow"/g) ?? []).length,
    2,
  );
  // Each unsaved line is described by its name.
  assert.match(renderZoneOverlay(e), /<li>Gate: from \[0\.200, 0\.400\]/);
  assert.equal(
    (renderZoneOverlay(e).match(/Side A is to the left/g) ?? []).length,
    2,
  );
});

test("The draw panel explains the sides of a line once it has a start", () => {
  assert.doesNotMatch(renderDrawPanel(drawingLine().draft), /zone-draw-note/);
  assert.match(
    renderDrawPanel(drawingLine([start]).draft),
    /<p class="zone-draw-note">The arrow points from the start to the end. Side A is to the left of it and side B to the right, as seen in the image.<\/p>/,
  );
  assert.doesNotMatch(renderDrawPanel(drawing().draft), /zone-draw-note/);
});

test("Removing a saved zone does not recolour an existing unsaved draft", () => {
  const e = editor();
  e.removed = { zone: new Set(), line: new Set() };
  e.zones = [
    { zone_id: "z1", name: "Dock" },
    { zone_id: "z2", name: "Gate" },
  ];
  startDraft(e);
  triangle.forEach((point) => addPoint(e.draft, point));
  assert.equal(finishDraft(e), true);
  const before = renderZoneOverlay(e);
  const beforeList = renderDraftList(e);
  e.removed.zone.add("z1");
  assert.equal(renderZoneOverlay(e), before);
  assert.equal(renderDraftList(e), beforeList);
});
