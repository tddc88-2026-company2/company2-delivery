import { afterEach, test } from "node:test";
import assert from "node:assert/strict";
import {
  HEALTH_TYPES,
  activeTypes,
  affectedCameras,
  healthFlag,
  healthFor,
  healthPanel,
  notificationItem,
  periodTimes,
  statusRows,
} from "../js/camera-health.js";
import {
  initHealthHeader,
  replaceIfChanged,
  unseenLabel,
} from "../js/health-header.js";
import {
  REQUEST_TIMEOUT_MS,
  healthNotifications,
  healthOverview,
  periodsLoader,
  pollHealth,
  refreshHealth,
} from "../js/health-store.js";
import { fmtDate, fmtTime } from "../js/format.js";

const CAMERA = "00000000-0000-0000-0000-0000000000c1";
const OTHER = "00000000-0000-0000-0000-0000000000c2";

// A camera with the given types active; every type is known.
function health(active = [], cameraId = CAMERA, name = "Camera 2") {
  return {
    camera_id: cameraId,
    camera_name: name,
    available: true,
    conditions: HEALTH_TYPES.map((type) => ({
      type,
      active: active.includes(type),
      changed_at: "2026-11-18T14:49:11.114Z",
    })),
  };
}

function overview(...cameras) {
  return { connected: true, cameras };
}

function statuses(rows) {
  return Object.fromEntries(rows.map((r) => [r.type, r.status]));
}

// ============== U1-19-02: current status per type ===============

test("U1-19-02 every type is OK when nothing is active", () => {
  const rows = statusRows(health());

  assert.deepEqual(
    rows.map((r) => r.label),
    [
      "Blocked image",
      "Redirected image",
      "Blurred image",
      "Underexposed image",
      "Scene unsuitable",
    ],
  );
  assert.ok(rows.every((r) => r.status === "ok" && r.text === "OK"));
});

test("U1-19-02 an active type is a problem", () => {
  const rows = statusRows(health(["block", "underexposure"]));

  assert.deepEqual(statuses(rows), {
    block: "active",
    redirect: "ok",
    blur: "ok",
    underexposure: "active",
    unsuitability: "ok",
  });
  assert.match(rows[0].text, /^Problem since \d/);
});

// The "Problem since" text of a blocked camera whose problem began at
// changedAt, seen at now. November is UTC+1 in Stockholm.
function sinceText(changedAt, now) {
  const value = health(["block"]);
  value.conditions[0].changed_at = changedAt;
  return statusRows(value, new Date(now))[0].text;
}

test("U1-19-02 a problem that began today shows only the time", () => {
  const text = sinceText("2026-11-20T09:30:00Z", "2026-11-20T13:00:00Z");

  assert.equal(text, "Problem since 10:30");
});

test("U1-19-02 a problem that began on an earlier day shows the date", () => {
  const text = sinceText("2026-11-18T09:30:00Z", "2026-11-20T13:00:00Z");

  assert.equal(text, "Problem since 18 Nov 10:30");
});

test("U1-19-02 a problem from 23:30 yesterday in Stockholm is not today", () => {
  // 23:30 on 19 Nov and 00:30 on 20 Nov in Stockholm; both 19 Nov in UTC.
  const text = sinceText("2026-11-19T22:30:00Z", "2026-11-19T23:30:00Z");

  assert.equal(text, "Problem since 19 Nov 23:30");
});

test("U1-19-02 a problem from 00:10 today in Stockholm is today", () => {
  // 00:10 on 20 Nov in Stockholm is still 19 Nov in UTC.
  const text = sinceText("2026-11-19T23:10:00Z", "2026-11-20T08:00:00Z");

  assert.equal(text, "Problem since 00:10");
});

test("U1-19-02 a problem that began in an earlier year shows the year", () => {
  const text = sinceText("2025-11-18T09:30:00Z", "2026-11-20T13:00:00Z");

  assert.equal(text, "Problem since 18 Nov 2025 10:30");
});

test("U1-19-02 a problem with an invalid start time shows a dash", () => {
  const text = sinceText("not a time", "2026-11-20T13:00:00Z");

  assert.equal(text, "Problem since –");
});

test("U1-19-13 an unsuitable scene leaves block, redirect and blur unmonitored", () => {
  const rows = statusRows(health(["unsuitability"]));

  assert.deepEqual(statuses(rows), {
    block: "unknown",
    redirect: "unknown",
    blur: "unknown",
    underexposure: "ok",
    unsuitability: "active",
  });
  assert.equal(rows[0].text, "Not monitored");
});

test("U1-19-13 an active type stays a problem while the scene is unsuitable", () => {
  // A covered lens: block first, unsuitability about 40 s later.
  const rows = statuses(statusRows(health(["block", "unsuitability"])));

  assert.equal(rows.block, "active");
  assert.equal(rows.redirect, "unknown");
  assert.equal(rows.blur, "unknown");
  assert.equal(rows.underexposure, "ok");
  assert.equal(rows.unsuitability, "active");
});

test("U1-19-03 unknown health is never OK", () => {
  for (const value of [
    null,
    { camera_id: CAMERA, available: false, conditions: [] },
  ]) {
    const rows = statusRows(value);
    assert.ok(rows.every((r) => r.status === "unknown"));
  }
});

test("U1-19-03 a type the camera has not sent is unknown", () => {
  const partial = health();
  partial.conditions = partial.conditions.filter((c) => c.type !== "blur");

  assert.equal(statuses(statusRows(partial)).blur, "unknown");
});

test("U1-19-03 health is unknown without a stream from Part 1", () => {
  assert.equal(
    healthFor({ connected: false, cameras: [health()] }, CAMERA),
    null,
  );
  assert.equal(healthFor(null, CAMERA), null);
  assert.equal(healthFor(overview(health()), null), null);
  assert.equal(healthFor(overview(health()), OTHER), null);
  assert.equal(healthFor(overview(health()), CAMERA).camera_id, CAMERA);
});

// ============== U1-19-07: card warning flag ===============

test("affectedCameras keeps only cameras with an active type", () => {
  const affected = affectedCameras(
    overview(health(["blur"]), health([], OTHER, "Camera 1")),
  );

  assert.deepEqual(
    affected.map((c) => [c.camera_id, c.types]),
    [[CAMERA, ["blur"]]],
  );
  assert.deepEqual(affectedCameras({ connected: false, cameras: [] }), []);
  assert.deepEqual(affectedCameras(null), []);
});

test("U1-19-07 the card flag shows while a type is active", () => {
  assert.equal(healthFlag(health()), "");
  assert.equal(healthFlag(null), "");
  const flag = healthFlag(health(["block", "unsuitability"]));
  assert.match(flag, /class="health-flag"/);
  assert.match(flag, /Blocked image, Scene unsuitable/);
});

test("U1-19-02 inactive types are not active", () => {
  assert.deepEqual(activeTypes(health()), []);
  assert.deepEqual(activeTypes(null), []);
});

// ============== U1-19-05: log and periods ===============

const period = {
  period_id: "11111111-1111-1111-1111-111111111111",
  camera_id: CAMERA,
  camera_name: "Camera 2",
  health_type: "block",
  started_at: "2026-11-18T10:30:00Z",
  ended_at: "2026-11-18T11:00:00Z",
  seen: false,
};

// Times in the browser's format, as the dashboard shows them.
function at(iso) {
  const d = new Date(iso);
  return { date: fmtDate(d), time: fmtTime(d) };
}

test("U1-19-05 a period shows its start and end", () => {
  const start = at(period.started_at);
  const end = at(period.ended_at);

  assert.equal(periodTimes(period), `${start.date} ${start.time}–${end.time}`);
});

test("U1-19-05 an ongoing period says so", () => {
  assert.match(periodTimes({ ...period, ended_at: null }), / – ongoing$/);
});

test("U1-19-05 a period over midnight shows both dates", () => {
  const text = periodTimes({
    ...period,
    started_at: "2026-11-18T12:00:00Z",
    ended_at: "2026-11-20T12:00:00Z",
  });

  const start = at("2026-11-18T12:00:00Z");
  const end = at("2026-11-20T12:00:00Z");
  assert.equal(text, `${start.date} ${start.time} – ${end.date} ${end.time}`);
});

test("U1-19-05 the panel lists periods, newest as given", () => {
  const panel = healthPanel(health(["block"]), [
    { ...period, ended_at: null },
    {
      ...period,
      period_id: "22222222-2222-2222-2222-222222222222",
      seen: true,
    },
  ]);

  assert.match(panel, /Image health now/);
  assert.match(panel, /data-status="active"/);
  assert.equal(panel.match(/class="health-period/g).length, 2);
  assert.equal(panel.match(/health-new/g).length, 1);
  assert.match(
    panel,
    /22222222-2222-2222-2222-222222222222" data-camera="[^"]+" disabled/,
  );
});

test("U1-19-05 the panel says when the log is loading, empty or failed", () => {
  assert.match(healthPanel(health(), undefined), /Loading…/);
  assert.match(
    healthPanel(health(), []),
    /No image problems in the last 30 days/,
  );
  assert.match(healthPanel(health(), null), /Could not load the log/);
  assert.match(
    healthPanel(null, []),
    /No image health from this camera right now/,
  );
});

// ============== U1-19-09, U1-19-10: notifications ===============

test("U1-19-09 an unseen notification is marked new", () => {
  const item = notificationItem(period);

  assert.match(item, /class="health-period unseen"/);
  assert.match(item, /data-seen="false"/);
  assert.match(item, /<b>Camera 2<\/b>/);
  assert.match(item, /Blocked image/);
});

test("U1-19-10 a seen notification is not new", () => {
  const item = notificationItem({ ...period, seen: true });

  assert.doesNotMatch(item, /health-new/);
  assert.match(item, /data-seen="true"/);
});

test("U1-19-09 a camera without a name gets a short ID", () => {
  // The end of the UUID, as in the other views; the start is the
  // same for every camera here.
  const item = notificationItem({ ...period, camera_name: null });
  assert.match(item, /<b>Camera …00c1<\/b>/);

  const placeholder = notificationItem({
    ...period,
    camera_name: `Camera ${CAMERA}`,
  });
  assert.match(placeholder, /<b>Camera …00c1<\/b>/);
});

test("U1-19-09 the unseen count is capped at 99+", () => {
  assert.equal(unseenLabel(3), "3");
  assert.equal(unseenLabel(99), "99");
  assert.equal(unseenLabel(100), "99+");
});

test("U1-19-02 names are escaped", () => {
  const item = notificationItem({
    ...period,
    camera_name: '<img src=x onerror="1">',
  });

  assert.doesNotMatch(item, /<img/);
});

// ============== Header lists and polling ===============

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  delete globalThis.document;
});

// A promise and its resolve function, to answer requests in any order.
function deferred() {
  let resolve;
  const promise = new Promise((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

// A fake fetch that answers each request when the test says so.
function fakeFetch() {
  const calls = [];
  globalThis.fetch = (url, options = {}) => {
    const answer = deferred();
    calls.push({
      url,
      method: options.method ?? "GET",
      answer: (body) => answer.resolve({ ok: true, json: async () => body }),
      fail: (status) =>
        answer.resolve({ ok: false, status, json: async () => ({}) }),
    });
    return answer.promise;
  };
  return calls;
}

// A list element whose buttons are the data-period values in its HTML.
function fakeList() {
  const list = {
    dataset: {},
    writes: 0,
    buttons: [],
    contains(element) {
      return this.buttons.includes(element);
    },
    querySelectorAll() {
      return this.buttons;
    },
  };
  Object.defineProperty(list, "innerHTML", {
    set(html) {
      list.writes += 1;
      list.buttons = [...html.matchAll(/data-period="([^"]*)"/g)].map(
        ([, id]) => {
          const button = {
            dataset: { period: id },
            focus() {
              globalThis.document.activeElement = button;
            },
          };
          return button;
        },
      );
    },
  });
  return list;
}

test("U1-19-09 an open list is not rebuilt when nothing changed", () => {
  globalThis.document = { activeElement: null };
  const list = fakeList();
  const html = notificationItem(period);

  replaceIfChanged(list, html);
  replaceIfChanged(list, html);

  assert.equal(list.writes, 1);
});

test("U1-19-09 a changed list keeps the focus on the same period", () => {
  globalThis.document = { activeElement: null };
  const list = fakeList();
  const other = { ...period, period_id: "p2" };
  replaceIfChanged(list, notificationItem(period) + notificationItem(other));
  list.buttons[1].focus();

  replaceIfChanged(
    list,
    notificationItem({ ...period, seen: true }) + notificationItem(other),
  );

  assert.equal(list.writes, 2);
  assert.equal(globalThis.document.activeElement, list.buttons[1]);
  assert.equal(globalThis.document.activeElement.dataset.period, "p2");
});

// A fake page with the header elements, where keydown runs capture
// listeners first and then the others, as a browser does on document.
function fakeHeaderPage() {
  const listeners = { capture: [], bubble: [] };
  const elements = {};
  const element = (id) => ({
    id,
    hidden: id === "healthNotifications",
    dataset: {},
    attributes: {},
    classes: new Set(),
    get classList() {
      return {
        toggle: (name, active) =>
          active ? this.classes.add(name) : this.classes.delete(name),
      };
    },
    listeners: {},
    addEventListener(type, listener) {
      this.listeners[type] = listener;
    },
    setAttribute(name, value) {
      this.attributes[name] = value;
    },
    focus() {
      globalThis.document.activeElement = this;
    },
  });
  globalThis.document = {
    activeElement: null,
    getElementById(id) {
      elements[id] ??= element(id);
      return elements[id];
    },
    addEventListener(type, listener, capture = false) {
      if (type === "keydown")
        listeners[capture ? "capture" : "bubble"].push(listener);
    },
    keydown(key) {
      let stopped = false;
      const event = {
        key,
        preventDefault() {},
        stopImmediatePropagation() {
          stopped = true;
        },
      };
      for (const listener of [...listeners.capture, ...listeners.bubble]) {
        if (stopped) break;
        listener(event);
      }
    },
  };
  return { elements, listeners };
}

test("U1-19-09 Escape closes an open health list and not the open camera", () => {
  const { elements, listeners } = fakeHeaderPage();
  let cameraClosed = 0;
  // Stands in for the camera view's and the anomaly details' handlers,
  // registered before the header's.
  listeners.bubble.push((event) => {
    if (event.key === "Escape") cameraClosed += 1;
  });
  initHealthHeader(() => {});
  elements.healthBell.listeners.click({ stopPropagation() {} });
  assert.equal(elements.healthNotifications.hidden, false);

  globalThis.document.keydown("Escape");

  assert.equal(elements.healthNotifications.hidden, true);
  assert.equal(cameraClosed, 0);
  assert.equal(globalThis.document.activeElement, elements.healthBell);
});

test("U1-19-09 Escape still closes the camera when no health list is open", () => {
  const { listeners } = fakeHeaderPage();
  let cameraClosed = 0;
  listeners.bubble.push((event) => {
    if (event.key === "Escape") cameraClosed += 1;
  });
  initHealthHeader(() => {});

  globalThis.document.keydown("Escape");

  assert.equal(cameraClosed, 1);
});

test("U1-19-10 an older poll answering late does not undo a mark-seen refresh", async () => {
  const calls = fakeFetch();
  const poll = refreshHealth();
  const afterSeen = refreshHealth();

  calls[2].answer(overview());
  calls[3].answer({ unseen_count: 0, periods: [] });
  await afterSeen;
  calls[0].answer(overview());
  calls[1].answer({ unseen_count: 1, periods: [period] });
  await poll;

  assert.equal(healthNotifications().unseen_count, 0);
});

test("U1-19-09 a poll is skipped while a refresh is still running", async () => {
  const calls = fakeFetch();
  const running = refreshHealth();

  const skipped = pollHealth();

  assert.equal(skipped, undefined);
  assert.equal(calls.length, 2);
  calls.forEach((call) => call.answer(null));
  await running;
});

test("U1-19-09 health is not polled while the browser tab is hidden", () => {
  const calls = fakeFetch();
  globalThis.document = { hidden: true };

  const skipped = pollHealth();

  assert.equal(skipped, undefined);
  assert.equal(calls.length, 0);
});

test("U1-19-05 opening another camera while a log loads shows that camera's log", async () => {
  const answers = {};
  const applied = [];
  const load = periodsLoader(
    (cameraId) => {
      answers[cameraId] = deferred();
      return answers[cameraId].promise;
    },
    (key, periods) => applied.push([key, periods]),
  );

  const first = load("a", CAMERA);
  const second = load("b", OTHER);
  answers[OTHER].resolve([period]);
  await second;
  answers[CAMERA].resolve([]);
  await first;

  assert.deepEqual(applied, [["b", [period]]]);
});

test("U1-19-05 asking again while a log loads fetches it once more afterwards", async () => {
  let fetches = 0;
  const applied = [];
  const load = periodsLoader(
    async () => {
      fetches += 1;
      return fetches === 1
        ? [{ ...period, seen: false }]
        : [{ ...period, seen: true }];
    },
    (key, periods) => applied.push(periods[0].seen),
  );

  const first = load("a", CAMERA);
  load("a", CAMERA);
  await first;
  await new Promise((r) => setTimeout(r, 0));

  assert.equal(fetches, 2);
  assert.deepEqual(applied, [false, true]);
});

test("U1-19-05 a log that cannot be loaded is shown as failed", async (t) => {
  t.mock.method(console, "warn", () => {});
  const applied = [];
  const load = periodsLoader(
    async () => {
      throw new Error("503");
    },
    (key, periods) => applied.push([key, periods]),
  );

  await load("a", CAMERA);

  assert.deepEqual(applied, [["a", null]]);
});

// Lets answered fetches reach the store.
const settle = () => new Promise((resolve) => setImmediate(resolve));

test("U1-19-03 current health is shown while notifications still load", async () => {
  const calls = fakeFetch();
  const refresh = refreshHealth();

  calls[0].answer({ connected: false, cameras: [] });
  await settle();

  assert.equal(healthOverview().connected, false);
  calls[1].answer({ unseen_count: 0, periods: [] });
  await refresh;
});

test("U1-19-03 a request that hangs counts as failed after the timeout", async (t) => {
  t.mock.method(console, "warn", () => {});
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const calls = fakeFetch();
  const refresh = refreshHealth();
  calls[1].answer({ unseen_count: 0, periods: [] });
  await settle();

  t.mock.timers.tick(REQUEST_TIMEOUT_MS);
  await refresh;

  assert.equal(healthOverview(), null);
  assert.ok(REQUEST_TIMEOUT_MS + 3000 < 30000);
  // The next poll asks again.
  pollHealth();
  assert.equal(calls.length, 4);
  calls[2].answer(overview());
  calls[3].answer({ unseen_count: 0, periods: [] });
  await settle();
});

test("Bell warns on the overview poll even with zero unseen notifications", async () => {
  const { elements } = fakeHeaderPage();
  initHealthHeader(() => {});
  const calls = fakeFetch();
  const refresh = refreshHealth();
  calls[0].answer(overview(health(["block"])));
  await settle();
  assert.equal(elements.healthBell.classes.has("has-image-problem"), true);
  assert.equal(
    elements.healthBell.attributes["aria-label"],
    "Image health notifications, active camera image problem",
  );
  calls[1].answer({ unseen_count: 0, periods: [] });
  await refresh;
  assert.equal(elements.healthBellCount.hidden, true);
  assert.equal(elements.healthBell.classes.has("has-image-problem"), true);
  assert.equal(
    elements.healthBell.attributes.title,
    "Image health notifications, active camera image problem",
  );
});

for (const [name, current] of [
  ["all OK", overview(health())],
  ["not connected", { connected: false, cameras: [health(["block"])] }],
  ["camera unavailable", overview({ ...health(["block"]), available: false })],
  ["failed overview", null],
]) {
  test(`Bell clears its warning when health becomes ${name}, preserving unseen count`, async () => {
    const { elements } = fakeHeaderPage();
    initHealthHeader(() => {});
    const calls = fakeFetch();
    const active = refreshHealth();
    calls[0].answer(overview(health(["blur"])));
    calls[1].answer({ unseen_count: 2, periods: [period] });
    await active;
    assert.equal(elements.healthBell.classes.has("has-image-problem"), true);
    assert.equal(
      elements.healthBell.attributes["aria-label"],
      "Image health notifications, 2 unseen, active camera image problem",
    );
    assert.equal(
      elements.healthBell.attributes.title,
      elements.healthBell.attributes["aria-label"],
    );

    const updated = refreshHealth();
    calls[2].answer(current);
    calls[3].answer({ unseen_count: 2, periods: [period] });
    await updated;

    assert.equal(elements.healthBell.classes.has("has-image-problem"), false);
    assert.equal(
      elements.healthBell.attributes["aria-label"],
      "Image health notifications, 2 unseen",
    );
    assert.equal(
      elements.healthBell.attributes.title,
      "Image health notifications, 2 unseen",
    );
    assert.equal(elements.healthBellCount.hidden, false);
    assert.equal(elements.healthBellCount.textContent, "2");
  });
}

// ============== Mark all as seen ===============

// A header whose bell has answered once with these notifications.
async function bellWith(notifications, openCamera = () => {}) {
  const page = fakeHeaderPage();
  initHealthHeader(openCamera);
  const calls = fakeFetch();
  const refresh = refreshHealth();
  calls[0].answer(overview());
  calls[1].answer(notifications);
  await refresh;
  return { ...page, calls };
}

const newest = {
  ...period,
  period_id: "22222222-2222-2222-2222-222222222222",
  started_at: "2026-11-18T12:00:00.123456+00:00",
};

test("U1-19-09 Mark all as seen is shown only while periods are unseen", async () => {
  const { elements, calls } = await bellWith({
    unseen_count: 60,
    periods: [newest, period],
  });
  assert.equal(elements.healthMarkAll.hidden, false);

  const refresh = refreshHealth();
  calls[2].answer(overview());
  calls[3].answer({ unseen_count: 0, periods: [{ ...newest, seen: true }] });
  await refresh;

  assert.equal(elements.healthMarkAll.hidden, true);
});

test("U1-19-10 Mark all as seen clears the badge without opening a camera", async () => {
  const opened = [];
  const { elements, calls } = await bellWith(
    { unseen_count: 60, periods: [newest, period] },
    (cameraId) => opened.push(cameraId),
  );

  const click = elements.healthMarkAll.listeners.click();

  // Up to the newest period shown, so one that starts later stays unseen.
  assert.equal(calls[2].method, "PUT");
  assert.equal(
    calls[2].url,
    "/api/camera-health/periods/seen?up_to=2026-11-18T12%3A00%3A00.123456%2B00%3A00",
  );
  assert.equal(elements.healthMarkAll.disabled, true);
  calls[2].answer(null);
  await settle();
  calls[3].answer(overview());
  calls[4].answer({
    unseen_count: 0,
    periods: [newest, period].map((p) => ({ ...p, seen: true })),
  });
  await click;

  assert.equal(elements.healthBellCount.hidden, true);
  assert.equal(elements.healthMarkAll.hidden, true);
  assert.equal(elements.healthMarkAll.disabled, false);
  assert.equal(elements.healthMarkAllError.hidden, true);
  assert.deepEqual(opened, []);
});

test("U1-19-10 a failed Mark all as seen shows an error and keeps the badge", async (t) => {
  t.mock.method(console, "warn", () => {});
  const { elements, calls } = await bellWith({
    unseen_count: 12,
    periods: [newest],
  });

  const click = elements.healthMarkAll.listeners.click();
  calls[2].fail(503);
  await click;

  assert.equal(elements.healthMarkAllError.hidden, false);
  assert.equal(
    elements.healthMarkAllError.textContent,
    "Could not mark the periods seen.",
  );
  assert.equal(elements.healthMarkAll.hidden, false);
  assert.equal(elements.healthMarkAll.disabled, false);
  assert.equal(elements.healthBellCount.hidden, false);
  assert.equal(elements.healthBellCount.textContent, "12");
  assert.equal(calls.length, 3);
});

test("U1-19-10 clicking one period still marks it seen and opens its camera", async () => {
  const opened = [];
  const { elements, calls } = await bellWith(
    { unseen_count: 2, periods: [newest, period] },
    (cameraId) => opened.push(cameraId),
  );
  const item = {
    dataset: { period: period.period_id, camera: CAMERA, seen: "false" },
  };

  const click = elements.healthNotificationList.listeners.click({
    target: { closest: () => item },
  });
  calls[2].answer(null);
  await click;

  assert.equal(calls[2].method, "PUT");
  assert.equal(
    calls[2].url,
    `/api/camera-health/periods/${period.period_id}/seen`,
  );
  assert.deepEqual(opened, [CAMERA]);
  calls[3].answer(overview());
  calls[4].answer({ unseen_count: 1, periods: [newest] });
  await settle();
});
