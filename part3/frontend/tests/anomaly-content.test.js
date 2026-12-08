import { test } from "node:test";
import assert from "node:assert/strict";
import {
  anomalyHeadline,
  comparisonSentence,
  comparisonValues,
  measuredValue,
  isUserThreshold,
  metricText,
  positionText,
  thresholdName,
  whatHappened,
} from "../js/anomaly-content.js";
import { comparisonHtml, detailHead, factRows } from "../js/anomaly-detail.js";
import { eventLogCard } from "../js/event-log.js";
import { formatMeasure } from "../js/baselines.js";
import { ruleAction } from "../js/baseline-rules.js";
import { fmtDateTime } from "../js/format.js";
import { anomalyCard } from "../js/render.js";

// Thursday 11:56 in Stockholm: slot 23, 11:30–12:00.
const base = {
  anomaly_id: "00000000-0000-0000-0000-000000000401",
  score: 0.8,
  score_method: "percentile",
  detected_at: "2026-11-05T10:56:58Z",
};

const rowsOf = (a) => Object.fromEntries(factRows(a));

// The card, the Event log card and the detail panel title show the same name.
function assertSameNameEverywhere(a, name) {
  assert.equal(anomalyHeadline(a), name);
  assert.equal(detailHead(a).title, name);
  assert.ok(anomalyCard(a).includes(`<h3>${name}</h3>`));
  assert.ok(eventLogCard(a).includes(`<h3>${name}</h3>`));
}

// Type, object, observed and threshold seconds, and the expected texts.
const dwellTypes = [
  [
    "significant_dwell_time",
    "human",
    82,
    35,
    "Human stayed 1 min 22 s",
    "people",
    "35 s",
  ],
  [
    "unusual_stationary_vehicle",
    "car",
    121,
    120,
    "Car stayed 2 min 1 s",
    "cars",
    "2 min",
  ],
  [
    "unusually_long_duration",
    "head",
    3725,
    20,
    "Head stayed 1 h 2 min",
    "heads",
    "20 s",
  ],
];

for (const [
  type,
  object,
  observed,
  threshold,
  headline,
  things,
  usual,
] of dwellTypes) {
  const a = {
    ...base,
    anomaly_type: type,
    object_type: object,
    observed_value: observed,
    threshold_value: threshold,
    explanation: `Track observed for ${observed.toFixed(1)}s; threshold was ${threshold.toFixed(1)}s.`,
    metrics: [
      { name: "stationary_duration", value: observed, unit: "seconds" },
    ],
  };
  const duration = headline.split(" stayed ")[1];

  test(`TestU3_09_01_${type}_HeadlineIsTheDuration`, () => {
    assertSameNameEverywhere(a, headline);
  });

  test(`TestU3_02_03_${type}_WhatHappenedComparesWithTheUsualMaximum`, () => {
    assert.equal(
      comparisonSentence(a),
      `Stayed ${duration}; normally at most ${usual} for ${things} here on Thursdays 11:30–12:00.`,
    );
  });

  test(`TestU3_02_03_${type}_DetailRowsShowTheDurationOnce`, () => {
    const rows = rowsOf(a);
    assert.equal(rows["Time stayed"], duration);
    assert.equal(rows["Usual maximum"], usual);
    // The metric is the same number as the observed value.
    assert.equal(rows["Stationary duration"], undefined);
    assert.equal(rows["Observed value"], undefined);
    assert.equal(rows["Technical explanation"], a.explanation);
  });
}

const fast = {
  ...base,
  anomaly_type: "fast_movement",
  object_type: "human",
  observed_value: 1.6999999284744263,
  threshold_value: 1.5,
  explanation:
    "Human track reached top speed 1.70 image units/s; threshold was 1.50 (p95) for slot 23.",
  metrics: [
    {
      name: "top_speed",
      value: 1.6999999284744263,
      unit: "normalised_image_units_per_s",
    },
  ],
};

test("TestU3_09_01_fast_movement_HasItsOwnHeadline", () => {
  assertSameNameEverywhere(fast, "Human moved unusually fast");
});

test("TestU3_02_03_fast_movement_WhatHappenedComparesTheTopSpeed", () => {
  assert.equal(
    comparisonSentence(fast),
    "Moved about 1.1 times faster than the usual top speed for people here on Thursdays 11:30–12:00.",
  );
  // The example from a review.
  assert.equal(
    comparisonSentence({
      ...fast,
      object_type: "car",
      observed_value: 1.7,
      threshold_value: 0.95,
    }),
    "Moved about 1.8 times faster than the usual top speed for cars here on Thursdays 11:30–12:00.",
  );
});

test("A speed just past the usual maximum is slightly faster, not 1.0 times", () => {
  assert.equal(
    comparisonSentence({ ...fast, observed_value: 1.52 }),
    "Moved slightly faster than the usual top speed for people here on Thursdays 11:30–12:00.",
  );
});

test("TestU3_02_03_fast_movement_DetailRowsUseAReadableUnit", () => {
  const rows = rowsOf(fast);
  assert.equal(rows["Top speed"], "1.7 image units/s");
  assert.equal(rows["Usual maximum"], "1.5 image units/s");
  // top_speed is the observed value: one row, not two.
  assert.equal(
    factRows(fast).filter(([label]) => label === "Top speed").length,
    1,
  );
  assert.doesNotMatch(JSON.stringify(factRows(fast)), /normalised_image/);
});

// Part 2 stores no explanation for collisions yet.
const collision = {
  ...base,
  anomaly_type: "suspected_collision",
  object_type: "car",
  observed_value: 4.525483593469407,
  threshold_value: 4,
  score: 0,
  explanation: "",
  metrics: [],
};

test("TestU3_09_01_suspected_collision_HasItsOwnHeadline", () => {
  // The title is the anomaly, not the braking that triggered it.
  assertSameNameEverywhere(collision, "Suspected collision");
});

test("TestU3_02_03_suspected_collision_WhatHappenedWithoutAnExplanation", () => {
  assert.equal(
    comparisonSentence(collision),
    "Braked hard near another object, about 1.1 times harder than the usual maximum for cars here on Thursdays 11:30–12:00.",
  );
});

test("TestU3_02_03_suspected_collision_DetailRowsUseAReadableUnit", () => {
  const rows = rowsOf(collision);
  assert.equal(rows["Braking"], "4.53 image units/s²");
  assert.equal(rows["Usual maximum"], "4 image units/s²");
  // An empty explanation gets no row (U3-02-03).
  assert.equal(rows["Technical explanation"], undefined);
});

// T2-16: positive acceleration against p95 (Part 2's SuddenMovementRule).
const suddenMovement = {
  ...base,
  anomaly_type: "sudden_movement",
  object_type: "human",
  observed_value: 4.95,
  threshold_value: 3,
  explanation:
    "Human track accelerated at 4.95 image units/s²; threshold was 3.00 (p95) for slot 22.",
  metrics: [],
};

test("TestU3_09_01_sudden_movement_HasItsOwnHeadline", () => {
  // Not Part 2's explanation, which is too long for a headline.
  assertSameNameEverywhere(suddenMovement, "Human sped up suddenly");
});

test("TestU3_02_03_sudden_movement_WhatHappenedComparesWithTheUsualMaximum", () => {
  assert.equal(
    comparisonSentence(suddenMovement),
    "Accelerated about 1.7 times harder than the usual maximum for people here on Thursdays 11:30–12:00.",
  );
  const rows = rowsOf(suddenMovement);
  assert.equal(rows["Acceleration"], "4.95 image units/s²");
  assert.equal(rows["Usual maximum"], "3 image units/s²");
});

test("A missing threshold falls back to Part 2's explanation", () => {
  const a = { ...fast, threshold_value: null };
  assert.equal(comparisonSentence(a), null);
  const rows = rowsOf(a);
  assert.equal(rows["Usual maximum"], undefined);
  assert.equal(rows["Top speed"], "1.7 image units/s");
  // Part 2's text is the lede then, so it is not repeated in the table.
  assert.equal(rows["Technical explanation"], undefined);
});

test("A missing observed value falls back to Part 2's explanation", () => {
  const a = { ...fast, observed_value: null };
  assert.equal(anomalyHeadline(a), fast.explanation);
  assert.equal(comparisonSentence(a), null);
  // Without the observed value, the metric is the only place for it.
  assert.equal(rowsOf(a)["Top speed"], "1.7 image units/s");
});

test("An unknown type uses Part 2's explanation or the type label", () => {
  const a = {
    ...base,
    anomaly_type: "rare_occurrence",
    score_method: "frequency",
    observed_value: 1,
    threshold_value: 30,
    explanation: "Person entered the loading dock.",
    metrics: [{ name: "occurrence_rate", value: 0.0333, unit: "per_slot" }],
  };
  assertSameNameEverywhere(a, "Person entered the loading dock.");
  assert.equal(anomalyHeadline({ ...a, explanation: "" }), "Rare occurrence");
  assert.equal(anomalyHeadline({ ...a, explanation: null }), "Rare occurrence");
  assert.equal(comparisonSentence(a), null);
  const rows = rowsOf(a);
  assert.equal(rows["Observed value"], "1");
  assert.equal(rows["Threshold"], "30");
  assert.equal(rows["Occurrence rate"], "0.03 per slot");
});

// Types that used Part 2's explanation as their headline and in What
// happened. The zone types also get a headline without an object_type.
const explainedTypes = [
  ["sudden_direction_change", "human", "Human changed direction suddenly"],
  ["unusual_direction", "car", "Car moved in an unusual direction"],
  ["after_hours_loitering", "human", "Human stayed after hours"],
  ["posture_change", "human", "Human changed posture"],
  ["possible_fall", "human", "Possible fall in Entrance", "Possible fall"],
  [
    "sudden_group_movement",
    "human",
    "Group of people moved suddenly in Entrance",
    "Group of people moved suddenly in a zone",
  ],
  [
    "sudden_crowd_disappearance",
    null,
    "Crowd suddenly disappeared from Entrance",
    "Crowd suddenly disappeared from a zone",
  ],
  [
    "unusual_zone_occupancy",
    null,
    "Unusually many objects in Entrance",
    "Unusually many objects in a zone",
  ],
  [
    "unexpected_object_class_in_zone",
    null,
    "Unexpected object in Entrance",
    "Unexpected object in a zone",
  ],
];

for (const [type, objectType, name, nameWithoutZone] of explainedTypes) {
  test(`TestU3_09_01_${type}_HasItsOwnHeadline`, () => {
    const a = {
      ...base,
      anomaly_type: type,
      object_type: objectType,
      zone_name: "Entrance",
      observed_value: 2.16,
      threshold_value: 1.8,
      explanation: "Part 2's long text; threshold was 1.80 (P95) for slot 31.",
      metrics: [],
    };
    assertSameNameEverywhere(a, name);
    assert.equal(
      anomalyHeadline({ ...a, zone_name: null }),
      nameWithoutZone ?? name,
    );
  });
}

// What happened and the detailed data of the same types: type, object,
// observed value, usual maximum, attributes, text and rows.
const explainedDetails = [
  [
    "sudden_direction_change",
    "human",
    2.16,
    1.8,
    {},
    "Changed direction about 1.2 times more sharply than the usual maximum for people here on Thursdays 11:30–12:00.",
    {
      "Turn sharpness": "2.16 image units/s³",
      "Usual maximum": "1.8 image units/s³",
    },
  ],
  [
    "unusual_direction",
    "car",
    142,
    60.5,
    {},
    "Moved 142° away from the usual direction; normally at most 60.5° for cars here on Thursdays 11:30–12:00.",
    {
      "Difference from the usual direction": "142°",
      "Usual maximum": "60.5°",
    },
  ],
  [
    "after_hours_loitering",
    "human",
    480,
    300,
    {},
    "Stayed 8 min after hours; normally at most 5 min for people here on Thursdays 11:30–12:00.",
    { "Time stayed after hours": "8 min", "Usual maximum": "5 min" },
  ],
  [
    "sudden_group_movement",
    "human",
    4,
    3,
    {},
    "4 people moved suddenly within 3 s in Entrance; normally at most 3 for people here on Thursdays 11:30–12:00.",
    { "Moved suddenly together": "4", "Usual maximum": "3" },
  ],
  [
    "sudden_crowd_disappearance",
    "human",
    6,
    4,
    {},
    "The number of people in Entrance dropped by 6 within 20 s; normally at most 4 for people here on Thursdays 11:30–12:00.",
    { "Drop in number": "6", "Usual maximum": "4" },
  ],
  [
    "unusual_zone_occupancy",
    "car",
    9,
    6.5,
    {},
    "The number of cars in Entrance reached 9; normally at most 6 for cars here on Thursdays 11:30–12:00.",
    { "Number in the zone": "9", "Usual maximum": "6" },
  ],
  [
    "posture_change",
    "human",
    2.92,
    null,
    { aspect_ratio: 2.92, aspect_ratio_before: 1.86 },
    "Human went to a more upright posture, for example by standing up.",
    { "Height to width before": "1.86", "Height to width after": "2.92" },
  ],
  [
    "posture_change",
    "human",
    0.5,
    null,
    { aspect_ratio: 0.5, aspect_ratio_before: 2.5 },
    "Human went to a lower posture, for example by sitting down or falling.",
    { "Height to width before": "2.50", "Height to width after": "0.50" },
  ],
  [
    "posture_change",
    "human",
    2.92,
    null,
    {},
    "Human changed posture suddenly.",
    {},
  ],
  // As earlier versions stored it.
  [
    "possible_fall",
    "human",
    12.4,
    null,
    {
      aspect_ratio: 0.5,
      aspect_ratio_before: 2.5,
      stationary_duration_at_detection_s: 12.4,
      position: { x: 0.4, y: 0.5 },
    },
    "Human went to a lower posture and then stayed still for more than 10 s.",
    {
      "Height to width before": "2.50",
      "Height to width after": "0.50",
      "Seen at": "40% from the left, 50% from the top",
    },
  ],
  [
    "unexpected_object_class_in_zone",
    "car",
    1,
    0,
    { object_count: 1 },
    "Car seen in Entrance, where cars are not normally seen on Thursdays 11:30–12:00.",
    { "Number in the zone": "1" },
  ],
  [
    "unexpected_object_class_in_zone",
    null,
    1,
    0,
    {},
    "Object seen in Entrance, where objects of this kind are not normally seen on Thursdays 11:30–12:00.",
    {},
  ],
];

for (const [
  type,
  object_type,
  observed_value,
  threshold_value,
  attributes,
  text,
  expectedRows,
] of explainedDetails) {
  test(`TestU3_02_03_${type}_WhatHappenedIsReadable: ${text}`, () => {
    const a = {
      ...base,
      anomaly_type: type,
      object_type,
      zone_name: "Entrance",
      observed_value,
      threshold_value,
      attributes,
      explanation: "Part 2's long text; threshold was 1.80 (P95) for slot 31.",
      metrics: [],
    };
    assert.equal(whatHappened(a), text);
    const rows = rowsOf(a);
    for (const [label, value] of Object.entries(expectedRows))
      assert.equal(String(rows[label]), value);
    // The technical text is in the detailed data, not repeated as raw rows.
    assert.equal(rows["Technical explanation"], a.explanation);
    assert.equal(rows["Observed value"], undefined);
    assert.equal(rows["Threshold"], undefined);
  });
}

// The usual maximum of a count is an interpolated percentile.
for (const type of [
  "sudden_group_movement",
  "sudden_crowd_disappearance",
  "unusual_zone_occupancy",
]) {
  test(`TestU3_02_03_${type}_ACountIsAboveTheUsualMaximumShown`, () => {
    const a = {
      ...base,
      anomaly_type: type,
      object_type: "human",
      zone_name: "Entrance",
      observed_value: 4,
      threshold_value: 3.97,
    };
    assert.match(whatHappened(a), /\b4\b.*; normally at most 3 for people/);
    const { observed, usual, above } = comparisonValues(a);
    assert.deepEqual(
      { observed, usual, above },
      { observed: "4", usual: "3", above: true },
    );
  });
}

// Part 2 also stores the observed value as this metric: type, metric, unit,
// the label it is shown with instead, and the metric's own label.
for (const [type, name, unit, label, metricRow] of [
  [
    "suspected_collision",
    "braking_magnitude",
    "normalised_image_units_per_s2",
    "Braking",
    "Braking magnitude",
  ],
  [
    "sudden_direction_change",
    "lateral_jerk",
    "normalised_image_units_per_s3",
    "Turn sharpness",
    "Lateral jerk",
  ],
  [
    "unusual_direction",
    "angular_deviation",
    "degrees",
    "Difference from the usual direction",
    "Angular deviation",
  ],
  [
    "sudden_group_movement",
    "affected_object_count",
    "tracks",
    "Moved suddenly together",
    "Affected object count",
  ],
  [
    "sudden_crowd_disappearance",
    "count_decrease",
    "objects",
    "Drop in number",
    "Count decrease",
  ],
  [
    "unusual_zone_occupancy",
    "occupancy_count",
    "objects",
    "Number in the zone",
    "Occupancy count",
  ],
]) {
  test(`TestU3_02_03_${type}_ShowsItsValueOnceAndOnTheBar`, () => {
    const a = {
      ...base,
      anomaly_type: type,
      object_type: "human",
      observed_value: 9,
      threshold_value: 6,
      metrics: [{ name, value: 9, unit }],
    };
    const rows = rowsOf(a);
    assert.ok(rows[label]);
    assert.equal(rows[metricRow], undefined);
    assert.ok(comparisonHtml(comparisonValues(a)).includes(label));
  });
}

test("TestU3_02_03_after_hours_loitering_IsOnTheBar", () => {
  const a = {
    ...base,
    anomaly_type: "after_hours_loitering",
    observed_value: 480,
    threshold_value: 300,
  };
  const { label, observed, usual } = comparisonValues(a);
  assert.deepEqual(
    [label, observed, usual],
    ["Time stayed after hours", "8 min", "5 min"],
  );
});

test("TestU3_02_03_possible_fall_NamesTheTimeStillWithoutItsUnit", () => {
  const rows = rowsOf({
    ...base,
    anomaly_type: "possible_fall",
    metrics: [
      {
        name: "stationary_duration_at_detection_s",
        value: 12,
        unit: "seconds",
      },
    ],
  });
  assert.equal(rows["Stationary duration at detection"], "12 s");
});

test("TestU3_09_01_VehicleotherIsWrittenAsOtherVehicle", () => {
  const a = {
    ...base,
    anomaly_type: "unexpected_object_class_in_zone",
    object_type: "vehicleother",
    zone_name: "Entrance",
    observed_value: 1,
  };
  assert.equal(anomalyHeadline(a), "Unexpected other vehicle in Entrance");
  assert.equal(
    whatHappened(a),
    "Other vehicle seen in Entrance, where other vehicles are not normally seen on Thursdays 11:30–12:00.",
  );
});

test("TestU3_02_03_AfterHoursAboveAUsersLimitIsReadable", () => {
  const a = {
    ...base,
    anomaly_type: "after_hours_loitering",
    object_type: "human",
    score_method: "user_limit",
    observed_value: 480,
    threshold_value: 300,
  };
  assert.equal(
    whatHappened(a),
    "Stayed 8 min after hours, above your limit of 5 min. The system has not learned what is normal here yet.",
  );
});

test("TestU3_09_01_ZoneHeadlinesNameTheObjectClassWhenItIsKnown", () => {
  const headline = (anomaly_type, object_type) =>
    anomalyHeadline({
      ...base,
      anomaly_type,
      object_type,
      zone_name: "Entrance",
      observed_value: 9,
    });
  assert.equal(
    headline("unexpected_object_class_in_zone", "car"),
    "Unexpected car in Entrance",
  );
  assert.equal(
    headline("unusual_zone_occupancy", "human"),
    "Unusually many people in Entrance",
  );
  assert.equal(
    headline("sudden_group_movement", null),
    "Group of objects moved suddenly in Entrance",
  );
});

test("A missing anomaly type does not throw", () => {
  assert.equal(anomalyHeadline({ observed_value: 3 }), "Anomaly");
  assert.equal(comparisonSentence({ observed_value: 3 }), null);
});

// Bag events are rule-based (score_method rule_trigger, no baseline): Part 2
// stores observed_value 1 and no threshold.
const bagEvents = [
  [
    "bag_handover",
    "Bag handed over",
    "A bag was passed from one person to another.",
  ],
  [
    "unattended_item",
    "Bag left unattended",
    "A person stopped carrying a bag and walked away from where it was last seen.",
  ],
  [
    "bag_picked_up",
    "Bag picked up",
    "A person who had been seen without a bag was then seen carrying one.",
  ],
];

for (const [type, headline, happened] of bagEvents) {
  const a = {
    ...base,
    anomaly_type: type,
    score: 1,
    score_method: "rule_trigger",
    object_type: "human",
    observed_value: 1,
    threshold_value: null,
    explanation: "Bag event at position (0.58, 0.28) by track person_777",
    metrics: [],
  };

  test(`TestU3_09_01_${type}_HasItsOwnHeadline`, () => {
    assertSameNameEverywhere(a, headline);
  });

  test(`TestU3_02_03_${type}_WhatHappenedIsReadable`, () => {
    assert.equal(comparisonSentence(a), null);
    assert.equal(whatHappened(a), happened);
  });

  test(`TestU3_02_03_${type}_DetailRowsLeaveOutTheValue`, () => {
    const rows = rowsOf(a);
    // observed_value 1 only says that the event happened.
    assert.equal(rows["Observed value"], undefined);
    assert.equal(rows["Threshold"], undefined);
    assert.equal(rows["Usual maximum"], undefined);
    // Part 2's text with the position stays available.
    assert.equal(rows["Technical explanation"], a.explanation);
    assert.equal(
      rowsOf({ ...a, explanation: "" })["Technical explanation"],
      undefined,
    );
  });
}

// The events.attributes and event_tracks of each bag event, as in Part 2's
// persistence contract for bag anomalies.
const bagEvent = (type, attributes, tracks) => ({
  ...base,
  anomaly_type: type,
  score_method: "rule_trigger",
  observed_value: 1,
  threshold_value: null,
  explanation: "",
  attributes,
  tracks,
});

test("TestU3_02_03_bag_handover_ShowsWhereAndWhoWasInvolved", () => {
  const rows = rowsOf(
    bagEvent(
      "bag_handover",
      {
        position: { x: 0.52, y: 0.41 },
        previous_owner_track_id: "person_123",
        new_owner_track_id: "person_456",
        confidence: 0.92,
      },
      [
        { role: "giver", object_type: "human", track_id: "person_123" },
        { role: "receiver", object_type: "human", track_id: "person_456" },
        { role: "subject", object_type: "bag", track_id: "bag_9" },
      ],
    ),
  );
  assert.equal(rows["Handed over at"], "52% from the left, 41% from the top");
  assert.equal(rows["Given by"], "person_123");
  assert.equal(rows["Received by"], "person_456");
  assert.equal(rows["Bag"], "bag_9");
  assert.equal(rows["Confidence"], "92%");
});

test("bag_handover falls back to the owner IDs without tracks", () => {
  const rows = rowsOf(
    bagEvent(
      "bag_handover",
      { previous_owner_track_id: "person_1", new_owner_track_id: "person_2" },
      [],
    ),
  );
  assert.equal(rows["Given by"], "person_1");
  assert.equal(rows["Received by"], "person_2");
  // Missing fields get no row (U3-02-03).
  for (const missing of ["Handed over at", "Bag", "Confidence"]) {
    assert.equal(rows[missing], undefined, missing);
  }
});

test("TestU3_02_03_unattended_item_ShowsWhereAndWhenTheBagWasLeft", () => {
  const rows = rowsOf(
    bagEvent(
      "unattended_item",
      {
        detachment_position: { x: 0.45, y: 0.67 },
        current_human_position: { x: 0.72, y: 0.81 },
        position: { x: 0.45, y: 0.67 },
        bag_left_event_id: "uuid-string-of-team1-event",
        human_track_id: "person_777",
        detachment_time: "2026-11-04T15:44:50Z",
      },
      [{ role: "subject", object_type: "human", track_id: "person_777" }],
    ),
  );
  assert.equal(rows["Bag last seen at"], "45% from the left, 67% from the top");
  assert.equal(
    rows["Bag last seen"],
    fmtDateTime(new Date("2026-11-04T15:44:50Z")),
  );
  assert.equal(
    rows["Person was then at"],
    "72% from the left, 81% from the top",
  );
});

test("TestU3_02_03_unattended_item_WithoutLastSeenTime_HasNoLastSeenRow", () => {
  // The camera did not report when it last saw the bag: the API sends "".
  const rows = rowsOf(
    bagEvent(
      "unattended_item",
      {
        detachment_position: { x: 0.45, y: 0.67 },
        human_track_id: "person_777",
        detachment_time: "",
      },
      [{ role: "subject", object_type: "human", track_id: "person_777" }],
    ),
  );
  assert.equal(rows["Bag last seen at"], "45% from the left, 67% from the top");
  assert.equal(rows["Bag last seen"], undefined);
});

test("TestU3_02_03_bag_picked_up_ShowsWhereTheBagWasPickedUp", () => {
  const rows = rowsOf(
    bagEvent(
      "bag_picked_up",
      {
        pickup_position: { x: 0.52, y: 0.38 },
        position: { x: 0.52, y: 0.38 },
        human_track_id: "person_999",
      },
      [{ role: "subject", object_type: "human", track_id: "person_999" }],
    ),
  );
  assert.equal(rows["Picked up at"], "52% from the left, 38% from the top");
});

test("Bag events without attributes get no event rows", () => {
  for (const type of ["bag_handover", "unattended_item", "bag_picked_up"]) {
    const rows = factRows({ ...bagEvent(type), attributes: undefined });
    for (const [label, value] of rows) {
      assert.ok(value !== null && value !== undefined, label);
    }
  }
});

test("positionText rounds to whole percent and needs both coordinates", () => {
  assert.equal(
    positionText({ x: 0.5750000476837158, y: 0.2750000059604645 }),
    "58% from the left, 28% from the top",
  );
  assert.equal(positionText({ x: 0.5 }), null);
  assert.equal(positionText(null), null);
});

test("metricText makes Part 2's units readable", () => {
  assert.equal(metricText(82, "seconds"), "1 min 22 s");
  assert.equal(
    metricText(0.4249, "normalised_image_units_per_s"),
    "0.425 image units/s",
  );
  assert.equal(
    metricText(4.5, "normalised_image_units_per_s2"),
    "4.5 image units/s²",
  );
  // Degrees and zone counts read as in Baselines, like the value rows.
  assert.equal(metricText(100.53, "degrees"), "100.5°");
  assert.equal(metricText(12.345, "objects"), "12.3 objects");
  assert.equal(metricText(2.5, "some_unit"), "2.5 some unit");
  assert.equal(metricText(2.5, ""), "2.5");
});

test("The comparison puts the observed value beside the usual maximum", () => {
  const values = comparisonValues({
    ...base,
    anomaly_type: "suspected_collision",
    object_type: "human",
    observed_value: 5,
    threshold_value: 4,
  });
  assert.deepEqual(values, {
    label: "Braking",
    // The observed value gives the unit once; the threshold leaves it out.
    observed: "5 image units/s²",
    usual: "4",
    usualLabel: "usual max",
    observedPercent: 80,
    usualPercent: 64,
    above: true,
  });
});

test("A duration below its usual maximum is not marked as above", () => {
  const values = comparisonValues({
    ...base,
    anomaly_type: "significant_dwell_time",
    object_type: "human",
    observed_value: 30,
    threshold_value: 60,
  });
  assert.equal(values.observed, "30 s");
  assert.equal(values.usual, "1 min");
  assert.equal(values.usualPercent, 80);
  assert.equal(values.above, false);
});

test("No comparison without a measured value or a usual maximum", () => {
  const collision = {
    ...base,
    anomaly_type: "suspected_collision",
    observed_value: 5,
    threshold_value: 4,
  };
  assert.equal(comparisonValues({ ...collision, threshold_value: 0 }), null);
  assert.equal(comparisonValues({ ...collision, threshold_value: null }), null);
  assert.equal(comparisonValues({ ...collision, observed_value: null }), null);
  assert.equal(
    comparisonValues({ ...collision, anomaly_type: "bag_left" }),
    null,
  );
  assert.equal(comparisonHtml(null), "");
});

// The bar is the measured value and the line the threshold, not
// the other way round.
test("The comparison bar is the observed value and the line the threshold", () => {
  const html = comparisonHtml({
    label: "Speed change",
    observed: "5.00",
    usual: "4.00",
    observedPercent: 80,
    usualPercent: 64,
    above: true,
  });
  assert.match(html, /class="compare above"/);
  // The key under the bar names the value and the line, without the unit.
  assert.match(
    html,
    /<ul class="compare-key"><li class="observed">Speed change 5\.00<\/li><li class="threshold">Usual max 4\.00<\/li><\/ul>/,
  );
  assert.doesNotMatch(html, /image units/);
  // The bar ends at the observed value: up to the threshold, then the
  // part past it, which stands out.
  assert.match(html, /compare-value" style="width: 64.0%"/);
  assert.match(html, /compare-over" style="left: 64.0%; width: 16.0%"/);
  assert.match(html, /compare-mark" style="left: 64.0%"/);
});

// A speed's sentence says how many times the usual maximum it was, without
// a value, so the key is where its unit is shown.
test("The key gives the unit of a speed once, on the observed value", () => {
  const fast = {
    ...base,
    anomaly_type: "fast_movement",
    object_type: "car",
    observed_value: 1.7,
    threshold_value: 0.95,
  };
  assert.doesNotMatch(comparisonSentence(fast), /image units/);
  const html = comparisonHtml(comparisonValues(fast));
  assert.match(
    html,
    /<li class="observed">Top speed 1\.7 image units\/s<\/li><li class="threshold">Usual max 0\.95<\/li>/,
  );
  assert.equal(html.match(/image units/g).length, 1);
});

test("Every measured type shows its unit in What happened or under the bar", () => {
  const types = [
    ["fast_movement", /image units\/s/],
    ["suspected_collision", /image units\/s²/],
    ["sudden_movement", /image units\/s²/],
    ["sudden_direction_change", /image units\/s³/],
    ["significant_dwell_time", /\b1 s\b/],
    ["after_hours_loitering", /\b1 s\b/],
  ];
  for (const [anomaly_type, unit] of types) {
    const a = {
      ...base,
      anomaly_type,
      object_type: "car",
      observed_value: 1,
      threshold_value: 0.5,
    };
    assert.match(
      whatHappened(a) + comparisonHtml(comparisonValues(a)),
      unit,
      anomaly_type,
    );
  }
});

test("A value below the threshold has no part past the line", () => {
  const html = comparisonHtml({
    label: "Time stayed",
    observed: "30 s",
    usual: "1 min",
    observedPercent: 40,
    usualPercent: 80,
    above: false,
  });
  assert.match(html, /class="compare"/);
  assert.match(html, /compare-value" style="width: 40.0%"/);
  assert.doesNotMatch(html, /compare-over/);
  assert.match(html, /compare-mark" style="left: 80.0%"/);
});

test("The scale has room past the larger value, so the line is not at the edge", () => {
  const values = comparisonValues({
    ...base,
    anomaly_type: "significant_dwell_time",
    object_type: "car",
    observed_value: 301,
    threshold_value: 300,
  });
  assert.equal(values.observed, "5 min 1 s");
  assert.equal(values.usual, "5 min");
  assert.ok(values.usualPercent < 80);
  assert.ok(values.observedPercent <= 80);
});

// A threshold that a user chose for a learned baseline (T3-24), as Part 2
// stores it with the anomaly.
const userThreshold = {
  ...base,
  anomaly_type: "unusual_stationary_vehicle",
  object_type: "car",
  observed_value: 301,
  threshold_value: 240,
  threshold_source: "value",
  default_threshold: 300,
};

test("A user's own threshold is not called the usual maximum", () => {
  assert.equal(isUserThreshold(userThreshold), true);
  assert.equal(thresholdName(userThreshold), "your threshold");
  assert.equal(
    comparisonSentence(userThreshold),
    "Stayed 5 min 1 s, above your threshold of 4 min for cars here on Thursdays 11:30–12:00. The usual maximum is 5 min.",
  );
  const rows = rowsOf(userThreshold);
  assert.equal(rows["Your threshold"], "4 min");
  assert.equal(rows["Usual maximum"], "5 min");
});

test("A user's threshold on a speed names the value and both thresholds", () => {
  const fast = {
    ...base,
    anomaly_type: "fast_movement",
    object_type: "car",
    observed_value: 0.6,
    threshold_value: 0.5,
    threshold_source: "p95",
    default_threshold: 0.7,
  };
  assert.equal(
    comparisonSentence(fast),
    "Top speed 0.6 image units/s, above your threshold of 0.5 image units/s for cars here on Thursdays 11:30–12:00. The usual maximum is 0.7 image units/s.",
  );
});

test("The bar marks the usual maximum beside a user's threshold", () => {
  const values = comparisonValues(userThreshold);
  assert.equal(values.usualLabel, "your threshold");
  assert.equal(values.learned, "5 min");
  // 301 s is the largest of the three, so the scale is 301 * 1.25.
  assert.equal(values.learnedPercent.toFixed(1), "79.7");
  const html = comparisonHtml(values);
  assert.match(
    html,
    /<li class="observed">Time stayed 5 min 1 s<\/li><li class="threshold">Your threshold 4 min<\/li><li class="learned">Usual max 5 min<\/li>/,
  );
  assert.match(html, /compare-mark learned" style="left: 79.7%"/);
});

test("The rule's own threshold and older anomalies read as the usual maximum", () => {
  for (const source of ["default", null, undefined]) {
    const a = { ...userThreshold, threshold_source: source };
    assert.equal(isUserThreshold(a), false);
    assert.equal(thresholdName(a), "usual max");
    assert.match(comparisonSentence(a), /normally at most 4 min for cars/);
    assert.equal(comparisonValues(a).learned, undefined);
    const rows = rowsOf(a);
    assert.equal(rows["Usual maximum"], "4 min");
    assert.equal(rows["Your threshold"], undefined);
  }
});

test("A user's threshold equal to the usual maximum shows one line", () => {
  const same = {
    ...userThreshold,
    threshold_source: "p99",
    default_threshold: 240,
  };
  assert.equal(comparisonValues(same).learned, undefined);
  assert.equal(
    comparisonSentence(same),
    "Stayed 5 min 1 s, above your threshold of 4 min for cars here on Thursdays 11:30–12:00.",
  );
});

test("A limit without a baseline stays a limit, whatever its source", () => {
  const limit = {
    ...userThreshold,
    score_method: "user_limit",
    default_threshold: null,
  };
  assert.equal(isUserThreshold(limit), false);
  assert.equal(thresholdName(limit), "your limit");
  assert.equal(rowsOf(limit)["Your limit"], "4 min");
});

// The anomaly texts show a value and its threshold as Baselines and
// Your rules do, so a value just above its threshold does not read as
// equal to it.
test("TestU3_24_03_AUsersValueUnder10SecondsReadsAsInBaselines", () => {
  const dwell = {
    ...base,
    anomaly_type: "significant_dwell_time",
    object_type: "human",
    observed_value: 4.7,
    threshold_value: 4.5,
    threshold_source: "value",
  };
  assert.equal(anomalyHeadline(dwell), "Human stayed 4.7 s");
  assert.equal(
    comparisonSentence(dwell),
    "Stayed 4.7 s, above your threshold of 4.5 s for people here on Thursdays 11:30–12:00.",
  );
  const values = comparisonValues(dwell);
  assert.equal(values.observed, "4.7 s");
  assert.equal(values.usual, "4.5 s");
  assert.equal(rowsOf(dwell)["Your threshold"], "4.5 s");
  // The same text as in Baselines and Your rules.
  assert.equal(formatMeasure(4.5, "seconds"), "4.5 s");
  assert.equal(
    ruleAction({ mode: "value", value: 4.5, unit: "seconds" }),
    "Own limit 4.5 s",
  );
});

test("TestU3_24_03_ADwellAfterHoursKeepsItsDecimal", () => {
  const late = {
    ...base,
    anomaly_type: "after_hours_loitering",
    object_type: "human",
    observed_value: 4.7,
    threshold_value: 4.5,
    threshold_source: "value",
  };
  assert.match(whatHappened(late), /^Stayed 4\.7 s after hours/);
  assert.equal(rowsOf(late)["Time stayed after hours"], "4.7 s");
});

test("TestU3_31_04_ASmallLimitIsNotShownAsZero", () => {
  const small = {
    ...base,
    anomaly_type: "fast_movement",
    object_type: "car",
    score_method: "user_limit",
    observed_value: 0.0062,
    threshold_value: 0.004,
  };
  assert.equal(
    comparisonSentence(small),
    "Top speed 0.0062 image units/s, above your limit of 0.004 image units/s. The system has not learned what is normal here yet.",
  );
  const values = comparisonValues(small);
  assert.equal(values.observed, "0.0062 image units/s");
  assert.equal(values.usual, "0.004");
  assert.match(comparisonHtml(values), /Your limit 0\.004</);
  assert.equal(rowsOf(small)["Your limit"], "0.004 image units/s");
  // The same text as in Your rules.
  assert.equal(
    ruleAction({
      mode: "value",
      value: 0.004,
      unit: "normalised_image_units_per_s",
    }),
    "Own limit 0.004 image units/s",
  );
});

test("Each measured unit reads as in Baselines", () => {
  const types = [
    ["fast_movement", "normalised_image_units_per_s"],
    ["suspected_collision", "normalised_image_units_per_s2"],
    ["sudden_movement", "normalised_image_units_per_s2"],
    ["sudden_direction_change", "normalised_image_units_per_s3"],
  ];
  for (const [anomaly_type, unit] of types) {
    const a = {
      ...base,
      anomaly_type,
      object_type: "car",
      observed_value: 0.123,
      threshold_value: 0.118,
    };
    const values = comparisonValues(a);
    assert.equal(values.observed, formatMeasure(0.123, unit), anomaly_type);
    assert.match(values.observed, /^0\.123 image units/, anomaly_type);
    assert.equal(values.usual, "0.118", anomaly_type);
    assert.equal(
      rowsOf(a)["Usual maximum"],
      formatMeasure(0.118, unit),
      anomaly_type,
    );
  }
  const direction = {
    ...base,
    anomaly_type: "unusual_direction",
    object_type: "car",
    observed_value: 45.26,
    threshold_value: 22.5,
    threshold_source: "value",
  };
  assert.equal(
    comparisonSentence(direction),
    "Moved 45.3° away from the usual direction, above your threshold of 22.5° for cars here on Thursdays 11:30–12:00.",
  );
  assert.equal(
    rowsOf(direction)["Your threshold"],
    formatMeasure(22.5, "degrees"),
  );
});

test("A direction of 100° or more keeps its decimal, so it reads above its threshold", () => {
  const direction = {
    ...base,
    anomaly_type: "unusual_direction",
    object_type: "car",
    observed_value: 179.3,
    threshold_value: 179.1,
  };
  assert.equal(
    comparisonSentence(direction),
    "Moved 179.3° away from the usual direction; normally at most 179.1° for cars here on Thursdays 11:30–12:00.",
  );
  const values = comparisonValues(direction);
  assert.equal(values.observed, "179.3°");
  assert.equal(values.usual, "179.1°");
  assert.equal(rowsOf(direction)["Usual maximum"], "179.1°");
  // The same text as in Baselines and Your rules.
  assert.equal(formatMeasure(179.1, "degrees"), "179.1°");
  assert.equal(
    ruleAction({ mode: "value", value: 179.1, unit: "degrees" }),
    "Own limit 179.1°",
  );
});

test("A small limit on a direction is not shown as 0°", () => {
  const direction = {
    ...base,
    anomaly_type: "unusual_direction",
    object_type: "car",
    observed_value: 0.04,
    threshold_value: 0.03,
    threshold_source: "value",
  };
  assert.equal(
    comparisonSentence(direction),
    "Moved 0.04° away from the usual direction, above your threshold of 0.03° for cars here on Thursdays 11:30–12:00.",
  );
  assert.equal(rowsOf(direction)["Your threshold"], "0.03°");
  // The same text as in Baselines and Your rules.
  assert.equal(formatMeasure(0.03, "degrees"), "0.03°");
  assert.equal(
    ruleAction({ mode: "value", value: 0.03, unit: "degrees" }),
    "Own limit 0.03°",
  );
});

// A normal event has its value and threshold, without an anomaly
// type; its event type's code tells how the value reads.
test("a normal event's value reads by its event type", () => {
  assert.equal(
    measuredValue({ event_type_code: "fast_movement" }).label,
    "Top speed",
  );
  assert.equal(
    measuredValue({ event_type_code: "loitering" }).label,
    "Time stayed",
  );
  // An anomaly's own type decides for it.
  assert.equal(
    measuredValue({
      anomaly_type: "sudden_movement",
      event_type_code: "loitering",
    }).label,
    "Acceleration",
  );
  for (const code of [undefined, "zone_occupancy", "constructor"]) {
    assert.equal(measuredValue({ event_type_code: code }), null);
  }
});

// As MEASURED_VALUES in part3/backend/domain/statistics.py stores them.
for (const [code, label, observed, text] of [
  ["loitering", "Time stayed", 82, "1 min 22 s"],
  ["after_hours_loitering", "Time stayed after hours", 82, "1 min 22 s"],
  ["fast_movement", "Top speed", 0.8, "0.8 image units/s"],
  ["suspected_collision", "Braking", 4.5, "4.5 image units/s²"],
  ["sudden_movement", "Acceleration", 4.5, "4.5 image units/s²"],
  ["sudden_direction_change", "Turn sharpness", 4.5, "4.5 image units/s³"],
]) {
  test(`a normal ${code} event's value reads as ${label}`, () => {
    const value = measuredValue({ event_type_code: code });
    assert.equal(value.label, label);
    assert.equal(value.format(observed), text);
  });
}

test("a normal event's bar ends before its usual maximum", () => {
  const values = comparisonValues({
    event_type_code: "fast_movement",
    observed_value: 0.8,
    threshold_value: 1.5,
    threshold_source: "default",
    default_threshold: 1.5,
  });
  assert.equal(values.label, "Top speed");
  assert.equal(values.observed, "0.8 image units/s");
  assert.equal(values.usual, "1.5");
  assert.equal(values.usualLabel, "usual max");
  assert.equal(values.above, false);
});

test("a normal event's bar names a user's threshold", () => {
  const values = comparisonValues({
    event_type_code: "loitering",
    observed_value: 30,
    threshold_value: 40,
    threshold_source: "p95",
    default_threshold: 60,
  });
  assert.equal(values.usualLabel, "your threshold");
  assert.equal(values.learned, "1 min");
});

test("a normal event without a value or threshold has no bar", () => {
  const event = {
    event_type_code: "fast_movement",
    observed_value: 0.8,
    threshold_value: 1.5,
  };
  assert.equal(comparisonValues({ ...event, threshold_value: null }), null);
  assert.equal(comparisonValues({ ...event, observed_value: null }), null);
  assert.equal(
    comparisonValues({ ...event, event_type_code: "zone_occupancy" }),
    null,
  );
});
