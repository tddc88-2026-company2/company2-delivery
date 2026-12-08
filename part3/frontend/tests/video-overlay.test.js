import { test } from "node:test";
import assert from "node:assert/strict";
import {
  INVOLVED_CROSSING,
  INVOLVED_FILL,
  INVOLVED_LINE,
  DEFAULT_MAX_BOX_AGE_MS,
  OVERLAY_KEY,
  PLACE_FILL,
  PLACE_LINE,
  TRACK_COLORS,
  ZONE_COLOR,
  boxAt,
  drawShapes,
  drawPlaces,
  drawableTracks,
  hasMarkings,
  hasPlaces,
  involvedLines,
  legendItems,
  maxBoxAge,
  mountOverlay,
  pictureRect,
  placeShapes,
  readOverlayVisible,
  saveOverlayVisible,
  shapesAt,
  trackLabel,
  zoneToDraw,
} from "../js/video-overlay.js";

// Boxes are [ms into the clip, left, top, right, bottom].
const walking = [
  [1000, 0.1, 0.2, 0.2, 0.6],
  [1200, 0.2, 0.2, 0.3, 0.6],
  [1400, 0.3, 0.2, 0.4, 0.6],
];
const zone = {
  name: "Entrance",
  polygon: [
    { x: 0.1, y: 0.1 },
    { x: 0.5, y: 0.1 },
    { x: 0.5, y: 0.5 },
  ],
};
const near = (actual, expected) =>
  assert.ok(Math.abs(actual - expected) < 1e-9, `${actual} != ${expected}`);

function fakeStorage(initial = {}) {
  const values = { ...initial };
  return {
    values,
    getItem: (key) => values[key] ?? null,
    setItem: (key, value) => {
      values[key] = value;
    },
    removeItem: (key) => {
      delete values[key];
    },
  };
}

test("TestU3_34_03_BoxFollowsTheTrackBetweenStoredBoxes", () => {
  // Halfway between two stored boxes the box is halfway between them.
  const box = boxAt(walking, 1100);
  near(box.left, 0.15);
  near(box.right, 0.25);
  near(box.top, 0.2);
  near(box.bottom, 0.6);
  // On a stored box it is that box.
  assert.deepEqual(boxAt(walking, 1200), {
    left: 0.2,
    top: 0.2,
    right: 0.3,
    bottom: 0.6,
  });
});

test("TestU3_34_03_BoxMovesAsTheVideoTimeMoves", () => {
  const lefts = [1000, 1100, 1200, 1300, 1400].map(
    (time) => boxAt(walking, time).left,
  );
  for (let index = 1; index < lefts.length; index++) {
    assert.ok(lefts[index] > lefts[index - 1]);
  }
});

test("TestU3_34_09_NoBoxWhenNoStoredBoxIsWithinOneSecond", () => {
  // Before the track is seen and after it is gone.
  assert.equal(boxAt(walking, 1000 - DEFAULT_MAX_BOX_AGE_MS - 1), null);
  assert.equal(boxAt(walking, 1400 + DEFAULT_MAX_BOX_AGE_MS + 1), null);
  // The first and last box are held for up to one second.
  assert.equal(boxAt(walking, 1000 - DEFAULT_MAX_BOX_AGE_MS).left, 0.1);
  assert.equal(boxAt(walking, 1400 + DEFAULT_MAX_BOX_AGE_MS).left, 0.3);
  assert.equal(boxAt([], 1000), null);
  assert.equal(boxAt(undefined, 1000), null);
});

test("TestU3_34_09_TheBackendSetsHowLongABoxIsHeld", () => {
  // Part 1 stores fewer boxes than once a second, so gaps are longer.
  const slow = { max_box_age_ms: 2000, tracks: [{ boxes: walking }] };
  assert.equal(maxBoxAge(slow), 2000);
  assert.equal(shapesAt(slow, 1400 + 1500).length, 1);
  assert.equal(shapesAt(slow, 1400 + 2001).length, 0);
  // Without it, or with a bad value, the default of one second holds.
  for (const value of [undefined, null, 0, -5, "2000", Number.NaN]) {
    const overlay = { max_box_age_ms: value, tracks: [{ boxes: walking }] };
    assert.equal(maxBoxAge(overlay), DEFAULT_MAX_BOX_AGE_MS);
    assert.equal(shapesAt(overlay, 1400 + 1500).length, 0);
  }
  assert.equal(boxAt(walking, 1400 + 1500, 2000).left, 0.3);
});

test("TestU3_34_09_BoxIsNotSlidAcrossAGapInTheTrack", () => {
  // The object was hidden for 5 seconds and came back elsewhere.
  const hidden = [
    [1000, 0.1, 0.2, 0.2, 0.6],
    [6000, 0.7, 0.2, 0.8, 0.6],
  ];
  assert.equal(boxAt(hidden, 1500).left, 0.1);
  assert.equal(boxAt(hidden, 3500), null);
  assert.equal(boxAt(hidden, 5500).left, 0.7);
});

test("TestU3_34_09_AStillObjectKeepsItsBox", () => {
  // Part 1 stores a still object once a second.
  const still = [
    [0, 0.4, 0.4, 0.5, 0.8],
    [1000, 0.4, 0.4, 0.5, 0.8],
    [2000, 0.4, 0.4, 0.5, 0.8],
  ];
  for (const time of [0, 500, 999, 1500, 2000]) {
    assert.equal(boxAt(still, time).left, 0.4);
  }
});

test("TestU3_34_04_OnlyTracksWithStoredBoxesAreDrawn", () => {
  const overlay = {
    tracks: [
      { track_id: "a", boxes: walking },
      { track_id: "b", boxes: [] },
      { track_id: "c" },
    ],
  };
  assert.deepEqual(
    drawableTracks(overlay).map((track) => track.track_id),
    ["a"],
  );
  const shapes = shapesAt(overlay, 1200);
  assert.equal(shapes.length, 1);
  assert.equal(shapes[0].kind, "box");
  assert.equal(shapes[0].left, 0.2);
});

test("TestU3_34_05_EachTrackHasItsOwnColourAndALegendRow", () => {
  const overlay = {
    tracks: [
      { track_id: "a", role: "giver", object_type: "human", boxes: walking },
      { track_id: "b", role: "receiver", object_type: "human", boxes: walking },
    ],
  };
  const shapes = shapesAt(overlay, 1200);
  assert.equal(shapes.length, 2);
  assert.notEqual(shapes[0].color, shapes[1].color);
  assert.deepEqual(legendItems(overlay), [
    { color: TRACK_COLORS[0], label: "Giver (Human)" },
    { color: TRACK_COLORS[1], label: "Receiver (Human)" },
  ]);
  // The legend's colours are the boxes' colours.
  assert.deepEqual(
    shapes.map((shape) => shape.color),
    legendItems(overlay).map((item) => item.color),
  );
});

test("TestU3_34_05_TrackLabelNamesRoleAndClass", () => {
  assert.equal(trackLabel({ role: "subject", object_type: "car" }, 0), "Car");
  assert.equal(trackLabel({ role: "giver" }, 0), "Giver");
  assert.equal(trackLabel({}, 1), "Object 2");
});

test("TestU3_34_06_ZoneOutlineIsDrawnWhenNoObjectCanBeMarked", () => {
  const overlay = { tracks: [{ track_id: "a", boxes: [] }], zone };
  assert.equal(zoneToDraw(overlay), zone);
  // The outline does not depend on the video time.
  for (const time of [0, 99_000]) {
    const shapes = shapesAt(overlay, time);
    assert.equal(shapes.length, 1);
    assert.equal(shapes[0].kind, "zone");
    assert.deepEqual(shapes[0].points, zone.polygon);
  }
  assert.deepEqual(
    legendItems(overlay).map((item) => item.label),
    ["Zone: Entrance"],
  );
});

test("TestU3_34_06_ZoneColourIsNotATrackColour", () => {
  assert.equal(TRACK_COLORS.includes(ZONE_COLOR), false);
  assert.notEqual(ZONE_COLOR, INVOLVED_CROSSING);
  const overlay = { tracks: [], zone };
  assert.equal(shapesAt(overlay, 0)[0].color, ZONE_COLOR);
  assert.equal(legendItems(overlay)[0].color, ZONE_COLOR);
  assert.equal(INVOLVED_LINE, ZONE_COLOR);
});

test("TestU3_34_06_ZoneOutlineIsNotDrawnWhenAnObjectIsMarked", () => {
  const overlay = { tracks: [{ track_id: "a", boxes: walking }], zone };
  assert.equal(zoneToDraw(overlay), null);
  assert.ok(shapesAt(overlay, 1200).every((shape) => shape.kind === "box"));
});

test("TestU3_34_08_NothingToMarkWithoutBoxesAndZone", () => {
  assert.equal(hasMarkings(null), false);
  assert.equal(hasMarkings({}), false);
  assert.equal(hasMarkings({ tracks: [], zone: null }), false);
  assert.equal(hasMarkings({ tracks: [{ track_id: "a", boxes: [] }] }), false);
  // A zone needs three points to have an outline.
  assert.equal(
    hasMarkings({ tracks: [], zone: { name: "z", polygon: [] } }),
    false,
  );
  assert.equal(hasMarkings({ tracks: [], zone }), true);
  assert.equal(hasMarkings({ tracks: [{ boxes: walking }] }), true);
});

test("TestU3_34_07_MarkingsAreShownUnlessTheUserTurnedThemOff", () => {
  assert.equal(readOverlayVisible(fakeStorage()), true);
  assert.equal(
    readOverlayVisible(fakeStorage({ [OVERLAY_KEY]: "off" })),
    false,
  );
  assert.equal(readOverlayVisible(null), true);
  const broken = {
    getItem() {
      throw new Error("blocked");
    },
  };
  assert.equal(readOverlayVisible(broken), true);
});

test("TestU3_34_07_TheChoiceIsStoredInTheBrowser", () => {
  const storage = fakeStorage();
  saveOverlayVisible(storage, false);
  assert.equal(readOverlayVisible(storage), false);
  saveOverlayVisible(storage, true);
  assert.equal(readOverlayVisible(storage), true);
  assert.deepEqual(storage.values, {});
  // A storage that cannot be written does not stop the page.
  saveOverlayVisible(
    {
      setItem() {
        throw new Error("full");
      },
    },
    false,
  );
});

test("TestU3_34_03_BoxesSkipTheBarsAroundThePicture", () => {
  // A 16:9 picture in a square element has bars above and below.
  assert.deepEqual(pictureRect(1920, 1080, 800, 800), {
    x: 0,
    y: 175,
    width: 800,
    height: 450,
  });
  // A 4:3 picture in a 16:9 element has bars left and right.
  assert.deepEqual(pictureRect(640, 480, 1600, 900), {
    x: 200,
    y: 0,
    width: 1200,
    height: 900,
  });
  // Before the video's size is known the whole element is used.
  assert.deepEqual(pictureRect(0, 0, 800, 450), {
    x: 0,
    y: 0,
    width: 800,
    height: 450,
  });
});

function fakeContext() {
  const calls = [];
  const record =
    (name) =>
    (...args) =>
      calls.push([name, ...args]);
  return {
    calls,
    beginPath: record("beginPath"),
    rect: record("rect"),
    moveTo: record("moveTo"),
    lineTo: record("lineTo"),
    closePath: record("closePath"),
    stroke: record("stroke"),
    fill: record("fill"),
    arc: record("arc"),
    fillText: record("fillText"),
    setLineDash: record("setLineDash"),
    clearRect: record("clearRect"),
    setTransform: record("setTransform"),
  };
}

test("TestU3_34_03_BoxIsDrawnAtItsPlaceInThePicture", () => {
  const context = fakeContext();
  drawShapes(
    context,
    [
      {
        kind: "box",
        color: "#fff",
        left: 0.25,
        top: 0.5,
        right: 0.5,
        bottom: 1,
      },
    ],
    { x: 0, y: 100, width: 800, height: 400 },
  );
  const rects = context.calls.filter(([name]) => name === "rect");
  // Drawn twice: a dark line under the coloured one.
  assert.equal(rects.length, 2);
  assert.deepEqual(rects[0], ["rect", 200, 300, 200, 200]);
});

test("TestU3_34_06_ZoneOutlineIsDrawnAsAClosedShape", () => {
  const context = fakeContext();
  drawShapes(context, [{ kind: "zone", color: "#fff", points: zone.polygon }], {
    x: 0,
    y: 0,
    width: 1000,
    height: 1000,
  });
  const names = context.calls.map(([name]) => name);
  assert.deepEqual(names.slice(0, 6), [
    "beginPath",
    "moveTo",
    "lineTo",
    "lineTo",
    "closePath",
    "stroke",
  ]);
  assert.deepEqual(context.calls[1], ["moveTo", 100, 100]);
});

// The parts of the page mountOverlay uses.
function fakeElement() {
  return {
    hidden: false,
    textContent: "",
    className: "",
    style: {},
    attributes: {},
    children: [],
    listeners: {},
    clientWidth: 800,
    clientHeight: 450,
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
    replaceChildren(...nodes) {
      this.children = nodes;
    },
    remove() {
      this.removed = true;
    },
  };
}

function fakePage(overlay, storage = fakeStorage()) {
  const context = fakeContext();
  const doc = {
    createElement(tag) {
      const element = fakeElement();
      element.tag = tag;
      if (tag === "canvas") element.getContext = () => context;
      return element;
    },
    createDocumentFragment: () => fakeElement(),
  };
  const page = {
    area: fakeElement(),
    video: { ...fakeElement(), currentTime: 1.2, paused: true },
    bar: { ...fakeElement(), hidden: true },
    toggle: fakeElement(),
    placesToggle: fakeElement(),
    legend: fakeElement(),
    context,
    storage,
  };
  page.remove = mountOverlay({
    ...page,
    overlay,
    doc,
    view: { devicePixelRatio: 1 },
  });
  page.canvas = page.area.children[0];
  return page;
}

const oneTrack = { tracks: [{ track_id: "a", boxes: walking }] };

test("TestU3_34_03_MountedLayerDrawsTheBoxForTheVideoTime", () => {
  const page = fakePage(oneTrack);
  assert.equal(page.canvas.tag, "canvas");
  assert.equal(page.bar.hidden, false);
  // currentTime 1.2 s is the stored box at 1200 ms: left 0.2 of 800 px.
  const rect = page.context.calls.find(([name]) => name === "rect");
  assert.deepEqual(rect.slice(1, 3), [160, 90]);

  // Seeking redraws at the new time: left 0.3 of 800 px.
  page.context.calls.length = 0;
  page.video.currentTime = 1.4;
  page.video.listeners.seeked();
  const moved = page.context.calls.find(([name]) => name === "rect");
  near(moved[1], 240);
});

test("TestU3_34_07_ToggleHidesAndShowsTheMarkings", () => {
  const page = fakePage(oneTrack);
  assert.equal(page.toggle.attributes["aria-pressed"], "true");
  assert.equal(page.toggle.textContent, "Hide markings");

  page.context.calls.length = 0;
  page.toggle.listeners.click();
  assert.equal(page.toggle.attributes["aria-pressed"], "false");
  assert.equal(page.toggle.textContent, "Show markings");
  assert.equal(page.canvas.hidden, true);
  assert.equal(page.legend.hidden, true);
  assert.equal(readOverlayVisible(page.storage), false);
  assert.equal(
    page.context.calls.some(([name]) => name === "rect"),
    false,
  );

  page.toggle.listeners.click();
  assert.equal(page.canvas.hidden, false);
  assert.equal(readOverlayVisible(page.storage), true);
  assert.ok(page.context.calls.some(([name]) => name === "rect"));
});

test("TestU3_34_07_TheNextVideoOpensWithTheStoredChoice", () => {
  const storage = fakeStorage({ [OVERLAY_KEY]: "off" });
  const page = fakePage(oneTrack, storage);
  assert.equal(page.toggle.attributes["aria-pressed"], "false");
  assert.equal(page.canvas.hidden, true);
  // The control is still there, to turn them on again.
  assert.equal(page.bar.hidden, false);
  assert.equal(
    page.context.calls.some(([name]) => name === "rect"),
    false,
  );
});

test("TestU3_34_08_NoLayerAndNoControlWhenThereIsNothingToMark", () => {
  const page = fakePage({ tracks: [], zone: null });
  assert.equal(page.area.children.length, 0);
  assert.equal(page.bar.hidden, true);
  assert.deepEqual(page.video.listeners, {});
  // Removing it is safe as well.
  page.remove();
});

test("TestU3_34_08_RemovingTheLayerHidesTheControlAgain", () => {
  const page = fakePage(oneTrack);
  page.remove();
  assert.equal(page.canvas.removed, true);
  assert.equal(page.bar.hidden, true);
  assert.deepEqual(page.video.listeners, {});
  assert.deepEqual(page.toggle.listeners, {});
  assert.deepEqual(page.legend.children, []);
});

test("TestU3_34_08_MountDoesNothingWithoutThePagesElements", () => {
  // The video element of an older test page has no addEventListener.
  const remove = mountOverlay({
    area: fakeElement(),
    video: { pause() {} },
    bar: undefined,
    toggle: undefined,
    legend: undefined,
    overlay: oneTrack,
    storage: fakeStorage(),
  });
  assert.equal(typeof remove, "function");
  remove();
});

const leftHalf = {
  name: "Left half",
  polygon: [
    { x: 0, y: 0 },
    { x: 0.5, y: 0 },
    { x: 0.5, y: 1 },
    { x: 0, y: 1 },
  ],
};
const door = {
  name: "Door",
  points: [
    { x: 0.2, y: 0.8 },
    { x: 0.6, y: 0.8 },
  ],
};

test("TestU3_34_10_CamerasZonesAndLinesBecomeShapes", () => {
  const shapes = placeShapes({
    zones: [leftHalf, { name: "Too few", polygon: [{ x: 0, y: 0 }] }],
    lines: [door, { name: "Broken", points: [{ x: 0, y: 0 }] }],
  });
  assert.deepEqual(
    shapes.map(({ kind, name }) => [kind, name]),
    [
      ["area", "Left half"],
      ["line", "Door"],
    ],
  );
  assert.equal(hasPlaces({ zones: [], lines: [] }), false);
  assert.equal(hasPlaces({}), false);
});

test("TestU3_34_10_ZonesAreFilledFaintlyAndLinesAreNot", () => {
  const context = fakeContext();
  drawPlaces(context, placeShapes({ zones: [leftHalf], lines: [door] }), {
    x: 0,
    y: 0,
    width: 1000,
    height: 1000,
  });
  const names = context.calls.map(([name]) => name);
  assert.equal(names.filter((name) => name === "fill").length, 1);
  assert.equal(names.filter((name) => name === "stroke").length, 2);
  assert.ok(context.calls.some(([, text]) => text === "Left half"));
  assert.ok(context.calls.some(([, text]) => text === "Door"));
});

test("TestU3_34_10_ZonesAndLinesStartHiddenAndCanBeShown", () => {
  const page = fakePage({ ...oneTrack, zones: [leftHalf], lines: [door] });
  assert.equal(page.placesToggle.hidden, false);
  assert.equal(page.placesToggle.attributes["aria-pressed"], "false");
  assert.equal(page.placesToggle.textContent, "Show zones and lines");
  assert.equal(
    page.context.calls.some(([name]) => name === "fill"),
    false,
  );

  page.context.calls.length = 0;
  page.placesToggle.listeners.click();
  assert.equal(page.placesToggle.attributes["aria-pressed"], "true");
  assert.equal(page.placesToggle.textContent, "Hide zones and lines");
  assert.ok(page.context.calls.some(([name]) => name === "fill"));
  // The markings are still drawn on top.
  assert.ok(page.context.calls.some(([name]) => name === "rect"));

  page.context.calls.length = 0;
  page.placesToggle.listeners.click();
  assert.equal(
    page.context.calls.some(([name]) => name === "fill"),
    false,
  );
});

test("TestU3_34_10_ZonesAndLinesAreNotRemembered", () => {
  const storage = fakeStorage();
  const first = fakePage({ zones: [leftHalf] }, storage);
  first.placesToggle.listeners.click();
  first.remove();
  const next = fakePage({ zones: [leftHalf] }, storage);
  assert.equal(next.placesToggle.attributes["aria-pressed"], "false");
});

test("TestU3_34_10_OnlyZonesAndLinesShowsTheirControlAlone", () => {
  const page = fakePage({ tracks: [], zone: null, lines: [door] });
  assert.equal(page.bar.hidden, false);
  assert.equal(page.toggle.hidden, true);
  assert.equal(page.placesToggle.hidden, false);
  assert.equal(page.canvas.hidden, true);
  page.placesToggle.listeners.click();
  assert.equal(page.canvas.hidden, false);
});

test("TestU3_34_10_NoZonesOrLinesHidesTheirControl", () => {
  const page = fakePage(oneTrack);
  assert.equal(page.placesToggle.hidden, true);
  assert.equal(page.toggle.hidden, false);
});

test("TestU3_34_10_TheEventsOwnZoneStandsOutAndLinesAreOnTop", () => {
  const shapes = placeShapes({
    zones: [
      { ...leftHalf, involved: true },
      { ...zone, name: "Other" },
    ],
    lines: [door, { ...door, name: "Crossed", involved: true }],
  });
  // Faint zones, faint lines, the event's zone, then the event's line.
  assert.deepEqual(
    shapes.map(({ name, involved }) => [name, involved]),
    [
      ["Other", false],
      ["Door", false],
      ["Left half", true],
      ["Crossed", true],
    ],
  );

  const context = fakeContext();
  const styles = [];
  context.stroke = () => styles.push([context.strokeStyle, context.lineWidth]);
  context.fill = () => styles.push(["fill", context.fillStyle]);
  drawPlaces(context, shapes.slice(0, 3), {
    x: 0,
    y: 0,
    width: 100,
    height: 100,
  });
  assert.deepEqual(styles, [
    ["fill", PLACE_FILL],
    [PLACE_LINE, 1.5],
    [PLACE_LINE, 1.5],
    ["fill", INVOLVED_FILL],
    [INVOLVED_LINE, 2.5],
  ]);
});

test("TestU3_34_10_TheEventsOwnLineHasItsOwnColourAndEndDots", () => {
  assert.notEqual(INVOLVED_CROSSING, INVOLVED_LINE);
  assert.equal(TRACK_COLORS.includes(INVOLVED_CROSSING), false);
  const context = fakeContext();
  const fills = [];
  context.fill = () => fills.push(context.fillStyle);
  drawPlaces(context, placeShapes({ lines: [{ ...door, involved: true }] }), {
    x: 0,
    y: 0,
    width: 100,
    height: 100,
  });
  // Solid, not dashed.
  const dashes = context.calls.filter(([name]) => name === "setLineDash");
  assert.deepEqual(dashes[0], ["setLineDash", []]);
  // A dot at the start and one at the end, in the line's colour.
  const arcs = context.calls.filter(([name]) => name === "arc");
  assert.deepEqual(
    arcs.map(([, cx, cy]) => [cx, cy]),
    [
      [20, 80],
      [60, 80],
    ],
  );
  assert.deepEqual(fills, [INVOLVED_CROSSING, INVOLVED_CROSSING]);
  // Its name by its middle.
  const label = context.calls.find(([name]) => name === "fillText");
  assert.deepEqual(label, ["fillText", "Door", 46, 94]);
});

test("TestU3_34_10_OtherLinesHaveNoEndDots", () => {
  const context = fakeContext();
  drawPlaces(context, placeShapes({ lines: [door] }), {
    x: 0,
    y: 0,
    width: 100,
    height: 100,
  });
  assert.equal(
    context.calls.some(([name]) => name === "arc"),
    false,
  );
});

// The line a crossing event is about shows by default, as the
// event's zone does.
const crossed = { ...door, name: "Crossed", involved: true };

test("TheEventsOwnLineIsAMarking", () => {
  assert.deepEqual(
    involvedLines({ lines: [door, crossed] }).map((line) => line.name),
    ["Crossed"],
  );
  assert.equal(hasMarkings({ tracks: [], zone: null, lines: [door] }), false);
  assert.equal(hasMarkings({ tracks: [], zone: null, lines: [crossed] }), true);
});

test("TheEventsOwnLineIsInTheLegendAfterTheObjects", () => {
  assert.deepEqual(legendItems({ ...oneTrack, lines: [door, crossed] }), [
    { color: TRACK_COLORS[0], label: "Object 1" },
    { color: INVOLVED_CROSSING, label: "Line: Crossed" },
  ]);
});

test("TheEventsOwnLineIsDrawnByDefaultWithTheBoxes", () => {
  const page = fakePage({ ...oneTrack, lines: [door, crossed] });
  assert.equal(page.canvas.hidden, false);
  assert.equal(page.placesToggle.attributes["aria-pressed"], "false");
  const strokes = [];
  const context = page.context;
  context.calls.length = 0;
  context.stroke = () => strokes.push(context.strokeStyle);
  page.video.listeners.seeked();
  // The crossed line in its colour, and not the other line.
  assert.ok(strokes.includes(INVOLVED_CROSSING));
  assert.equal(strokes.includes(PLACE_LINE), false);
  assert.ok(context.calls.some(([name]) => name === "rect"));
});

test("HidingTheMarkingsHidesTheEventsOwnLine", () => {
  const page = fakePage({ tracks: [], zone: null, lines: [crossed] });
  assert.equal(page.toggle.hidden, false);
  assert.equal(page.canvas.hidden, false);
  page.toggle.listeners.click();
  assert.equal(page.canvas.hidden, true);
});

test("ShowingTheZonesAndLinesDrawsTheEventsLineOnce", () => {
  const page = fakePage({ ...oneTrack, lines: [crossed] });
  const strokes = [];
  const context = page.context;
  context.stroke = () => strokes.push(context.strokeStyle);
  page.placesToggle.listeners.click();
  assert.equal(
    strokes.filter((style) => style === INVOLVED_CROSSING).length,
    1,
  );
});
