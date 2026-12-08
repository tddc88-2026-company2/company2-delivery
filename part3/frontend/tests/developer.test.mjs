import assert from "node:assert/strict";
import test from "node:test";

import {
  ago,
  mergeSessions,
  rowMarkup,
  showDeveloperTab,
  stopCamera,
} from "../js/developer.js";

const C1 = "00000000-0000-0000-0000-0000000000c1";
const C2 = "00000000-0000-0000-0000-0000000000c2";

function fakeFetch(status, body = {}) {
  const calls = [];
  const fetchFn = async (url, options) => {
    calls.push({ url, method: options?.method ?? "GET" });
    return { ok: status < 400, status, json: async () => body };
  };
  return { fetchFn, calls };
}

test("sessions are merged into one row per camera", () => {
  const rows = mergeSessions({
    metadata: [{ camera_id: C2, received: 1 }],
    video: [
      { camera_id: C1, chunks: 3 },
      { camera_id: C2, chunks: 5 },
    ],
  });

  assert.deepEqual(
    rows.map((r) => [r.camera_id, r.metadata?.received, r.video?.chunks]),
    [
      [C1, undefined, 3],
      [C2, 1, 5],
    ],
  );
  assert.equal(rows[0].metadata, null);
});

test("an empty answer gives no rows", () => {
  assert.deepEqual(mergeSessions({ metadata: [], video: [] }), []);
});

test("ago counts seconds, then minutes", () => {
  const now = 1_000_000_000;
  assert.equal(ago(null, now), "never");
  assert.equal(ago(now / 1000 - 7, now), "7 s ago");
  assert.equal(ago(now / 1000 - 600, now), "10 min ago");
});

test("a row shows the dashboard name, counts and a Stop button", () => {
  const now = 1_000_000_000;
  const row = {
    camera_id: C1,
    metadata: {
      received: 10,
      accepted: 9,
      rejected: 0,
      malformed: 1,
      last_message_at: now / 1000 - 2,
    },
    video: null,
  };

  const html = rowMarkup(row, new Map([[C1, "Camera 1"]]), now);

  assert.match(html, /<b>Camera 1<\/b>/);
  assert.match(html, /10 received · 9 accepted · 0 rejected · 1 malformed/);
  assert.match(html, /Last message 2 s ago/);
  assert.match(html, /Not connected/);
  assert.match(html, new RegExp(`data-stop="${C1}"`));
});

test("image health, sound and zoom sessions are merged into the row", () => {
  const [row] = mergeSessions({
    metadata: [],
    video: [],
    health: [{ camera_id: C1, received: 4 }],
    optics: [{ camera_id: C1, received: 9 }],
  });

  assert.equal(row.health.received, 4);
  assert.equal(row.sound, null);
  assert.equal(row.optics.received, 9);
});

test("a row shows its image health, sound and zoom sessions", () => {
  const now = 1_000_000_000;
  const session = (received, rejected = 0) => ({
    received,
    accepted: received - rejected,
    rejected,
    malformed: 0,
    last_message_at: now / 1000 - 3,
  });
  const html = rowMarkup(
    {
      camera_id: C1,
      metadata: null,
      video: null,
      health: session(4),
      sound: null,
      optics: session(9, 1),
    },
    new Map(),
    now,
  );

  assert.match(html, /Image health: 4 received · last 3 s ago/);
  assert.match(html, /Sound: not connected/);
  assert.match(
    html,
    /Zoom and focus: 9 received · 1 rejected · 0 malformed · last 3 s ago/,
  );
});

test("sounds Part 1 could not take yet are not shown as rejected", () => {
  const now = 1_000_000_000;
  const html = rowMarkup(
    {
      camera_id: C1,
      metadata: null,
      video: null,
      health: null,
      sound: {
        received: 3,
        accepted: 1,
        retry: 2,
        rejected: 0,
        malformed: 0,
        last_message_at: now / 1000 - 3,
      },
      optics: null,
    },
    new Map(),
    now,
  );

  assert.match(html, /Sound: 3 received · 2 retry attempts · last 3 s ago/);
  assert.doesNotMatch(html, /rejected/);
});

test("an unregistered camera is named as such and its ID is escaped", () => {
  const html = rowMarkup({
    camera_id: "<x>",
    metadata: null,
    video: null,
  });

  assert.match(html, /Unregistered camera/);
  assert.doesNotMatch(html, /<x>/);
});

test("the tab appears only when the developer receiver answers", async () => {
  const button = { hidden: true };

  assert.equal(await showDeveloperTab(button, fakeFetch(200).fetchFn), true);
  assert.equal(button.hidden, false);

  // 403: streaming disabled. 502: no receiver behind nginx.
  for (const status of [403, 404, 502]) {
    assert.equal(
      await showDeveloperTab(button, fakeFetch(status).fetchFn),
      false,
    );
    assert.equal(button.hidden, true);
  }
});

test("Stop posts to the camera's stop URL", async () => {
  const { fetchFn, calls } = fakeFetch(200, { stopped: 2 });

  assert.deepEqual(await stopCamera(C1, fetchFn), { stopped: 2 });
  assert.deepEqual(calls, [
    { url: `/developer/sessions/${C1}/stop`, method: "POST" },
  ]);
});

test("a failed Stop is reported with its status", async () => {
  await assert.rejects(stopCamera(C1, fakeFetch(404).fetchFn), {
    status: 404,
  });
});
