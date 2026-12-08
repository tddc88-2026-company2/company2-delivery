import assert from "node:assert/strict";
import { test } from "node:test";
import {
  discardGeometryEdits,
  draggedImagePoint,
  dropStaleSelection,
  editedItems,
  hasGeometryEdits,
  insertSelectedCorner,
  isDraftSelected,
  moveSelectedPoint,
  removeDraftShape,
  removeSelectedCorner,
  renameSelected,
  renderEditableHandles,
  renderSavedSelection,
  selectDraftShape,
  selectedShape,
  selectSavedShape,
  finishTypingPoint,
  startTypingPoint,
  stopTypingPoint,
  typedCoordinate,
} from "../js/zone-editing.js";
import { hasUnsavedChanges } from "../js/zone-drawing.js";
import { MAX_ZONE_CORNERS } from "../js/zone-checks.js";

function editor() {
  return {
    editing: true,
    camera: { status: "online", snapshot_url: "/snapshot" },
    drafts: [],
    lineDrafts: [],
    zones: [
      {
        zone_id: "zone-a",
        channel_id: "2",
        name: "Platform",
        polygon: [
          { x: 0.1, y: 0.1 },
          { x: 0.8, y: 0.1 },
          { x: 0.4, y: 0.8 },
        ],
      },
    ],
    lines: [
      {
        line_id: "line-a",
        channel_id: "3",
        name: "Gate",
        points: [
          { x: 0.2, y: 0.2 },
          { x: 0.8, y: 0.8 },
        ],
      },
    ],
  };
}

test("TestU3_13_12_SavedShapesCannotBeSelectedOrChangedOutsideEditMode", () => {
  const e = editor();
  e.editing = false;
  assert.equal(selectSavedShape(e, "zone", "zone-a"), false);
  e.selected = { type: "line", id: "line-a" };
  assert.equal(moveSelectedPoint(e, 0, { x: 0.3, y: 0.3 }), false);
  assert.equal(renameSelected(e, "Renamed"), false);
  assert.equal(hasGeometryEdits(e), false);
  assert.equal(renderSavedSelection(e), "");
  assert.equal(renderEditableHandles(e), "");
});

test("TestU3_13_13_EditModeSelectsOnlyAnExistingShape", () => {
  const e = editor();
  assert.equal(selectSavedShape(e, "zone", "missing"), false);
  assert.equal(selectSavedShape(e, "other", "zone-a"), false);
  assert.equal(selectSavedShape(e, "zone", "zone-a"), true);
  assert.equal(selectedShape(e).name, "Platform");
  assert.equal(hasUnsavedChanges(e), false);
});

test("TestU3_13_14_SelectionShowsEveryCornerOrEndpointAndItsName", () => {
  const e = editor();
  selectSavedShape(e, "zone", "zone-a");
  assert.equal(
    (renderEditableHandles(e).match(/data-point-index=/g) ?? []).length,
    3,
  );
  assert.match(renderSavedSelection(e), /value="Platform"/);
  selectSavedShape(e, "line", "line-a");
  assert.equal(
    (renderEditableHandles(e).match(/data-point-index=/g) ?? []).length,
    2,
  );
  const html = renderSavedSelection(e);

  assert.match(html, /Line name/);
  assert.match(html, /data-selected-name/);
  assert.match(html, /value="Gate"/);
  assert.match(html, /data-selected-tailgating/);
  assert.doesNotMatch(html, /data-zone-action="select-shape"/);
});

test("TestU3_13_01_MovingCornersAndEndpointsPreservesOtherPointsAndLineLength", () => {
  const e = editor();
  selectSavedShape(e, "zone", "zone-a");
  moveSelectedPoint(e, 1, { x: 0.7, y: 0.2 });
  assert.deepEqual(editedItems(e, "zone")[0].polygon, [
    { x: 0.1, y: 0.1 },
    { x: 0.7, y: 0.2 },
    { x: 0.4, y: 0.8 },
  ]);
  selectSavedShape(e, "line", "line-a");
  moveSelectedPoint(e, 0, { x: 0.3, y: 0.4 });
  assert.deepEqual(editedItems(e, "line")[0].points, [
    { x: 0.3, y: 0.4 },
    { x: 0.8, y: 0.8 },
  ]);
  assert.equal(moveSelectedPoint(e, 2, { x: 0.5, y: 0.5 }), false);
});

test("TestU3_13_03_PreviewIsSeparateFromSavedConfigurationAndCountsAsUnsaved", () => {
  const e = editor();
  const before = structuredClone({ zones: e.zones, lines: e.lines });
  selectSavedShape(e, "zone", "zone-a");
  moveSelectedPoint(e, 0, { x: 0.2, y: 0.2 });
  renameSelected(e, "Walkway");
  assert.deepEqual({ zones: e.zones, lines: e.lines }, before);
  assert.equal(selectedShape(e).name, "Walkway");
  assert.equal(hasUnsavedChanges(e), true);
  assert.equal(selectedShape(e).channel_id, "2");
});

test("TestU3_13_15_DragCoordinatesScaleWithTheImageAndStayOnItsEdges", () => {
  const rect = { left: 100, top: 50, width: 800, height: 450 };
  assert.deepEqual(draggedImagePoint(300, 387.5, rect), { x: 0.25, y: 0.75 });
  assert.deepEqual(draggedImagePoint(-10, 800, rect), { x: 0, y: 1 });
  assert.equal(draggedImagePoint(100, 100, { ...rect, width: 0 }), null);
  assert.equal(draggedImagePoint(NaN, 100, rect), null);
});

test("TestU3_13_09_RenameKeepsTheDraftNameIncludingInvalidInputUntilValidation", () => {
  const e = editor();
  selectSavedShape(e, "line", "line-a");
  renameSelected(e, "New gate");
  assert.equal(selectedShape(e).name, "New gate");
  assert.equal(e.lines[0].name, "Gate");
  renameSelected(e, "");
  assert.equal(selectedShape(e).name, "");
});

test("TestU3_13_08_DiscardRestoresNamesAndGeometryForBothKinds", () => {
  const e = editor();
  selectSavedShape(e, "zone", "zone-a");
  renameSelected(e, "Changed");
  selectSavedShape(e, "line", "line-a");
  moveSelectedPoint(e, 1, { x: 0.9, y: 0.9 });
  discardGeometryEdits(e);
  assert.deepEqual(editedItems(e, "zone"), e.zones);
  assert.deepEqual(editedItems(e, "line"), e.lines);
  assert.equal(hasUnsavedChanges(e), false);
  assert.equal(e.selected, null);
});

test("RestoringTheOriginalShapeAndNameRemovesTheDirtyFlag", () => {
  const e = editor();
  selectSavedShape(e, "line", "line-a");
  moveSelectedPoint(e, 0, { x: 0.3, y: 0.3 });
  renameSelected(e, "Changed");
  moveSelectedPoint(e, 0, { x: 0.2, y: 0.2 });
  renameSelected(e, "Gate");
  assert.equal(hasUnsavedChanges(e), false);
});

test("EditingIsLockedDuringSavingSuggestingOrDrawingAndMarkupEscapesNames", () => {
  for (const lock of [
    { saving: true },
    { suggesting: true },
    { draft: { points: [] } },
  ]) {
    const e = editor();
    selectSavedShape(e, "zone", "zone-a");
    Object.assign(e, lock);
    assert.equal(selectSavedShape(e, "line", "line-a"), false);
    assert.equal(renameSelected(e, "Changed"), false);
    assert.equal(moveSelectedPoint(e, 0, { x: 0.3, y: 0.3 }), false);
  }
  const e = editor();
  e.zones[0].name = '<script>"</script>';
  selectSavedShape(e, "zone", "zone-a");
  assert.doesNotMatch(
    renderSavedSelection(e) + renderEditableHandles(e),
    /<script>/,
  );
});

test("RemovedSavedShapesCannotBeSelectedOrEdited", () => {
  const e = editor();

  assert.equal(selectSavedShape(e, "zone", "zone-a"), true);
  assert.ok(selectedShape(e));

  e.removed = {
    zone: new Set(["zone-a"]),
    line: new Set(),
  };

  // A previously selected shape must no longer be editable.
  assert.equal(selectedShape(e), null);
  assert.equal(renderSavedSelection(e), "");
  assert.equal(renderEditableHandles(e), "");

  // It must also be impossible to select it again.
  e.selected = null;
  assert.equal(selectSavedShape(e, "zone", "zone-a"), false);
  assert.equal(e.selected, null);

  // Other saved shapes remain selectable.
  assert.equal(selectSavedShape(e, "line", "line-a"), true);
  assert.ok(selectedShape(e));
});
// Unsaved zones and lines can be selected and changed before Save.
function withDrafts() {
  const e = editor();
  e.drafts = [
    {
      name: "New zone 2",
      polygon: [
        { x: 0.5, y: 0.5 },
        { x: 0.7, y: 0.5 },
        { x: 0.7, y: 0.9 },
      ],
    },
    {
      name: "New zone 3",
      polygon: [
        { x: 0.1, y: 0.5 },
        { x: 0.3, y: 0.5 },
        { x: 0.3, y: 0.9 },
      ],
    },
  ];
  e.lineDrafts = [
    {
      name: "New line 2",
      points: [
        { x: 0.1, y: 0.9 },
        { x: 0.9, y: 0.9 },
      ],
      tailgating_enabled: false,
    },
  ];
  return e;
}

test("AnUnsavedZoneCanBeSelectedAndShowsItsCorners", () => {
  const e = withDrafts();
  assert.equal(selectDraftShape(e, "zone", 1), true);
  assert.equal(selectedShape(e), e.drafts[1]);
  assert.equal(isDraftSelected(e.selected, "zone", e.drafts[1]), true);
  assert.equal(isDraftSelected(e.selected, "zone", e.drafts[0]), false);
  const handles = renderEditableHandles(e);
  assert.equal((handles.match(/data-point-index=/g) ?? []).length, 3);
  assert.equal((handles.match(/data-insert-after=/g) ?? []).length, 3);
  // Tab goes round the outline: corner 1, its +, corner 2, its +, ...
  assert.deepEqual(
    [...handles.matchAll(/data-(point-index|insert-after)="(\d)"/g)].map(
      ([, kind, index]) => `${kind === "point-index" ? "corner" : "+"}${index}`,
    ),
    ["corner0", "+0", "corner1", "+1", "corner2", "+2"],
  );
  assert.match(renderSavedSelection(e), /New zone 3<\/b> \(unsaved\)/);
  // Its name is changed in the list of unsaved ones, not here.
  assert.doesNotMatch(renderSavedSelection(e), /data-selected-name/);
  assert.equal(renameSelected(e, "Other"), false);
});

test("MovingAnUnsavedCornerChangesTheUnsavedZoneOnly", () => {
  const e = withDrafts();
  selectDraftShape(e, "zone", 0);
  assert.equal(moveSelectedPoint(e, 2, { x: 0.6, y: 1 }), true);
  assert.deepEqual(e.drafts[0].polygon[2], { x: 0.6, y: 1 });
  assert.deepEqual(e.drafts[0].polygon[0], { x: 0.5, y: 0.5 });
  // Nothing saved changes, so it stays a draft and not a geometry edit.
  assert.equal(hasGeometryEdits(e), false);
  assert.deepEqual(e.zones[0].polygon[0], { x: 0.1, y: 0.1 });
  assert.equal(hasUnsavedChanges(e), true);
  // Off the image is refused.
  assert.equal(moveSelectedPoint(e, 0, { x: 1.2, y: 0.5 }), false);
});

test("AnUnsavedLinesEndCanBeMoved", () => {
  const e = withDrafts();
  assert.equal(selectDraftShape(e, "line", 0), true);
  assert.equal(moveSelectedPoint(e, 1, { x: 0.8, y: 0.2 }), true);
  assert.deepEqual(e.lineDrafts[0].points[1], { x: 0.8, y: 0.2 });
  // A line has no corners to add or remove.
  assert.equal(insertSelectedCorner(e, 0), -1);
  assert.equal(removeSelectedCorner(e, 0), false);
  assert.doesNotMatch(renderEditableHandles(e), /data-insert-after/);
});

test("UnsavedShapesAreNotSelectedWhileDrawingSavingOrOutsideEditMode", () => {
  for (const change of [
    { editing: false },
    { saving: true },
    { suggesting: true },
    { draft: { kind: "zone", points: [] } },
    { drag: { index: 0 } },
  ]) {
    const e = { ...withDrafts(), ...change };
    assert.equal(selectDraftShape(e, "zone", 0), false);
  }
  const e = withDrafts();
  assert.equal(selectDraftShape(e, "zone", 5), false);
  assert.equal(selectDraftShape(e, "other", 0), false);
});

test("RemovingAnUnsavedZoneKeepsTheSelectionOfAnother", () => {
  const e = withDrafts();
  const second = e.drafts[1];
  selectDraftShape(e, "zone", 1);
  assert.equal(removeDraftShape(e, "zone", 0), true);
  assert.deepEqual(e.drafts, [second]);
  // The selection follows the zone, now first in the list.
  assert.equal(selectedShape(e), second);

  assert.equal(removeDraftShape(e, "zone", 0), true);
  assert.equal(e.selected, null);
  assert.equal(removeDraftShape(e, "zone", 0), false);
});

test("ASavedOrRemovedUnsavedZoneIsNoLongerSelected", () => {
  const e = withDrafts();
  selectDraftShape(e, "zone", 0);
  // As Save changes does once the zones are saved.
  e.drafts = [];
  dropStaleSelection(e);
  assert.equal(e.selected, null);
  // A saved selection that is still there stays.
  selectSavedShape(e, "zone", "zone-a");
  dropStaleSelection(e);
  assert.deepEqual(e.selected, { type: "zone", id: "zone-a" });
});

test("ACornerIsAddedInTheMiddleOfAnEdge", () => {
  const e = withDrafts();
  selectDraftShape(e, "zone", 0);
  assert.equal(insertSelectedCorner(e, 0), 1);
  assert.deepEqual(e.drafts[0].polygon[1], { x: 0.6, y: 0.5 });
  // The edge from the last corner back to the first.
  assert.equal(insertSelectedCorner(e, 3), 4);
  assert.deepEqual(e.drafts[0].polygon[4], { x: 0.6, y: 0.7 });
  assert.equal(e.drafts[0].polygon.length, 5);
  assert.equal(insertSelectedCorner(e, 9), -1);
});

test("ACornerCanBeAddedToASavedZoneAsAnEdit", () => {
  const e = editor();
  selectSavedShape(e, "zone", "zone-a");
  assert.equal(insertSelectedCorner(e, 2), 3);
  assert.equal(e.zones[0].polygon.length, 3);
  assert.equal(e.zoneEdits["zone-a"].polygon.length, 4);
  assert.equal(hasGeometryEdits(e), true);
  // Removing it again leaves the zone as saved.
  assert.equal(removeSelectedCorner(e, 3), true);
  assert.equal(hasGeometryEdits(e), false);
});

test("AZoneKeepsThreeCornersAndAtMostTheMaximum", () => {
  const e = withDrafts();
  selectDraftShape(e, "zone", 0);
  assert.equal(removeSelectedCorner(e, 0), false);
  insertSelectedCorner(e, 0);
  assert.equal(removeSelectedCorner(e, 0), true);
  assert.deepEqual(e.drafts[0].polygon[0], { x: 0.6, y: 0.5 });
  assert.equal(e.drafts[0].polygon.length, 3);

  e.drafts[0].polygon = Array.from({ length: MAX_ZONE_CORNERS }, (_, i) => ({
    x: 0.5 + 0.4 * Math.cos((2 * Math.PI * i) / MAX_ZONE_CORNERS),
    y: 0.5 + 0.4 * Math.sin((2 * Math.PI * i) / MAX_ZONE_CORNERS),
  }));
  assert.equal(insertSelectedCorner(e, 0), -1);
  assert.doesNotMatch(renderEditableHandles(e), /data-insert-after/);
});

test("Coordinates by a point near the bottom-right corner go above and to the left", () => {
  const e = {
    editing: true,
    camera: { snapshot_url: "/snapshot.jpg" },
    selected: { type: "line", id: "corner" },
    zones: [],
    lines: [
      {
        line_id: "corner",
        name: "Corner",
        points: [
          { x: 0, y: 0 },
          { x: 1, y: 1 },
        ],
      },
    ],
    zoneEdits: {},
    lineEdits: {},
  };

  const html = renderEditableHandles(e);

  assert.match(
    html,
    /<button type="button" class="zone-point-coordinate" [^>]*>\[0\.000, 0\.000\]<\/button>/,
  );
  assert.match(
    html,
    /<button type="button" class="zone-point-coordinate is-left is-above" [^>]*>\[1\.000, 1\.000\]<\/button>/,
  );
});

// Typing a point's coordinates.
test("TestU3_27_04_TypedCoordinatesGoFromZeroToOne", () => {
  assert.equal(typedCoordinate("0"), 0);
  assert.equal(typedCoordinate("1"), 1);
  assert.equal(typedCoordinate(" 0.25 "), 0.25);
  assert.equal(typedCoordinate("0,5"), 0.5);
  assert.equal(typedCoordinate(".5"), 0.5);
  assert.equal(typedCoordinate("0.123456"), 0.1235);
  for (const wrong of ["", " ", "1.01", "-0.1", "2", "abc", "0.5x", "1e-1"])
    assert.equal(typedCoordinate(wrong), null, wrong);
});

test("TestU3_27_13_TypedCoordinatesMoveTheSelectedPoint", () => {
  const e = editor();
  selectSavedShape(e, "zone", "zone-a");
  assert.equal(startTypingPoint(e, 1), true);
  assert.match(
    renderEditableHandles(e),
    /<span class="zone-point-coordinate zone-coordinate-fields" role="group" data-coordinate-fields="1"[^>]*>\[<input [^>]*data-coordinate-axis="x"[^>]*value="0\.800"[^>]*\/>, <input [^>]*data-coordinate-axis="y"[^>]*value="0\.100"[^>]*\/>\]<\/span>/,
  );
  // The other points keep their labels.
  assert.match(renderEditableHandles(e), /data-coordinate-index="0"/);
  assert.doesNotMatch(renderEditableHandles(e), /data-coordinate-index="1"/);

  assert.deepEqual(finishTypingPoint(e, "1", "0,5"), []);
  assert.deepEqual(editedItems(e, "zone")[0].polygon[1], { x: 1, y: 0.5 });
  assert.equal(e.typingPoint, null);
  assert.match(renderEditableHandles(e), /data-coordinate-index="1"/);
  assert.equal(e.zones[0].polygon[1].x, 0.8);
});

test("Wrong typed coordinates keep the point and say which are wrong", () => {
  const e = editor();
  selectSavedShape(e, "line", "line-a");
  startTypingPoint(e, 0);
  assert.deepEqual(finishTypingPoint(e, "1.5", "0.3"), ["x"]);
  assert.deepEqual(finishTypingPoint(e, "", "x"), ["x", "y"]);
  assert.deepEqual(editedItems(e, "line")[0].points[0], { x: 0.2, y: 0.2 });
  // Still typing until they are right, or stopped.
  assert.match(renderEditableHandles(e), /data-coordinate-fields="0"/);
  assert.equal(stopTypingPoint(e), true);
  assert.equal(stopTypingPoint(e), false);
  assert.deepEqual(editedItems(e, "line")[0].points[0], { x: 0.2, y: 0.2 });
});

test("Typed coordinates belong to the selection they were started on", () => {
  const e = editor();
  selectSavedShape(e, "zone", "zone-a");
  startTypingPoint(e, 0);
  selectSavedShape(e, "line", "line-a");
  assert.doesNotMatch(renderEditableHandles(e), /data-coordinate-fields/);
  assert.deepEqual(finishTypingPoint(e, "0.5", "0.5"), []);
  assert.deepEqual(editedItems(e, "line")[0].points[0], { x: 0.2, y: 0.2 });
  assert.deepEqual(editedItems(e, "zone")[0].polygon[0], { x: 0.1, y: 0.1 });
  // Nothing to type in without a selection, outside Edit mode or for a
  // point that is not there.
  e.selected = null;
  assert.equal(startTypingPoint(e, 0), false);
  selectSavedShape(e, "zone", "zone-a");
  assert.equal(startTypingPoint(e, 3), false);
  e.editing = false;
  assert.equal(startTypingPoint(e, 0), false);
});
