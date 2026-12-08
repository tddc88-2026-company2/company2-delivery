import { test } from "node:test";
import assert from "node:assert/strict";
import {
  anomalyTypeLabel,
  cameraName,
  cameraWithLocation,
  esc,
  fmtDate,
  fmtDateTime,
  fmtDuration,
  fmtTime,
  foundText,
  measureText,
  pageLabel,
  objectLabel,
  severityLabel,
  significant,
  timeContext,
  zoneWithCamera,
} from "../js/format.js";

test("esc escapes HTML special characters", () => {
  assert.equal(
    esc(`<a href="x">Tom & Jerry</a>`),
    "&lt;a href=&quot;x&quot;&gt;Tom &amp; Jerry&lt;/a&gt;",
  );
});

test("esc converts non-strings to text", () => {
  assert.equal(esc(42), "42");
});

test("objectLabel capitalizes the object type", () => {
  assert.equal(objectLabel("human"), "Human");
  assert.equal(objectLabel("vehicleother"), "Other vehicle");
});

test("objectLabel shows unknown or missing types as Object", () => {
  assert.equal(objectLabel("unknown"), "Object");
  assert.equal(objectLabel(""), "Object");
  assert.equal(objectLabel(undefined), "Object");
});

test("severityLabel maps the score to low, medium or high", () => {
  assert.equal(severityLabel({ score: 0.5 }), "Low");
  assert.equal(severityLabel({ score: 0.74 }), "Low");
  assert.equal(severityLabel({ score: 0.75 }), "Medium");
  assert.equal(severityLabel({ score: 0.99 }), "Medium");
  assert.equal(severityLabel({ score: 1 }), "High");
});

// A boolean event has score 1 but is low, and a baseline anomaly
// with score 1 or more is still high.
test("severityLabel gives a boolean event low severity", () => {
  assert.equal(
    severityLabel({ score: 1, score_method: "rule_trigger" }),
    "Low",
  );
  assert.equal(severityLabel({ score: 1, score_method: "percentile" }), "High");
  assert.equal(
    severityLabel({ score: 1.2, score_method: "percentile" }),
    "High",
  );
});

// The backend's severity, also from the user's Flag rule, goes first.
test("severityLabel shows the severity the backend gives", () => {
  assert.equal(severityLabel({ severity: "low", score: 1 }), "Low");
  assert.equal(
    severityLabel({
      severity: "medium",
      score: 1,
      score_method: "rule_trigger",
    }),
    "Medium",
  );
  assert.equal(severityLabel({ severity: "high", score: 0.6 }), "High");
});

test("fmtDuration rounds to seconds, minutes and hours", () => {
  assert.equal(fmtDuration(45), "45 s");
  assert.equal(fmtDuration(20.4), "20 s");
  assert.equal(fmtDuration(120), "2 min");
  assert.equal(fmtDuration(121), "2 min 1 s");
  assert.equal(fmtDuration(3600), "1 h");
  assert.equal(fmtDuration(3725), "1 h 2 min");
});

test("fmtDuration carries 60 rounded minutes into the hour", () => {
  assert.equal(fmtDuration(7170), "2 h");
  assert.equal(fmtDuration(10799), "3 h");
  assert.equal(fmtDuration(7169), "1 h 59 min");
});

test("timeContext uses Stockholm time, also in summer", () => {
  // 10:56 UTC in November is 11:56 CET: Thursday, slot 23 (11:30–12:00).
  assert.deepEqual(timeContext(new Date("2026-11-05T10:56:58Z")), {
    weekday: "Thursday",
    slot: 23,
  });
  // 10:56 UTC in July is 12:56 CEST: slot 25 (12:30–13:00).
  assert.deepEqual(timeContext(new Date("2026-07-02T10:56:58Z")), {
    weekday: "Thursday",
    slot: 25,
  });
  // 23:10 UTC on Sunday is 00:10 on Monday in Stockholm.
  assert.deepEqual(timeContext(new Date("2026-11-08T23:10:00Z")), {
    weekday: "Monday",
    slot: 0,
  });
});

test("pageLabel counts the pages once the total is known", () => {
  assert.equal(pageLabel(0, null, 50), "Page 1");
  assert.equal(pageLabel(1, 101, 50), "Page 2 of 3");
  assert.equal(pageLabel(0, 50, 50), "Page 1 of 1");
  assert.equal(pageLabel(0, 0, 50), "Page 1 of 1");
});

test("foundText says how many anomalies or events were found", () => {
  assert.equal(foundText(21), "21 anomalies");
  assert.equal(foundText(1), "1 anomaly");
  assert.equal(
    foundText(21, { filtered: true }),
    "21 anomalies match the filters",
  );
  assert.equal(
    foundText(1, { filtered: true }),
    "1 anomaly matches the filters",
  );
  assert.equal(foundText(3, { events: true }), "3 events");
  assert.equal(
    foundText(1, { events: true, filtered: true }),
    "1 event matches the filters",
  );
});

test("cameraName shows a real name unchanged", () => {
  const id = "00000000-0000-0000-0000-0000000000c1";
  assert.equal(cameraName("Entrance camera", id), "Entrance camera");
  // A real name that only starts like the placeholder.
  assert.equal(cameraName("Camera 1", id), "Camera 1");
  assert.equal(
    cameraName("Camera 0000 by the door", id),
    "Camera 0000 by the door",
  );
  // A real name with the placeholder in it, but not only the placeholder.
  assert.equal(cameraName(`Lab Camera ${id}`, id), `Lab Camera ${id}`);
  assert.equal(cameraName(`Camera ${id} north`, id), `Camera ${id} north`);
});

test("cameraName shortens a missing or placeholder name", () => {
  const id = "00000000-0000-0000-0000-0000000000c1";
  // No name.
  assert.equal(cameraName(null, id), "Camera …00c1");
  assert.equal(cameraName("", id), "Camera …00c1");
  // The name Part 2 stores for a camera nobody has named.
  assert.equal(cameraName(`Camera ${id}`, id), "Camera …00c1");
  assert.equal(cameraName(`Camera ${id.toUpperCase()}`, id), "Camera …00c1");
  assert.equal(cameraName(` Camera ${id}  `, id), "Camera …00c1");
  // The UUID in the name is used when the camera ID is not given.
  assert.equal(cameraName(`Camera ${id}`, undefined), "Camera …00c1");
  assert.equal(cameraName(null, undefined), "Camera ?");
});

test("cameraWithLocation adds the location to the shortened name", () => {
  const id = "00000000-0000-0000-0000-0000000000c1";
  assert.equal(
    cameraWithLocation(`Camera ${id}`, id, "Office"),
    "Camera …00c1 (Office)",
  );
  assert.equal(cameraWithLocation("Camera 2", id, null), "Camera 2");
});

test("zoneWithCamera names the zone's camera as cameraName does", () => {
  const id = "00000000-0000-0000-0000-0000000000c1";
  const zone = { id: "zone-1", name: "Checkout", camera_id: id };
  assert.equal(
    zoneWithCamera({ ...zone, camera_name: "Entrance camera" }),
    "Checkout (Entrance camera)",
  );
  // Part 2's placeholder name, or no name.
  assert.equal(
    zoneWithCamera({ ...zone, camera_name: `Camera ${id}` }),
    "Checkout (Camera …00c1)",
  );
  assert.equal(
    zoneWithCamera({ ...zone, camera_name: null }),
    "Checkout (Camera …00c1)",
  );
  // Without a camera, only the zone.
  assert.equal(zoneWithCamera({ id: "zone-1", name: "Checkout" }), "Checkout");
});

// Cards and the detail panel showed the browser's locale and time
// zone ("02:05 PM", "Dec 1") under Stockholm's "14:00" heading.
test("fmtTime, fmtDate and fmtDateTime use Stockholm's clock in en-GB style", () => {
  const winter = new Date("2026-12-01T13:05:09Z");
  assert.equal(fmtTime(winter), "14:05");
  assert.equal(fmtDate(winter), "1 Dec");
  assert.equal(fmtDateTime(winter), "1 Dec 2026, 14:05:09");
  // Summer time, and a UTC evening that is past midnight in Stockholm.
  const summer = new Date("2026-06-30T22:30:00Z");
  assert.equal(fmtTime(summer), "00:30");
  assert.equal(fmtDate(summer), "1 Jul");
  assert.equal(fmtDateTime(summer), "1 Jul 2026, 00:30:00");
});

test("anomalyTypeLabel prefers the event type title", () => {
  assert.equal(
    anomalyTypeLabel("left_behind", "Object left behind"),
    "Object left behind",
  );
  assert.equal(anomalyTypeLabel("rare_occurrence"), "Rare occurrence");
});

test("significant keeps 3 significant digits without trailing zeros", () => {
  assert.equal(significant(4.7), "4.7");
  assert.equal(significant(0.004), "0.004");
  assert.equal(significant(0.12345), "0.123");
  assert.equal(significant(1.5), "1.5");
  assert.equal(significant(245.6), "246");
  assert.equal(significant(0), "0");
});

test("measureText keeps a value apart from a threshold just below it", () => {
  // Under 10 s a duration keeps its decimal; from 10 s it reads as fmtDuration.
  assert.equal(measureText(4.7, "seconds"), "4.7 s");
  assert.equal(measureText(4.5, "seconds"), "4.5 s");
  assert.equal(measureText(0.4, "seconds"), "0.4 s");
  assert.equal(measureText(10.4, "seconds"), fmtDuration(10.4));
  assert.equal(measureText(125, "seconds"), "2 min 5 s");
  assert.equal(measureText(12.345, "degrees"), "12.3°");
  assert.equal(measureText(179.3, "degrees"), "179.3°");
  assert.equal(measureText(179.1, "degrees"), "179.1°");
  assert.equal(measureText(0.03, "degrees"), "0.03°");
  assert.equal(measureText(100, "degrees"), "100°");
  assert.equal(
    measureText(0.004, "normalised_image_units_per_s"),
    "0.004 image units/s",
  );
  assert.equal(
    measureText(0.123, "normalised_image_units_per_s"),
    "0.123 image units/s",
  );
  assert.equal(
    measureText(0.118, "normalised_image_units_per_s2"),
    "0.118 image units/s²",
  );
  assert.equal(
    measureText(2.164, "normalised_image_units_per_s3"),
    "2.16 image units/s³",
  );
  assert.equal(measureText(2.5, "events_per_30min"), "2.5 per half hour");
  assert.equal(measureText(2, "objects"), "2 objects");
  assert.equal(
    measureText(4, "objects_per_20s_window"),
    "4 objects within 20 s",
  );
  assert.equal(measureText(2.5, "metres"), "2.5 metres");
  assert.equal(measureText(2.5, ""), "2.5");
  assert.equal(measureText(null, "seconds"), "–");
  assert.equal(measureText(Number.NaN, "seconds"), "–");
});
