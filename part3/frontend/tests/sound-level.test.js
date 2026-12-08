// T2-24: an "unusual sound level" anomaly, a sound above the camera's
// sound pressure level threshold (T1-20), shown like the other boolean
// events with its highest level and length instead of a usual maximum.
import { test } from "node:test";
import assert from "node:assert/strict";
import {
  anomalyHeadline,
  eventRows,
  hasMeasuredValue,
  whatHappened,
} from "../js/anomaly-content.js";
import { factRows } from "../js/anomaly-detail.js";

const sound = {
  anomaly_id: "00000000-0000-0000-0000-000000000601",
  anomaly_type: "unusual_sound_level",
  object_type: "sound",
  score: 1,
  score_method: "rule_trigger",
  observed_value: 68.354507,
  detected_at: "2026-11-23T13:40:32.890Z",
  attributes: {
    max_level_dba: 68.354507,
    duration_seconds: 27.541,
    reached_max_length: false,
    audio_source: "AudioDevice0Input0",
  },
};

test("TestU2_24_02_ASoundShowsItsHighestLevelAndLength", () => {
  assert.equal(anomalyHeadline(sound), "Sound up to 68 dBA");
  assert.equal(
    whatHappened(sound),
    "The sound level went above the camera's threshold for 28 s, at most 68 dBA.",
  );
  assert.deepEqual(eventRows(sound), [
    ["Highest level", "68 dBA"],
    ["Length", "28 s"],
    ["Audio input", "AudioDevice0Input0"],
  ]);
});

test("TestU2_24_02_ASoundIsNotComparedWithAUsualMaximum", () => {
  // The level is shown in its own row, not as an observed value against
  // a usual maximum, since a sound is a boolean event.
  assert.equal(hasMeasuredValue("unusual_sound_level"), false);
  assert.equal(
    factRows(sound).some(([label]) => label === "Usual maximum"),
    false,
  );
});

test("TestU2_24_02_ASoundWithoutALevelStillReads", () => {
  // Reported at the maximum length before the camera gave a level.
  const a = {
    ...sound,
    observed_value: 1,
    attributes: {
      duration_seconds: 30,
      reached_max_length: true,
      audio_source: "AudioDevice0Input0",
    },
  };
  assert.equal(anomalyHeadline(a), "Loud sound");
  assert.equal(
    whatHappened(a),
    "The sound level went above the camera's threshold for 30 s. It was still going on when it was reported.",
  );
  assert.deepEqual(
    eventRows(a).filter(([, value]) => value !== null),
    [
      ["Length", "30 s"],
      ["Audio input", "AudioDevice0Input0"],
    ],
  );
});

test("A sound without attributes does not throw", () => {
  const a = { ...sound, attributes: undefined, observed_value: 1 };
  assert.equal(anomalyHeadline(a), "Loud sound");
  assert.equal(
    whatHappened(a),
    "The sound level went above the camera's threshold.",
  );
});

test("TestU2_24_02_TheCardAndDetailShowTheSameHeadline", () => {
  // The anomaly list has no attributes; the card reads the level from
  // the observed value, so it says the same as the detail panel.
  const card = { ...sound, attributes: undefined };
  assert.equal(anomalyHeadline(card), anomalyHeadline(sound));
  assert.equal(anomalyHeadline({ ...card, observed_value: 1 }), "Loud sound");
});
