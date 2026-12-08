import { test } from "node:test";
import assert from "node:assert/strict";
import {
  duplicateNameProblems,
  lineProblems,
  MAX_ZONE_CORNERS,
  MAX_ZONE_NAME_LENGTH,
  zoneArea,
  zoneProblems,
} from "../js/zone-checks.js";

const triangle = [
  { x: 0.1, y: 0.1 },
  { x: 0.5, y: 0.1 },
  { x: 0.3, y: 0.5 },
];
const zone = (changes = {}) => ({
  name: "Entrance",
  polygon: triangle,
  ...changes,
});

// A regular polygon with n corners around the middle of the image.
function polygon(n) {
  return Array.from({ length: n }, (_, i) => ({
    x: 0.5 + 0.4 * Math.cos((2 * Math.PI * i) / n),
    y: 0.5 + 0.4 * Math.sin((2 * Math.PI * i) / n),
  }));
}

test("TestU3_14_04_ValidZoneHasNoProblems", () => {
  assert.deepEqual(zoneProblems(zone()), []);
  assert.deepEqual(
    zoneProblems(zone({ polygon: polygon(MAX_ZONE_CORNERS) })),
    [],
  );
  // Corners on the image's edges are inside it.
  assert.deepEqual(
    zoneProblems(
      zone({
        polygon: [
          { x: 0, y: 0 },
          { x: 1, y: 0 },
          { x: 1, y: 1 },
        ],
      }),
    ),
    [],
  );
});

test("TestU3_14_04_ZoneNeedsANameOfAtMost60Characters", () => {
  assert.deepEqual(zoneProblems(zone({ name: "" })), ["Give the zone a name"]);
  assert.deepEqual(zoneProblems(zone({ name: "   " })), [
    "Give the zone a name",
  ]);
  assert.deepEqual(
    zoneProblems(zone({ name: "x".repeat(MAX_ZONE_NAME_LENGTH) })),
    [],
  );
  assert.deepEqual(zoneProblems(zone({ name: "x".repeat(61) })), [
    "A zone name can be at most 60 characters, got 61",
  ]);
});

test("TestU3_14_04_ZoneNeedsThreeTo24DistinctCorners", () => {
  assert.deepEqual(zoneProblems(zone({ polygon: triangle.slice(0, 2) })), [
    "A zone needs at least 3 corners, got 2",
  ]);
  assert.deepEqual(zoneProblems(zone({ polygon: polygon(25) })), [
    "A zone can have at most 24 corners, got 25",
  ]);
  assert.deepEqual(
    zoneProblems(zone({ polygon: [...triangle, { x: 0.1005, y: 0.1005 }] }))[0],
    "Corners 1 and 4 are too close together; keep them at least 0.001 apart",
  );
});

test("TestU3_14_04_CoordinatesGoFrom0To1", () => {
  for (const corner of [
    { x: 1.01, y: 0.5 },
    { x: -0.01, y: 0.5 },
    { x: 0.5, y: Number.NaN },
    { x: Number.POSITIVE_INFINITY, y: 0.5 },
  ]) {
    assert.deepEqual(
      zoneProblems(zone({ polygon: [...triangle.slice(0, 2), corner] })),
      ["Corner 3 is outside the image; coordinates go from 0 to 1"],
    );
  }
});

test("TestU3_14_04_EdgesMustNotCrossOrTouch", () => {
  const crossing = [
    { x: 0.1, y: 0.1 },
    { x: 0.5, y: 0.5 },
    { x: 0.5, y: 0.1 },
    { x: 0.1, y: 0.5 },
  ];
  // Its halves cancel out in the area, but only the crossing is reported.
  assert.deepEqual(zoneProblems(zone({ polygon: crossing })), [
    "The zone's edges must not cross or touch each other",
  ]);
  // Corner 3 lies on edge 1, which is found before the turn at corner 2,
  // as in the backend.
  const backwardsTouching = [
    { x: 0.1, y: 0.1 },
    { x: 0.5, y: 0.1 },
    { x: 0.3, y: 0.1 },
    { x: 0.3, y: 0.5 },
  ];
  assert.equal(
    zoneProblems(zone({ polygon: backwardsTouching }))[0],
    "The zone's edges must not cross or touch each other",
  );
  // Edge 4 comes in along edge 1 and turns straight back at corner 1.
  const backwards = [
    { x: 0.3, y: 0.1 },
    { x: 0.5, y: 0.1 },
    { x: 0.4, y: 0.5 },
    { x: 0.6, y: 0.1 },
  ];
  assert.equal(
    zoneProblems(zone({ polygon: backwards }))[0],
    "The zone's edges turn back on themselves at corner 1",
  );
  // A concave zone is fine.
  const arrow = [
    { x: 0.1, y: 0.1 },
    { x: 0.5, y: 0.3 },
    { x: 0.1, y: 0.5 },
    { x: 0.2, y: 0.3 },
  ];
  assert.deepEqual(zoneProblems(zone({ polygon: arrow })), []);
});

test("TestU3_14_04_ZoneMustBeLargeEnoughToSee", () => {
  const sliver = [
    { x: 0.1, y: 0.1 },
    { x: 0.2, y: 0.1 },
    { x: 0.15, y: 0.1015 },
  ];
  assert.ok(zoneArea(sliver) < 0.0001);
  assert.deepEqual(zoneProblems(zone({ polygon: sliver })), [
    "The zone is too small to see; its area must be at least 0.0001 of the image",
  ]);
  assert.equal(zoneArea(triangle).toFixed(4), "0.0800");
});

test("TestU3_14_05_EachFailedCheckHasItsOwnMessage", () => {
  const sliver = [
    { x: 0.1, y: 0.1 },
    { x: 0.2, y: 0.1 },
    { x: 0.15, y: 0.1015 },
  ];
  assert.deepEqual(zoneProblems({ name: "", polygon: sliver }), [
    "Give the zone a name",
    "The zone is too small to see; its area must be at least 0.0001 of the image",
  ]);
});

const line = (changes = {}) => ({
  name: "Gate",
  points: [
    { x: 0.2, y: 0.5 },
    { x: 0.8, y: 0.5 },
  ],
  ...changes,
});

test("TestU3_27_04_ValidLineHasNoProblems", () => {
  assert.deepEqual(lineProblems(line()), []);
  // Points on the image's edges, exactly the shortest length apart, and a
  // name of 60 characters are allowed.
  assert.deepEqual(
    lineProblems(
      line({
        name: "x".repeat(60),
        points: [
          { x: 0, y: 1 },
          { x: 0.001, y: 1 },
        ],
      }),
    ),
    [],
  );
});

test("TestU3_27_05_InvalidLineGetsAMessageForEachCheck", () => {
  assert.deepEqual(lineProblems(line({ name: "  " })), [
    "Give the line a name",
  ]);
  assert.deepEqual(lineProblems(line({ name: "x".repeat(61) })), [
    "A line name can be at most 60 characters, got 61",
  ]);
  assert.deepEqual(lineProblems(line({ points: [{ x: 0.2, y: 0.5 }] })), [
    "A line needs a start and an end point, got 1 point",
  ]);
  assert.deepEqual(
    lineProblems(
      line({
        points: [
          { x: 0.2, y: 0.5 },
          { x: 0.2005, y: 0.5005 },
        ],
      }),
    ),
    [
      "The start and end are too close together; keep them at least 0.001 apart",
    ],
  );
  assert.deepEqual(
    lineProblems(
      line({
        points: [
          { x: -0.1, y: 0.5 },
          { x: 0.5, y: 0.5 },
        ],
      }),
    ),
    ["The start point is outside the image; coordinates go from 0 to 1"],
  );
  assert.deepEqual(
    lineProblems(
      line({
        points: [
          { x: 0.5, y: 0.5 },
          { x: 0.5, y: Number.NaN },
        ],
      }),
    ),
    ["The end point is outside the image; coordinates go from 0 to 1"],
  );
  assert.deepEqual(
    lineProblems(
      line({
        points: [
          { x: -0.1, y: 0.5 },
          { x: 1.2, y: 0.5 },
        ],
      }),
    ),
    [
      "The start and end points are outside the image; coordinates go from 0 to 1",
    ],
  );
  // Each failing check gives its own message.
  assert.deepEqual(
    lineProblems({
      name: "",
      points: [
        { x: 0.3, y: 0.3 },
        { x: 0.3, y: 0.3 },
      ],
    }),
    [
      "Give the line a name",
      "The start and end are too close together; keep them at least 0.001 apart",
    ],
  );
});

test("Two zones or two lines with the same name are each named once", () => {
  assert.deepEqual(
    duplicateNameProblems("zone", [
      { name: "Dock" },
      { name: "Gate" },
      { name: " dock " },
      { name: "DOCK" },
      { name: "gate" },
      { name: "" },
      { name: "  " },
    ]),
    [
      'Two zones have the same name "Dock"; give each zone on the camera a different name',
      'Two zones have the same name "Gate"; give each zone on the camera a different name',
    ],
  );
  assert.deepEqual(
    duplicateNameProblems("line", [{ name: "Dock" }, { name: "Gate" }]),
    [],
  );
});
