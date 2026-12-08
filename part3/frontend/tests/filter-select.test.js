// T3-18: the select filters' own scrolling dropdown.
import { afterEach, beforeEach, test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  enhanceFilterSelects,
  enhanceSelect,
  moveIndex,
  selectOptions,
  syncSelects,
} from "../js/filter-select.js";

const labels = [
  "All anomaly types",
  "Attribute change",
  "Bag handover",
  "Bag picked up",
  "Fast movement",
];

test("TestU3_18_02_ArrowsMoveThroughEveryOption", () => {
  assert.equal(moveIndex("ArrowDown", 0, labels), 1);
  assert.equal(moveIndex("ArrowDown", 4, labels), 4);
  assert.equal(moveIndex("ArrowUp", 0, labels), 0);
  assert.equal(moveIndex("End", 0, labels), 4);
  assert.equal(moveIndex("Home", 3, labels), 0);
  assert.equal(moveIndex("PageDown", 1, labels), 4);
});

test("Typing a letter steps through the options starting with it", () => {
  assert.equal(moveIndex("b", 0, labels), 2);
  assert.equal(moveIndex("b", 2, labels), 3);
  // Past the last one it starts over.
  assert.equal(moveIndex("B", 3, labels), 2);
  assert.equal(moveIndex("z", 0, labels), null);
  assert.equal(moveIndex("Shift", 0, labels), null);
  assert.equal(moveIndex("ArrowDown", 0, []), null);
});

test("TestU3_18_03_TheDropdownShowsTheSelectsOptions", () => {
  const select = {
    options: [
      { value: "", textContent: "All cameras" },
      { value: "cam-1", textContent: "Entrance camera" },
    ],
  };
  assert.deepEqual(selectOptions(select), [
    { value: "", label: "All cameras" },
    { value: "cam-1", label: "Entrance camera" },
  ]);
  // With no dropdowns on the page, syncing does nothing.
  assert.doesNotThrow(syncSelects);
});

test("TestU3_18_01_TheListFitsOnTheScreenAndScrolls", () => {
  const css = readFileSync(
    new URL("../css/event-log.css", import.meta.url),
    "utf8",
  );
  const rule = css.match(/\.filter-select-list \{[^}]*\}/)[0];
  assert.match(rule, /max-height: min\(320px, 50vh\)/);
  assert.match(rule, /overflow-y: auto/);
});

test("TestU3_18_04_EveryFilterPageUsesTheDropdown", () => {
  const selects = [cameraSelect(), cameraSelect()];
  let asked;
  enhanceFilterSelects({
    querySelectorAll: (selector) => {
      asked = selector;
      return selects;
    },
  });
  assert.equal(asked, ".filter-group select:not([hidden])");
  for (const select of selects) {
    assert.equal(select.hidden, true);
    assert.equal(nextOf(select).className, "filter-select");
  }

  const main = readFileSync(new URL("../js/main.js", import.meta.url), "utf8");
  assert.match(main, /enhanceFilterSelects\(\);/);
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  // Internal anomaly filters must not become visible dropdowns.
  for (const id of ["eventLogAnomalyType", "savedAnomalyType"]) {
    assert.match(html, new RegExp(`<select id="${id}" hidden>`));
  }
  // The selects it enhances are in the filter groups of all three pages.
  for (const id of ["eventLogCamera", "savedCamera", "baselineCamera"]) {
    const before = html.slice(0, html.indexOf(`id="${id}"`));
    assert.ok(
      before.lastIndexOf('class="filter-group"') >
        before.lastIndexOf("</section>"),
      `${id} is in a filter group`,
    );
  }
});

// ------------------------------------------------------------------
// The dropdown itself, in a small fake DOM
// ------------------------------------------------------------------

class FakeNode {
  constructor(tagName) {
    this.tagName = tagName;
    this.children = [];
    this.parent = null;
    this.attributes = {};
    this.dataset = {};
    this.listeners = {};
    this.classes = new Set();
    this.classList = {
      toggle: (name, on) =>
        on ? this.classes.add(name) : this.classes.delete(name),
    };
    this.hidden = false;
    this.textContent = "";
  }

  setAttribute(name, value) {
    this.attributes[name] = String(value);
  }

  getAttribute(name) {
    return this.attributes[name] ?? null;
  }

  removeAttribute(name) {
    delete this.attributes[name];
  }

  append(...nodes) {
    for (const node of nodes) {
      node.parent = this;
      this.children.push(node);
    }
  }

  replaceChildren(...nodes) {
    this.children = [];
    this.append(...nodes);
  }

  after(node) {
    const siblings = this.parent.children;
    node.parent = this.parent;
    siblings.splice(siblings.indexOf(this) + 1, 0, node);
  }

  matches(selector) {
    return selector === '[role="option"]'
      ? this.attributes.role === "option"
      : this.tagName === selector;
  }

  descendants() {
    return this.children.flatMap((child) => [child, ...child.descendants()]);
  }

  querySelectorAll(selector) {
    return this.descendants().filter((node) => node.matches(selector));
  }

  querySelector(selector) {
    return this.querySelectorAll(selector)[0] ?? null;
  }

  closest(selector) {
    for (let node = this; node; node = node.parent) {
      if (node.matches(selector)) return node;
    }
    return null;
  }

  contains(other) {
    for (let node = other; node; node = node.parent) {
      if (node === this) return true;
    }
    return false;
  }

  focus() {
    globalThis.document.activeElement = this;
  }

  addEventListener(type, listener) {
    (this.listeners[type] ??= []).push(listener);
  }

  dispatchEvent(event) {
    for (const listener of this.listeners[event.type] ?? []) listener(event);
  }
}

class FakeSelect extends FakeNode {
  constructor() {
    super("select");
    this.value = "";
  }

  get options() {
    return this.children;
  }
}

let observers;

beforeEach(() => {
  observers = [];
  globalThis.document = {
    activeElement: null,
    createElement: (tagName) => new FakeNode(tagName),
    addEventListener() {},
  };
  globalThis.MutationObserver = class {
    constructor(callback) {
      this.callback = callback;
      observers.push(this);
    }

    observe(target) {
      this.target = target;
    }
  };
});

afterEach(() => {
  delete globalThis.document;
  delete globalThis.MutationObserver;
});

function option(value, label) {
  const node = new FakeNode("option");
  node.value = value;
  node.textContent = label;
  return node;
}

// <label><span>Camera</span><select>…</select></label>
function cameraSelect() {
  const label = new FakeNode("label");
  const name = new FakeNode("span");
  name.textContent = "Camera";
  const select = new FakeSelect();
  select.append(
    option("", "All cameras"),
    option("cam-1", "Entrance camera"),
    option("cam-2", "Exit camera"),
  );
  label.append(name, select);
  return select;
}

// Replaces a select's options, as a page does when it narrows them.
function refill(select, options) {
  select.replaceChildren(...options);
  for (const observer of observers) {
    if (observer.target === select) observer.callback();
  }
}

const nextOf = (node) =>
  node.parent.children[node.parent.children.indexOf(node) + 1];

function dropdown() {
  const select = cameraSelect();
  const changes = [];
  select.addEventListener("change", () => changes.push(select.value));
  enhanceSelect(select);
  const box = nextOf(select);
  const [button, list] = box.children;
  const items = () => list.querySelectorAll('[role="option"]');
  const key = (target, name) =>
    target.dispatchEvent({
      type: "keydown",
      key: name,
      preventDefault() {},
      stopPropagation() {},
    });
  const click = (target) =>
    (target.closest('[role="option"]') ? list : target).dispatchEvent({
      type: "click",
      target,
    });
  // A mouse click on the button as Safari and Firefox on macOS do it: the
  // button does not take focus, so unless mouse-down is prevented, focus
  // leaves the dropdown for nowhere before the click.
  const clickLikeSafari = (target) => {
    let prevented = false;
    target.dispatchEvent({
      type: "mousedown",
      target,
      preventDefault: () => (prevented = true),
    });
    if (!prevented && box.contains(globalThis.document.activeElement)) {
      globalThis.document.activeElement = null;
      box.dispatchEvent({ type: "focusout", relatedTarget: null });
    }
    click(target);
  };
  return { select, changes, button, list, items, key, click, clickLikeSafari };
}

test("TestU3_18_03_ChoosingAnOptionSetsTheFilterAndFiresChange", () => {
  const { select, changes, button, list, items, click } = dropdown();
  assert.equal(select.hidden, true);
  assert.equal(button.querySelector("span").textContent, "All cameras");

  click(button);
  assert.equal(list.hidden, false);
  assert.equal(button.getAttribute("aria-expanded"), "true");
  click(items()[2]);

  assert.equal(select.value, "cam-2");
  assert.deepEqual(changes, ["cam-2"]);
  assert.equal(list.hidden, true);
  assert.equal(button.querySelector("span").textContent, "Exit camera");
  assert.equal(items()[2].getAttribute("aria-selected"), "true");
  assert.equal(globalThis.document.activeElement, button);
});

test("A second click on the button closes the list, also in Safari", () => {
  const { select, changes, button, list, clickLikeSafari } = dropdown();

  clickLikeSafari(button);
  assert.equal(list.hidden, false);
  assert.equal(globalThis.document.activeElement, list);

  clickLikeSafari(button);
  assert.equal(list.hidden, true);
  assert.equal(button.getAttribute("aria-expanded"), "false");
  assert.equal(globalThis.document.activeElement, button);
  assert.equal(select.value, "");
  assert.deepEqual(changes, []);

  // A third click opens it again.
  clickLikeSafari(button);
  assert.equal(list.hidden, false);
});

test("Mouse-down on the button is left to the browser while the list is closed", () => {
  const { button, list, click } = dropdown();
  const mouseDown = () => {
    let prevented = false;
    button.dispatchEvent({
      type: "mousedown",
      target: button,
      preventDefault: () => (prevented = true),
    });
    return prevented;
  };

  // Closed: the browser may focus the button, so no focus ring follows.
  assert.equal(list.hidden, true);
  assert.equal(mouseDown(), false);

  // Open: focus stays in the list until the click closes it.
  click(button);
  assert.equal(list.hidden, false);
  assert.equal(mouseDown(), true);
});

test("TestU3_18_03_TheArrowKeysAndEnterChooseAnOption", () => {
  const { select, changes, button, list, key } = dropdown();

  key(button, "ArrowDown");
  assert.equal(list.hidden, false);
  key(list, "ArrowDown");
  key(list, "Enter");

  assert.equal(select.value, "cam-1");
  assert.deepEqual(changes, ["cam-1"]);
  assert.equal(list.hidden, true);
});

test("TestU3_18_02_EscapeClosesTheListAndChangesNothing", () => {
  const { select, changes, button, list, key } = dropdown();

  key(button, "ArrowDown");
  key(list, "ArrowDown");
  key(list, "Escape");

  assert.equal(list.hidden, true);
  assert.equal(select.value, "");
  assert.deepEqual(changes, []);
  assert.equal(button.querySelector("span").textContent, "All cameras");
  assert.equal(globalThis.document.activeElement, button);
});

test("TestU3_18_04_NarrowedOptionsAreShownAfterARefill", () => {
  const { select, items } = dropdown();

  refill(select, [option("", "All cameras"), option("cam-3", "Hall camera")]);

  assert.deepEqual(
    items().map((item) => item.textContent),
    ["All cameras", "Hall camera"],
  );
});

test("TestU3_18_04_ClearAllShowsTheAllOptionAgain", () => {
  const { select, button, items, click } = dropdown();
  click(button);
  click(items()[1]);

  // Clear all sets the values in code and then syncs the dropdowns.
  select.value = "";
  syncSelects();

  assert.equal(button.querySelector("span").textContent, "All cameras");
  assert.equal(items()[0].getAttribute("aria-selected"), "true");
  assert.equal(items()[1].getAttribute("aria-selected"), "false");
});

test("Disabled filters cannot open or choose with mouse or keyboard", () => {
  const { select, changes, button, list, items, key, click } = dropdown();
  select.disabled = true;
  syncSelects();
  assert.equal(button.disabled, true);
  click(button);
  key(button, "ArrowDown");
  assert.equal(list.hidden, true);
  click(items()[1]);
  assert.equal(select.value, "");
  assert.deepEqual(changes, []);
  select.disabled = false;
  syncSelects();
  click(button);
  assert.equal(list.hidden, false);
  select.disabled = true;
  syncSelects();
  assert.equal(list.hidden, true);
});

test("The custom dropdown preserves the select's accessible description", () => {
  const select = cameraSelect();
  select.setAttribute("aria-describedby", "summaryContext");

  enhanceSelect(select);

  const [button] = nextOf(select).children;

  assert.equal(select.hidden, true);
  assert.equal(button.getAttribute("aria-describedby"), "summaryContext");
});

test("Both Type filters contain their accessible summary context", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");

  for (const prefix of ["saved", "eventLog"]) {
    const field = html.match(
      new RegExp(
        `<label class="field">\\s*<span>Type</span>\\s*` +
          `<select[^>]*id="${prefix}EventType"[^>]*>` +
          `[\\s\\S]*?</label>`,
      ),
    );

    assert.ok(field, `${prefix} Type field exists`);
    assert.match(
      field[0],
      new RegExp(`aria-describedby="${prefix}AnomalyContext"`),
    );
    assert.match(
      field[0],
      new RegExp(`<small[^>]*id="${prefix}AnomalyContext"[^>]*hidden`),
    );
  }
});
