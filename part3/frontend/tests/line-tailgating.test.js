// T3-32: choosing whether a line detects tailgating, while it is drawn
// and when a saved line is edited.
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  finishDraft,
  renderDraftList,
  renderDrawPanel,
  setDraftTailgating,
  startDraft,
} from "../js/zone-drawing.js";
import {
  editedItems,
  renderSavedSelection,
  selectSavedShape,
  setSelectedTailgating,
} from "../js/zone-editing.js";
import { renderSavedGeometry } from "../js/zones-lines.js";

const start = { x: 0.2, y: 0.4 };
const end = { x: 0.6, y: 0.8 };

const gate = {
  line_id: "line-1",
  name: "Gate",
  channel_id: "1",
  points: [start, end],
  tailgating_enabled: false,
};

function editor() {
  return {
    camera: { camera_id: "camera-uuid", zone_count: 0, line_count: 1 },
    editing: true,
    drafts: [],
    lineDrafts: [],
    zones: [
      {
        zone_id: "zone-1",
        name: "Hall",
        channel_id: "1",
        polygon: [start, end, { x: 0.2, y: 0.8 }],
      },
    ],
    lines: [structuredClone(gate)],
    zoneEdits: {},
    lineEdits: {},
    selected: null,
  };
}

test("TestU3_32_01_TheLineBeingDrawnCanDetectTailgating", () => {
  const e = editor();
  startDraft(e, "line");
  assert.match(
    renderDrawPanel(e.draft),
    /<label class="zone-check"><input type="checkbox" id="zoneDraftTailgating" data-draft-tailgating \/> Detect tailgating<\/label>/,
  );
  // A zone has no such setting.
  const zone = editor();
  startDraft(zone, "zone");
  assert.doesNotMatch(renderDrawPanel(zone.draft), /tailgating/i);

  e.draft.tailgating_enabled = true;
  assert.match(renderDrawPanel(e.draft), /data-draft-tailgating checked/);
  e.draft.points = [start, end];
  assert.equal(finishDraft(e), true);
  assert.equal(e.lineDrafts[0].tailgating_enabled, true);
});

test("TestU3_32_01_AnUnsavedLineCanBeTurnedOnInTheList", () => {
  const e = editor();
  e.lineDrafts.push({
    name: "Exit",
    points: [start, end],
    tailgating_enabled: false,
  });
  assert.match(
    renderDraftList(e),
    /<input type="checkbox" data-draft-tailgating-index="0" aria-label="Detect tailgating on unsaved line 1" \/>/,
  );
  assert.equal(setDraftTailgating(e, 0, true), true);
  assert.match(renderDraftList(e), /data-draft-tailgating-index="0" checked/);
  assert.equal(setDraftTailgating(e, 3, true), false);
});

test("TestU3_32_01_ASavedLineCanBeTurnedOnAndOffAgain", () => {
  const e = editor();
  assert.equal(selectSavedShape(e, "line", "line-1"), true);
  assert.match(
    renderSavedSelection(e),
    /<input type="checkbox" id="selectedShapeTailgating" data-selected-tailgating \/> Detect tailgating/,
  );

  assert.equal(setSelectedTailgating(e, true), true);
  // An unsaved change of the line, shown checked.
  assert.equal(editedItems(e, "line")[0].tailgating_enabled, true);
  assert.deepEqual(Object.keys(e.lineEdits), ["line-1"]);
  assert.match(renderSavedSelection(e), /data-selected-tailgating checked/);

  // Back as it was saved: nothing left to save.
  setSelectedTailgating(e, false);
  assert.deepEqual(e.lineEdits, {});

  // A zone has no tailgating setting.
  selectSavedShape(e, "zone", "zone-1");
  assert.equal(setSelectedTailgating(e, true), false);
  assert.doesNotMatch(renderSavedSelection(e), /tailgating/i);
});

test("TestU3_32_01_ASavedLineThatDetectsTailgatingSaysSo", () => {
  const html = renderSavedGeometry(
    [],
    [
      { ...gate, tailgating_enabled: true },
      { ...gate, line_id: "line-2", name: "Exit" },
    ],
  );
  assert.match(html, />Gate · Tailgating<\/span>/);
  assert.match(html, />Exit<\/span>/);
});
