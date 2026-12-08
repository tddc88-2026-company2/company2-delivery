import { readFileSync } from "node:fs";
import { afterEach, test } from "node:test";
import { URL } from "node:url";
import { setImmediate } from "node:timers";
import assert from "node:assert/strict";
import { initRouter, setCameraIdInUrl } from "../js/router.js";
import {
  editedItems,
  moveSelectedPoint,
  renameSelected,
  selectedShape,
  selectSavedShape,
  setSelectedTailgating,
} from "../js/zone-editing.js";
import {
  confirmLeaveZonesLines,
  confirmRemoveZoneLine,
  DOUBLE_PRESS_MS,
  initZonesLines,
  LEAVE_MESSAGE,
  loadZonesLines,
  renderEditBar,
  renderEditTools,
  renderSelectedCamera,
  resetZonesLines,
  saveZonesLines,
  suggestZones,
  zoneEditor,
} from "../js/zones-lines.js";

const cameras = [
  {
    id: "camera1",
    camera_id: "database-uuid",
    name: "Entrance",
    location: "Door",
    status: "online",
    snapshot_url: "/snapshot1",
    zone_count: 2,
    line_count: 1,
  },
  {
    id: "camera2",
    camera_id: null,
    name: "Exit",
    location: "Gate",
    status: "online",
    snapshot_url: "/snapshot2",
  },
];

const tick = () => new Promise((resolve) => setImmediate(resolve));

function removalDialog() {
  const elements = new Map();
  const listeners = new Map();

  const dialog = {
    open: false,
    returnValue: "",
    querySelector(selector) {
      if (!elements.has(selector)) {
        elements.set(selector, { textContent: "" });
      }
      return elements.get(selector);
    },
    addEventListener(type, listener) {
      listeners.set(type, listener);
    },
    removeEventListener(type, listener) {
      if (listeners.get(type) === listener) {
        listeners.delete(type);
      }
    },
    showModal() {
      this.open = true;
    },
    close(value = "") {
      this.returnValue = value;
      this.open = false;
      listeners.get("close")?.();
    },
  };

  return dialog;
}

// A grid whose edit bar can be queried, and a window that records confirms.
// Its history keeps each entry's state and moves with go() like a browser.
function fixture(url = "/zones-lines?camera=camera1", answer = false) {
  const entries = [{ url, state: null }];
  let index = 0;
  const listeners = {};
  const confirms = [];
  const win = {
    location: {},
    history: {
      get state() {
        return entries[index].state;
      },
      pushState(state, _title, next) {
        entries.splice(++index, entries.length, { url: next, state });
        update(next);
      },
      replaceState(state, _title, next) {
        entries[index] = { url: next, state };
        update(next);
      },
      go(delta) {
        index += delta;
        update(entries[index].url);
        listeners.popstate();
      },
    },
    addEventListener(type, fn) {
      listeners[type] = fn;
    },
    confirm(message) {
      confirms.push(message);
      return answer;
    },
  };
  function update(next) {
    const parsed = new URL(next, "http://localhost");
    win.location = parsed;
  }
  update(url);
  const focused = [];
  // The parts of the camera view that editing redraws, and the snapshot,
  // shown 800 × 450 at (100, 50) on the page.
  const region = () => ({
    innerHTML: "",
    textContent: "",
    hidden: true,
    className: "",
  });
  const regions = {
    ".zone-edit-bar": region(),
    ".zone-camera-counts": region(),
    ".zone-toolbar": region(),
    ".zone-caption": region(),
    ".zone-overlay": region(),
    ".zone-draw-panel": region(),
    ".zone-draft-list": region(),
    ".zone-save-message": region(),
    ".zone-saved-lists": region(),
    ".zone-saved-geometry": region(),
    ".zone-edit-selection": region(),
    ".zone-edit-handles": region(),
    ".zone-load-errors": region(),
  };
  regions[".zone-saved-shapes"] = regions[".zone-saved-geometry"];
  const bar = regions[".zone-edit-bar"];
  const image = {
    getBoundingClientRect: () => ({
      left: 100,
      top: 50,
      width: 800,
      height: 450,
    }),
  };
  const pointer = { textContent: "–" };
  let shown = null;
  // A control's name for f.focused: its data-zone-action, or "name".
  function control(selector, within) {
    const action = selector.match(/data-zone-action="([^"]*)"/)?.[1];
    const html = action ? `data-zone-action="${action}"` : "data-zone-name";
    return within.some((r) => r?.innerHTML.includes(html))
      ? { focus: () => focused.push(action ?? "name") }
      : null;
  }
  const docHandlers = {};
  const handlers = {};
  const dialog = removalDialog();
  // The discard dialog works like the removal dialog.
  const discardDialog = removalDialog();
  const grid = {
    innerHTML: "",
    ownerDocument: {
      activeElement: {},
      getElementById(id) {
        if (id === "discardZonesLinesDialog") return discardDialog;
        return id === "removeZoneLineDialog" ? dialog : null;
      },
      addEventListener(type, fn) {
        docHandlers[type] = fn;
      },
    },
    classList: { toggle() {} },
    querySelector(selector) {
      if (!this.innerHTML.includes('class="zone-edit-bar"')) return null;
      if (shown !== this.innerHTML) {
        shown = this.innerHTML;
        for (const r of Object.values(regions)) Object.assign(r, region());
        bar.innerHTML = this.innerHTML.match(
          /<div class="zone-edit-bar">([\s\S]*?)<\/div>\s*<div class="zone-camera-workspace">/,
        )[1];
        regions[".zone-load-errors"].innerHTML =
          this.innerHTML.match(
            /<div class="zone-load-errors">([\s\S]*?)<\/div>/,
          )?.[1] ?? "";
      }
      if (selector in regions) return regions[selector];
      if (selector === ".zone-camera-frame img")
        return this.innerHTML.includes("<img") ? image : null;
      if (selector === "[data-zone-pointer]")
        return regions[".zone-caption"].innerHTML.includes("data-zone-pointer")
          ? pointer
          : null;
      if (selector === '.zone-saved-lists button[aria-pressed="true"]') {
        const id = regions[".zone-saved-lists"].innerHTML.match(
          /data-(?:zone|line)-id="([^"]+)" aria-pressed="true"/,
        )?.[1];
        return id && { focus: () => focused.push(id) };
      }
      const [, prefix] = selector.match(/^(\.[\w-]+) /) ?? [];
      return control(
        selector,
        prefix ? [regions[prefix]] : Object.values(regions),
      );
    },
    querySelectorAll(selector) {
      if (
        !selector.includes(".zone-saved-geometry") &&
        !selector.includes(".zone-saved-lists")
      )
        return [];
      const nodes = [];
      for (const regionName of [".zone-saved-geometry", ".zone-saved-lists"]) {
        const region = regions[regionName];
        for (const match of region.innerHTML.matchAll(
          /<(?:polygon|line|button)\b[^>]*data-(?:zone|line)-id="[^"]+"[^>]*>/g,
        )) {
          const tag = match[0];
          const type = tag.includes("data-zone-id=") ? "zone" : "line";
          const id = tag.match(new RegExp(`data-${type}-id="([^"]+)"`))?.[1];
          if (!id) continue;
          nodes.push({
            hasAttribute(name) {
              return name === `data-${type}-id`;
            },
            getAttribute(name) {
              return name === `data-${type}-id` ? id : null;
            },
            matches(name) {
              return name === "button" && tag.startsWith("<button");
            },
            setAttribute(name, value) {
              region.innerHTML = region.innerHTML.replace(
                new RegExp(
                  `(<(?:polygon|line|button)\\b[^>]*data-${type}-id="${id}"[^>]*)(>)`,
                ),
                (whole, start, end) => {
                  const attr = new RegExp(` ${name}="[^"]*"`);
                  return (
                    (attr.test(start)
                      ? start.replace(attr, ` ${name}="${value}"`)
                      : start + ` ${name}="${value}"`) + end
                  );
                },
              );
            },
            removeAttribute(name) {
              region.innerHTML = region.innerHTML.replace(
                new RegExp(
                  `(<(?:polygon|line|button)\\b[^>]*data-${type}-id="${id}"[^>]*)(>)`,
                ),
                (_whole, start, end) =>
                  start.replace(new RegExp(` ${name}="[^"]*"`), "") + end,
              );
            },
          });
        }
      }
      return nodes;
    },
    addEventListener(type, fn) {
      handlers[type] = fn;
    },
  };
  function press(action, data = {}) {
    return handlers.click({
      target: {
        closest: (selector) =>
          selector.startsWith("button")
            ? { dataset: { zoneAction: action, ...data } }
            : null,
      },
      button: 0,
      preventDefault() {},
    });
  }
  function allCameras() {
    let prevented = false;
    handlers.click({
      target: {
        closest: (selector) =>
          selector.startsWith("button")
            ? null
            : { dataset: {}, hasAttribute: () => true },
      },
      button: 0,
      preventDefault() {
        prevented = true;
      },
    });
    return prevented;
  }
  return {
    win,
    grid,
    bar,
    listeners,
    dialog,
    discardDialog,
    // Discard, confirmed in its dialog when there is something to lose.
    async discard() {
      press("discard");
      if (discardDialog.open) discardDialog.close("confirm");
      await tick();
    },
    confirms,
    focused,
    press,
    remove(type, id) {
      return handlers.click({
        target: {
          closest: (selector) =>
            selector === "button[data-zone-action]"
              ? { dataset: { zoneAction: `remove-${type}`, itemId: id } }
              : null,
        },
        button: 0,
        preventDefault() {},
      });
    },
    select(type, id) {
      handlers.click({
        target: {
          closest: (selector) =>
            selector === "[data-zone-id], [data-line-id]"
              ? { dataset: { [`${type}Id`]: id } }
              : null,
        },
      });
    },
    allCameras,
    urls: () => entries.map((entry) => entry.url),
    at: () => entries[index].url,
    answer(value) {
      answer = value;
    },
    go: (delta) => win.history.go(delta),
    regions,
    pointer,
    image,
    handlers,
    // A click at (x, y) on the page, over the snapshot's layer.
    clickImage(x, y) {
      handlers.click({
        target: {
          closest: (selector) => (selector === ".zone-overlay" ? {} : null),
        },
        button: 0,
        clientX: x,
        clientY: y,
        preventDefault() {},
      });
    },
    move(x, y) {
      handlers.pointermove({ clientX: x, clientY: y });
    },
    key(key, target) {
      let prevented = false;
      docHandlers.keydown({
        key,
        target,
        preventDefault() {
          prevented = true;
        },
      });
      return prevented;
    },
    typeName(value) {
      handlers.input({
        target: { value, matches: (s) => s === "[data-zone-name]" },
      });
    },
  };
}

// No saved zones, so the overlay holds only what is drawn.
const noSavedZones = async (path) => (path === "/cameras" ? cameras : []);

async function openCamera(f) {
  initZonesLines(f.grid, noSavedZones, f.win);
  await loadZonesLines(f.grid, noSavedZones, f.win);
}

test("TestU3_14_11_DrawZoneIsNotAvailableOutsideEditMode", async () => {
  const f = fixture();
  await openCamera(f);
  assert.match(
    f.grid.innerHTML,
    /<button type="button" class="control zone-primary" data-zone-action="edit">Edit zones &amp; lines<\/button>/,
  );
  assert.doesNotMatch(f.grid.innerHTML, /Draw zone|Discard|Save changes/);
  assert.equal(zoneEditor(f.grid).editing, false);
});

test("TestU3_14_11_CamerasWithoutCameraIDCannotBeEdited", () => {
  const html = renderSelectedCamera(cameras[1]);
  assert.match(html, /class="zone-edit-note"/);
  assert.match(html, /cannot be edited/);
  assert.doesNotMatch(html, /<button|Draw zone/);
});

test("TestU3_14_12_EditTurnsOnEditModeWithDrawZoneDiscardAndSave", async () => {
  const f = fixture();
  await openCamera(f);
  const page = f.grid.innerHTML;
  f.press("edit");
  assert.equal(zoneEditor(f.grid).editing, true);
  const toolbar = f.regions[".zone-toolbar"];
  assert.equal(toolbar.hidden, false);
  assert.match(toolbar.innerHTML, /role="toolbar" aria-label="Edit tools"/);
  assert.match(
    toolbar.innerHTML,
    /data-zone-action="draw-zone" aria-pressed="false">\+ Draw zone</,
  );
  assert.match(
    toolbar.innerHTML,
    /Draw a new zone or line on the camera image/,
  );
  assert.equal(f.regions[".zone-caption"].hidden, false);
  assert.match(f.bar.innerHTML, /role="status">No changes yet</);
  // Without changes the button only ends editing.
  assert.match(f.bar.innerHTML, /data-zone-action="discard">Done</);
  assert.match(
    f.bar.innerHTML,
    /data-zone-action="save" disabled>Save changes</,
  );
  assert.doesNotMatch(f.bar.innerHTML, /data-zone-action="edit"/);
  // Only the bar changes, so the snapshot is not loaded again.
  assert.equal(f.grid.innerHTML, page);
  assert.deepEqual(f.focused, ["draw-zone"]);
});

test("TestU3_14_12_DrawZoneIsPressedUntilSelectedAgain", async () => {
  const f = fixture();
  await openCamera(f);
  f.press("edit");
  f.press("draw-zone");
  assert.equal(zoneEditor(f.grid).tool, "draw-zone");
  const toolbar = f.regions[".zone-toolbar"];
  assert.match(
    toolbar.innerHTML,
    /data-zone-action="draw-zone" aria-pressed="true"/,
  );
  assert.match(toolbar.innerHTML, /Click each corner on the image/);
  assert.match(
    f.bar.innerHTML,
    /role="status">Drawing a zone\. Finish or cancel the drawing to save\.</,
  );
  f.press("draw-zone");
  assert.equal(zoneEditor(f.grid).tool, null);
  assert.match(
    toolbar.innerHTML,
    /data-zone-action="draw-zone" aria-pressed="false"/,
  );
  // Starting a zone focuses its name; stopping returns to Draw zone.
  assert.deepEqual(f.focused, ["draw-zone", "name", "draw-zone"]);
});

test("TestU3_14_12_SaveChangesIsEnabledOnlyWithUnsavedChanges", () => {
  const editor = { editing: true, tool: null, drafts: [], lineDrafts: [] };
  assert.match(
    renderEditBar(cameras[0], editor),
    /data-zone-action="save" disabled/,
  );
  editor.drafts.push({ name: "Door" });
  assert.match(renderEditBar(cameras[0], editor), /data-zone-action="save">/);
});

test("TestU3_14_08_DiscardDropsUnsavedChangesAndLeavesEditMode", async () => {
  const f = fixture();
  await openCamera(f);
  f.press("edit");
  f.press("draw-zone");
  zoneEditor(f.grid).drafts.push({ name: "Door" });
  await f.discard();
  const editor = zoneEditor(f.grid);
  assert.equal(editor.editing, false);
  assert.equal(editor.tool, null);
  assert.deepEqual(editor.drafts, []);
  assert.match(f.bar.innerHTML, /data-zone-action="edit"/);
  assert.doesNotMatch(f.bar.innerHTML, /Draw zone|Save changes/);
  // The saved zones are kept, and only the page's own dialog asked.
  assert.match(f.grid.innerHTML, /2 zones · 1 line configured/);
  assert.deepEqual(f.confirms, []);
  assert.equal(f.focused.at(-1), "edit");
});

// Discard asks before it drops unsaved work.
for (const [what, change] of [
  ["an unsaved zone", (editor) => editor.drafts.push({ name: "Door" })],
  ["an unsaved line", (editor) => editor.lineDrafts.push({ name: "Gate" })],
  ["a removal", (editor) => editor.removed.zone.add("zone-123")],
  [
    "a drawing with a point",
    (editor) => {
      editor.tool = "draw-zone";
      editor.draft = { kind: "zone", name: "", points: [{ x: 0.1, y: 0.1 }] };
    },
  ],
]) {
  test(`Discard with ${what} asks first, and Keep editing changes nothing`, async () => {
    const f = fixture();
    await openCamera(f);
    f.press("edit");
    const editor = zoneEditor(f.grid);
    change(editor);
    const before = structuredClone({
      drafts: editor.drafts,
      lineDrafts: editor.lineDrafts,
      removed: [...editor.removed.zone],
      draft: editor.draft,
    });
    assert.match(
      renderEditBar(cameras[0], editor),
      /data-zone-action="discard">Discard</,
    );

    f.press("discard");

    assert.equal(f.discardDialog.open, true);
    assert.equal(editor.editing, true);
    assert.equal(
      f.discardDialog.querySelector("[data-discard-message]").textContent,
      "Discard your unsaved changes to the zones and lines?",
    );
    assert.equal(
      f.discardDialog.querySelector("[data-discard-confirm]").textContent,
      "Discard changes",
    );
    assert.equal(
      f.discardDialog.querySelector("[data-discard-cancel]").textContent,
      "Keep editing",
    );

    // Keep editing, or Escape, which closes the dialog with no value.
    f.discardDialog.close("cancel");
    await tick();

    assert.equal(editor.editing, true);
    assert.deepEqual(
      structuredClone({
        drafts: editor.drafts,
        lineDrafts: editor.lineDrafts,
        removed: [...editor.removed.zone],
        draft: editor.draft,
      }),
      before,
    );
    assert.deepEqual(f.confirms, []);
  });
}

test("Discard without changes leaves Edit mode at once", async () => {
  const f = fixture();
  await openCamera(f);
  f.press("edit");
  const editor = zoneEditor(f.grid);
  // Draw zone pressed, but no corner clicked yet: nothing to lose.
  f.press("draw-zone");
  assert.match(f.bar.innerHTML, /data-zone-action="discard">Done</);

  f.press("discard");

  assert.equal(f.discardDialog.open, false);
  assert.equal(editor.editing, false);
  assert.equal(editor.draft, null);
  assert.equal(f.focused.at(-1), "edit");
});

test("A second Discard while the dialog is open does nothing", async () => {
  const f = fixture();
  await openCamera(f);
  f.press("edit");
  const editor = zoneEditor(f.grid);
  editor.drafts.push({ name: "Door" });
  f.press("discard");

  f.press("discard");
  f.discardDialog.close("confirm");
  await tick();

  assert.equal(editor.editing, false);
  assert.equal(f.discardDialog.open, false);
});

test("A confirmed Discard after the camera was closed changes nothing", async () => {
  const f = fixture();
  await openCamera(f);
  f.press("edit");
  const editor = zoneEditor(f.grid);
  editor.drafts.push({ name: "Door" });
  f.press("discard");

  resetZonesLines(f.grid);
  f.discardDialog.close("confirm");
  await tick();

  assert.equal(editor.editing, true);
  assert.equal(editor.drafts.length, 1);
});

test("Leaving the camera without unsaved changes does not ask", async () => {
  const f = fixture();
  await openCamera(f);
  f.press("edit");
  assert.equal(f.allCameras(), true);
  await tick();
  assert.deepEqual(f.confirms, []);
  assert.equal(f.win.location.search, "");
  assert.equal(zoneEditor(f.grid), null);
});

test("All cameras asks before unsaved changes are dropped", async () => {
  for (const answer of [false, true]) {
    const f = fixture("/zones-lines?camera=camera1", answer);
    await openCamera(f);
    f.press("edit");
    zoneEditor(f.grid).drafts.push({ name: "Door" });
    f.allCameras();
    await tick();
    assert.deepEqual(f.confirms, [LEAVE_MESSAGE]);
    if (answer) {
      assert.equal(f.win.location.search, "");
      assert.match(f.grid.innerHTML, /zone-camera-card/);
      assert.equal(zoneEditor(f.grid), null);
    } else {
      assert.equal(f.win.location.search, "?camera=camera1");
      assert.deepEqual(f.urls(), ["/zones-lines?camera=camera1"]);
      assert.equal(zoneEditor(f.grid).drafts.length, 1);
    }
  }
});

// A router like main.js's, on the history A → Camera → B, now at Camera.
async function cameraBetweenTwoPages() {
  const f = fixture("/zones-lines", false);
  const shown = [];
  initZonesLines(f.grid, async () => cameras, f.win);
  const navigate = initRouter(
    (view) => {
      shown.push(view);
      resetZonesLines(f.grid);
      if (view === "zonesLines")
        loadZonesLines(f.grid, async () => cameras, f.win);
    },
    f.win,
    () => confirmLeaveZonesLines({ grid: f.grid, win: f.win }),
  );
  setCameraIdInUrl("camera1", f.win);
  await loadZonesLines(f.grid, async () => cameras, f.win);
  navigate("saved");
  f.go(-1);
  await tick();
  f.press("edit");
  zoneEditor(f.grid).drafts.push({ name: "Door" });
  shown.length = 0;
  return { f, shown, navigate };
}

const historyUrls = ["/zones-lines", "/zones-lines?camera=camera1", "/saved"];

test("Other views ask before unsaved changes are dropped", async () => {
  for (const answer of [false, true]) {
    const { f, shown, navigate } = await cameraBetweenTwoPages();
    f.answer(answer);
    navigate("eventLog");
    assert.deepEqual(f.confirms, [LEAVE_MESSAGE]);
    if (answer) {
      assert.equal(f.at(), "/event-log");
      assert.deepEqual(shown, ["eventLog"]);
      assert.equal(zoneEditor(f.grid), null);
    } else {
      assert.equal(f.at(), "/zones-lines?camera=camera1");
      assert.deepEqual(f.urls(), historyUrls);
      assert.deepEqual(shown, []);
      assert.equal(zoneEditor(f.grid).drafts.length, 1);
    }
  }
});

test("A cancelled Forward keeps the history, and Back then goes back", async () => {
  const { f, shown } = await cameraBetweenTwoPages();
  f.go(1);
  assert.deepEqual(f.confirms, [LEAVE_MESSAGE]);
  // Undone with go(-1): no entry is added and the camera is not reloaded.
  assert.equal(f.at(), "/zones-lines?camera=camera1");
  assert.deepEqual(f.urls(), historyUrls);
  assert.deepEqual(shown, []);
  assert.equal(zoneEditor(f.grid).drafts.length, 1);

  f.answer(true);
  f.go(-1);
  assert.equal(f.confirms.length, 2);
  assert.equal(f.at(), "/zones-lines");
  assert.deepEqual(shown, ["zonesLines"]);
  f.go(1);
  f.go(1);
  assert.equal(f.at(), "/saved");
  assert.deepEqual(f.urls(), historyUrls);
});

test("A cancelled Back keeps the history, and Forward then goes forward", async () => {
  const { f, shown } = await cameraBetweenTwoPages();
  f.go(-1);
  assert.deepEqual(f.confirms, [LEAVE_MESSAGE]);
  assert.equal(f.at(), "/zones-lines?camera=camera1");
  assert.deepEqual(f.urls(), historyUrls);
  assert.deepEqual(shown, []);

  f.answer(true);
  f.go(1);
  assert.equal(f.at(), "/saved");
  assert.deepEqual(shown, ["saved"]);
  assert.deepEqual(f.urls(), historyUrls);
});

test("Reloading or closing the page with unsaved changes asks", async () => {
  const f = fixture();
  await openCamera(f);
  let prevented = 0;
  const unload = { preventDefault: () => prevented++ };
  f.listeners.beforeunload(unload);
  assert.equal(prevented, 0);
  f.press("edit");
  zoneEditor(f.grid).drafts.push({ name: "Door" });
  f.listeners.beforeunload(unload);
  assert.equal(prevented, 1);
});

const savedZones = [
  {
    zone_id: "zone-123",
    name: "Entrance zone",
    polygon: [
      { x: 0.1, y: 0.1 },
      { x: 0.4, y: 0.1 },
      { x: 0.1, y: 0.4 },
    ],
  },
  {
    zone_id: "zone-789",
    name: "Loading area",
    polygon: [
      { x: 0.5, y: 0.5 },
      { x: 0.8, y: 0.5 },
      { x: 0.5, y: 0.8 },
    ],
  },
];

const savedLines = [
  {
    line_id: "line-456",
    name: "Front gate",
    points: [
      { x: 0.2, y: 0.2 },
      { x: 0.4, y: 0.4 },
    ],
  },
  {
    line_id: "line-012",
    name: "Side gate",
    points: [
      { x: 0.6, y: 0.6 },
      { x: 0.8, y: 0.8 },
    ],
  },
];

const withSavedItems = async (path) => {
  if (path === "/cameras") {
    return [cameras[0], { ...cameras[1], camera_id: "other-camera-uuid" }];
  }
  return path.endsWith("/zones") ? savedZones : savedLines;
};

async function openSavedItems(f) {
  initZonesLines(f.grid, withSavedItems, f.win);
  await loadZonesLines(f.grid, withSavedItems, f.win);
}

test("TestU1_21_08_EachZoneAndLineIsMarkedAndConfirmedOnItsOwn", async () => {
  // Arrange: after a zoom the zone Entrance zone and the line Side gate
  // need a check
  const f = fixture();
  // Only this test shows the notice, so the others read no optics.
  f.regions[".zone-check-notice"] = {
    innerHTML: "",
    hidden: true,
    dataset: {},
  };
  const optics = {
    zones_need_check: true,
    zones_to_check: [{ zone_id: "zone-123", name: "Entrance zone" }],
    lines_to_check: [{ line_id: "line-012", name: "Side gate" }],
  };
  const read = async (path) =>
    path.endsWith("/optics") ? optics : withSavedItems(path);
  initZonesLines(f.grid, read, f.win);
  await loadZonesLines(f.grid, read, f.win);
  await tick();

  const notice = f.regions[".zone-check-notice"];
  const lists = () => f.regions[".zone-saved-lists"].innerHTML;
  const mark = '<span class="zone-check-mark">Check after zoom</span>';
  assert.equal(notice.hidden, false);
  assert.match(
    notice.innerHTML,
    /Zone: Entrance zone <button[^>]*data-zone-check="zone" data-item-id="zone-123"/,
  );
  assert.match(
    notice.innerHTML,
    /Line: Side gate <button[^>]*data-zone-check="line" data-item-id="line-012"/,
  );
  assert.ok(lists().includes(`Entrance zone${mark}`));
  assert.ok(lists().includes(`Side gate${mark}`));
  assert.ok(!lists().includes(`Loading area${mark}`));

  // Act: confirm only the zone
  let request;
  globalThis.fetch = async (url, options) => {
    request = { url, options };
    return new Response(JSON.stringify({ ...optics, zones_to_check: [] }));
  };
  f.handlers.click({
    target: {
      closest: (selector) =>
        selector === "button[data-zone-check]"
          ? { dataset: { zoneCheck: "zone", itemId: "zone-123" } }
          : null,
    },
    button: 0,
    preventDefault() {},
  });
  await tick();
  await tick();

  // Assert: the zone is checked, the line keeps its mark
  assert.equal(
    request.url,
    "/api/cameras/database-uuid/zones/zone-123/checked",
  );
  assert.equal(request.options.method, "POST");
  assert.ok(!lists().includes(`Entrance zone${mark}`));
  assert.ok(lists().includes(`Side gate${mark}`));
  assert.doesNotMatch(notice.innerHTML, /zone-123/);
  assert.match(notice.innerHTML, /line-012/);
});

test("TestU3_21_01_RemoveZoneOpensConfirmation", async () => {
  const f = fixture();
  await openSavedItems(f);

  f.press("edit");

  const editor = zoneEditor(f.grid);
  f.select("zone", "zone-123");

  // Rename the saved zone without saving.
  const name = "Renamed entrance zone";
  f.handlers.input({
    target: {
      value: name,
      matches: (selector) => selector === "[data-selected-name]",
    },
  });

  editor.drafts.push({ name: "Entrance zone" });

  f.remove("zone", "zone-123");

  assert.equal(f.dialog.open, true);
  assert.equal(
    f.dialog.querySelector("[data-remove-title]").textContent,
    "Remove zone?",
  );
  assert.equal(
    f.dialog.querySelector("[data-remove-message]").textContent,
    `Remove zone "${name}"?`,
  );
  assert.equal(
    f.dialog.querySelector("[data-remove-confirm]").textContent,
    "Remove zone",
  );

  // Opening the dialogue must not alter selection or unsaved drafts.
  assert.deepEqual(editor.selected, {
    type: "zone",
    id: "zone-123",
  });
  assert.deepEqual(editor.drafts, [{ name: "Entrance zone" }]);

  f.dialog.close("cancel");
  await tick();

  // Cancelling must leave the edited zone intact.
  assert.equal(editor.removed.zone.has("zone-123"), false);
  assert.equal(editor.zoneEdits["zone-123"]?.name, name);
});

test("TestU3_21_01_RemoveLineOpensConfirmation", async () => {
  const f = fixture();
  await openSavedItems(f);

  f.press("edit");

  const editor = zoneEditor(f.grid);
  f.select("line", "line-456");

  // Rename the saved line without saving.
  const name = "Renamed front gate";
  f.handlers.input({
    target: {
      value: name,
      matches: (selector) => selector === "[data-selected-name]",
    },
  });

  f.remove("line", "line-456");

  assert.equal(f.dialog.open, true);
  assert.equal(
    f.dialog.querySelector("[data-remove-title]").textContent,
    "Remove line?",
  );
  assert.equal(
    f.dialog.querySelector("[data-remove-message]").textContent,
    `Remove line "${name}"?`,
  );
  assert.equal(
    f.dialog.querySelector("[data-remove-confirm]").textContent,
    "Remove line",
  );

  assert.deepEqual(editor.selected, {
    type: "line",
    id: "line-456",
  });

  f.dialog.close("cancel");
  await tick();

  assert.equal(editor.removed.line.has("line-456"), false);
  assert.equal(editor.lineEdits["line-456"]?.name, name);
});

test("TestU3_21_01_CancelAndConfirmReturnCorrectResults", async () => {
  const dialog = removalDialog();

  const cancelled = confirmRemoveZoneLine("zone", dialog);
  assert.equal(dialog.open, true);

  dialog.close("cancel");
  assert.equal(await cancelled, false);

  const confirmed = confirmRemoveZoneLine("line", dialog);
  assert.equal(dialog.open, true);

  dialog.close("confirm");
  assert.equal(await confirmed, true);
});

test("TestU3_21_01_EscapeCancelsRemoval", async () => {
  const dialog = removalDialog();

  const result = confirmRemoveZoneLine("zone", dialog);

  // Native dialogs close with an empty return value on Escape.
  dialog.close("");

  assert.equal(await result, false);
});

test("TestU3_21_01_RemovalRequiresMatchingSelectionAndEditMode", async () => {
  const f = fixture();
  await openCamera(f);

  const editor = zoneEditor(f.grid);

  // Cannot remove outside Edit mode.
  editor.selected = { type: "zone", id: "zone-123" };
  f.remove("zone", "zone-123");
  assert.equal(f.dialog.open, false);

  f.press("edit");

  // Cannot remove a line whilst a zone is selected.
  f.remove("line", "line-456");
  assert.equal(f.dialog.open, false);

  // Cannot remove anything without a selection.
  editor.selected = null;
  f.remove("zone", "zone-123");
  assert.equal(f.dialog.open, false);
});

for (const [type, id, name] of [
  ["zone", "zone-123", "Entrance zone"],
  ["line", "line-456", "Front gate"],
]) {
  test(`TestU3_21_02_ConfirmRemovesOnlySelectedSaved${type}AndDiscardRestoresIt`, async () => {
    const f = fixture();
    await openSavedItems(f);
    f.select(type, id);
    assert.equal(zoneEditor(f.grid).selected, null);
    f.press("edit");

    const editor = zoneEditor(f.grid);
    const geometry = f.regions[".zone-saved-geometry"];
    const lists = f.regions[".zone-saved-lists"];
    const original = geometry.innerHTML;
    const otherType = type === "zone" ? "line" : "zone";
    f.select(type, id);
    assert.deepEqual(editor.selected, { type, id });
    assert.match(
      lists.innerHTML,
      new RegExp(`data-${type}-id="${id}" aria-pressed="true"`),
    );
    assert.match(geometry.innerHTML, /aria-current="true"/);
    assert.equal(f.focused.at(-1), id);
    assert.match(
      lists.innerHTML,
      new RegExp(`data-zone-action="remove-${type}" data-item-id="${id}"`),
    );
    assert.match(
      lists.innerHTML,
      new RegExp(`data-zone-action="remove-${otherType}"`),
    );
    assert.doesNotMatch(
      f.bar.innerHTML,
      /data-zone-action="remove-(?:zone|line)"/,
    );

    f.remove(type, id);
    assert.equal(f.dialog.open, true);
    assert.match(geometry.innerHTML, new RegExp(id));
    f.dialog.close("confirm");
    await tick();
    const counts = f.grid.querySelector(".zone-camera-counts");

    assert.equal(counts.textContent, "2 zones · 1 line configured");

    assert.equal(f.dialog.open, false);
    assert.equal(editor.selected, null);
    assert.equal(f.focused.at(-1), "save");
    assert.doesNotMatch(lists.innerHTML, /aria-pressed="true"/);
    assert.match(f.bar.innerHTML, /data-zone-action="save">Save changes/);
    for (const markup of [lists.innerHTML, geometry.innerHTML]) {
      assert.doesNotMatch(markup, new RegExp(`${id}|${name}`));
      for (const other of [...savedZones, ...savedLines].filter(
        (item) => item.name !== name,
      )) {
        assert.ok(markup.includes(other.name));
        assert.ok(markup.includes(other.zone_id ?? other.line_id));
      }
    }
    assert.doesNotMatch(lists.innerHTML, new RegExp(`data-item-id="${id}"`));

    await f.discard();
    assert.equal(counts.textContent, "2 zones · 1 line configured");
    assert.equal(editor.editing, false);
    assert.equal(geometry.innerHTML, original);
    assert.ok(lists.innerHTML.includes(name));
    assert.doesNotMatch(lists.innerHTML, /<button/);
  });
}

test("TestU3_21_02_RemovalAloneEnablesSaveAndSendsOnlyRemainingItems", async () => {
  for (const [type, id] of [
    ["zone", "zone-123"],
    ["line", "line-456"],
  ]) {
    const f = fixture();
    await openSavedItems(f);
    f.press("edit");
    f.select(type, id);
    f.remove(type, id);
    f.dialog.close("confirm");
    await tick();
    assert.match(f.bar.innerHTML, /data-zone-action="save">Save changes/);
    const calls = [];
    await saveZonesLines(f.grid, async (path, items) => {
      calls.push({ path, items });
      return items;
    });
    assert.equal(calls.length, 1);
    assert.equal(calls[0].path, `/cameras/database-uuid/${type}s`);
    assert.ok(calls[0].items.every((item) => item[`${type}_id`] !== id));
    assert.equal(f.dialog.open, false);
    assert.equal(zoneEditor(f.grid).editing, false);
    assert.equal(zoneEditor(f.grid).removed[type].size, 0);
  }
});

test("TestU3_21_02_FailedRemovalSaveCanBeRetriedWithoutLosingTheRemoval", async () => {
  for (const [type, id] of [
    ["zone", "zone-123"],
    ["line", "line-456"],
  ]) {
    const f = fixture();
    await openSavedItems(f);
    f.press("edit");
    f.select(type, id);
    f.remove(type, id);
    f.dialog.close("confirm");
    await tick();

    const editor = zoneEditor(f.grid);
    const error = new Error("Backend unavailable");
    error.status = 503;
    await saveZonesLines(f.grid, async () => {
      throw error;
    });
    assert.equal(editor.editing, true);
    assert.ok(editor.removed[type].has(id));
    assert.match(f.bar.innerHTML, /data-zone-action="save">Save changes/);
    assert.doesNotMatch(
      f.regions[".zone-saved-lists"].innerHTML,
      new RegExp(id),
    );

    const calls = [];
    await saveZonesLines(f.grid, async (path, items) => {
      calls.push({ path, items });
      return items;
    });
    assert.equal(calls.length, 1);
    assert.equal(calls[0].path, `/cameras/database-uuid/${type}s`);
    assert.ok(calls[0].items.every((item) => item[`${type}_id`] !== id));
    assert.equal(editor.editing, false);
    assert.equal(editor.removed[type].size, 0);
  }
});

test("TestU3_21_03_CancelAndEscapeRestoreSelectionFromInlineTrash", async () => {
  const f = fixture();
  await openSavedItems(f);
  f.press("edit");
  const editor = zoneEditor(f.grid);
  f.select("zone", "zone-123");
  const geometry = f.regions[".zone-saved-geometry"].innerHTML;
  const lists = f.regions[".zone-saved-lists"].innerHTML;

  for (const result of ["cancel", ""]) {
    f.remove("line", "line-456");
    assert.equal(f.dialog.open, true);
    assert.match(
      f.dialog.querySelector("[data-remove-message]").textContent,
      /Front gate/,
    );
    assert.deepEqual(editor.selected, { type: "zone", id: "zone-123" });
    if (!result) assert.equal(f.key("Escape"), false);
    f.dialog.close(result);
    await tick();
    assert.deepEqual(editor.selected, { type: "zone", id: "zone-123" });
    assert.equal(f.regions[".zone-saved-geometry"].innerHTML, geometry);
    assert.equal(f.regions[".zone-saved-lists"].innerHTML, lists);
    assert.equal(editor.removed.line.size, 0);
  }

  f.select("zone", "zone-123");
  assert.equal(editor.selected, null);
  f.remove("line", "line-456");
  f.dialog.close("cancel");
  await tick();
  assert.equal(editor.selected, null);
  assert.equal(editor.removed.line.size, 0);
});

test("TestU3_21_03_DrawingPreventsSavedItemSelectionAndRemoval", async () => {
  const f = fixture();
  await openSavedItems(f);
  f.press("edit");
  f.press("draw-zone");
  f.typeName("Unfinished");
  f.clickImage(...onImage(0.2, 0.3));

  const editor = zoneEditor(f.grid);
  const draft = editor.draft;
  const geometry = f.regions[".zone-saved-geometry"].innerHTML;
  const lists = f.regions[".zone-saved-lists"].innerHTML;

  // Selecting an existing item must not interrupt the drawing.
  f.select("line", "line-456");
  f.select("zone", "zone-123");

  assert.equal(editor.selected, null);
  assert.equal(editor.draft, draft);
  assert.equal(f.regions[".zone-saved-geometry"].innerHTML, geometry);
  assert.equal(f.regions[".zone-saved-lists"].innerHTML, lists);

  // Removal must remain unavailable.
  f.remove("line", "line-456");
  f.remove("zone", "zone-123");

  assert.equal(f.dialog.open, false);
  assert.equal(editor.removed.line.size, 0);
  assert.equal(editor.removed.zone.size, 0);

  // The drawing must still be completable.
  f.clickImage(...onImage(0.6, 0.3));
  assert.deepEqual(draft.points, [
    { x: 0.2, y: 0.3 },
    { x: 0.6, y: 0.3 },
  ]);

  f.clickImage(...onImage(0.4, 0.6));
  f.press("finish-zone");

  assert.equal(editor.drafts[0].name, "Unfinished");
  assert.match(f.bar.innerHTML, /data-zone-action="save">Save changes/);
});

for (const [type, id] of [
  ["zone", "zone-123"],
  ["line", "line-456"],
]) {
  test(`TestU3_21_02_RemovingSaved${type}WarnsBeforeLeavingAndReloading`, async () => {
    const f = fixture("/zones-lines?camera=camera1", false);
    await openSavedItems(f);
    f.press("edit");

    const editor = zoneEditor(f.grid);
    f.select(type, id);
    f.remove(type, id);

    assert.equal(f.dialog.open, true);
    f.dialog.close("confirm");
    await tick();

    assert.equal(editor.removed[type].has(id), true);
    assert.equal(editor.drafts.length, 0);

    // Cancelling navigation keeps the pending removal.
    f.allCameras();
    await tick();

    assert.deepEqual(f.confirms, [LEAVE_MESSAGE]);
    assert.equal(f.win.location.search, "?camera=camera1");
    assert.equal(zoneEditor(f.grid), editor);
    assert.equal(editor.removed[type].has(id), true);

    // Reloading also detects the pending removal.
    let prevented = 0;
    f.listeners.beforeunload({
      preventDefault() {
        prevented++;
      },
    });
    assert.equal(prevented, 1);

    // Discard restores the saved item and clears both warnings.
    await f.discard();

    assert.equal(editor.removed[type].size, 0);
    assert.equal(confirmLeaveZonesLines({ grid: f.grid, win: f.win }), true);
    assert.deepEqual(f.confirms, [LEAVE_MESSAGE]);

    f.listeners.beforeunload({
      preventDefault() {
        prevented++;
      },
    });
    assert.equal(prevented, 1);
  });
}

test("TestU3_21_02_StaleConfirmCannotRemoveAnotherSelectionOrApplyAfterNavigation", async () => {
  const f = fixture();
  await openSavedItems(f);
  f.press("edit");
  f.select("zone", "zone-123");
  f.remove("zone", "zone-123");
  f.select("zone", "zone-789");
  f.dialog.close("confirm");
  await tick();
  const oldEditor = zoneEditor(f.grid);
  assert.equal(oldEditor.removed.zone.size, 0);
  assert.deepEqual(oldEditor.selected, { type: "zone", id: "zone-789" });

  f.remove("zone", "zone-123");
  setCameraIdInUrl("camera2", f.win);
  await loadZonesLines(f.grid, withSavedItems, f.win);
  f.press("edit");
  f.select("zone", "zone-789");
  f.dialog.close("confirm");
  await tick();
  assert.equal(oldEditor.removed.zone.size, 0);
  const newEditor = zoneEditor(f.grid);
  assert.deepEqual(newEditor.selected, { type: "zone", id: "zone-789" });
  assert.match(f.regions[".zone-saved-geometry"].innerHTML, /Loading area/);

  f.remove("zone", "zone-123");
  resetZonesLines(f.grid);
  f.dialog.close("confirm");
  await tick();
  assert.equal(newEditor.removed.zone.size, 0);
});

// The snapshot is shown 800 × 450 at (100, 50), so (x, y) on the image is
// at (100 + 800x, 50 + 450y) on the page.
const onImage = (x, y) => [100 + 800 * x, 50 + 450 * y];

async function drawing(f) {
  await openCamera(f);
  f.press("edit");
  f.press("draw-zone");
}

test("TestU3_14_02_DrawZoneStartsANamedZoneAndFocusesItsName", async () => {
  const f = fixture();
  await drawing(f);
  const panel = f.regions[".zone-draw-panel"];
  assert.equal(panel.hidden, false);
  assert.match(
    panel.innerHTML,
    /data-zone-name maxlength="60" value="New zone 3"/,
  );
  assert.equal(f.regions[".zone-overlay"].hidden, false);
  assert.equal(f.regions[".zone-overlay"].className, "zone-overlay is-drawing");
  assert.equal(f.focused.at(-1), "name");
  f.typeName("Main door");
  assert.equal(zoneEditor(f.grid).draft.name, "Main door");
});

test("TestU3_14_10_ClicksOnTheImageAddNumberedCorners", async () => {
  const f = fixture();
  await drawing(f);
  f.clickImage(...onImage(0.1, 0.1));
  f.clickImage(...onImage(0.5, 0.1));
  // A click outside the image adds nothing.
  f.clickImage(950, 100);
  assert.deepEqual(zoneEditor(f.grid).draft.points, [
    { x: 0.1, y: 0.1 },
    { x: 0.5, y: 0.1 },
  ]);
  const overlay = f.regions[".zone-overlay"].innerHTML;
  assert.match(
    overlay,
    /<polyline class="zone-draft" points="0.1,0.1 0.5,0.1" stroke="#ffb75d" \/>/,
  );
  assert.match(overlay, /><span>2<\/span><\/span>/);
  assert.match(
    f.regions[".zone-draw-panel"].innerHTML,
    /2 corners of at most 24/,
  );
});

test("TestU3_14_13_PointerCoordinatesFollowThePointerOnTheImage", async () => {
  const f = fixture();
  await drawing(f);
  f.move(...onImage(0.25, 0.75));
  assert.equal(f.pointer.textContent, "[0.250, 0.750]");
  f.move(20, 20);
  assert.equal(f.pointer.textContent, "–");
});

test("TestU3_14_01_FinishPolygonAddsTheZoneAsUnsaved", async () => {
  const f = fixture();
  await drawing(f);
  for (const [x, y] of [
    [0.1, 0.1],
    [0.5, 0.1],
    [0.3, 0.5],
  ])
    f.clickImage(...onImage(x, y));
  // Corner 1's handle and Finish polygon run the same action.
  f.press("finish-zone");
  const editor = zoneEditor(f.grid);
  assert.equal(editor.draft, null);
  assert.deepEqual(editor.drafts, [
    {
      name: "New zone 3",
      polygon: [
        { x: 0.1, y: 0.1 },
        { x: 0.5, y: 0.1 },
        { x: 0.3, y: 0.5 },
      ],
    },
  ]);
  assert.equal(f.regions[".zone-draw-panel"].hidden, true);
  assert.equal(f.regions[".zone-overlay"].hidden, false);
  // Not drawing: the finished one can be clicked to select it.
  assert.equal(
    f.regions[".zone-overlay"].className,
    "zone-overlay is-selectable",
  );
  assert.match(
    f.regions[".zone-overlay"].innerHTML,
    /<polygon class="zone-shape"/,
  );
  assert.match(f.bar.innerHTML, /role="status">Unsaved changes</);
  assert.match(
    f.regions[".zone-draft-list"].innerHTML,
    /value="New zone 3" aria-label="Name of unsaved zone 1" \/> <span class="zone-unsaved-tag">Unsaved/,
  );
  assert.match(f.bar.innerHTML, /data-zone-action="save">Save changes/);
  assert.match(
    f.regions[".zone-toolbar"].innerHTML,
    /data-zone-action="draw-zone" aria-pressed="false"/,
  );
  assert.equal(f.focused.at(-1), "draw-zone");
});

test("TestU3_14_05_FinishPolygonRefusesAnInvalidZoneAndKeepsDrawing", async () => {
  const f = fixture();
  await drawing(f);
  f.typeName("");
  for (const [x, y] of [
    [0.1, 0.1],
    [0.5, 0.5],
    [0.5, 0.1],
    [0.1, 0.5],
  ])
    f.clickImage(...onImage(x, y));
  f.press("finish-zone");
  const panel = f.regions[".zone-draw-panel"].innerHTML;
  assert.match(
    panel,
    /role="alert"><ul><li>Give the zone a name<\/li><li>The zone's edges must not cross or touch each other<\/li><\/ul>/,
  );
  assert.equal(zoneEditor(f.grid).drafts.length, 0);
  assert.equal(zoneEditor(f.grid).draft.points.length, 4);
  assert.equal(f.focused.at(-1), "finish-zone");
});

test("Undo corner and the keyboard work while drawing", async () => {
  const f = fixture();
  await drawing(f);
  f.clickImage(...onImage(0.1, 0.1));
  f.clickImage(...onImage(0.5, 0.1));
  f.press("undo-point");
  assert.equal(zoneEditor(f.grid).draft.points.length, 1);
  assert.equal(f.focused.at(-1), "undo-point");
  f.press("undo-point");
  assert.equal(zoneEditor(f.grid).draft.points.length, 0);
  assert.equal(f.focused.at(-1), "name");
  // Other keys do nothing; Escape drops the draft.
  assert.equal(f.key("Enter"), false);
  assert.notEqual(zoneEditor(f.grid).draft, null);
  assert.equal(f.key("Escape"), true);
  assert.equal(zoneEditor(f.grid).draft, null);
  assert.equal(f.regions[".zone-draw-panel"].hidden, true);
  assert.equal(f.focused.at(-1), "draw-zone");
  // Without a draft, Escape is left to the rest of the page.
  assert.equal(f.key("Escape"), false);
});

// A zone with many corners is not lost to one key press.
async function drawingCorners(f, corners) {
  await drawing(f);
  for (let i = 0; i < corners; i++)
    f.clickImage(...onImage(0.1 + 0.1 * i, i % 2 ? 0.2 : 0.6));
  return zoneEditor(f.grid).draft;
}

test("Escape on a zone with two corners drops it at once", async () => {
  const f = fixture();
  await drawingCorners(f, 2);

  assert.equal(f.key("Escape"), true);

  assert.equal(f.discardDialog.open, false);
  assert.equal(zoneEditor(f.grid).draft, null);
  assert.equal(f.focused.at(-1), "draw-zone");
});

test("Escape on a zone with three or more corners asks, and Keep drawing keeps it", async () => {
  const f = fixture();
  const draft = await drawingCorners(f, 8);
  const points = structuredClone(draft.points);

  assert.equal(f.key("Escape"), true);
  assert.equal(f.discardDialog.open, true);
  assert.equal(
    f.discardDialog.querySelector("[data-discard-message]").textContent,
    "Discard the zone you are drawing and its 8 corners?",
  );
  assert.equal(
    f.discardDialog.querySelector("[data-discard-cancel]").textContent,
    "Keep drawing",
  );
  // The dialog's own Escape closes it and must not drop the drawing too.
  assert.equal(f.key("Escape"), false);
  f.discardDialog.close("");
  await tick();

  const editor = zoneEditor(f.grid);
  assert.equal(editor.draft, draft);
  assert.deepEqual(editor.draft.points, points);
  assert.equal(editor.tool, "draw-zone");
});

test("Escape on a zone with three or more corners drops it once confirmed", async () => {
  const f = fixture();
  await drawingCorners(f, 3);

  f.key("Escape");
  f.discardDialog.close("confirm");
  await tick();

  const editor = zoneEditor(f.grid);
  assert.equal(editor.draft, null);
  assert.equal(editor.editing, true);
  assert.equal(f.regions[".zone-draw-panel"].hidden, true);
  assert.equal(f.focused.at(-1), "draw-zone");
});

test("TestU3_14_08_CancelDrawingAndDiscardKeepTheSavedZones", async () => {
  const f = fixture();
  await drawing(f);
  f.clickImage(...onImage(0.1, 0.1));
  f.press("cancel-drawing");
  assert.equal(zoneEditor(f.grid).draft, null);
  assert.equal(f.regions[".zone-overlay"].hidden, true);
  f.press("draw-zone");
  for (const [x, y] of [
    [0.1, 0.1],
    [0.5, 0.1],
    [0.3, 0.5],
  ])
    f.clickImage(...onImage(x, y));
  f.press("finish-zone");
  f.press("draw-zone");
  f.clickImage(...onImage(0.7, 0.7));
  // Discard drops the finished zone and the draft.
  await f.discard();
  const editor = zoneEditor(f.grid);
  assert.deepEqual(editor.drafts, []);
  assert.equal(editor.draft, null);
  assert.equal(f.regions[".zone-overlay"].hidden, true);
  assert.equal(f.regions[".zone-draft-list"].innerHTML, "");
  assert.match(f.grid.innerHTML, /2 zones · 1 line configured/);
  assert.deepEqual(f.confirms, []);
});

test("TestU3_14_08_SavedZonesAndDraftsSurviveSnapshotRefreshAndDiscard", async (t) => {
  t.mock.timers.enable({ apis: ["setInterval", "Date"], now: 0 });
  const f = fixture();
  Object.assign(f.win, {
    URL,
    setInterval: globalThis.setInterval,
    clearInterval: globalThis.clearInterval,
  });
  let fallback;
  Object.assign(f.image, {
    tagName: "IMG",
    ownerDocument: {
      createElement: () => ({
        remove: () => {
          fallback = null;
        },
      }),
    },
    after: (element) => {
      fallback = element;
    },
    src: "/snapshot1",
  });
  const saved = {
    zone_id: "zone-saved",
    name: "Platform",
    polygon: [
      { x: 0.6, y: 0.6 },
      { x: 0.9, y: 0.6 },
      { x: 0.75, y: 0.9 },
    ],
  };
  const savedLine = {
    line_id: "line_saved",
    name: "Entrance line",
    points: [
      { x: 0.2, y: 0.2 },
      { x: 0.8, y: 0.8 },
    ],
  };
  let status = "online";
  let statusUnavailable = false;
  let snapshotUrl = cameras[0].snapshot_url;
  const warn = t.mock.method(console, "warn", () => {});
  const withSavedGeometry = async (path) => {
    if (path === "/cameras/database-uuid/zones") return [saved];
    if (path === "/cameras/database-uuid/lines") return [savedLine];

    if (path !== "/cameras") {
      throw new Error(`Unexpected request: ${path}`);
    }

    if (statusUnavailable) throw new Error("Camera list unavailable");

    return [
      {
        ...cameras[0],
        status,
        snapshot_url: snapshotUrl,
        zone_suggestions: Boolean(snapshotUrl),
      },
      cameras[1],
    ];
  };
  let currentImage = f.image;
  const query = f.grid.querySelector.bind(f.grid);
  f.grid.querySelector = (selector) => {
    if (selector === ".zone-camera-frame img") return currentImage;
    if (selector === ".zone-camera-frame > .camera-placeholder") {
      return {
        set outerHTML(markup) {
          assert.match(markup, /<img src="\/snapshot1"/);
          currentImage = f.image;
        },
      };
    }
    return query(selector);
  };
  Object.defineProperty(f.image, "outerHTML", {
    set(markup) {
      assert.match(markup, /Camera offline/);
      currentImage = null;
    },
  });
  initZonesLines(f.grid, withSavedGeometry, f.win);
  await loadZonesLines(f.grid, withSavedGeometry, f.win);
  // The saved zone is drawn in the frame, under the drawing overlay.
  const savedZone = () => {
    const html = f.grid.innerHTML;
    const at = html.indexOf('data-zone-id="zone-saved"');
    assert.ok(at >= 0, "the saved zone is drawn");
    assert.ok(at < html.indexOf('class="zone-overlay"'));
    assert.match(html, />Platform<\/span>/);
  };
  savedZone();
  f.press("edit");
  f.press("draw-zone");
  for (const [x, y] of [
    [0.1, 0.1],
    [0.5, 0.1],
    [0.3, 0.5],
  ])
    f.clickImage(...onImage(x, y));
  savedZone();
  assert.match(f.regions[".zone-overlay"].innerHTML, /class="zone-draft"/);
  const overlay = f.regions[".zone-overlay"].innerHTML;
  const editor = zoneEditor(f.grid);
  const draft = globalThis.structuredClone(editor.draft);
  const workspace = f.grid.innerHTML;
  const savedListsBefore = f.regions[".zone-saved-lists"].innerHTML;

  assert.match(savedListsBefore, /Platform/);
  assert.match(savedListsBefore, /Entrance line/);
  f.handlers.error({ target: f.image });
  assert.equal(fallback.textContent, "Snapshot unavailable");
  assert.equal(fallback.className, "camera-placeholder");
  assert.equal(f.image.hidden, true);
  const savedListsAfter = f.regions[".zone-saved-lists"].innerHTML;

  assert.match(savedListsAfter, /Platform/);
  assert.match(savedListsAfter, /Entrance line/);
  assert.equal(savedListsAfter, savedListsBefore);
  assert.match(
    f.regions[".zone-toolbar"].innerHTML,
    /Drawing needs the camera image/,
  );
  const css = readFileSync(
    new URL("../css/zones-lines.css", import.meta.url),
    "utf8",
  );
  assert.match(
    css,
    /\.zone-camera-frame\s*>\s*\.camera-placeholder\s*~\s*:is\(\s*\.zone-camera-overlay,\s*\.zone-shape-label,\s*\.zone-saved-shapes,\s*\.zone-edit-handles\s*\)\s*\{\s*display:\s*none;/,
  );
  assert.equal(f.grid.innerHTML, workspace);
  assert.equal(f.regions[".zone-overlay"].innerHTML, overlay);
  assert.deepEqual(editor.draft, draft);
  t.mock.timers.tick(29999);
  assert.equal(f.image.src, "/snapshot1");
  statusUnavailable = true;
  t.mock.timers.tick(1);
  await tick();
  assert.equal(f.image.src, "http://localhost/snapshot1?t=30000");
  assert.equal(warn.mock.callCount(), 1);
  statusUnavailable = false;
  f.handlers.load({ target: f.image });
  assert.equal(fallback, null);
  assert.equal(f.image.hidden, false);
  t.mock.timers.tick(30000);
  await tick();
  assert.equal(f.image.src, "http://localhost/snapshot1?t=60000");
  status = "offline";
  snapshotUrl = null;
  t.mock.timers.tick(30000);
  await tick();
  assert.equal(currentImage, null);
  assert.equal(f.image.src, "http://localhost/snapshot1?t=90000");
  assert.equal(editor.camera.status, "offline");
  assert.equal(editor.camera.zone_suggestions, false);
  assert.match(f.regions[".zone-toolbar"].innerHTML, / disabled/);
  assert.equal(f.regions[".zone-overlay"].innerHTML, overlay);
  assert.deepEqual(editor.draft, draft);

  status = "online";
  snapshotUrl = cameras[0].snapshot_url;
  t.mock.timers.tick(30000);
  await tick();
  assert.equal(currentImage, f.image);
  assert.equal(editor.camera.status, "online");
  assert.equal(editor.camera.zone_suggestions, true);
  // Draw zone is back; Draw line stays locked while the zone has corners.
  assert.match(
    f.regions[".zone-toolbar"].innerHTML,
    /data-zone-action="draw-zone" aria-pressed="true">/,
  );
  assert.equal(f.grid.innerHTML, workspace);
  assert.equal(f.regions[".zone-overlay"].innerHTML, overlay);
  assert.equal(zoneEditor(f.grid), editor);
  assert.deepEqual(editor.draft, draft);
  f.press("finish-zone");
  savedZone();
  assert.match(f.regions[".zone-overlay"].innerHTML, /class="zone-shape"/);
  await f.discard();
  savedZone();
  assert.equal(f.regions[".zone-overlay"].hidden, true);
  assert.doesNotMatch(f.regions[".zone-overlay"].innerHTML, /<polygon/);
});

test("TestU3_14_03_DrawingDoesNotCallTheAPI", async () => {
  const f = fixture();
  const requests = [];
  const fetchCameras = async (path) => {
    requests.push(path);
    return noSavedZones(path);
  };
  initZonesLines(f.grid, fetchCameras, f.win);
  await loadZonesLines(f.grid, fetchCameras, f.win);
  f.press("edit");
  f.press("draw-zone");
  for (const [x, y] of [
    [0.1, 0.1],
    [0.5, 0.1],
    [0.3, 0.5],
  ])
    f.clickImage(...onImage(x, y));
  f.press("finish-zone");
  await tick();
  assert.deepEqual(requests, [
    "/cameras",
    "/cameras/database-uuid/zones",
    "/cameras/database-uuid/lines",
  ]);
});

test("Leaving or reloading asks once a draft has corners", async () => {
  const f = fixture();
  await drawing(f);
  let prevented = 0;
  const unload = { preventDefault: () => prevented++ };
  f.listeners.beforeunload(unload);
  assert.equal(prevented, 0);
  f.clickImage(...onImage(0.1, 0.1));
  f.listeners.beforeunload(unload);
  assert.equal(prevented, 1);
  f.allCameras();
  assert.deepEqual(f.confirms, [LEAVE_MESSAGE]);
});

test("Draw zone needs the camera image", () => {
  const editor = { editing: true, tool: null, drafts: [], lineDrafts: [] };
  for (const camera of [
    { ...cameras[0], status: "offline", snapshot_url: null },
    { ...cameras[0], snapshot_url: null },
  ]) {
    const html = renderEditTools(camera, editor);
    assert.match(
      html,
      /data-zone-action="draw-zone" aria-pressed="false" disabled>/,
    );
    assert.match(html, /Drawing needs the camera image/);
  }
  assert.doesNotMatch(
    renderEditTools(cameras[0], editor),
    /disabled>\+ Draw zone|needs the camera image/,
  );
});

// Lines (T3-27).
async function drawingLine(f) {
  await openCamera(f);
  f.press("edit");
  f.press("draw-line");
}

test("TestU3_23_04_MissingImageShowsFallbackWithOrWithoutGeometry", async () => {
  const savedZone = {
    zone_id: "zone-saved",
    name: "Platform",
    polygon: [
      { x: 0.1, y: 0.1 },
      { x: 0.5, y: 0.1 },
      { x: 0.3, y: 0.5 },
    ],
  };

  const savedLine = {
    line_id: "line-saved",
    name: "Entrance line",
    points: [
      { x: 0.2, y: 0.2 },
      { x: 0.8, y: 0.8 },
    ],
  };

  for (const configured of [false, true]) {
    const f = fixture();

    const camera = {
      ...cameras[0],
      snapshot_url: null,
      zone_count: configured ? 1 : 0,
      line_count: configured ? 1 : 0,
    };

    const fetchData = async (path) => {
      if (path === "/cameras") return [camera];
      if (path.endsWith("/zones")) return configured ? [savedZone] : [];
      if (path.endsWith("/lines")) return configured ? [savedLine] : [];
      throw new Error(`Unexpected request: ${path}`);
    };

    initZonesLines(f.grid, fetchData, f.win);
    await loadZonesLines(f.grid, fetchData, f.win);

    // No image URL: the fallback must be displayed.
    assert.match(f.grid.innerHTML, /Snapshot unavailable/);
    assert.doesNotMatch(f.grid.innerHTML, /<img\b/);

    // The rest of the selected-camera workspace remains available.
    assert.match(f.grid.innerHTML, /zone-camera-workspace/);
    assert.match(f.grid.innerHTML, /zone-camera-labels/);
    assert.match(f.grid.innerHTML, /Edit zones &amp; lines/);

    // Verify that actual saved configuration was loaded.
    const editor = zoneEditor(f.grid);

    assert.equal(editor.zones.length, configured ? 1 : 0);
    assert.equal(editor.lines.length, configured ? 1 : 0);

    // Enter Edit mode and verify that the saved names remain accessible.
    f.press("edit");

    const savedLists = f.regions[".zone-saved-lists"].innerHTML;

    if (configured) {
      assert.match(savedLists, /Platform/);
      assert.match(savedLists, /Entrance line/);
    } else {
      assert.doesNotMatch(savedLists, /Platform|Entrance line/);
    }

    // Without a camera image, neither drawing tool should be available.
    const toolbar = f.regions[".zone-toolbar"].innerHTML;

    assert.match(toolbar, /Drawing needs the camera image/);
    assert.match(
      toolbar,
      /data-zone-action="draw-zone" aria-pressed="false" disabled>/,
    );
    assert.match(
      toolbar,
      /data-zone-action="draw-line" aria-pressed="false" disabled>/,
    );
  }
});

test("TestU3_27_11_DrawLineIsNotAvailableOutsideEditMode", async () => {
  const f = fixture();
  await openCamera(f);
  assert.doesNotMatch(f.grid.innerHTML, /Draw line|draw-line/);
  assert.equal(f.regions[".zone-toolbar"].innerHTML, "");
  f.press("edit");
  f.press("discard");
  assert.equal(f.regions[".zone-toolbar"].hidden, true);
  assert.doesNotMatch(f.regions[".zone-toolbar"].innerHTML, /draw-line/);
  // Without Edit mode, Draw line does nothing.
  f.press("draw-line");
  assert.equal(zoneEditor(f.grid).draft ?? null, null);
});

test("TestU3_27_12_EditModeShowsDrawLineBesideDrawZone", async () => {
  const f = fixture();
  await openCamera(f);
  f.press("edit");
  const toolbar = f.regions[".zone-toolbar"];
  assert.match(
    toolbar.innerHTML,
    /data-zone-action="draw-zone" aria-pressed="false">\+ Draw zone<\/button><button type="button" class="control" data-zone-action="draw-line" aria-pressed="false">\+ Draw line</,
  );
  f.press("draw-line");
  assert.match(
    toolbar.innerHTML,
    /data-zone-action="draw-line" aria-pressed="true"/,
  );
  assert.match(
    toolbar.innerHTML,
    /data-zone-action="draw-zone" aria-pressed="false"/,
  );
  assert.match(toolbar.innerHTML, /Click the start and then the end/);
  assert.match(
    f.bar.innerHTML,
    /role="status">Drawing a line\. Finish or cancel the drawing to save\.</,
  );
  // Draw zone switches to a new zone; Draw line again stops drawing.
  f.press("draw-zone");
  assert.equal(zoneEditor(f.grid).draft.kind, "zone");
  f.press("draw-line");
  f.press("draw-line");
  assert.equal(zoneEditor(f.grid).draft, null);
  assert.equal(f.focused.at(-1), "draw-line");
});

test("TestU3_27_02_DrawLineStartsANamedLineAndFocusesItsName", async () => {
  const f = fixture();
  await drawingLine(f);
  const panel = f.regions[".zone-draw-panel"];
  assert.equal(panel.hidden, false);
  assert.match(panel.innerHTML, /Line name/);
  assert.match(
    panel.innerHTML,
    /data-zone-name maxlength="60" value="New line 2"/,
  );
  assert.equal(f.regions[".zone-overlay"].className, "zone-overlay is-drawing");
  assert.equal(f.focused.at(-1), "name");
  f.typeName("Gate");
  assert.equal(zoneEditor(f.grid).draft.name, "Gate");
});

test("TestU3_27_10_TheSecondClickDrawsAndFinishesTheLine", async () => {
  const f = fixture();
  await drawingLine(f);
  f.clickImage(...onImage(0.2, 0.4));
  assert.deepEqual(zoneEditor(f.grid).draft.points, [{ x: 0.2, y: 0.4 }]);
  assert.match(
    f.regions[".zone-overlay"].innerHTML,
    /><span>1<\/span><\/span>/,
  );
  assert.doesNotMatch(f.regions[".zone-overlay"].innerHTML, /<line/);
  f.move(...onImage(0.5, 0.5));
  assert.equal(f.pointer.textContent, "[0.500, 0.500]");
  f.clickImage(...onImage(0.6, 0.8));
  const editor = zoneEditor(f.grid);
  assert.equal(editor.draft, null);
  assert.deepEqual(editor.lineDrafts, [
    {
      name: "New line 2",
      points: [
        { x: 0.2, y: 0.4 },
        { x: 0.6, y: 0.8 },
      ],
      tailgating_enabled: false,
    },
  ]);
  assert.match(
    f.regions[".zone-overlay"].innerHTML,
    /<line class="zone-overlay-line" x1="0.2" y1="0.4" x2="0.6" y2="0.8" data-draft-line="0" \/>/,
  );
  // Not drawing: the finished one can be clicked to select it.
  assert.equal(
    f.regions[".zone-overlay"].className,
    "zone-overlay is-selectable",
  );
  assert.match(
    f.regions[".zone-draft-list"].innerHTML,
    /value="New line 2" aria-label="Name of unsaved line 1" \/> <span class="zone-unsaved-tag">Unsaved/,
  );
  assert.match(f.bar.innerHTML, /role="status">Unsaved changes</);
  assert.match(f.bar.innerHTML, /data-zone-action="save">Save changes/);
  // The name field is gone, so focus moves to Draw line.
  assert.equal(f.focused.at(-1), "draw-line");
});

test("TestU3_27_13_ClicksBecomeNormalisedPointsStartFirst", async () => {
  const f = fixture();
  await drawingLine(f);
  // The snapshot is shown 800 × 450 at (100, 50); a click outside it, as
  // in a letterbox, adds nothing.
  f.clickImage(950, 100);
  assert.deepEqual(zoneEditor(f.grid).draft.points, []);
  f.clickImage(900, 500);
  f.clickImage(100, 50);
  assert.deepEqual(zoneEditor(f.grid).lineDrafts[0].points, [
    { x: 1, y: 1 },
    { x: 0, y: 0 },
  ]);
});

test("TestU3_27_04_FinishLineRefusesAnInvalidLineAndKeepsDrawing", async () => {
  const f = fixture();
  await drawingLine(f);
  f.typeName(" ");
  f.clickImage(...onImage(0.2, 0.4));
  f.clickImage(...onImage(0.6, 0.8));
  const editor = zoneEditor(f.grid);
  assert.deepEqual(editor.lineDrafts, []);
  assert.equal(editor.draft.points.length, 2);
  assert.match(
    f.regions[".zone-draw-panel"].innerHTML,
    /role="alert"><ul><li>Give the line a name<\/li><\/ul>/,
  );
  // The segment stays dashed until the line is finished.
  assert.match(
    f.regions[".zone-overlay"].innerHTML,
    /<line class="zone-overlay-line zone-draft"/,
  );
  f.press("finish-line");
  assert.equal(f.focused.at(-1), "finish-line");
  f.typeName("Gate");
  f.press("finish-line");
  assert.equal(editor.draft, null);
  assert.equal(editor.lineDrafts[0].name, "Gate");
  assert.equal(f.focused.at(-1), "draw-line");
});

test("TestU3_27_01_AThirdClickOnTheImageKeepsTheEndpoints", async () => {
  const f = fixture();
  await drawingLine(f);
  f.typeName("");
  f.clickImage(...onImage(0.2, 0.4));
  f.clickImage(...onImage(0.6, 0.8));
  f.clickImage(...onImage(0.9, 0.1));
  assert.deepEqual(zoneEditor(f.grid).draft.points, [
    { x: 0.2, y: 0.4 },
    { x: 0.6, y: 0.8 },
  ]);
  assert.match(
    f.regions[".zone-draw-panel"].innerHTML,
    /<li>Give the line a name<\/li>/,
  );
});

test("TestU3_27_05_UndoPointRemovesTheEndThenTheStart", async () => {
  const f = fixture();
  await drawingLine(f);
  // Too short: the end is within 0.001 of the start.
  f.clickImage(...onImage(0.2, 0.4));
  f.clickImage(...onImage(0.2005, 0.4));
  assert.match(
    f.regions[".zone-draw-panel"].innerHTML,
    /<li>The start and end are too close together; keep them at least 0.001 apart<\/li>/,
  );
  // The problem shows above the image too, as the panel may be off screen.
  assert.match(
    f.regions[".zone-toolbar"].innerHTML,
    /<span class="zone-edit-note zone-edit-problem">The start and end are too close together; keep them at least 0.001 apart<\/span>/,
  );
  f.press("undo-point");
  assert.deepEqual(zoneEditor(f.grid).draft.points, [{ x: 0.2, y: 0.4 }]);
  assert.match(
    f.regions[".zone-toolbar"].innerHTML,
    /Click the start and then the end/,
  );
  assert.equal(f.focused.at(-1), "undo-point");
  f.press("undo-point");
  assert.deepEqual(zoneEditor(f.grid).draft.points, []);
  assert.equal(f.focused.at(-1), "name");
});

test("TestU3_27_08_CancelEscapeAndDiscardDropTheLine", async () => {
  const f = fixture();
  await drawingLine(f);
  f.clickImage(...onImage(0.2, 0.4));
  f.press("cancel-drawing");
  assert.equal(zoneEditor(f.grid).draft, null);
  assert.equal(f.regions[".zone-overlay"].hidden, true);
  assert.equal(f.focused.at(-1), "draw-line");

  f.press("draw-line");
  f.clickImage(...onImage(0.2, 0.4));
  assert.equal(f.key("Escape"), true);
  assert.equal(zoneEditor(f.grid).draft, null);
  assert.equal(f.focused.at(-1), "draw-line");

  // Discard drops a finished but unsaved line, and a draft.
  f.press("draw-line");
  f.clickImage(...onImage(0.2, 0.4));
  f.clickImage(...onImage(0.6, 0.8));
  f.press("draw-line");
  f.clickImage(...onImage(0.1, 0.1));
  await f.discard();
  const editor = zoneEditor(f.grid);
  assert.deepEqual(editor.lineDrafts, []);
  assert.equal(editor.draft, null);
  assert.equal(f.regions[".zone-overlay"].hidden, true);
  assert.equal(f.regions[".zone-draft-list"].innerHTML, "");
  assert.match(f.grid.innerHTML, /2 zones · 1 line configured/);
  assert.deepEqual(f.confirms, []);
});

test("TestU3_27_03_DrawingALineDoesNotCallTheAPI", async () => {
  const f = fixture();
  const requests = [];
  const fetchCameras = async (path) => {
    requests.push(path);
    return noSavedZones(path);
  };
  initZonesLines(f.grid, fetchCameras, f.win);
  await loadZonesLines(f.grid, fetchCameras, f.win);
  f.press("edit");
  f.press("draw-line");
  f.clickImage(...onImage(0.2, 0.4));
  f.clickImage(...onImage(0.6, 0.8));
  await tick();
  assert.deepEqual(requests, [
    "/cameras",
    "/cameras/database-uuid/zones",
    "/cameras/database-uuid/lines",
  ]);
  assert.equal(zoneEditor(f.grid).camera.line_count, 1);
});

test("Leaving asks once a line has a point or is finished", async () => {
  const f = fixture();
  await drawingLine(f);
  let prevented = 0;
  const unload = { preventDefault: () => prevented++ };
  f.listeners.beforeunload(unload);
  assert.equal(prevented, 0);
  f.clickImage(...onImage(0.2, 0.4));
  f.listeners.beforeunload(unload);
  assert.equal(prevented, 1);
  f.clickImage(...onImage(0.6, 0.8));
  assert.equal(zoneEditor(f.grid).draft, null);
  f.allCameras();
  assert.deepEqual(f.confirms, [LEAVE_MESSAGE]);
});

test("TestU3_27_12_TheOtherToolIsLockedWhileADraftHasPoints", async () => {
  const f = fixture();
  await drawing(f);
  const toolbar = f.regions[".zone-toolbar"];
  // An empty zone draft can still be switched for a line.
  assert.match(
    toolbar.innerHTML,
    /data-zone-action="draw-line" aria-pressed="false">/,
  );
  f.clickImage(...onImage(0.1, 0.1));
  assert.match(
    toolbar.innerHTML,
    /data-zone-action="draw-line" aria-pressed="false" disabled>/,
  );
  // Pressing it anyway keeps the zone and its corner.
  f.press("draw-line");
  assert.equal(zoneEditor(f.grid).draft.kind, "zone");
  assert.equal(zoneEditor(f.grid).draft.points.length, 1);
  // Draw zone still stops drawing, and then both tools are free.
  f.press("draw-zone");
  assert.equal(zoneEditor(f.grid).draft, null);
  assert.doesNotMatch(toolbar.innerHTML, / disabled/);
  // The same holds the other way round.
  f.press("draw-line");
  f.clickImage(...onImage(0.2, 0.4));
  assert.match(
    toolbar.innerHTML,
    /data-zone-action="draw-zone" aria-pressed="false" disabled>/,
  );
  f.press("draw-zone");
  assert.equal(zoneEditor(f.grid).draft.kind, "line");
});

test("A line left unfinished describes its direction with the name typed", async () => {
  const f = fixture();
  await drawingLine(f);
  f.typeName(" ");
  f.clickImage(...onImage(0.2, 0.4));
  f.clickImage(...onImage(0.6, 0.8));
  // Without a name the line is not finished, and still has a direction.
  assert.equal(zoneEditor(f.grid).draft.points.length, 2);
  f.typeName("Gate");
  assert.match(
    f.regions[".zone-overlay"].innerHTML,
    /<li>Gate: from \[0\.200, 0\.400\] to \[0\.600, 0\.800\]\. Side A is to the left of the direction, side B to the right\.<\/li>/,
  );
});

test("TestU3_27_02_AFinishedLineCanBeRenamedInTheList", async () => {
  const f = fixture();
  await drawingLine(f);
  f.clickImage(...onImage(0.2, 0.4));
  f.clickImage(...onImage(0.6, 0.8));
  const list = f.regions[".zone-draft-list"].innerHTML;
  assert.match(
    list,
    /<input type="text" class="zone-draft-name" data-draft-name data-kind="line" data-index="0" maxlength="60" value="New line 2" aria-label="Name of unsaved line 1" \/>/,
  );
  const field = {
    value: "  Main gate ",
    dataset: { kind: "line", index: "0" },
    matches: (selector) => selector === "[data-draft-name]",
  };
  f.handlers.input({ target: field });
  const editor = zoneEditor(f.grid);
  assert.equal(editor.lineDrafts[0].name, "Main gate");
  assert.match(f.regions[".zone-overlay"].innerHTML, />Main gate<\/span>/);
  // The list is not redrawn while typing, so the field keeps its focus.
  assert.equal(f.regions[".zone-draft-list"].innerHTML, list);
  // An empty name is not taken: leaving the field gives the last one back.
  field.value = " ";
  f.handlers.input({ target: field });
  f.handlers.change({ target: field });
  assert.equal(editor.lineDrafts[0].name, "Main gate");
  assert.equal(field.value, "Main gate");
  assert.match(f.regions[".zone-overlay"].innerHTML, />Main gate<\/span>/);
});

test("Unsaved zones can be renamed in the list too", async () => {
  const f = fixture();
  await drawing(f);
  for (const [x, y] of [
    [0.1, 0.1],
    [0.5, 0.1],
    [0.3, 0.5],
  ])
    f.clickImage(...onImage(x, y));
  f.press("finish-zone");
  f.handlers.input({
    target: {
      value: "Entrance",
      dataset: { kind: "zone", index: "0" },
      matches: (selector) => selector === "[data-draft-name]",
    },
  });
  assert.equal(zoneEditor(f.grid).drafts[0].name, "Entrance");
  assert.match(f.regions[".zone-overlay"].innerHTML, />Entrance<\/span>/);
});

const originalFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = originalFetch;
});

const savedLine = {
  line_id: "saved-line",
  name: "Gate",
  channel_id: "2",
  points: [
    { x: 0.1, y: 0.2 },
    { x: 0.9, y: 0.8 },
  ],
};
const newLine = {
  name: "Exit",
  points: [
    { x: 0.3, y: 0.1 },
    { x: 0.3, y: 0.7 },
  ],
};
const savedZone = {
  zone_id: "saved-zone",
  name: "Platform",
  channel_id: "1",
  polygon: [
    { x: 0.1, y: 0.1 },
    { x: 0.8, y: 0.1 },
    { x: 0.4, y: 0.8 },
  ],
};

async function saveFixture() {
  const f = fixture();
  const read = async (path) =>
    path === "/cameras"
      ? cameras
      : path.endsWith("/lines")
        ? [structuredClone(savedLine)]
        : [structuredClone(savedZone)];
  initZonesLines(f.grid, read, f.win);
  await loadZonesLines(f.grid, read, f.win);
  f.press("edit");
  const editor = zoneEditor(f.grid);
  editor.lineDrafts.push(structuredClone(newLine));
  return { ...f, editor, read };
}

test("TestU3_27_06_SaveSendsFullLineListAndDisplaysTheAnswerWithoutChangingZones", async () => {
  const f = await saveFixture();
  let request;
  const answer = [
    savedLine,
    { ...newLine, name: "Stored exit", line_id: "new-id", channel_id: "1" },
  ];
  globalThis.fetch = async (url, options) => {
    request = { url, options };
    return new Response(JSON.stringify(answer));
  };

  // The real Save changes click handler calls the real API helper.
  await f.press("save");

  assert.equal(request.url, "/api/cameras/database-uuid/lines");
  assert.equal(request.options.method, "PUT");
  // Every line says whether it detects tailgating (U3-32-05).
  assert.deepEqual(JSON.parse(request.options.body), [
    { ...savedLine, tailgating_enabled: false },
    { ...newLine, channel_id: "1", tailgating_enabled: false },
  ]);
  assert.deepEqual(f.editor.zones, [savedZone]);
  assert.deepEqual(f.editor.lines, answer);
  assert.deepEqual(f.editor.lineDrafts, []);
  assert.equal(f.editor.editing, false);
  assert.match(f.regions[".zone-saved-shapes"].innerHTML, /Stored exit/);
  assert.match(f.regions[".zone-save-message"].textContent, /Lines saved/);
});

test("TestU3_27_07_ReopeningTheCameraLoadsSavedNamesAndEndpoints", async () => {
  const f = await saveFixture();
  const answer = [
    savedLine,
    { ...newLine, line_id: "new-id", channel_id: "1" },
  ];
  await saveZonesLines(f.grid, async () => answer);
  const paths = [];

  await loadZonesLines(
    f.grid,
    async (path) => {
      paths.push(path);
      return path.endsWith("/lines") ? answer : f.read(path);
    },
    f.win,
  );

  assert.ok(paths.includes("/cameras/database-uuid/lines"));
  assert.match(
    f.grid.innerHTML,
    /data-line-id="new-id" x1="30" y1="10" x2="30" y2="70"/,
  );
  assert.match(f.grid.innerHTML, />Exit<\/span>/);
  assert.equal(zoneEditor(f.grid).editing, false);
});

test("TestU3_27_04_SaveChecksEveryLineBeforeSendingEitherList", async () => {
  for (const invalid of [
    { ...newLine, name: "" },
    { ...newLine, points: [{ x: 0.2, y: 0.2 }] },
    {
      ...newLine,
      points: [
        { x: 0.2, y: 0.2 },
        { x: 0.2, y: 0.2 },
      ],
    },
    {
      ...newLine,
      points: [
        { x: -0.1, y: 0.2 },
        { x: 0.4, y: 0.2 },
      ],
    },
  ]) {
    const f = await saveFixture();
    f.editor.lines = [{ ...savedLine, ...invalid }];
    f.editor.drafts.push({
      ...savedZone,
      zone_id: undefined,
      name: "New zone",
    });
    let calls = 0;

    await saveZonesLines(f.grid, async () => {
      calls++;
      return [];
    });

    assert.equal(calls, 0);
    assert.equal(f.editor.editing, true);
    assert.equal(f.editor.lineDrafts.length, 1);
    assert.equal(f.editor.drafts.length, 1);
    assert.ok(f.regions[".zone-save-message"].textContent.length > 0);
  }
});

test("TestU3_27_05_ValidationAndNetworkFailuresKeepTheDraftAndExplainTheProblem", async () => {
  for (const [response, message] of [
    [
      () =>
        new Response(JSON.stringify({ detail: [{ msg: "Line is invalid" }] }), {
          status: 422,
        }),
      /Line is invalid/,
    ],
    [
      () =>
        new Response(JSON.stringify({ detail: "Unknown channel" }), {
          status: 422,
        }),
      /Unknown channel/,
    ],
    [
      () => {
        throw new TypeError("Failed to fetch");
      },
      /Could not reach the API/,
    ],
  ]) {
    const f = await saveFixture();
    globalThis.fetch = async () => response();

    await f.press("save");

    assert.equal(f.editor.editing, true);
    assert.deepEqual(f.editor.lineDrafts, [newLine]);
    assert.deepEqual(f.editor.lines, [savedLine]);
    assert.match(f.regions[".zone-save-message"].textContent, message);
    assert.equal(f.editor.saving, false);
  }
});

test("Save changes is disabled with no changes or while either shape is being drawn", async () => {
  const f = await saveFixture();
  for (const kind of ["zone", "line"]) {
    f.press(`draw-${kind}`);
    assert.match(
      renderEditBar(f.editor.camera, f.editor),
      /data-zone-action="save" disabled/,
    );
    let calls = 0;
    await saveZonesLines(f.grid, async () => {
      calls++;
    });
    assert.equal(calls, 0);
    f.press("cancel-drawing");
  }
  f.editor.lineDrafts = [];
  assert.match(
    renderEditBar(f.editor.camera, f.editor),
    /data-zone-action="save" disabled/,
  );
});

test("TestU3_27_06_PartialSaveKeepsOnlyFailedDraftsAndRetrySendsOnlyThatList", async () => {
  for (const failedKind of ["zones", "lines"]) {
    const f = await saveFixture();
    f.editor.drafts.push({
      ...savedZone,
      zone_id: undefined,
      name: "New zone",
    });
    const calls = [];
    const put = async (path, items) => {
      calls.push(path);
      if (path.endsWith(`/${failedKind}`))
        throw Object.assign(new Error("Rejected"), { status: 422 });
      return items.map((item) => ({ ...item, name: `Saved ${item.name}` }));
    };

    await saveZonesLines(f.grid, put);

    assert.equal(calls.length, 2);
    assert.equal(f.editor.editing, true);
    assert.equal(f.editor.drafts.length, failedKind === "zones" ? 1 : 0);
    assert.equal(f.editor.lineDrafts.length, failedKind === "lines" ? 1 : 0);
    assert.match(f.regions[".zone-save-message"].textContent, /saved\./);
    assert.match(f.regions[".zone-save-message"].textContent, /Rejected/);
    assert.match(f.regions[".zone-saved-shapes"].innerHTML, /Saved/);
    const retry = [];
    await saveZonesLines(f.grid, async (path, items) => {
      retry.push(path);
      return items;
    });
    assert.deepEqual(retry, [`/cameras/database-uuid/${failedKind}`]);
    assert.equal(f.editor.editing, false);
  }
});

test("TestU3_32_05_SaveSendsTheTailgatingSettingOfNewAndSavedLines", async () => {
  const f = await saveFixture();
  f.editor.lineDrafts[0].tailgating_enabled = true;
  selectSavedShape(f.editor, "line", "saved-line");
  assert.equal(setSelectedTailgating(f.editor, true), true);
  let body;
  globalThis.fetch = async (url, options) => {
    body = JSON.parse(options.body);
    return new Response(JSON.stringify(body));
  };

  await f.press("save");

  assert.deepEqual(
    body.map((line) => [line.name, line.tailgating_enabled]),
    [
      ["Gate", true],
      ["Exit", true],
    ],
  );
});

test("Saving freezes editing and navigation and ignores duplicate submissions", async () => {
  const f = await saveFixture();
  let finish;
  let calls = 0;
  const pending = saveZonesLines(f.grid, () => {
    calls++;
    return new Promise((resolve) => {
      finish = resolve;
    });
  });
  assert.match(f.bar.innerHTML, /Saving…/);
  assert.match(f.bar.innerHTML, /data-zone-action="discard" disabled/);
  assert.match(f.bar.innerHTML, /data-zone-action="save" disabled/);
  assert.match(f.regions[".zone-toolbar"].innerHTML, /disabled>\+ Draw line/);
  f.press("discard");
  f.press("draw-line");
  await saveZonesLines(f.grid);
  assert.equal(f.editor.editing, true);
  assert.equal(f.editor.draft, undefined);
  assert.equal(confirmLeaveZonesLines({ grid: f.grid, win: f.win }), false);
  assert.equal(calls, 1);

  finish([savedLine, { ...newLine, line_id: "new-id", channel_id: "1" }]);
  await pending;
  assert.equal(f.editor.editing, false);
});

test("TestU3_27_05_FailedInitialLoadCannotReplaceExistingLinesWithAnIncompleteList", async (t) => {
  const f = fixture();
  t.mock.method(console, "warn", () => {});
  await loadZonesLines(
    f.grid,
    async (path) => {
      if (path === "/cameras") return cameras;
      if (path.endsWith("/lines")) throw new Error("Offline");
      return [];
    },
    f.win,
  );
  const editor = zoneEditor(f.grid);
  editor.editing = true;
  editor.lineDrafts.push(newLine);
  let calls = 0;

  await saveZonesLines(f.grid, async () => {
    calls++;
  });

  assert.equal(calls, 0);
  assert.deepEqual(editor.lineDrafts, [newLine]);
  assert.match(
    f.regions[".zone-save-message"].textContent,
    /Reload the saved lines/,
  );
});

test("TestU3_14_04_InvalidZonePreventsSavingBothListsAndKeepsDrafts", async () => {
  const f = await saveFixture();
  f.editor.drafts.push({ name: "Bad zone", polygon: [{ x: 0.2, y: 0.2 }] });
  let calls = 0;

  await saveZonesLines(f.grid, async () => {
    calls++;
    return [];
  });

  assert.equal(calls, 0);
  assert.equal(f.editor.editing, true);
  assert.equal(f.editor.lineDrafts.length, 1);
  assert.equal(f.editor.drafts.length, 1);
  assert.match(
    f.regions[".zone-save-message"].textContent,
    /at least 3 corners/,
  );
});

test("TestU3_27_06_SavingBothListsUsesServerIDsAndLeavesEditMode", async () => {
  const f = await saveFixture();
  f.editor.drafts.push({ ...savedZone, zone_id: undefined, name: "New zone" });
  const calls = [];

  await saveZonesLines(f.grid, async (path, items) => {
    calls.push(path);
    const id = path.endsWith("/lines") ? "line_id" : "zone_id";
    return items.map((item) => ({ ...item, [id]: item[id] ?? "server-id" }));
  });

  assert.deepEqual(calls.sort(), [
    "/cameras/database-uuid/lines",
    "/cameras/database-uuid/zones",
  ]);
  assert.equal(f.editor.editing, false);
  assert.deepEqual(f.editor.lineDrafts, []);
  assert.deepEqual(f.editor.drafts, []);
  assert.equal(f.editor.lines[1].line_id, "server-id");
  assert.equal(f.editor.zones[1].zone_id, "server-id");
});

test("An empty drawing explains why finished shapes cannot be saved", async () => {
  const f = await saveFixture();
  for (const kind of ["zone", "line"]) {
    f.press(`draw-${kind}`);
    assert.equal(f.editor.draft.points.length, 0);
    assert.match(f.bar.innerHTML, /Finish or cancel the drawing to save/);
    assert.match(f.bar.innerHTML, /data-zone-action="save" disabled/);
    f.press("cancel-drawing");
    assert.match(f.bar.innerHTML, /data-zone-action="save">/);
  }
});

test("TestU3_27_05_SaveShowsReadableIndexedFastAPIValidationMessages", async () => {
  const f = await saveFixture();
  globalThis.fetch = async () =>
    new Response(
      JSON.stringify({
        detail: [
          {
            loc: ["body", 1, "name"],
            msg: "Value error, Give the line a name",
          },
        ],
      }),
      { status: 422 },
    );

  await f.press("save");

  assert.match(
    f.regions[".zone-save-message"].textContent,
    /Item 2: Give the line a name/,
  );
  assert.doesNotMatch(
    f.regions[".zone-save-message"].textContent,
    /Value error,/,
  );
  assert.deepEqual(f.editor.lineDrafts, [newLine]);
});

test("Navigation during saving explains why leaving is blocked and success clears selection", async () => {
  const f = await saveFixture();
  f.editor.selected = { type: "line", id: "saved-line" };
  let finish;
  const pending = saveZonesLines(
    f.grid,
    () =>
      new Promise((resolve) => {
        finish = resolve;
      }),
  );

  assert.equal(confirmLeaveZonesLines({ grid: f.grid, win: f.win }), false);
  assert.equal(f.regions[".zone-save-message"].hidden, false);
  assert.match(
    f.regions[".zone-save-message"].textContent,
    /Saving…, wait for it to finish/,
  );

  finish([savedLine, { ...newLine, line_id: "server-id", channel_id: "1" }]);
  await pending;
  assert.equal(f.editor.selected, null);
});

const newZone = {
  name: "Walkway",
  polygon: [
    { x: 0.2, y: 0.2 },
    { x: 0.6, y: 0.2 },
    { x: 0.4, y: 0.6 },
  ],
};

async function zoneSaveFixture() {
  const f = await saveFixture();
  f.editor.lineDrafts = [];
  return f;
}

function drawWalkway(f) {
  f.press("draw-zone");
  f.typeName(newZone.name);
  for (const { x, y } of newZone.polygon) f.clickImage(...onImage(x, y));
  f.press("finish-zone");
}

test("TestU3_14_06_SaveNewZoneSendsFullListAndShowsSavedAnswerWithoutChangingLines", async () => {
  const f = await zoneSaveFixture();
  drawWalkway(f);
  const requests = [];
  const stored = {
    ...newZone,
    name: "Stored walkway",
    channel_id: "1",
    zone_id: "server-zone",
  };
  globalThis.fetch = async (url, options) => {
    requests.push({ url, options });
    return new Response(JSON.stringify([savedZone, stored]));
  };

  await f.press("save");

  assert.equal(requests.length, 1);
  assert.equal(requests[0].url, "/api/cameras/database-uuid/zones");
  assert.equal(requests[0].options.method, "PUT");
  assert.deepEqual(JSON.parse(requests[0].options.body), [
    savedZone,
    { ...newZone, channel_id: "1" },
  ]);
  assert.deepEqual(f.editor.zones, [savedZone, stored]);
  assert.deepEqual(f.editor.lines, [savedLine]);
  assert.deepEqual(f.editor.drafts, []);
  assert.equal(f.editor.editing, false);
  assert.equal(f.editor.selected, null);
  assert.match(
    f.regions[".zone-saved-shapes"].innerHTML,
    /data-zone-id="server-zone"/,
  );
  assert.match(
    f.regions[".zone-saved-shapes"].innerHTML,
    />Stored walkway<\/span>/,
  );
  assert.match(f.bar.innerHTML, /data-zone-action="edit"/);
  assert.equal(f.regions[".zone-overlay"].hidden, true);
});

test("TestU3_14_07_ReopeningCameraRetrievesSavedZonesWithNamesAndPolygons", async () => {
  const f = await zoneSaveFixture();
  drawWalkway(f);
  let stored = [savedZone];
  globalThis.fetch = async (_url, options) => {
    stored = JSON.parse(options.body).map((zone) => ({
      ...zone,
      zone_id: zone.zone_id ?? "server-zone",
    }));
    return new Response(JSON.stringify(stored));
  };
  await f.press("save");
  const paths = [];

  await loadZonesLines(
    f.grid,
    async (path) => {
      paths.push(path);
      return path.endsWith("/zones") ? stored : f.read(path);
    },
    f.win,
  );

  assert.ok(paths.includes("/cameras/database-uuid/zones"));
  assert.deepEqual(zoneEditor(f.grid).zones, stored);
  assert.match(
    f.grid.innerHTML,
    /data-zone-id="server-zone" points="20,20 60,20 40,60"/,
  );
  assert.match(f.grid.innerHTML, />Walkway<\/span>/);
  assert.match(f.grid.innerHTML, />Platform<\/span>/);
  assert.match(f.grid.innerHTML, /data-line-id="saved-line"/);
  assert.equal(zoneEditor(f.grid).editing, false);
});

test("Save refuses two zones or two lines with the same name", async () => {
  const f = await zoneSaveFixture();
  const requests = [];
  globalThis.fetch = async (url, options) => {
    requests.push({ url, body: JSON.parse(options.body) });
    return new Response(options.body);
  };
  // An AI suggestion named as the saved zone, and a line as the saved line.
  f.editor.drafts.push({ ...newZone, name: "platform", suggested: true });
  f.editor.lineDrafts.push({ ...newLine, name: "GATE" });

  await f.press("save");

  assert.deepEqual(requests, []);
  assert.equal(f.editor.editing, true);
  assert.equal(
    f.regions[".zone-save-message"].textContent,
    'Two zones have the same name "Platform"; give each zone on the camera a different name · ' +
      'Two lines have the same name "Gate"; give each line on the camera a different name',
  );

  // Removing the saved zone frees its name; renaming the line does too.
  f.editor.removed.zone.add("saved-zone");
  f.editor.lineDrafts[0].name = "Exit";
  await f.press("save");

  assert.deepEqual(
    requests.map(({ url, body }) => [url, body.map((item) => item.name)]),
    [
      ["/api/cameras/database-uuid/zones", ["platform"]],
      ["/api/cameras/database-uuid/lines", ["Gate", "Exit"]],
    ],
  );
});

test("Saved zones with the same name load and can be renamed apart", async () => {
  const f = fixture();
  const twins = [
    savedZone,
    { ...savedZone, zone_id: "twin-zone", name: "platform" },
  ];
  const read = async (path) =>
    path === "/cameras" ? cameras : path.endsWith("/zones") ? twins : [];
  initZonesLines(f.grid, read, f.win);
  await loadZonesLines(f.grid, read, f.win);
  const editor = zoneEditor(f.grid);
  assert.deepEqual(editor.zones, twins);
  assert.match(f.grid.innerHTML, /data-zone-id="twin-zone"/);

  f.press("edit");
  editor.zoneEdits["twin-zone"] = { ...twins[1], name: "Platform 2" };
  const requests = [];
  globalThis.fetch = async (url, options) => {
    requests.push(JSON.parse(options.body).map((zone) => zone.name));
    return new Response(options.body);
  };
  await f.press("save");

  assert.deepEqual(requests, [["Platform", "Platform 2"]]);
  assert.equal(editor.editing, false);
});

test("TestU3_14_04_SaveRevalidatesEveryZoneBeforeSendingAndRetainsInvalidDrafts", async () => {
  for (const invalid of [
    { ...newZone, name: "" },
    { ...newZone, polygon: newZone.polygon.slice(0, 2) },
    { ...newZone, polygon: [{ x: -0.1, y: 0.2 }, ...newZone.polygon.slice(1)] },
    {
      ...newZone,
      polygon: [
        { x: 0.2, y: 0.2 },
        { x: 0.8, y: 0.8 },
        { x: 0.8, y: 0.2 },
        { x: 0.2, y: 0.8 },
      ],
    },
    {
      ...newZone,
      polygon: [
        { x: 0.2, y: 0.2 },
        { x: 0.201, y: 0.2 },
        { x: 0.2, y: 0.201 },
      ],
    },
  ]) {
    for (const invalidSavedZone of [false, true]) {
      const f = await zoneSaveFixture();
      f.editor.drafts.push(
        structuredClone(invalidSavedZone ? newZone : invalid),
      );
      if (invalidSavedZone) f.editor.zones = [{ ...savedZone, ...invalid }];
      let requests = 0;
      globalThis.fetch = async () => {
        requests++;
        return new Response("[]");
      };

      await f.press("save");

      assert.equal(requests, 0);
      assert.equal(f.editor.drafts.length, 1);
      assert.equal(f.editor.editing, true);
      assert.deepEqual(f.editor.lines, [savedLine]);
      assert.equal(f.regions[".zone-save-message"].hidden, false);
      assert.ok(f.regions[".zone-save-message"].textContent.length > 0);
    }
  }
});

test("TestU3_14_05_ZoneSaveErrorsExplainTheProblemAndRetainDraftsAndSavedConfiguration", async () => {
  for (const [respond, message] of [
    [
      () =>
        new Response(
          JSON.stringify({
            detail: [
              {
                loc: ["body", 1, "polygon"],
                msg: "Value error, The zone is too small",
              },
            ],
          }),
          { status: 422 },
        ),
      /Item 2: The zone is too small/,
    ],
    [
      () =>
        new Response(JSON.stringify({ detail: "Could not save zones" }), {
          status: 503,
        }),
      /Could not save zones/,
    ],
    [
      () => {
        throw new TypeError("Failed to fetch");
      },
      /Could not reach the API/,
    ],
  ]) {
    const f = await zoneSaveFixture();
    drawWalkway(f);
    globalThis.fetch = async () => respond();

    await f.press("save");

    assert.deepEqual(f.editor.drafts, [newZone]);
    assert.deepEqual(f.editor.zones, [savedZone]);
    assert.deepEqual(f.editor.lines, [savedLine]);
    assert.equal(f.editor.editing, true);
    assert.equal(f.editor.saving, false);
    assert.match(f.regions[".zone-save-message"].textContent, message);
    assert.match(f.bar.innerHTML, /data-zone-action="save">/);
  }
});

test("TestU3_14_05_FailedInitialZoneLoadCannotOverwriteTheCameraConfiguration", async (t) => {
  const f = fixture();
  t.mock.method(console, "warn", () => {});
  const read = async (path) => {
    if (path === "/cameras") return cameras;
    if (path.endsWith("/zones")) throw new Error("Offline");
    return [savedLine];
  };
  initZonesLines(f.grid, read, f.win);
  await loadZonesLines(f.grid, read, f.win);
  // Edit is disabled while the zones are not loaded; the save guard
  // must still hold if editing was started anyway.
  zoneEditor(f.grid).editing = true;
  drawWalkway(f);
  let requests = 0;
  globalThis.fetch = async () => {
    requests++;
    return new Response("[]");
  };

  await f.press("save");

  assert.equal(requests, 0);
  assert.deepEqual(zoneEditor(f.grid).drafts, [newZone]);
  assert.equal(zoneEditor(f.grid).editing, true);
  assert.match(
    f.regions[".zone-save-message"].textContent,
    /Reload the saved zones/,
  );
});

// The saved zones fail to load until zonesOk() is called; requests are
// counted per path.
async function failedZonesFixture() {
  const f = fixture();
  let zonesOk = false;
  const calls = { zones: 0, lines: 0 };
  const read = async (path) => {
    if (path === "/cameras") return cameras;
    if (path.endsWith("/zones")) {
      calls.zones++;
      if (!zonesOk) throw new Error("Offline");
      return [structuredClone(savedZone)];
    }
    calls.lines++;
    return [structuredClone(savedLine)];
  };
  initZonesLines(f.grid, read, f.win);
  await loadZonesLines(f.grid, read, f.win);
  return {
    ...f,
    calls,
    editor: zoneEditor(f.grid),
    zonesOk() {
      zonesOk = true;
    },
  };
}

test("Edit is disabled with a reason while the saved zones or lines could not be loaded", async (t) => {
  t.mock.method(console, "warn", () => {});
  const f = await failedZonesFixture();

  f.press("edit");

  assert.match(
    f.bar.innerHTML,
    /Saved zones could not be loaded, so they cannot be edited\.[\s\S]*data-zone-action="edit" disabled>/,
  );
  assert.equal(f.editor.editing, false);
  assert.match(
    renderEditBar(cameras[0], {
      editing: false,
      zonesError: true,
      linesError: true,
    }),
    /Saved zones and lines could not be loaded, so they cannot be edited\.[\s\S]*data-zone-action="edit" disabled>/,
  );
  assert.match(
    renderEditBar(cameras[0], { editing: false, linesError: true }),
    /Saved lines could not be loaded/,
  );
  assert.match(
    renderEditBar(cameras[0], { editing: false }),
    /data-zone-action="edit">/,
  );
});

test("Retry loads only the failed saved list again, draws it and enables Edit", async (t) => {
  t.mock.method(console, "warn", () => {});
  const f = await failedZonesFixture();
  assert.match(
    f.regions[".zone-load-errors"].innerHTML,
    /Could not load saved zones\. <button [^>]*data-zone-action="reload-saved" data-kind="zones"[^>]*>Retry<\/button>/,
  );
  f.zonesOk();

  await f.press("reload-saved", { kind: "zones" });

  assert.deepEqual(f.calls, { zones: 2, lines: 1 });
  assert.equal(f.editor.zonesError, false);
  assert.deepEqual(f.editor.zones, [savedZone]);
  assert.deepEqual(f.editor.lines, [savedLine]);
  assert.equal(f.regions[".zone-load-errors"].innerHTML, "");
  assert.match(f.regions[".zone-saved-geometry"].innerHTML, /saved-zone/);
  assert.match(f.bar.innerHTML, /data-zone-action="edit">/);
  assert.doesNotMatch(f.bar.innerHTML, /could not be loaded/);
  assert.deepEqual(f.focused, ["edit"]);
  f.press("edit");
  assert.equal(f.editor.editing, true);
});

test("A failed Retry keeps the error and the disabled Edit and allows another Retry", async (t) => {
  t.mock.method(console, "warn", () => {});
  const f = await failedZonesFixture();
  let release;
  f.editor.fetchJson = (path) =>
    new Promise((_resolve, reject) => {
      release = () => reject(new Error(`Offline: ${path}`));
    });

  const pending = f.press("reload-saved", { kind: "zones" });
  assert.match(
    f.regions[".zone-load-errors"].innerHTML,
    /data-kind="zones" aria-busy="true" disabled>Retrying…<\/button>/,
  );
  f.press("reload-saved", { kind: "zones" });
  release();
  await pending;

  assert.equal(f.editor.zonesError, true);
  assert.deepEqual(f.editor.zones, []);
  assert.match(
    f.regions[".zone-load-errors"].innerHTML,
    /Could not load saved zones\. <button [^>]*aria-busy="false">Retry<\/button>/,
  );
  assert.match(f.bar.innerHTML, /data-zone-action="edit" disabled>/);
  assert.deepEqual(f.focused, ["reload-saved"]);
});

test("A Retry in Edit mode keeps unsaved drafts, geometry edits and staged removals", async (t) => {
  t.mock.method(console, "warn", () => {});
  const f = fixture();
  let linesOk = false;
  const read = async (path) => {
    if (path === "/cameras") return cameras;
    if (path.endsWith("/zones")) return [structuredClone(savedZone)];
    if (!linesOk) throw new Error("Offline");
    return [structuredClone(savedLine)];
  };
  initZonesLines(f.grid, read, f.win);
  await loadZonesLines(f.grid, read, f.win);
  const editor = zoneEditor(f.grid);
  editor.editing = true;
  editor.drafts.push(structuredClone(newZone));
  editor.lineDrafts.push(structuredClone(newLine));
  const moved = structuredClone(savedZone.polygon);
  moved[0] = { x: 0.15, y: 0.15 };
  editor.zoneEdits["saved-zone"] = { ...savedZone, polygon: moved };
  editor.removed.zone.add("saved-zone");
  linesOk = true;

  await f.press("reload-saved", { kind: "lines" });

  assert.equal(editor.linesError, false);
  assert.deepEqual(editor.lines, [savedLine]);
  assert.equal(editor.editing, true);
  assert.deepEqual(editor.drafts, [newZone]);
  assert.deepEqual(editor.lineDrafts, [newLine]);
  assert.deepEqual(editor.zoneEdits["saved-zone"].polygon, moved);
  assert.deepEqual([...editor.removed.zone], ["saved-zone"]);
  assert.match(f.bar.innerHTML, /Unsaved changes/);
});

test("A Retry answer for a camera that was left is ignored", async (t) => {
  t.mock.method(console, "warn", () => {});
  const f = await failedZonesFixture();
  let release;
  f.editor.fetchJson = () =>
    new Promise((resolve) => {
      release = () => resolve([structuredClone(savedZone)]);
    });

  const pending = f.press("reload-saved", { kind: "zones" });
  resetZonesLines(f.grid);
  release();
  await pending;

  assert.equal(f.editor.zonesError, true);
  assert.deepEqual(f.editor.zones, []);
});

test("Zone saving is disabled without changes and while drawing and locks controls while pending", async () => {
  const f = await zoneSaveFixture();
  assert.match(f.bar.innerHTML, /data-zone-action="save" disabled/);
  let calls = 0;
  await saveZonesLines(f.grid, async () => {
    calls++;
    return [];
  });
  assert.equal(calls, 0);
  f.press("draw-zone");
  f.clickImage(...onImage(0.2, 0.2));
  assert.match(f.bar.innerHTML, /data-zone-action="save" disabled/);
  await saveZonesLines(f.grid, async () => {
    calls++;
    return [];
  });
  assert.equal(calls, 0);
  f.press("cancel-drawing");
  drawWalkway(f);
  const controls = [{ disabled: false }, { disabled: false }];
  f.grid.querySelectorAll = () => controls;
  let finish;
  globalThis.fetch = () =>
    new Promise((resolve) => {
      finish = resolve;
    });

  const pending = f.press("save");

  assert.match(f.bar.innerHTML, /Saving…/);
  assert.match(f.bar.innerHTML, /data-zone-action="save" disabled/);
  assert.match(f.bar.innerHTML, /data-zone-action="discard" disabled/);
  assert.ok(controls.every((control) => control.disabled));
  assert.equal(confirmLeaveZonesLines({ grid: f.grid, win: f.win }), false);
  finish(
    new Response(
      JSON.stringify([
        savedZone,
        { ...newZone, zone_id: "server-zone", channel_id: "1" },
      ]),
    ),
  );
  await pending;
  assert.equal(f.editor.editing, false);
});

// ------------------------------------------------ AI zone suggestions (T3-12)

const suggestedLane = {
  name: "Traffic lane A",
  polygon: [
    { x: 0.5, y: 0.5 },
    { x: 0.7, y: 0.5 },
    { x: 0.7, y: 1 },
  ],
};
const suggestedGrass = {
  name: "Grass",
  polygon: [
    { x: 0.05, y: 0.05 },
    { x: 0.3, y: 0.05 },
    { x: 0.3, y: 0.3 },
    { x: 0.05, y: 0.3 },
  ],
};

// The camera with a saved zone, an API key in Part 3, in Edit mode.
async function suggestFixture({ zoneSuggestions = true } = {}) {
  const f = fixture();
  const suggestCameras = cameras.map((camera) => ({
    ...camera,
    zone_suggestions: zoneSuggestions,
  }));
  const read = async (path) =>
    path === "/cameras"
      ? suggestCameras
      : path.endsWith("/lines")
        ? []
        : [structuredClone(savedZone)];
  initZonesLines(f.grid, read, f.win);
  await loadZonesLines(f.grid, read, f.win);
  f.press("edit");
  return { ...f, editor: zoneEditor(f.grid) };
}

const answer =
  (zones, discarded = 0) =>
  async () => ({
    zones: structuredClone(zones),
    discarded,
    model: "claude-opus-5-5",
  });

function clickWith(f, dataset) {
  return f.handlers.click({
    target: {
      closest: (selector) =>
        selector.startsWith("button") ? { dataset } : null,
    },
    button: 0,
    preventDefault() {},
  });
}

test("TestU3_12_01_SuggestWithAIIsAToolInEditMode", async () => {
  const f = await suggestFixture();

  const tools = f.regions[".zone-toolbar"].innerHTML;

  assert.match(
    tools,
    /<button type="button" class="control zone-suggest" data-zone-action="suggest-zones" aria-busy="false">Suggest with AI<\/button>/,
  );
});

test("Suggest with AI is not offered without an API key in Part 3", async () => {
  const f = await suggestFixture({ zoneSuggestions: false });

  assert.doesNotMatch(f.regions[".zone-toolbar"].innerHTML, /Suggest with AI/);
});

test("Suggest with AI needs the camera image", async () => {
  const f = await suggestFixture();
  f.editor.camera = { ...f.editor.camera, status: "offline" };
  assert.doesNotMatch(
    renderEditTools(f.editor.camera, f.editor),
    /data-zone-action="suggest-zones" aria-busy="false" disabled>/,
  );
  f.editor.snapshotUnavailable = true;

  const tools = renderEditTools(f.editor.camera, f.editor);

  assert.match(
    tools,
    /data-zone-action="suggest-zones" aria-busy="false" disabled>/,
  );
});

test("Suggest with AI waits while a zone with corners is drawn", async () => {
  const f = await suggestFixture();
  f.press("draw-zone");
  f.clickImage(180, 95);
  let asked = false;

  await suggestZones(f.grid, async () => {
    asked = true;
    return { zones: [] };
  });

  assert.equal(asked, false);
  assert.match(
    f.regions[".zone-toolbar"].innerHTML,
    /data-zone-action="suggest-zones" aria-busy="false" disabled>/,
  );
});

test("TestU3_12_02_GeneratingShowsProgressAndLocksTheEditor", async () => {
  const f = await suggestFixture();
  let reply;
  const pending = suggestZones(
    f.grid,
    () => new Promise((resolve) => (reply = resolve)),
  );

  assert.equal(f.editor.suggesting, true);
  assert.match(
    f.bar.innerHTML,
    /role="status"><span class="zone-busy" aria-hidden="true"><\/span>Generating zone suggestions…/,
  );
  assert.match(f.bar.innerHTML, /data-zone-action="discard" disabled>/);
  assert.match(f.bar.innerHTML, /data-zone-action="save" disabled>/);
  const tools = f.regions[".zone-toolbar"].innerHTML;
  assert.match(tools, /aria-busy="true" disabled>Suggesting…<\/button>/);
  assert.match(
    tools,
    /data-zone-action="draw-zone" aria-pressed="false" disabled>/,
  );
  assert.match(tools, /This can take up to a minute/);

  reply({ zones: [] });
  await pending;

  assert.equal(f.editor.suggesting, false);
  assert.match(
    f.regions[".zone-toolbar"].innerHTML,
    /aria-busy="false">Suggest with AI/,
  );
});

test("TestU3_12_03_SuggestionsAreDrawnOnTheCameraImage", async () => {
  const f = await suggestFixture();

  await suggestZones(f.grid, answer([suggestedLane, suggestedGrass]));

  const overlay = f.regions[".zone-overlay"];
  assert.equal(overlay.hidden, false);
  assert.match(
    overlay.innerHTML,
    /<polygon class="zone-shape is-suggested" data-draft-zone="\d+" points="0.5,0.5 0.7,0.5 0.7,1"/,
  );
  assert.match(overlay.innerHTML, />Traffic lane A<\/span>/);
  assert.match(overlay.innerHTML, />Grass<\/span>/);
});

test("TestU3_12_04_SuggestionsAreListedWithCornersAndMarkedUnsaved", async () => {
  const f = await suggestFixture();

  await suggestZones(f.grid, answer([suggestedLane]));

  const list = f.regions[".zone-draft-list"].innerHTML;
  assert.match(list, /value="Traffic lane A"/);
  assert.match(list, /<span class="zone-unsaved-tag">Unsaved<\/span>/);
  assert.match(list, /AI suggestion/);
  assert.match(
    list,
    /<li>1 · \[0\.500, 0\.500\]<\/li><li>2 · \[0\.700, 0\.500\]<\/li><li>3 · \[0\.700, 1\.000\]<\/li>/,
  );
  assert.match(f.bar.innerHTML, /Unsaved changes/);
  assert.match(
    f.regions[".zone-save-message"].textContent,
    /^1 suggested zone added as unsaved\./,
  );
});

test("TestU3_12_05_SaveChangesSavesTheSuggestions", async () => {
  const f = await suggestFixture();
  await suggestZones(f.grid, answer([suggestedLane]));
  let request;
  globalThis.fetch = async (url, options) => {
    request = { url, options };
    return new Response(
      JSON.stringify([
        savedZone,
        { ...suggestedLane, zone_id: "new-zone", channel_id: "1" },
      ]),
    );
  };

  await f.press("save");

  assert.equal(request.url, "/api/cameras/database-uuid/zones");
  assert.deepEqual(JSON.parse(request.options.body), [
    savedZone,
    { ...suggestedLane, channel_id: "1" },
  ]);
  assert.deepEqual(f.editor.drafts, []);
  assert.equal(f.editor.editing, false);
  assert.match(f.regions[".zone-saved-shapes"].innerHTML, /Traffic lane A/);
});

test("TestU3_12_06_RejectRemovesTheSuggestionsAndSavesNothing", async () => {
  const f = await suggestFixture();
  await suggestZones(f.grid, answer([suggestedLane, suggestedGrass]));
  let saved = false;
  globalThis.fetch = async () => {
    saved = true;
    return new Response("[]");
  };
  assert.match(
    f.bar.innerHTML,
    /data-zone-action="reject-suggestions">Reject suggestions/,
  );

  f.press("reject-suggestions");

  assert.equal(saved, false);
  assert.deepEqual(f.editor.drafts, []);
  assert.deepEqual(f.editor.zones, [savedZone]);
  assert.doesNotMatch(f.bar.innerHTML, /Reject suggestions/);
  assert.match(f.bar.innerHTML, /No changes yet/);
  assert.equal(f.regions[".zone-overlay"].hidden, true);
  assert.equal(
    f.regions[".zone-save-message"].textContent,
    "Suggestions removed. Nothing was saved.",
  );
});

test("Rejecting suggestions keeps zones drawn by hand", async () => {
  const f = await suggestFixture();
  const drawn = { name: "Drawn", polygon: suggestedGrass.polygon };
  f.editor.drafts.push(drawn);
  await suggestZones(f.grid, answer([suggestedLane]));

  f.press("reject-suggestions");

  assert.deepEqual(f.editor.drafts, [drawn]);
  assert.match(f.bar.innerHTML, /Unsaved changes/);
});

test("One suggestion can be removed from the list", async () => {
  const f = await suggestFixture();
  await suggestZones(f.grid, answer([suggestedLane, suggestedGrass]));

  clickWith(f, { zoneAction: "remove-suggestion", index: "0" });

  assert.deepEqual(
    f.editor.drafts.map((zone) => zone.name),
    ["Grass"],
  );
  assert.doesNotMatch(
    f.regions[".zone-draft-list"].innerHTML,
    /Traffic lane A/,
  );
});

test("TestU3_12_07_NoSuggestionsShowsAMessageAndAllowsRetryOrDrawing", async () => {
  const f = await suggestFixture();

  await suggestZones(f.grid, answer([]));

  assert.equal(
    f.regions[".zone-save-message"].textContent,
    "No zones could be suggested for this image. Try again, or draw the zones manually.",
  );
  assert.equal(f.regions[".zone-save-message"].hidden, false);
  const tools = f.regions[".zone-toolbar"].innerHTML;
  assert.match(
    tools,
    /data-zone-action="suggest-zones" aria-busy="false">Suggest with AI/,
  );
  assert.match(tools, /data-zone-action="draw-zone" aria-pressed="false">/);
  assert.deepEqual(f.editor.drafts, []);
});

test("Suggestions left out by the checks are counted in the message", async () => {
  const f = await suggestFixture();
  const crossing = {
    name: "Bow tie",
    polygon: [
      { x: 0.1, y: 0.1 },
      { x: 0.3, y: 0.3 },
      { x: 0.3, y: 0.1 },
      { x: 0.1, y: 0.3 },
    ],
  };

  await suggestZones(f.grid, answer([suggestedLane, crossing], 1));

  assert.equal(f.editor.drafts.length, 1);
  assert.match(
    f.regions[".zone-save-message"].textContent,
    /2 suggestions did not pass the zone checks and were left out\.$/,
  );
});

test("TestU3_12_08_SavedZonesStayAndSuggestionsAreShownInAddition", async () => {
  const f = await suggestFixture();
  const savedShapes = f.regions[".zone-saved-shapes"].innerHTML;

  await suggestZones(f.grid, answer([suggestedLane]));

  assert.deepEqual(f.editor.zones, [savedZone]);
  assert.equal(f.regions[".zone-saved-shapes"].innerHTML, savedShapes);
  assert.equal(f.editor.drafts.length, 1);
  assert.equal(f.editor.drafts[0].suggested, true);
});

test("An API error is shown and the editor can be used again", async () => {
  const f = await suggestFixture();

  await suggestZones(f.grid, async () => {
    const error = new Error("The AI service is busy. Try again in a minute.");
    error.status = 503;
    throw error;
  });

  assert.equal(
    f.regions[".zone-save-message"].textContent,
    "Could not suggest zones: The AI service is busy. Try again in a minute.",
  );
  assert.equal(f.editor.suggesting, false);
  assert.deepEqual(f.editor.drafts, []);
  assert.match(
    f.regions[".zone-toolbar"].innerHTML,
    /aria-busy="false">Suggest with AI/,
  );
});

test("A network failure says the API could not be reached", async () => {
  const f = await suggestFixture();

  await suggestZones(f.grid, async () => {
    throw new TypeError("Failed to fetch");
  });

  assert.match(
    f.regions[".zone-save-message"].textContent,
    /^Could not suggest zones: Could not reach the API or read its response\. Failed to fetch$/,
  );
});

test("Suggestions for a camera that was closed are dropped", async () => {
  const f = await suggestFixture();
  let reply;
  const pending = suggestZones(
    f.grid,
    () => new Promise((resolve) => (reply = resolve)),
  );
  const editor = f.editor;
  resetZonesLines(f.grid);

  reply({ zones: [suggestedLane] });
  await pending;

  assert.equal(zoneEditor(f.grid), null);
  assert.equal(editor.suggesting, false);
});

test("The Suggest with AI click calls the suggestion endpoint", async () => {
  const f = await suggestFixture();
  let request;
  globalThis.fetch = async (url, options) => {
    request = { url, method: options.method };
    return new Response(JSON.stringify({ zones: [], discarded: 0 }));
  };

  await f.press("suggest-zones");

  assert.deepEqual(request, {
    url: "/api/cameras/database-uuid/zones/suggestions",
    method: "POST",
  });
});

test("Leaving with suggestions asks first", async () => {
  const f = await suggestFixture();
  await suggestZones(f.grid, answer([suggestedLane]));

  const left = confirmLeaveZonesLines({ grid: f.grid, win: f.win });

  assert.equal(left, false);
  assert.deepEqual(f.confirms, [LEAVE_MESSAGE]);
});

async function redrawFixture() {
  const f = await saveFixture();
  f.editor.lineDrafts = [];
  return f;
}

function selectExisting(f, kind = "zone") {
  f.select(kind, kind === "zone" ? savedZone.zone_id : savedLine.line_id);
}

function dragExisting(f, index, x, y, type = "pointermove", pointerId = 7) {
  const event = {
    type,
    pointerId,
    button: 0,
    clientX: 100 + 800 * x,
    clientY: 50 + 450 * y,
    target: {
      closest: (selector) =>
        selector === "[data-point-index]"
          ? { dataset: { pointIndex: String(index) } }
          : null,
    },
    preventDefault() {},
  };
  f.handlers[type](event);
}

test("TestU3_13_01_RealPointerHandlersDragZoneCornersAndLineEndpointsOnScaledImage", async () => {
  const f = await redrawFixture();
  let capture;
  f.grid.setPointerCapture = (id) => {
    capture = id;
  };
  f.grid.hasPointerCapture = (id) => capture === id;
  f.grid.releasePointerCapture = () => {
    capture = null;
  };
  const original = structuredClone({
    zones: f.editor.zones,
    lines: f.editor.lines,
  });
  for (const kind of ["zone", "line"]) {
    selectExisting(f, kind);
    assert.match(
      f.regions[".zone-edit-handles"].innerHTML,
      /data-point-index="0"/,
    );
    dragExisting(f, 0, 0.3, 0.4, "pointerdown");
    assert.equal(capture, 7);
    dragExisting(f, 0, 0.4, 0.5, "pointermove", 9);
    dragExisting(f, 0, 0.3, 0.4);
    dragExisting(f, 0, 0.3, 0.4, "pointerup");
    assert.equal(capture, null);
    assert.deepEqual(
      editedItems(f.editor, kind)[0][kind === "zone" ? "polygon" : "points"][0],
      { x: 0.3, y: 0.4 },
    );
    assert.equal(confirmLeaveZonesLines({ grid: f.grid, win: f.win }), false);
  }
  assert.deepEqual({ zones: f.editor.zones, lines: f.editor.lines }, original);
  assert.match(
    f.regions[".zone-saved-shapes"].innerHTML,
    /points="30,40 80,10 40,80"/,
  );
});

test("TestU3_13_09_SelectedNameInputPreviewsRenamingWithoutChangingSavedName", async () => {
  const f = await redrawFixture();
  selectExisting(f, "line");
  f.handlers.input({
    target: {
      value: "Loading gate",
      matches: (selector) => selector === "[data-selected-name]",
    },
  });
  assert.equal(editedItems(f.editor, "line")[0].name, "Loading gate");
  assert.equal(f.editor.lines[0].name, savedLine.name);
  assert.match(
    f.regions[".zone-saved-shapes"].innerHTML,
    />Loading gate<\/span>/,
  );
  assert.match(f.bar.innerHTML, /data-zone-action="save">/);
});

test("TestU3_13_06_RedrawSavesIDsChannelsAndFullListWithoutChangingOtherGeometry", async () => {
  for (const kind of ["zone", "line"]) {
    const f = await redrawFixture();
    selectExisting(f, kind);
    moveSelectedPoint(f.editor, 0, { x: 0.25, y: 0.25 });
    renameSelected(f.editor, "Adjusted");
    const requests = [];
    globalThis.fetch = async (url, options) => {
      const items = JSON.parse(options.body);
      requests.push({ url, items });
      return new Response(
        JSON.stringify(
          items.map((item) => ({ ...item, name: "Stored adjustment" })),
        ),
      );
    };

    await f.press("save");

    const original = kind === "zone" ? savedZone : savedLine;
    const shape = kind === "zone" ? "polygon" : "points";
    assert.equal(requests.length, 1);
    assert.equal(requests[0].url, `/api/cameras/database-uuid/${kind}s`);
    assert.deepEqual(requests[0].items, [
      {
        ...original,
        name: "Adjusted",
        [shape]: [{ x: 0.25, y: 0.25 }, ...original[shape].slice(1)],
        ...(kind === "line" ? { tailgating_enabled: false } : {}),
      },
    ]);
    assert.equal(f.editor.editing, false);
    assert.equal(f.editor[`${kind}s`][0].name, "Stored adjustment");
    assert.deepEqual(f.editor[kind === "zone" ? "lines" : "zones"], [
      kind === "zone" ? savedLine : savedZone,
    ]);
    assert.match(
      f.regions[".zone-saved-shapes"].innerHTML,
      /Stored adjustment/,
    );
  }
});

test("TestU3_13_04_EditedShapesAreValidatedBeforeAnyWriteAndIdentifyTheInvalidShape", async () => {
  for (const kind of ["zone", "line"]) {
    const f = await redrawFixture();
    selectExisting(f, kind);
    const point = kind === "zone" ? savedZone.polygon[1] : savedLine.points[1];
    moveSelectedPoint(f.editor, 0, point);
    renameSelected(f.editor, "");
    let calls = 0;
    globalThis.fetch = async () => {
      calls++;
      return new Response("[]");
    };

    await f.press("save");

    assert.equal(calls, 0);
    assert.equal(f.editor.editing, true);
    assert.match(
      f.regions[".zone-save-message"].textContent,
      new RegExp(kind === "zone" ? savedZone.name : savedLine.name),
    );
    assert.match(
      f.regions[".zone-save-message"].textContent,
      /Give the .* a name/,
    );
    assert.deepEqual(f.editor.zones, [savedZone]);
    assert.deepEqual(f.editor.lines, [savedLine]);
  }
});

test("TestU3_13_05_FailedSaveRetainsEditsAndOriginalsForCorrectionAndRetry", async () => {
  const f = await redrawFixture();
  selectExisting(f);
  renameSelected(f.editor, "Adjusted zone");
  globalThis.fetch = async () =>
    new Response(JSON.stringify({ detail: "Zone cannot be saved" }), {
      status: 422,
    });

  await f.press("save");

  assert.equal(f.editor.editing, true);
  assert.equal(editedItems(f.editor, "zone")[0].name, "Adjusted zone");
  assert.deepEqual(f.editor.zones, [savedZone]);
  assert.match(
    f.regions[".zone-save-message"].textContent,
    /Zone cannot be saved/,
  );
});

test("TestU3_13_06_PartialSaveClearsOnlySuccessfulEditsAndRetrySendsFailedKind", async () => {
  for (const failedKind of ["zone", "line"]) {
    const f = await redrawFixture();
    for (const kind of ["zone", "line"]) {
      selectExisting(f, kind);
      renameSelected(f.editor, `Adjusted ${kind}`);
    }
    await saveZonesLines(f.grid, async (path, items) => {
      if (path.endsWith(`/${failedKind}s`))
        throw Object.assign(new Error("Rejected"), { status: 422 });
      return items;
    });
    assert.equal(f.editor.editing, true);
    assert.equal(
      Object.keys(f.editor.zoneEdits).length,
      failedKind === "zone" ? 1 : 0,
    );
    assert.equal(
      Object.keys(f.editor.lineEdits).length,
      failedKind === "line" ? 1 : 0,
    );
    const retry = [];
    await saveZonesLines(f.grid, async (path, items) => {
      retry.push(path);
      return items;
    });
    assert.deepEqual(retry, [`/cameras/database-uuid/${failedKind}s`]);
    assert.equal(f.editor.editing, false);
  }
});

test("TestU3_13_07_ReloadRetrievesTheUpdatedNameAndBoundaries", async () => {
  const f = await redrawFixture();
  selectExisting(f, "line");
  moveSelectedPoint(f.editor, 0, { x: 0.25, y: 0.25 });
  renameSelected(f.editor, "Adjusted gate");
  let saved;
  await saveZonesLines(f.grid, async (_path, items) => {
    saved = items;
    return items;
  });

  await loadZonesLines(
    f.grid,
    (path) => (path.endsWith("/lines") ? saved : f.read(path)),
    f.win,
  );

  assert.match(f.grid.innerHTML, />Adjusted gate<\/span>/);
  assert.match(f.grid.innerHTML, /data-line-id="saved-line" x1="25" y1="25"/);
});

test("TestU3_13_08_DiscardRestoresSavedShapesAndStopsNavigationWarning", async () => {
  const f = await redrawFixture();
  selectExisting(f);
  moveSelectedPoint(f.editor, 0, { x: 0.2, y: 0.2 });
  renameSelected(f.editor, "Discarded name");

  await f.discard();

  assert.equal(confirmLeaveZonesLines({ grid: f.grid, win: f.win }), true);
  assert.equal(f.editor.editing, false);
  assert.deepEqual(editedItems(f.editor, "zone"), [savedZone]);
  assert.match(f.regions[".zone-saved-shapes"].innerHTML, />Platform<\/span>/);
  assert.doesNotMatch(
    f.regions[".zone-saved-shapes"].innerHTML,
    /Discarded name/,
  );
  assert.equal(f.regions[".zone-edit-handles"].innerHTML, "");
});

test("TestU3_13_15_KeyboardMovementAndCancelledPointersKeepValidCoordinates", async () => {
  const f = await redrawFixture();
  selectExisting(f, "line");
  const target = { closest: () => ({ dataset: { pointIndex: "0" } }) };
  let prevented = false;
  f.handlers.keydown({
    key: "ArrowRight",
    shiftKey: true,
    target,
    preventDefault() {
      prevented = true;
    },
  });
  assert.equal(prevented, true);
  assert.deepEqual(editedItems(f.editor, "line")[0].points[0], {
    x: 0.11,
    y: 0.2,
  });
  dragExisting(f, 0, 0.2, 0.2, "pointerdown");
  dragExisting(f, 0, -1, 2);
  dragExisting(f, 0, -1, 2, "pointercancel");
  assert.equal(f.editor.drag, null);
  assert.deepEqual(editedItems(f.editor, "line")[0].points[0], { x: 0, y: 1 });
});

// The listed coordinates follow a moved point in Edit mode.
test("TestU3_27_13_SavedListShowsTheMovedCoordinates", async () => {
  const f = await redrawFixture();
  selectExisting(f, "line");
  f.handlers.keydown({
    key: "ArrowRight",
    shiftKey: true,
    target: { closest: () => ({ dataset: { pointIndex: "0" } }) },
    preventDefault() {},
  });

  assert.match(
    f.regions[".zone-saved-lists"].innerHTML,
    /<li>Start · \[0\.110, 0\.200\]<\/li>/,
  );
});

// The selected line's coordinates are shown by its handles on the image,
// and follow a moved point. Gate ends at x 0.9, so that label goes
// to the left of its handle.
test("TestU3_27_13_SelectedLineShowsItsCoordinatesOnTheImage", async () => {
  const f = await redrawFixture();
  selectExisting(f, "line");

  const handles = () => f.regions[".zone-edit-handles"].innerHTML;
  assert.match(
    handles(),
    /<button type="button" class="zone-point-coordinate" data-coordinate-index="0" style="left: 10%; top: 20%" aria-label="Type the coordinates of point 1, now \[0\.100, 0\.200\]">\[0\.100, 0\.200\]<\/button>/,
  );
  assert.match(
    handles(),
    /<button type="button" class="zone-point-coordinate is-left" data-coordinate-index="1" style="left: 90%; top: 80%"[^>]*>\[0\.900, 0\.800\]<\/button>/,
  );

  f.handlers.keydown({
    key: "ArrowRight",
    shiftKey: true,
    target: { closest: () => ({ dataset: { pointIndex: "0" } }) },
    preventDefault() {},
  });
  assert.match(handles(), />\[0\.110, 0\.200\]<\/button>/);
});

// A click on a point's coordinates on the image types new ones; Enter
// moves the point, Escape keeps it.
test("TestU3_27_13_TypedCoordinatesOnTheImageMoveThePoint", async () => {
  const f = await redrawFixture();
  selectExisting(f, "line");
  const handles = () => f.regions[".zone-edit-handles"].innerHTML;
  f.handlers.click({
    target: {
      closest: (selector) =>
        selector === "button[data-coordinate-index]"
          ? { dataset: { coordinateIndex: "1" } }
          : null,
    },
  });
  assert.match(handles(), /data-coordinate-fields="1"/);

  const values = { x: "0,75", y: "1.2" };
  const marked = {};
  const fields = {
    dataset: { coordinateFields: "1" },
    querySelector: (selector) => {
      const axis = selector.match(/axis="(\w)"/)[1];
      return {
        value: values[axis],
        setAttribute: (_name, value) => (marked[axis] = value),
        focus() {},
      };
    },
  };
  const key = (name) => {
    let prevented = false;
    f.handlers.keydown({
      key: name,
      target: {
        closest: (selector) => (selector.includes("fields") ? fields : null),
      },
      preventDefault() {
        prevented = true;
      },
    });
    return prevented;
  };

  // y is outside the image: marked, and the point stays.
  assert.equal(key("Enter"), true);
  assert.deepEqual(marked, { x: "false", y: "true" });
  assert.deepEqual(
    editedItems(f.editor, "line")[0].points[1],
    savedLine.points[1],
  );
  assert.match(handles(), /data-coordinate-fields="1"/);

  values.y = "0.25";
  assert.equal(key("Enter"), true);
  assert.deepEqual(editedItems(f.editor, "line")[0].points[1], {
    x: 0.75,
    y: 0.25,
  });
  assert.doesNotMatch(handles(), /data-coordinate-fields/);
  assert.match(handles(), />\[0\.750, 0\.250\]<\/button>/);
  assert.match(f.bar.innerHTML, /Unsaved changes/);

  // Escape closes them without moving the point.
  f.handlers.click({
    target: {
      closest: (selector) =>
        selector === "button[data-coordinate-index]"
          ? { dataset: { coordinateIndex: "0" } }
          : null,
    },
  });
  fields.dataset.coordinateFields = "0";
  values.x = "0.5";
  assert.equal(key("Escape"), true);
  assert.doesNotMatch(handles(), /data-coordinate-fields/);
  assert.deepEqual(
    editedItems(f.editor, "line")[0].points[0],
    savedLine.points[0],
  );
});

test("TestU3_13_06_RedrawRetainsUnselectedShapesOfTheSameKind", async () => {
  const f = await redrawFixture();
  const sibling = {
    ...savedZone,
    zone_id: "another-zone",
    name: "Unchanged platform",
  };
  f.editor.zones.push(structuredClone(sibling));
  selectExisting(f);
  renameSelected(f.editor, "Adjusted platform");
  let payload;

  await saveZonesLines(f.grid, async (_path, items) => {
    payload = items;
    return items;
  });

  assert.equal(payload.length, 2);
  assert.equal(payload[0].zone_id, savedZone.zone_id);
  assert.equal(payload[0].name, "Adjusted platform");
  assert.deepEqual(payload[1], sibling);
  assert.deepEqual(f.editor.lines, [savedLine]);
});

test("Redraw selection keeps unfinished removal controls disabled", async () => {
  const f = await redrawFixture();
  for (const kind of ["zone", "line"]) {
    selectExisting(f, kind);
    assert.match(
      f.regions[".zone-saved-lists"].innerHTML,
      /data-zone-action="remove-zone"/,
    );
    assert.match(
      f.regions[".zone-saved-lists"].innerHTML,
      /data-zone-action="remove-line"/,
    );
    assert.doesNotMatch(
      f.bar.innerHTML,
      /data-zone-action="remove-(zone|line)"/,
    );
    f.handlers.click({
      target: {
        closest: () => ({
          disabled: true,
          dataset: { zoneAction: `remove-${kind}` },
        }),
      },
    });
    assert.equal(f.dialog.open, false);
  }
});

test("TestU3_13_09_RenamingUpdatesSavedListWithoutReplacingFocusedInput", async () => {
  const f = await redrawFixture();
  selectExisting(f, "line");

  const panel = f.regions[".zone-edit-selection"].innerHTML;
  const input = {
    value: "Loading <gate>",
    matches: (selector) => selector === "[data-selected-name]",
  };
  f.grid.ownerDocument.activeElement = input;

  f.handlers.input({ target: input });

  // The edited name appears in both the saved list and image label.
  assert.equal(editedItems(f.editor, "line")[0].name, "Loading <gate>");
  assert.match(
    f.regions[".zone-saved-lists"].innerHTML,
    /Loading &lt;gate&gt;/,
  );
  assert.match(
    f.regions[".zone-saved-shapes"].innerHTML,
    /Loading &lt;gate&gt;/,
  );

  // Renaming must not recreate the selection panel or steal input focus.
  assert.equal(f.regions[".zone-edit-selection"].innerHTML, panel);
  assert.equal(f.grid.ownerDocument.activeElement, input);

  // An empty name remains an unsaved edit until validation.
  input.value = "";
  f.handlers.input({ target: input });

  assert.equal(editedItems(f.editor, "line")[0].name, "");
  assert.equal(f.regions[".zone-edit-selection"].innerHTML, panel);
  assert.equal(f.grid.ownerDocument.activeElement, input);
});

test("TestU3_13_05_UnnamedNewShapeValidationUsesPositionInsteadOfAnID", async () => {
  const f = await redrawFixture();
  f.editor.drafts.push({ name: "", polygon: savedZone.polygon });
  let requests = 0;

  await saveZonesLines(f.grid, async () => {
    requests++;
    return [];
  });

  assert.equal(requests, 0);
  assert.match(
    f.regions[".zone-save-message"].textContent,
    /Zone 2: Give the zone a name/,
  );
});

test("SelectingSavedLineShowsNameAndTailgatingControls", async () => {
  const f = await redrawFixture();

  f.select("line", savedLine.line_id);

  const panel = f.regions[".zone-edit-selection"];

  assert.equal(f.editor.selected?.type, "line");
  assert.match(panel.innerHTML, /Line name/);
  assert.match(panel.innerHTML, /data-selected-name/);
  assert.match(panel.innerHTML, /value="Gate"/);
  assert.match(panel.innerHTML, /data-selected-tailgating/);

  assert.equal(panel.hidden, false);
  assert.match(f.regions[".zone-toolbar"].innerHTML, /change its name below/);

  // The duplicate saved-shape picker must not reappear.
  assert.doesNotMatch(panel.innerHTML, /data-zone-action="select-shape"/);
});

// An unsaved zone or line can be selected and changed before Save.
async function oneUnsavedZone(f) {
  await drawing(f);
  for (const [x, y] of [
    [0.1, 0.1],
    [0.5, 0.1],
    [0.3, 0.5],
  ])
    f.clickImage(...onImage(x, y));
  f.press("finish-zone");
  return zoneEditor(f.grid);
}

// A click on an element that answers closest(selector) with dataset.
function clickOn(f, selector, dataset, extra = {}) {
  f.handlers.click({
    target: {
      closest: (s) => (s === selector ? { dataset } : null),
      matches: () => false,
    },
    button: 0,
    detail: 1,
    preventDefault() {},
    ...extra,
  });
}

function drag(f, target, [x, y]) {
  f.handlers.pointerdown({
    target: { closest: (s) => (s === target.selector ? target : null) },
    pointerId: 7,
    isPrimary: true,
    button: 0,
    preventDefault() {},
  });
  f.handlers.pointermove({ pointerId: 7, clientX: x, clientY: y });
  f.handlers.pointerup({ pointerId: 7, clientX: x, clientY: y });
}

test("An unsaved zone is selected on the image and shows its corners", async () => {
  const f = fixture();
  const editor = await oneUnsavedZone(f);
  assert.match(f.regions[".zone-overlay"].innerHTML, /data-draft-zone="0"/);

  clickOn(f, "[data-draft-zone], [data-draft-line]", { draftZone: "0" });

  assert.equal(editor.selected.draft, editor.drafts[0]);
  const handles = f.regions[".zone-edit-handles"].innerHTML;
  assert.equal((handles.match(/data-point-index=/g) ?? []).length, 3);
  assert.equal((handles.match(/data-insert-after=/g) ?? []).length, 3);
  assert.match(
    f.regions[".zone-overlay"].innerHTML,
    /data-draft-zone="0"[^>]*aria-current="true"/,
  );
  assert.match(
    f.regions[".zone-draft-list"].innerHTML,
    /<li class="is-selected">.*aria-pressed="true"/,
  );
  assert.equal(f.regions[".zone-edit-selection"].hidden, false);

  // Clicking it again deselects it.
  clickOn(f, "[data-draft-zone], [data-draft-line]", { draftZone: "0" });
  assert.equal(editor.selected, null);
  assert.equal(f.regions[".zone-edit-handles"].innerHTML, "");
});

test("A dragged corner of an unsaved zone is what Save changes sends", async () => {
  const f = fixture();
  const editor = await oneUnsavedZone(f);
  clickOn(f, "button[data-draft-select]", {
    draftSelect: "",
    kind: "zone",
    index: "0",
  });

  drag(
    f,
    { selector: "[data-point-index]", dataset: { pointIndex: "2" } },
    onImage(0.4, 0.6),
  );

  assert.deepEqual(editor.drafts[0].polygon, [
    { x: 0.1, y: 0.1 },
    { x: 0.5, y: 0.1 },
    { x: 0.4, y: 0.6 },
  ]);
  assert.equal(editor.drag, null);
  assert.match(f.regions[".zone-edit-handles"].innerHTML, /top: 60%/);
  assert.doesNotMatch(f.bar.innerHTML, /data-zone-action="save" disabled/);

  const sent = [];
  await saveZonesLines(f.grid, async (path, items) => {
    sent.push([path, items]);
    return items.map((item, i) => ({ ...item, zone_id: `zone-${i}` }));
  });
  assert.deepEqual(sent, [
    [
      "/cameras/database-uuid/zones",
      [
        {
          name: "New zone 3",
          channel_id: "1",
          polygon: [
            { x: 0.1, y: 0.1 },
            { x: 0.5, y: 0.1 },
            { x: 0.4, y: 0.6 },
          ],
        },
      ],
    ],
  ]);
  // Saved, it is no longer an unsaved one to select.
  assert.equal(editor.selected, null);
});

test("Dragging a + adds a corner there and moves it", async () => {
  const f = fixture();
  const editor = await oneUnsavedZone(f);
  clickOn(f, "[data-draft-zone], [data-draft-line]", { draftZone: "0" });

  drag(
    f,
    { selector: "[data-insert-after]", dataset: { insertAfter: "0" } },
    onImage(0.3, 0),
  );

  assert.deepEqual(editor.drafts[0].polygon, [
    { x: 0.1, y: 0.1 },
    { x: 0.3, y: 0 },
    { x: 0.5, y: 0.1 },
    { x: 0.3, y: 0.5 },
  ]);
  assert.equal(
    (
      f.regions[".zone-edit-handles"].innerHTML.match(/data-point-index=/g) ??
      []
    ).length,
    4,
  );
});

test("A + chosen with the keyboard adds a corner in the middle of its edge", async () => {
  const f = fixture();
  const editor = await oneUnsavedZone(f);
  clickOn(f, "[data-draft-zone], [data-draft-line]", { draftZone: "0" });
  clickOn(f, "button[data-insert-after]", { insertAfter: "1" }, { detail: 0 });
  assert.deepEqual(editor.drafts[0].polygon[2], { x: 0.4, y: 0.3 });
  assert.equal(editor.drafts[0].polygon.length, 4);
});

test("Delete on a focused corner removes the corner, never below three", async () => {
  const f = fixture();
  const editor = await oneUnsavedZone(f);
  clickOn(f, "[data-draft-zone], [data-draft-line]", { draftZone: "0" });
  clickOn(f, "button[data-insert-after]", { insertAfter: "0" }, { detail: 0 });
  const corner = (index) => ({
    closest: (s) =>
      s === "[data-point-index]" ? { dataset: { pointIndex: index } } : null,
  });
  const press = (target) => {
    let prevented = false;
    f.handlers.keydown({
      key: "Delete",
      target,
      preventDefault() {
        prevented = true;
      },
    });
    return prevented;
  };

  assert.equal(press(corner("1")), true);
  assert.equal(editor.drafts[0].polygon.length, 3);
  assert.equal(press(corner("1")), true);
  // A zone keeps three corners, and the zone itself is not removed.
  assert.equal(editor.drafts.length, 1);
  assert.equal(editor.drafts[0].polygon.length, 3);
});

// Two presses on a corner, as a real double-click sends them: each
// pointerdown is followed by pointerup, which re-renders the corners, so
// the browser sends no dblclick.
function pressCorner(f, index, { timeStamp, x = 100, y = 100 } = {}) {
  const corner = { dataset: { pointIndex: String(index) } };
  f.handlers.pointerdown({
    target: { closest: (s) => (s === "[data-point-index]" ? corner : null) },
    pointerId: 7,
    isPrimary: true,
    button: 0,
    clientX: x,
    clientY: y,
    timeStamp,
    preventDefault() {},
  });
  f.handlers.pointerup({ pointerId: 7, clientX: x, clientY: y });
}

test("A double-click on a corner removes it, never below three", async () => {
  const f = fixture();
  const editor = await oneUnsavedZone(f);
  clickOn(f, "[data-draft-zone], [data-draft-line]", { draftZone: "0" });
  const drawn = structuredClone(editor.drafts[0].polygon);
  clickOn(f, "button[data-insert-after]", { insertAfter: "0" }, { detail: 0 });
  assert.equal(editor.drafts[0].polygon.length, 4);

  pressCorner(f, 1, { timeStamp: 1000 });
  pressCorner(f, 1, { timeStamp: 1250 });

  // The added corner is gone again.
  assert.deepEqual(editor.drafts[0].polygon, drawn);
  assert.equal(editor.drag, null);
  assert.equal(
    (
      f.regions[".zone-edit-handles"].innerHTML.match(/data-point-index=/g) ??
      []
    ).length,
    3,
  );
  // A zone keeps three corners.
  pressCorner(f, 1, { timeStamp: 2000 });
  pressCorner(f, 1, { timeStamp: 2100 });
  assert.equal(editor.drafts[0].polygon.length, 3);
  assert.equal(editor.drafts.length, 1);
});

test("The second press of a double-click on a zone of three drags the corner", async () => {
  const f = fixture();
  const editor = await oneUnsavedZone(f);
  clickOn(f, "[data-draft-zone], [data-draft-line]", { draftZone: "0" });
  const drawn = structuredClone(editor.drafts[0].polygon);
  pressCorner(f, 2, { timeStamp: 1000 });

  // The second press cannot remove a corner, so it starts a drag.
  const corner = { dataset: { pointIndex: "2" } };
  f.handlers.pointerdown({
    target: { closest: (s) => (s === "[data-point-index]" ? corner : null) },
    pointerId: 7,
    isPrimary: true,
    button: 0,
    clientX: 100,
    clientY: 100,
    timeStamp: 1100,
    preventDefault() {},
  });
  assert.equal(editor.drag?.index, 2);
  const [x, y] = onImage(0.4, 0.6);
  f.handlers.pointermove({ pointerId: 7, clientX: x, clientY: y });
  f.handlers.pointerup({ pointerId: 7, clientX: x, clientY: y });

  assert.deepEqual(editor.drafts[0].polygon, [
    drawn[0],
    drawn[1],
    { x: 0.4, y: 0.6 },
  ]);
  assert.equal(editor.drag, null);
});

test("Two slow presses, or presses on two corners, keep the corners", async () => {
  const f = fixture();
  const editor = await oneUnsavedZone(f);
  clickOn(f, "[data-draft-zone], [data-draft-line]", { draftZone: "0" });
  clickOn(f, "button[data-insert-after]", { insertAfter: "0" }, { detail: 0 });

  pressCorner(f, 1, { timeStamp: 1000 });
  pressCorner(f, 1, { timeStamp: 1000 + DOUBLE_PRESS_MS + 1 });
  pressCorner(f, 1, { timeStamp: 3000 });
  pressCorner(f, 2, { timeStamp: 3100 });
  // A second press elsewhere, as after dragging the corner away.
  pressCorner(f, 2, { timeStamp: 3200, x: 160, y: 100 });

  assert.equal(editor.drafts[0].polygon.length, 4);
});

test("A double-click on a saved zone's corner removes it too", async () => {
  const f = await redrawFixture();
  selectExisting(f);
  clickOn(f, "button[data-insert-after]", { insertAfter: "0" }, { detail: 0 });
  assert.equal(selectedShape(f.editor).polygon.length, 4);
  // Each press makes a new copy of the saved zone; it is still the same
  // selection.
  pressCorner(f, 1, { timeStamp: 500 });
  pressCorner(f, 1, { timeStamp: 700 });
  assert.deepEqual(selectedShape(f.editor).polygon, savedZone.polygon);
});

test("Renaming the selected unsaved zone renames it in its note", async () => {
  const f = fixture();
  await oneUnsavedZone(f);
  clickOn(f, "[data-draft-zone], [data-draft-line]", { draftZone: "0" });
  f.handlers.input({
    target: {
      value: "Loading bay",
      dataset: { kind: "zone", index: "0" },
      matches: (selector) => selector === "[data-draft-name]",
    },
  });
  assert.match(
    f.regions[".zone-edit-selection"].innerHTML,
    /<b>Loading bay<\/b> \(unsaved\)/,
  );
});

test("An unsaved zone can be removed from the list or with Delete", async () => {
  const f = fixture();
  const editor = await oneUnsavedZone(f);
  f.press("remove-draft", { kind: "zone", index: "0" });
  assert.deepEqual(editor.drafts, []);
  assert.equal(f.regions[".zone-overlay"].hidden, true);

  const g = fixture();
  const next = await oneUnsavedZone(g);
  clickOn(g, "[data-draft-zone], [data-draft-line]", { draftZone: "0" });
  assert.equal(next.drafts.length, 1);
  assert.equal(g.key("Delete", { closest: () => null }), true);
  assert.deepEqual(next.drafts, []);
  assert.equal(next.selected, null);
  // Nothing to ask about: it was never saved.
  assert.equal(g.dialog.open, false);
});

test("Clicking the image beside the shapes deselects", async () => {
  const f = fixture();
  const editor = await oneUnsavedZone(f);
  clickOn(f, "[data-draft-zone], [data-draft-line]", { draftZone: "0" });
  f.handlers.click({
    target: {
      closest: () => null,
      matches: (s) => s.includes(".zone-camera-frame img"),
    },
    button: 0,
    preventDefault() {},
  });
  assert.equal(editor.selected, null);
});

test("An unsaved line's end can be moved before Save", async () => {
  const f = fixture();
  await drawingLine(f);
  f.clickImage(...onImage(0.2, 0.4));
  f.clickImage(...onImage(0.6, 0.8));
  const editor = zoneEditor(f.grid);
  clickOn(f, "[data-draft-zone], [data-draft-line]", { draftLine: "0" });
  assert.equal(editor.selected.draft, editor.lineDrafts[0]);
  drag(
    f,
    { selector: "[data-point-index]", dataset: { pointIndex: "1" } },
    onImage(0.9, 0.1),
  );
  assert.deepEqual(editor.lineDrafts[0].points, [
    { x: 0.2, y: 0.4 },
    { x: 0.9, y: 0.1 },
  ]);
});

test("While drawing, an unsaved zone cannot be selected", async () => {
  const f = fixture();
  const editor = await oneUnsavedZone(f);
  f.press("draw-zone");
  clickOn(f, "[data-draft-zone], [data-draft-line]", { draftZone: "0" });
  assert.equal(editor.selected ?? null, null);
});
