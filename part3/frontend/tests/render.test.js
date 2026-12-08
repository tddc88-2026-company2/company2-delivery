import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { anomalyCard } from "../js/render.js";

const ENTRANCE = "00000000-0000-0000-0000-0000000000c1";
const PARKING = "00000000-0000-0000-0000-0000000000c2";

const anomaly = {
  anomaly_id: "00000000-0000-0000-0000-000000000401",
  anomaly_type: "unusually_long_duration",
  observed_value: 82.04,
  threshold_value: 41.0,
  score: 0.82,
  score_method: "percentile",
  explanation: "Person stationary for 82 s; p95 is 41 s.",
  detected_at: "2026-09-20T20:09:15Z",
  camera_id: ENTRANCE,
  camera_name: "Entrance camera",
  location: "Main entrance",
  channel_id: "1",
  object_type: "human",
  track_id: "815bcccc-5a94-4722-89ce-b317c08204cc",
};

test("anomalyCard shows the duration", () => {
  assert.match(anomalyCard(anomaly), /Human stayed 1 min 22 s/);
});

test("anomalyCard leaves how unusual to the detail view", () => {
  const html = anomalyCard(anomaly);
  assert.doesNotMatch(html, /×/);
  assert.doesNotMatch(html, /normal ≤/);
  assert.doesNotMatch(html, /class="how"/);
});

test("anomalyCard leaves channel and track to the detail view", () => {
  const html = anomalyCard(anomaly);
  assert.doesNotMatch(html, /ch 1/);
  assert.doesNotMatch(html, /Track/);
  assert.doesNotMatch(html, /815bcccc/);
});

test("anomalyCard carries its anomaly ID and is focusable", () => {
  const html = anomalyCard(anomaly);
  assert.ok(html.includes(`data-anomaly-id="${anomaly.anomaly_id}"`));
  assert.match(html, /<article class="card"[^>]*tabindex="0"/);
});

test("anomalyCard shows the severity", () => {
  assert.match(anomalyCard(anomaly), /class="pill medium">Medium</);
});

test("anomalyCard shows the camera name", () => {
  assert.match(anomalyCard(anomaly), /<p>Entrance camera · /);
});

test("anomalyCard shows the camera location", () => {
  assert.match(anomalyCard(anomaly), /Entrance camera · Main entrance<\/p>/);
});

test("anomalyCard shows a dash when the location is missing", () => {
  // "" is a camera configured without a location.
  for (const location of [null, ""]) {
    assert.match(
      anomalyCard({ ...anomaly, location }),
      /Entrance camera · –<\/p>/,
    );
  }
});

test("anomalyCard escapes API strings", () => {
  const html = anomalyCard({ ...anomaly, camera_name: "<x>" });
  assert.match(html, /&lt;x&gt;/);
  assert.doesNotMatch(html, /<x>/);
});

test("anomalyCard escapes the anomaly id on the star", () => {
  const html = anomalyCard({ ...anomaly, anomaly_id: '"><x>' });
  assert.ok(html.includes('data-anomaly-id="&quot;&gt;&lt;x&gt;"'));
  assert.doesNotMatch(html, /<x>/);
});

test("TestU3_05_04_CardShowsClickableOutlineStarWhenUnsaved", () => {
  const html = anomalyCard({ ...anomaly, saved: false });

  assert.ok(html.includes('aria-pressed="false"'));
  assert.ok(html.includes(">☆</button>"));
  assert.ok(html.includes(`data-anomaly-id="${anomaly.anomaly_id}"`));
  assert.ok(!html.includes("disabled"));
});

test("TestU3_05_04_CardShowsFilledStarWhenSaved", () => {
  const html = anomalyCard({ ...anomaly, saved: true });

  assert.ok(html.includes('aria-pressed="true"'));
  assert.ok(html.includes(">★</button>"));
});

test("the star has the same screen-reader label whether saved or not", () => {
  for (const saved of [false, true]) {
    const html = anomalyCard({ ...anomaly, saved });

    assert.ok(html.includes('aria-label="Save anomaly"'));
  }
});

test("The start page has no What's normal section", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  assert.doesNotMatch(html, /id="baselines"/);
  assert.doesNotMatch(html, /What's normal/);
});

// A normal event's star saves the event itself.
test("a normal event's card has a star of its own", async () => {
  const { normalEventCard, starButton } = await import("../js/render.js");
  const event = {
    event_id: "e-1",
    event_type: "Loitering",
    camera_name: "Entrance camera",
  };

  for (const saved of [false, true]) {
    const html = normalEventCard({ ...event, saved }, "2026-09-20T20:09:15Z");
    assert.ok(
      html.includes(
        `<button class="star" data-event-id="e-1" aria-label="Save event" aria-pressed="${saved}">${saved ? "★" : "☆"}</button>`,
      ),
    );
    assert.ok(!html.includes("data-anomaly-id"));
  }
  // An item with an anomaly is saved as that anomaly.
  assert.ok(
    starButton({ anomaly_id: "a-1", event_id: "e-1" }).includes(
      'data-anomaly-id="a-1" aria-label="Save anomaly"',
    ),
  );
});
