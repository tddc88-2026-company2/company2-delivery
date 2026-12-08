import { test } from "node:test";
import assert from "node:assert/strict";
import {
  coverRect,
  livePlaceShapes,
  mountLivePlaces,
  pictureSize,
  placesRect,
  toggleText,
} from "../js/live-places.js";
import { PLACE_FILL, PLACE_LINE } from "../js/video-overlay.js";

const near = (actual, expected) =>
  assert.ok(Math.abs(actual - expected) < 1e-9, `${actual} != ${expected}`);

const entrance = {
  name: "Entrance",
  involved: true,
  polygon: [
    { x: 0, y: 0 },
    { x: 0.5, y: 0 },
    { x: 0.5, y: 1 },
  ],
};
const door = {
  name: "Door",
  points: [
    { x: 0.2, y: 0.8 },
    { x: 0.6, y: 0.8 },
  ],
};

test("a picture wider than the video's box fills its height and is cut at the sides", () => {
  // 4:3 picture in a 16:9 box of 1600 × 900: 1200 × 900 would leave bars,
  // so it is scaled to 1600 × 1200 and cut at the top and bottom.
  const rect = coverRect(640, 480, 1600, 900);
  near(rect.width, 1600);
  near(rect.height, 1200);
  near(rect.x, 0);
  near(rect.y, -150);
});

test("a picture of the box's shape fills it exactly", () => {
  assert.deepEqual(coverRect(1920, 1080, 800, 450), {
    x: 0,
    y: 0,
    width: 800,
    height: 450,
  });
});

test("an unknown picture size fills the layer", () => {
  assert.deepEqual(coverRect(0, 0, 800, 450), {
    x: 0,
    y: 0,
    width: 800,
    height: 450,
  });
  assert.equal(pictureSize(null), null);
  assert.deepEqual(placesRect(null, "cover", 800, 450), {
    x: 0,
    y: 0,
    width: 800,
    height: 450,
  });
});

test("the picture size comes from the video or the snapshot", () => {
  assert.deepEqual(pictureSize({ videoWidth: 1920, videoHeight: 1080 }), {
    width: 1920,
    height: 1080,
  });
  assert.deepEqual(pictureSize({ naturalWidth: 640, naturalHeight: 480 }), {
    width: 640,
    height: 480,
  });
});

test("a video shown with contain keeps its bars", () => {
  const rect = placesRect(
    { videoWidth: 640, videoHeight: 480 },
    "contain",
    1600,
    900,
  );
  near(rect.width, 1200);
  near(rect.x, 200);
});

test("every zone and line is drawn faintly in the live video", () => {
  const shapes = livePlaceShapes([entrance], [door]);
  assert.deepEqual(
    shapes.map(({ kind, name, involved }) => [kind, name, involved]),
    [
      ["area", "Entrance", false],
      ["line", "Door", false],
    ],
  );
  assert.deepEqual(livePlaceShapes(null, undefined), []);
});

test("the toggle says what it does", () => {
  assert.equal(toggleText(false), "Show zones and lines");
  assert.equal(toggleText(true), "Hide zones and lines");
});

function fakeContext() {
  const calls = [];
  const record =
    (name) =>
    (...args) =>
      calls.push([name, ...args]);
  const context = {
    calls,
    styles: [],
    beginPath: record("beginPath"),
    moveTo: record("moveTo"),
    lineTo: record("lineTo"),
    closePath: record("closePath"),
    arc: record("arc"),
    fillText: record("fillText"),
    setLineDash: record("setLineDash"),
    clearRect: record("clearRect"),
    setTransform: record("setTransform"),
  };
  context.stroke = () => context.styles.push(context.strokeStyle);
  context.fill = () => context.styles.push(context.fillStyle);
  return context;
}

function fakeElement(extra = {}) {
  return {
    hidden: false,
    textContent: "",
    attributes: {},
    listeners: {},
    children: [],
    setAttribute(name, value) {
      this.attributes[name] = value;
    },
    addEventListener(type, listener) {
      this.listeners[type] = listener;
    },
    removeEventListener(type) {
      delete this.listeners[type];
    },
    append(...nodes) {
      this.children.push(...nodes);
    },
    remove() {
      this.removed = true;
    },
    ...extra,
  };
}

function fakeCard({
  shapes,
  visible = false,
  video = { videoWidth: 1600, videoHeight: 900 },
  observe = false,
} = {}) {
  const context = fakeContext();
  const toggle = fakeElement({ hidden: true });
  const thumb = fakeElement({
    clientWidth: 800,
    clientHeight: 450,
    // Honours :not([hidden]) for the snapshot, as the browser does.
    querySelector: (selector) =>
      video?.tagName === "IMG" &&
      video.hidden &&
      selector.includes("img:not([hidden])")
        ? null
        : video,
  });
  const card = fakeElement({
    querySelector: (selector) =>
      selector === ".thumb"
        ? thumb
        : selector.includes("places")
          ? toggle
          : null,
  });
  const choices = [];
  const observers = [];
  const view = {
    devicePixelRatio: 1,
    listeners: {},
    ResizeObserver: observe
      ? class {
          constructor(callback) {
            this.callback = callback;
            this.observed = [];
            observers.push(this);
          }
          observe(element) {
            this.observed.push(element);
          }
          disconnect() {
            this.disconnected = true;
          }
        }
      : undefined,
    getComputedStyle: () => ({ objectFit: "cover" }),
    addEventListener(type, listener) {
      this.listeners[type] = listener;
    },
    removeEventListener(type) {
      delete this.listeners[type];
    },
  };
  const doc = {
    createElement(tag) {
      const element = fakeElement({ tag });
      element.getContext = () => context;
      return element;
    },
  };
  const remove = mountLivePlaces({
    card,
    shapes,
    visible,
    onToggle: (value) => choices.push(value),
    doc,
    view,
  });
  return {
    card,
    toggle,
    thumb,
    context,
    choices,
    view,
    observers,
    remove,
    canvas: card.children[0],
  };
}

test("the zones and lines start hidden and the toggle shows them", () => {
  const page = fakeCard({ shapes: livePlaceShapes([entrance], [door]) });
  assert.equal(page.toggle.hidden, false);
  assert.equal(page.toggle.attributes["aria-pressed"], "false");
  assert.equal(page.toggle.textContent, "Show zones and lines");
  assert.equal(page.canvas.hidden, true);
  assert.deepEqual(page.context.styles, []);

  page.toggle.listeners.click();
  assert.equal(page.canvas.hidden, false);
  assert.equal(page.toggle.attributes["aria-pressed"], "true");
  assert.equal(page.toggle.textContent, "Hide zones and lines");
  assert.deepEqual(page.choices, [true]);
  // Drawn as the faint zones and lines of an anomaly's video.
  assert.deepEqual(page.context.styles, [PLACE_FILL, PLACE_LINE, PLACE_LINE]);
  assert.ok(page.context.calls.some(([, text]) => text === "Entrance"));

  page.toggle.listeners.click();
  assert.equal(page.canvas.hidden, true);
  assert.deepEqual(page.choices, [true, false]);
});

test("the choice is kept when the card is built again", () => {
  const page = fakeCard({
    shapes: livePlaceShapes([entrance], []),
    visible: true,
  });
  assert.equal(page.canvas.hidden, false);
  assert.equal(page.toggle.attributes["aria-pressed"], "true");
});

test("the shapes are drawn where the picture is", () => {
  const page = fakeCard({
    shapes: livePlaceShapes([entrance], []),
    visible: true,
  });
  // The 16:9 picture fills the 800 × 450 layer: corner (0.5, 0) is at 400.
  assert.ok(
    page.context.calls.some(
      ([name, x, y]) => name === "lineTo" && x === 400 && y === 0,
    ),
  );
});

test("a loaded video redraws the layer", () => {
  const page = fakeCard({
    shapes: livePlaceShapes([entrance], []),
    visible: true,
  });
  page.context.styles.length = 0;
  page.thumb.listeners.loadedmetadata();
  assert.deepEqual(page.context.styles, [PLACE_FILL, PLACE_LINE]);
});

test("a change of the video's box redraws the layer", () => {
  const page = fakeCard({
    shapes: livePlaceShapes([entrance], []),
    visible: true,
    observe: true,
  });
  const [observer] = page.observers;
  assert.deepEqual(observer.observed, [page.thumb]);
  // The window's resize is not needed then.
  assert.deepEqual(page.view.listeners, {});

  // The column narrows, as when a scrollbar appears.
  page.thumb.clientWidth = 400;
  page.thumb.clientHeight = 225;
  page.context.calls.length = 0;
  observer.callback();
  assert.ok(
    page.context.calls.some(
      ([name, x, y]) => name === "lineTo" && x === 200 && y === 0,
    ),
  );

  page.remove();
  assert.equal(observer.disconnected, true);
});

test("nothing is drawn over a camera's placeholder", () => {
  const page = fakeCard({
    shapes: livePlaceShapes([entrance], []),
    visible: true,
    video: null,
  });
  assert.equal(page.canvas.hidden, true);
  assert.deepEqual(page.context.styles, []);
  // Nor before the picture has its size.
  const loading = fakeCard({
    shapes: livePlaceShapes([entrance], []),
    visible: true,
    video: { videoWidth: 0, videoHeight: 0 },
  });
  assert.equal(loading.canvas.hidden, true);
  assert.deepEqual(loading.context.styles, []);
});

test("nothing is drawn over a snapshot that failed to load", () => {
  const page = fakeCard({
    shapes: livePlaceShapes([entrance], []),
    visible: true,
    video: { tagName: "IMG", hidden: true, naturalWidth: 0 },
  });
  assert.equal(page.canvas.hidden, true);
  assert.deepEqual(page.context.styles, []);
});

// With MediaMTX the live video is an iframe from another origin,
// whose picture size cannot be read, and the toggle did nothing.
test("the zones and lines are drawn over MediaMTX's live player", () => {
  const page = fakeCard({
    shapes: livePlaceShapes([entrance], []),
    video: { tagName: "IFRAME" },
  });
  page.toggle.listeners.click();
  assert.equal(page.canvas.hidden, false);
  assert.deepEqual(page.context.styles, [PLACE_FILL, PLACE_LINE]);
  // Filling the layer: corner (0.5, 0) is at 400 of 800.
  assert.ok(
    page.context.calls.some(
      ([name, x, y]) => name === "lineTo" && x === 400 && y === 0,
    ),
  );
});

test("a camera without zones and lines has no toggle", () => {
  const page = fakeCard({ shapes: [] });
  assert.equal(page.toggle.hidden, true);
  assert.equal(page.canvas, undefined);
});

test("removing the layer hides the toggle and stops listening", () => {
  const page = fakeCard({ shapes: livePlaceShapes([], [door]) });
  page.remove();
  assert.equal(page.canvas.removed, true);
  assert.equal(page.toggle.hidden, true);
  assert.deepEqual(page.toggle.listeners, {});
  assert.deepEqual(page.thumb.listeners, {});
  assert.deepEqual(page.view.listeners, {});
});

test("a page without the card's elements gets nothing", () => {
  const remove = mountLivePlaces({ card: null, shapes: [] });
  assert.equal(typeof remove, "function");
  remove();
});
