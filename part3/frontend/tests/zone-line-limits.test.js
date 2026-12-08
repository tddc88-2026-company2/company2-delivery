// T2-26 to T2-28: zone entries, exits and line crossings, and T3-31: an
// anomaly above a user's own limit where no baseline exists yet.
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  anomalyHeadline,
  comparisonSentence,
  comparisonValues,
  eventRows,
  hasMeasuredValue,
  whatHappened,
} from "../js/anomaly-content.js";
import { comparisonHtml, factRows } from "../js/anomaly-detail.js";
import { changeAllBlocker, changeAllLabel } from "../js/baselines.js";
import {
  confirmText,
  currentChoice,
  noBaselinesNote,
  thresholdChoices,
} from "../js/baseline-threshold.js";

const base = {
  anomaly_id: "00000000-0000-0000-0000-000000000501",
  score: 1,
  score_method: "rule_trigger",
  observed_value: 1,
  detected_at: "2026-11-20T11:05:00Z",
};

test("TestU2_26_01_AZoneEntryNamesTheObjectAndZone", () => {
  const a = {
    ...base,
    anomaly_type: "entered_zone",
    object_type: "human",
    zone_name: "Parking",
    attributes: { position: { x: 0.4, y: 0.6 } },
  };
  assert.equal(anomalyHeadline(a), "Human entered Parking");
  assert.equal(whatHappened(a), "Human entered the zone Parking.");
  assert.deepEqual(eventRows(a), [
    ["Entered at", "40% from the left, 60% from the top"],
  ]);
  // It only happened: no observed value or usual maximum is shown.
  assert.equal(hasMeasuredValue("entered_zone"), false);
  assert.equal(
    factRows(a).some(([label]) => label === "Usual maximum"),
    false,
  );
});

test("TestU2_27_01_AZoneExitNamesTheObjectAndZone", () => {
  const a = { ...base, anomaly_type: "exited_zone", object_type: "car" };
  assert.equal(
    anomalyHeadline({ ...a, zone_name: "Lane A" }),
    "Car left Lane A",
  );
  // Without the zone's name, the headline still reads.
  assert.equal(anomalyHeadline(a), "Car left a zone");
});

test("TestU2_28_01_ALineCrossingNamesTheLineAndDirection", () => {
  const a = {
    ...base,
    anomaly_type: "line_crossed",
    object_type: "car",
    line_name: "Gate",
    attributes: { direction: "b_to_a", position: { x: 0.3, y: 0.7 } },
  };
  assert.equal(anomalyHeadline(a), "Car crossed Gate");
  assert.equal(
    whatHappened(a),
    "Car crossed the line Gate from side B to side A.",
  );
  assert.deepEqual(eventRows(a), [
    ["Crossed at", "30% from the left, 70% from the top"],
    ["Direction", "from side B to side A"],
  ]);
});

const limited = {
  ...base,
  anomaly_type: "fast_movement",
  object_type: "car",
  score_method: "user_limit",
  observed_value: 0.42,
  threshold_value: 0.3,
};

test("TestU3_31_04_AnAnomalyOverTheUsersLimitSaysSo", () => {
  assert.equal(
    comparisonSentence(limited),
    "Top speed 0.42 image units/s, above your limit of 0.3 image units/s. The system has not learned what is normal here yet.",
  );
  const values = comparisonValues(limited);
  assert.equal(values.usualLabel, "your limit");
  assert.match(
    comparisonHtml(values),
    /<li class="threshold">Your limit 0\.3<\/li>/,
  );
  const rows = Object.fromEntries(factRows(limited));
  assert.equal(rows["Your limit"], "0.3 image units/s");
  assert.equal(rows["Usual maximum"], undefined);
});

test("TestU3_31_04_ADurationOverTheLimitReadsAsAStay", () => {
  assert.equal(
    comparisonSentence({
      ...limited,
      anomaly_type: "significant_dwell_time",
      object_type: "human",
      observed_value: 100,
      threshold_value: 50,
    }),
    "Stayed 1 min 40 s, above your limit of 50 s. The system has not learned what is normal here yet.",
  );
});

test("TestU3_31_02_WithoutBaselinesOnlyAnOwnLimitIsOffered", () => {
  assert.deepEqual(
    thresholdChoices({ isBoolean: false, noBaselines: true }).map(
      (c) => c.mode,
    ),
    ["value"],
  );
  assert.equal(currentChoice({ isBoolean: false, noBaselines: true }), "value");
  // A boolean event is flagged or not, baselines or not.
  assert.deepEqual(
    thresholdChoices({ isBoolean: true, noBaselines: true }).map((c) => c.mode),
    ["flag", "ignore"],
  );
});

test("TestU3_31_01_ChangeAllWorksWithNoMatchingBaselines", () => {
  assert.equal(changeAllLabel(0), "Set a rule for these filters");
  assert.equal(changeAllLabel(12), "Change all 12 filtered");
  assert.equal(
    changeAllBlocker({ eventType: "7" }, { noBaselines: true, settable: true }),
    "",
  );
  assert.match(
    changeAllBlocker(
      { eventType: "13" },
      { noBaselines: true, settable: false },
    ),
    /no limit that can be set/,
  );
  // With baselines, every event type can be changed as before.
  assert.equal(
    changeAllBlocker(
      { eventType: "13" },
      { noBaselines: false, settable: false },
    ),
    "",
  );
});

test("TestU3_31_01_ThePanelSaysWhenARuleWithoutBaselinesApplies", () => {
  assert.match(
    noBaselinesNote({ isBoolean: false, limitWithoutBaseline: true }),
    /applies to new events at once, also before the system has learned/,
  );
  assert.match(
    noBaselinesNote({ isBoolean: false, limitWithoutBaseline: false }),
    /applies once the system has learned/,
  );
  assert.match(
    noBaselinesNote({ isBoolean: true }),
    /Your choice applies to new events/,
  );
  for (const text of [
    noBaselinesNote({ isBoolean: false }),
    noBaselinesNote({ isBoolean: true }),
    confirmText({ baselines: 0, replaced_rules: 0 }),
  ]) {
    assert.doesNotMatch(text, /Part [123]/);
  }
  assert.equal(
    confirmText({ baselines: 0, replaced_rules: 1 }),
    "No baselines match the filters yet. The change applies to new events that match them. It replaces 1 earlier change. Select Confirm to save.",
  );
});

test("TestU3_31_04_TheLimitHasTheSameUnitEverywhere", async () => {
  const { formatMeasure } = await import("../js/baselines.js");
  const { ruleAction } = await import("../js/baseline-rules.js");
  // The rule list and Baselines view, and the anomaly over the limit.
  assert.equal(
    formatMeasure(0.3, "normalised_image_units_per_s"),
    "0.3 image units/s",
  );
  assert.equal(
    ruleAction({
      mode: "value",
      value: 0.3,
      unit: "normalised_image_units_per_s",
    }),
    "Own limit 0.3 image units/s",
  );
  assert.match(
    comparisonSentence(limited),
    /your limit of 0\.3 image units\/s/,
  );
  for (const unit of [
    "normalised_image_units_per_s",
    "normalised_image_units_per_s2",
    "normalised_image_units_per_s3",
  ]) {
    assert.doesNotMatch(formatMeasure(1, unit), /frame/);
  }
});

// T2-09: possible tailgating, two tracks near each other crossing a line
// that detects tailgating close together, in the same direction.
test("TestU2_09_03_PossibleTailgatingSaysWhereWhoAndHowCloseTogether", () => {
  const a = {
    ...base,
    anomaly_type: "tailgating",
    object_type: "human",
    line_name: "Main door",
    attributes: {
      direction: "a_to_b",
      first_track_id: "track-1",
      second_track_id: "track-2",
      gap_seconds: 1.6,
      position: { x: 0.5, y: 0.7 },
    },
  };
  assert.equal(anomalyHeadline(a), "Possible tailgating at Main door");
  assert.equal(
    whatHappened(a),
    "Two objects that were near each other crossed the line Main door 1.6 s apart, both from side A to side B. The camera cannot tell whether either had permission.",
  );
  assert.deepEqual(eventRows(a), [
    ["Crossed first", "track-1"],
    ["Crossed second", "track-2"],
    ["Time between", "1.6 s"],
    ["Direction", "from side A to side B"],
    ["Second crossed at", "50% from the left, 70% from the top"],
  ]);
  assert.equal(hasMeasuredValue("tailgating"), false);
  // A card from the anomaly list has no attributes or line name.
  const card = { ...base, anomaly_type: "tailgating", object_type: "human" };
  assert.equal(anomalyHeadline(card), "Possible tailgating at a line");
  assert.equal(
    whatHappened(card),
    "Two objects that were near each other crossed the line close together, in the same direction. The camera cannot tell whether either had permission.",
  );
});
