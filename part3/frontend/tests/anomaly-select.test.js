import { test } from "node:test";
import assert from "node:assert/strict";
import { onAnomalySelect, selectedAnomalyId } from "../js/anomaly-select.js";

const ID = "00000000-0000-0000-0000-000000000401";

// An event whose target is inside an item with this anomaly ID, and
// optionally inside a button in that item.
function itemEvent(type, anomalyId, { key, inButton = false } = {}) {
  const item = anomalyId ? { dataset: { anomalyId } } : null;
  return {
    type,
    key,
    target: {
      closest: (selector) =>
        selector === "button" ? (inButton ? {} : null) : item,
    },
    preventDefault() {
      this.prevented = true;
    },
  };
}

function fakeContainer() {
  return {
    addEventListener(type, listener) {
      this[type] = listener;
    },
  };
}

test("TestU3_02_01_ClickOrEnterOnRowSelectsItsAnomaly", () => {
  assert.equal(selectedAnomalyId(itemEvent("click", ID)), ID);
  assert.equal(
    selectedAnomalyId(itemEvent("keydown", ID, { key: "Enter" })),
    ID,
  );
  assert.equal(selectedAnomalyId(itemEvent("keydown", ID, { key: " " })), ID);
});

test("selectedAnomalyId ignores other keys and clicks outside items", () => {
  assert.equal(
    selectedAnomalyId(itemEvent("keydown", ID, { key: "Tab" })),
    null,
  );
  assert.equal(selectedAnomalyId(itemEvent("click", null)), null);
});

test("selectedAnomalyId ignores clicks on a button inside the item", () => {
  assert.equal(
    selectedAnomalyId(itemEvent("click", ID, { inButton: true })),
    null,
  );
});

test("onAnomalySelect calls onSelect for selected items only", () => {
  const container = fakeContainer();
  const selected = [];
  onAnomalySelect(container, (id) => selected.push(id));

  container.click(itemEvent("click", ID));
  const space = itemEvent("keydown", ID, { key: " " });
  container.keydown(space);
  container.click(itemEvent("click", null));

  assert.deepEqual(selected, [ID, ID]);
  assert.equal(space.prevented, true);
});
