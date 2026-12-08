import { test } from "node:test";
import assert from "node:assert/strict";
import {
  POLL_MS,
  TARGET_MS,
  WRITE_ERROR_MS,
  clampZoom,
  closeOptics,
  confirmZoomText,
  controlValues,
  controlsInUse,
  focusPercent,
  focusPosition,
  initCameraOptics,
  openOptics,
  opticsHandlesEscape,
  opticsPanelHtml,
  opticsStatus,
  parseNumberField,
  unavailableReason,
  zoomText,
  zoomUnchanged,
} from "../js/camera-optics.js";
import { zoneCheckHtml } from "../js/zones-lines.js";

// Camera 1 as it reported its optics on 24 Nov 2026.
const ready = {
  camera_id: "00000000-0000-0000-0000-0000000000c2",
  enabled: true,
  connected: true,
  available: true,
  zoom_supported: true,
  magnification: 1.2793,
  max_magnification: 2.4133,
  focus_position: 0.6305,
  zoom_moving: false,
  focus_moving: false,
  pending: false,
  error: "",
  zones_need_check: false,
};

test("TestU1_21_03_FocusIsShownFrom0To100AsOnTheCamera", () => {
  assert.equal(focusPercent(0.6305), 63);
  assert.equal(focusPercent(null), null);
  assert.equal(zoomText(1.2793), "1.28");
  assert.equal(zoomText(undefined), "–");
});

test("TestU1_21_01_AZoomStaysWithinTheCameraRange", () => {
  assert.equal(clampZoom("9", ready), 2.4133);
  assert.equal(clampZoom("0.5", ready), 1);
  assert.equal(clampZoom("1.555", ready), 1.56);
  assert.equal(clampZoom("x", ready), null);
});

test("TestU1_21_07_AnEmptyZoomFieldIsNoZoom", () => {
  // A number field gives "" when it is empty or holds "-" or "e".
  assert.equal(clampZoom("", ready), null);
  assert.equal(clampZoom("   ", ready), null);
  assert.equal(clampZoom("1", ready), 1);
});

test("TestU1_21_03_AFocusFieldGivesAPositionOnlyForANumber", () => {
  assert.equal(focusPosition("63"), 0.63);
  assert.equal(focusPosition("0"), 0);
  assert.equal(focusPosition("100"), 1);
  assert.equal(focusPosition("-5"), 0);
  assert.equal(focusPosition("150"), 1);
  assert.equal(focusPosition(""), null);
  assert.equal(focusPosition("  "), null);
  assert.equal(focusPosition("x"), null);
});

test("TestU1_21_03_AValueFieldHoldsANumberOnlyWhenItHasOne", () => {
  assert.equal(parseNumberField("0"), 0);
  assert.equal(parseNumberField(" 1.5 "), 1.5);
  assert.equal(parseNumberField(2), 2);
  assert.equal(parseNumberField(""), null);
  assert.equal(parseNumberField("\t"), null);
  assert.equal(parseNumberField("-"), null);
  assert.equal(parseNumberField("Infinity"), null);
  assert.equal(parseNumberField(null), null);
  assert.equal(parseNumberField(undefined), null);
});

test("TestU1_21_10_ControlsThatCannotWorkSayWhy", () => {
  assert.equal(
    unavailableReason({ ...ready, enabled: false }),
    "Zoom and focus are turned off.",
  );
  assert.equal(
    unavailableReason({ ...ready, connected: false }),
    "Zoom and focus are not known right now.",
  );
  assert.equal(
    unavailableReason({ ...ready, available: false }),
    "The camera cannot be reached.",
  );
  assert.equal(
    unavailableReason({ ...ready, zoom_supported: false }),
    "This camera has no zoom lens.",
  );
  assert.equal(unavailableReason(ready), "");

  const html = opticsPanelHtml({ ...ready, zoom_supported: false });
  assert.match(html, /This camera has no zoom lens/);
  assert.equal(html.match(/ disabled/g).length, 6);
});

test("TestU1_21_05_TheStatusShowsWhatTheCameraIsDoing", () => {
  assert.deepEqual(opticsStatus({ ...ready, zoom_moving: true }), {
    text: "Zooming…",
    kind: "busy",
  });
  assert.deepEqual(opticsStatus({ ...ready, focus_moving: true }), {
    text: "Focusing…",
    kind: "busy",
  });
  assert.deepEqual(opticsStatus({ ...ready, pending: true }), {
    text: "Sending to the camera…",
    kind: "busy",
  });
  assert.deepEqual(opticsStatus(ready), { text: "Ready", kind: "ok" });
});

test("TestU1_21_11_AChangeTheCameraRefusedIsShown", () => {
  const status = opticsStatus({
    ...ready,
    error: "Invalid parameter value (2104)",
  });
  assert.equal(status.kind, "error");
  assert.match(status.text, /Invalid parameter value \(2104\)/);
});

test("TestU1_21_05_ThePanelShowsTheCameraActualZoomAndFocus", () => {
  const html = opticsPanelHtml(ready);
  assert.match(html, /<b>Zoom and focus<\/b>/);
  assert.match(
    html,
    /id="opticsZoom" data-optics="zoom" min="1" max="2.4133" step="0.01" value="1.2793"/,
  );
  assert.match(html, /id="opticsZoomValue"[^>]*value="1.28"/);
  assert.match(
    html,
    /id="opticsFocus" data-optics="focus" min="0" max="100" step="1" value="63"/,
  );
  assert.match(html, /<span>Wide<\/span><span>Tele<\/span>/);
  assert.match(html, /<span>Near<\/span><span>Far<\/span>/);
  for (const action of ["autofocus", "reset-focus"]) {
    assert.match(html, new RegExp(`data-optics-action="${action}"`));
  }
  assert.doesNotMatch(html, / disabled/);
});

test("TestU1_21_07_AZoomAsksFirstWhatItAffects", () => {
  const html = opticsPanelHtml(ready, 1.5);
  assert.match(html, /role="alertdialog"/);
  assert.match(html, /Zoom to 1.50×\?/);
  assert.match(html, /zones and lines must be checked/);
  assert.match(html, /baselines are learned again/);
  assert.match(html, /data-optics-action="confirm-zoom">Zoom to 1.50×</);
  assert.match(html, /data-optics-action="cancel-zoom"/);
  assert.match(confirmZoomText(2), /Zoom to 2.00×/);
  assert.doesNotMatch(opticsPanelHtml(ready), /alertdialog/);
});

test("TestU1_21_08_ZonesToCheckAfterAZoomAreShown", () => {
  const html = opticsPanelHtml({ ...ready, zones_need_check: true });
  assert.match(html, /data-optics-action="open-zones"/);
  assert.match(html, /data-optics-action="zones-fit">They all still fit/);
  assert.doesNotMatch(opticsPanelHtml(ready), /open-zones/);

  assert.match(
    zoneCheckHtml({ zones_need_check: true }),
    /data-zone-check="fit">They all still fit/,
  );
  assert.equal(zoneCheckHtml({ zones_need_check: false }), "");
  assert.equal(zoneCheckHtml(null), "");
});

test("TestU1_21_08_EachZoneAndLineToCheckCanBeConfirmed", () => {
  const html = zoneCheckHtml({
    zones_need_check: true,
    zones_to_check: [{ zone_id: "z1", name: "Door <a>" }],
    lines_to_check: [{ line_id: "l1", name: "Gate" }],
  });
  assert.match(
    html,
    /<li>Zone: Door &lt;a&gt; <button type="button" class="control" data-zone-check="zone" data-item-id="z1" aria-label="Door &lt;a&gt; still fits">Still fits<\/button><\/li>/,
  );
  assert.match(
    html,
    /<li>Line: Gate <button[^>]*data-zone-check="line" data-item-id="l1"[^>]*>Still fits<\/button><\/li>/,
  );
  assert.match(html, /data-zone-check="fit">They all still fit/);
});

test("TestU1_21_05_ThePanelWhileLoading", () => {
  const html = opticsPanelHtml(null);
  assert.match(html, /Loading zoom and focus/);
  assert.match(html, /id="opticsZoomValue"[^>]*value=""/);
});

test("TestU1_21_07_TheCurrentZoomIsNotAskedAbout", () => {
  // Camera 1 at 1.2793x
  assert.equal(zoomUnchanged(1.28, ready), true);
  assert.equal(zoomUnchanged(1.27, ready), true);
  assert.equal(zoomUnchanged(1.29, ready), false);
  // On its way to 1.50x: going back to 1.28x is a change
  assert.equal(
    zoomUnchanged(1.28, { ...ready, desired_magnification: 1.5 }),
    false,
  );
  // Nothing known: asked about
  assert.equal(zoomUnchanged(1.28, null), false);
});

test("TestU1_21_07_ASliderStaysWhereItWasLetGoWhileTheZoomIsConfirmed", () => {
  // Let go at 1.50x: the confirmation shows, and the slider does not jump
  // back to the camera's 1.28x.
  const html = opticsPanelHtml(ready, 1.5);
  assert.match(html, /id="opticsZoom" data-optics="zoom"[^>]*value="1.5"/);
  assert.match(html, /id="opticsZoomValue"[^>]*value="1.50"/);
  // Cancelled: back to the camera's zoom.
  assert.match(
    opticsPanelHtml(ready),
    /id="opticsZoom" data-optics="zoom"[^>]*value="1.2793"/,
  );
});

// A zoom or focus sent from the dashboard at the time at (ms).
function sent(value, at = 0, answered = true) {
  return { value, at, answered };
}

test("TestU1_21_05_SlidersShowWhatWasSentUntilTheCameraIsThere", () => {
  // Not answered yet: shown, however long it takes.
  assert.deepEqual(
    controlValues(ready, null, { zoom: sent(1.5, 0, false) }, 60000),
    { zoom: 1.5, focus: 0.6305 },
  );
  // Answered, and the camera has not done it yet.
  assert.deepEqual(
    controlValues({ ...ready, pending: true }, null, { zoom: sent(1.5) }, 0),
    { zoom: 1.5, focus: 0.6305 },
  );
  // A manual focus that the camera took, while the lens still moves.
  assert.deepEqual(
    controlValues(
      { ...ready, focus_moving: true },
      null,
      { focus: sent(0.8) },
      0,
    ),
    { zoom: 1.2793, focus: 0.8 },
  );
  const html = opticsPanelHtml({ ...ready, pending: true }, null, {
    zoom: sent(1.5, Date.now()),
    focus: sent(0.8, Date.now()),
  });
  assert.match(html, /id="opticsZoomValue"[^>]*value="1.50"/);
  assert.match(html, /id="opticsFocus" data-optics="focus"[^>]*value="80"/);
});

test("TestU1_21_05_SlidersShowTheCameraWhenNothingIsOnItsWay", () => {
  // There: the camera's own values, even if they differ a little.
  assert.deepEqual(
    controlValues(
      { ...ready, magnification: 1.4987 },
      null,
      { zoom: sent(1.5), focus: sent(0.6) },
      0,
    ),
    { zoom: 1.4987, focus: 0.6305 },
  );
  // Moved by someone else, with a zoom set from the dashboard before
  // (05-c): the zoom is on its way only while pending.
  assert.deepEqual(
    controlValues(
      {
        ...ready,
        magnification: 2,
        zoom_moving: true,
        desired_magnification: 1.5,
      },
      null,
      { zoom: sent(1.5) },
      0,
    ),
    { zoom: 2, focus: 0.6305 },
  );
  // An autofocus sends no value: the camera's focus as it moves.
  assert.deepEqual(
    controlValues(
      { ...ready, pending: true, focus_moving: true },
      null,
      { focus: sent(null) },
      0,
    ),
    { zoom: 1.2793, focus: 0.6305 },
  );
  assert.deepEqual(controlValues(null), { zoom: null, focus: null });
});

test("TestU1_21_11_WhatWasSentIsShownForALimitedTime", () => {
  // The camera does not do it: pending stays true.
  const failing = { ...ready, pending: true };

  assert.equal(
    controlValues(failing, null, { zoom: sent(2) }, TARGET_MS - 1).zoom,
    2,
  );
  assert.equal(
    controlValues(failing, null, { zoom: sent(2) }, TARGET_MS).zoom,
    1.2793,
  );
  assert.equal(
    controlValues(failing, null, { focus: sent(0.8) }, TARGET_MS).focus,
    0.6305,
  );
});

test("TestU1_21_05_ControlsInUseAreNotRedrawn", () => {
  const slider = { matches: (s) => s === "input" };
  const button = { matches: () => false };
  const node = { contains: (el) => el === slider || el === button };
  // A slider held down with the mouse, which does not focus it in Safari.
  assert.equal(controlsInUse(true, null, node), true);
  // A focused slider or value.
  assert.equal(controlsInUse(false, slider, node), true);
  // A focused button, or focus elsewhere on the page.
  assert.equal(controlsInUse(false, button, node), false);
  assert.equal(controlsInUse(false, { matches: () => true }, node), false);
  assert.equal(controlsInUse(false, null, node), false);
});

// ------------------------------------------------------------------
// The controls in the page, through initCameraOptics
// ------------------------------------------------------------------

const realFetch = globalThis.fetch;

// Lets the page handle what was answered.
const settle = () => new Promise((resolve) => setImmediate(resolve));

// A fetch whose requests the test answers, when and in the order it says.
function fakeFetch() {
  const requests = [];
  globalThis.fetch = (url, options = {}) =>
    new Promise((resolve) => {
      requests.push({
        url,
        method: options.method ?? "GET",
        body: options.body && JSON.parse(options.body),
        resolve,
      });
    });
  return requests;
}

function latest(requests, method) {
  return requests.findLast((request) => request.method === method);
}

async function respond(request, body, status = 200) {
  request.resolve({ ok: status < 400, status, json: async () => body });
  await settle();
}

// A zoom or focus slider in the panel, with the value it was let go at.
function slider(kind, value = "") {
  return {
    dataset: { optics: kind },
    value,
    inPanel: true,
    matches: (selector) =>
      selector === "input" || selector === '.optics-panel input[type="range"]',
  };
}

function button(action) {
  const node = {
    dataset: { opticsAction: action },
    disabled: false,
    inPanel: true,
    matches: () => false,
  };
  node.closest = (selector) =>
    selector === "[data-optics-action]" ? node : null;
  return node;
}

// The open camera's actions, with enough of the page for openOptics and
// initCameraOptics: the panel keeps the HTML last drawn, and events go to
// the listeners as in a browser. The pointer focuses nothing, as in
// Safari.
function fakePage() {
  const listeners = { container: {}, document: {} };
  const listen = (where) => (type, listener) => {
    (listeners[where][type] ??= []).push(listener);
  };
  const fire = (where, type, target) => {
    for (const listener of listeners[where][type] ?? [])
      listener({ type, target });
  };
  let open = false;
  const status = { textContent: "", className: "" };
  const panel = {
    html: "",
    draws: 0,
    status,
    contains: (element) => Boolean(element?.inPanel),
    querySelector: (selector) =>
      selector === ".optics-status" ? status : { value: "", focus() {} },
    remove() {
      open = false;
    },
  };
  Object.defineProperty(panel, "innerHTML", {
    set(html) {
      panel.draws += 1;
      panel.html = html;
    },
  });
  globalThis.document = {
    hidden: false,
    activeElement: null,
    querySelector: (selector) =>
      selector === ".optics-panel" && open ? panel : null,
    addEventListener: listen("document"),
  };
  return {
    panel,
    container: { addEventListener: listen("container") },
    host: {
      insertAdjacentHTML(_where, html) {
        open = true;
        panel.html = html;
      },
    },
    press: (target) => fire("container", "pointerdown", target),
    release: (type) => fire("document", type, null),
    change: (target) => fire("container", "change", target),
    click: (action) => fire("container", "click", button(action)),
  };
}

// The zoom and focus the value fields were last drawn with.
function drawn(page) {
  const value = (id) =>
    page.panel.html.match(new RegExp(`id="${id}"[^>]*value="([^"]*)"`))?.[1];
  return { zoom: value("opticsZoomValue"), focus: value("opticsFocusValue") };
}

// Opens Camera 1's controls with a fake page, fetch and clock (at 0 ms),
// and answers the first reading with optics.
async function openControls(t, optics = ready) {
  t.mock.timers.enable({ apis: ["setInterval", "Date"], now: 0 });
  t.mock.method(console, "warn", () => {});
  const page = fakePage();
  const requests = fakeFetch();
  t.after(() => {
    closeOptics();
    globalThis.fetch = realFetch;
    delete globalThis.document;
  });
  initCameraOptics(page.container);
  openOptics(ready.camera_id, page.host);
  await respond(latest(requests, "GET"), optics);
  return { page, requests };
}

// The next reading of the camera's optics, answered with optics.
async function reading(t, requests, optics) {
  t.mock.timers.tick(POLL_MS);
  await respond(latest(requests, "GET"), optics);
}

// Camera 1 once a change from the dashboard is stored, before it is done.
const sending = { ...ready, pending: true };

test("TestU1_21_05_AHeldSliderIsNotRedrawnUntilPointerup", async (t) => {
  const { page, requests } = await openControls(t);
  const draws = page.panel.draws;

  page.press(slider("zoom"));
  await reading(t, requests, { ...ready, magnification: 1.5 });

  assert.equal(page.panel.draws, draws);
  assert.equal(drawn(page).zoom, "1.28");

  page.release("pointerup");
  await reading(t, requests, { ...ready, magnification: 1.5 });

  assert.equal(page.panel.draws, draws + 1);
  assert.equal(drawn(page).zoom, "1.50");
});

test("TestU1_21_05_AHeldSliderIsNotRedrawnUntilPointercancel", async (t) => {
  const { page, requests } = await openControls(t);
  const draws = page.panel.draws;

  page.press(slider("focus"));
  await reading(t, requests, { ...ready, focus_position: 0.7 });

  assert.equal(page.panel.draws, draws);

  page.release("pointercancel");
  await reading(t, requests, { ...ready, focus_position: 0.7 });

  assert.equal(drawn(page).focus, "70");
});

test("TestU1_21_05_AHeldSliderStillShowsWhatTheCameraIsDoing", async (t) => {
  const { page, requests } = await openControls(t);

  page.press(slider("zoom"));
  await reading(t, requests, { ...ready, zoom_moving: true });

  assert.equal(page.panel.status.textContent, "Zooming…");
  assert.equal(page.panel.status.className, "optics-status busy");
});

test("TestU1_21_05_PressingAButtonHoldsNoSlider", async (t) => {
  const { page, requests } = await openControls(t);

  page.press(button("autofocus"));
  await reading(t, requests, { ...ready, focus_position: 0.7 });

  assert.equal(drawn(page).focus, "70");
});

test("TestU1_21_07_AZoomLetGoBeforePointerupIsAskedAbout", async (t) => {
  // The change ends the hold, whatever order the browser sends them in.
  const { page } = await openControls(t);

  page.press(slider("zoom"));
  page.change(slider("zoom", "1.57"));

  assert.match(page.panel.html, /Zoom to 1.57×\?/);
  assert.equal(drawn(page).zoom, "1.57");
});

test("TestU1_21_03_AFocusLetGoBeforePointerupIsDrawnWhenAnswered", async (t) => {
  const { page, requests } = await openControls(t);
  page.press(slider("focus"));
  page.change(slider("focus", "80"));
  const draws = page.panel.draws;

  await respond(latest(requests, "PUT"), sending);

  assert.equal(page.panel.draws, draws + 1);
  assert.equal(drawn(page).focus, "80");
});

test("TestU1_21_07_TheZoomStaysAfterConfirmingUntilTheAnswer", async (t) => {
  const { page, requests } = await openControls(t);
  page.change(slider("zoom", "1.57"));
  page.click("confirm-zoom");

  // A reading before the zoom is answered still has the camera's old zoom.
  await reading(t, requests, ready);

  assert.deepEqual(latest(requests, "PUT").body, {
    magnification: 1.57,
    confirmed: true,
  });
  assert.equal(drawn(page).zoom, "1.57");
  assert.doesNotMatch(page.panel.html, /alertdialog/);

  await respond(latest(requests, "PUT"), sending);

  assert.equal(drawn(page).zoom, "1.57");
});

test("TestU1_21_07_AReadingOnItsWayWhenConfirmingIsNotShown", async (t) => {
  const { page, requests } = await openControls(t);
  page.change(slider("zoom", "1.57"));
  t.mock.timers.tick(POLL_MS);
  const onItsWay = latest(requests, "GET");
  page.click("confirm-zoom");

  await respond(latest(requests, "PUT"), sending);
  await respond(onItsWay, ready);

  assert.equal(drawn(page).zoom, "1.57");
});

test("TestU1_21_03_AFocusStaysWhileItIsSentEvenWithoutFocus", async (t) => {
  // In Safari the slider has no focus after a drag, so it is redrawn.
  const { page, requests } = await openControls(t);
  page.change(slider("focus", "80"));

  await reading(t, requests, ready);

  assert.deepEqual(latest(requests, "PUT").body, { position: 0.8 });
  assert.equal(drawn(page).focus, "80");

  t.mock.timers.tick(POLL_MS);
  const onItsWay = latest(requests, "GET");
  await respond(latest(requests, "PUT"), sending);
  await respond(onItsWay, ready);

  assert.equal(drawn(page).focus, "80");
});

test("TestU1_21_03_AFocusStaysWhileTheLensStillMovesThere", async (t) => {
  const { page, requests } = await openControls(t);
  page.change(slider("focus", "80"));
  await respond(latest(requests, "PUT"), sending);

  // The camera took the focus (pending is false), but the lens moves on.
  await reading(t, requests, {
    ...ready,
    focus_position: 0.7,
    focus_moving: true,
  });

  assert.equal(drawn(page).focus, "80");

  await reading(t, requests, { ...ready, focus_position: 0.79 });

  assert.equal(drawn(page).focus, "79");
});

test("TestU1_21_11_AZoomTheCameraDoesNotDoShowsItsZoomAfterALimit", async (t) => {
  // The camera answers HTTP 500: pending stays true, no error.
  const { page, requests } = await openControls(t);
  page.change(slider("zoom", "2"));
  page.click("confirm-zoom");
  await respond(latest(requests, "PUT"), sending);
  t.mock.timers.tick(TARGET_MS - 2 * POLL_MS);

  await reading(t, requests, sending);

  assert.equal(drawn(page).zoom, "2.00");

  await reading(t, requests, sending);

  assert.equal(drawn(page).zoom, "1.28");
  assert.match(page.panel.html, /id="opticsZoom"[^>]*value="1.2793"/);
});

test("TestU1_21_11_AFocusTheCameraDoesNotDoShowsItsFocusAfterALimit", async (t) => {
  const { page, requests } = await openControls(t);
  page.change(slider("focus", "80"));
  await respond(latest(requests, "PUT"), sending);
  t.mock.timers.tick(TARGET_MS - 2 * POLL_MS);

  await reading(t, requests, sending);

  assert.equal(drawn(page).focus, "80");

  await reading(t, requests, sending);

  assert.equal(drawn(page).focus, "63");
});

test("TestU1_21_11_AZoomThatCannotBeSentShowsTheCameraZoom", async (t) => {
  const { page, requests } = await openControls(t);
  page.change(slider("zoom", "2"));
  page.click("confirm-zoom");

  await respond(
    latest(requests, "PUT"),
    { detail: "The camera cannot be reached" },
    409,
  );

  assert.equal(drawn(page).zoom, "1.28");
  assert.match(
    page.panel.html,
    /Could not send the change: The camera cannot be reached/,
  );
});

test("TestU1_21_11_AChangePart3RefusedIsShownBeforeTheReading", () => {
  // Part 3's own answer is not the camera's.
  const refused = { text: "The camera cannot be reached", at: 0 };

  assert.deepEqual(opticsStatus(ready, refused, 0), {
    text: "Could not send the change: The camera cannot be reached",
    kind: "error",
  });
  // Also while the readings say the link is down, or the camera is busy.
  assert.equal(
    opticsStatus({ ...ready, connected: false }, refused, 0).kind,
    "error",
  );
  assert.equal(
    opticsStatus({ ...ready, zoom_moving: true }, refused, 0).kind,
    "error",
  );
  assert.match(
    opticsPanelHtml(ready, null, {}, { ...refused, at: Date.now() }),
    /class="optics-status error" role="status">Could not send the change: The camera cannot be reached</,
  );
});

test("TestU1_21_11_AChangePart3RefusedIsShownForALimitedTime", () => {
  const refused = { text: "Could not store zoom and focus", at: 1000 };

  assert.equal(
    opticsStatus(ready, refused, 1000 + WRITE_ERROR_MS - 1).kind,
    "error",
  );
  assert.deepEqual(opticsStatus(ready, refused, 1000 + WRITE_ERROR_MS), {
    text: "Ready",
    kind: "ok",
  });
  // Without one, the reading as before, the camera's own error included.
  assert.deepEqual(opticsStatus(ready, null, 0), { text: "Ready", kind: "ok" });
  assert.match(
    opticsStatus({ ...ready, error: "Invalid parameter value (2104)" }, null)
      .text,
    /^The camera could not: Invalid parameter value \(2104\)$/,
  );
});

test("TestU1_21_05_AZoomChangedOnTheCameraIsShownAsItReportsIt", async (t) => {
  // 05-c: a zoom to 1.50 from the dashboard is done, then the zoom is
  // changed in the camera's own web interface.
  const { page, requests } = await openControls(t);
  page.change(slider("zoom", "1.5"));
  page.click("confirm-zoom");
  await respond(latest(requests, "PUT"), {
    ...sending,
    desired_magnification: 1.5,
  });
  await reading(t, requests, {
    ...ready,
    magnification: 1.4997,
    desired_magnification: 1.5,
  });

  await reading(t, requests, {
    ...ready,
    magnification: 2,
    zoom_moving: true,
    desired_magnification: 1.5,
  });

  assert.equal(drawn(page).zoom, "2.00");
});

test("TestU1_21_05_AFocusChangedOnTheCameraIsShownAsItReportsIt", async (t) => {
  // 05-c: a focus to 80 from the dashboard is done, then an autofocus
  // runs from the camera's own web interface.
  const { page, requests } = await openControls(t);
  page.change(slider("focus", "80"));
  await respond(latest(requests, "PUT"), sending);
  await reading(t, requests, { ...ready, focus_position: 0.8 });

  await reading(t, requests, {
    ...ready,
    focus_position: 0.6,
    focus_moving: true,
  });

  assert.equal(drawn(page).focus, "60");
});

test("TestU1_21_05_AZoomFromAnotherDashboardIsShownAsTheCameraReportsIt", async (t) => {
  const { page, requests } = await openControls(t);
  page.change(slider("zoom", "1.5"));
  page.click("confirm-zoom");
  await respond(latest(requests, "PUT"), sending);
  await reading(t, requests, { ...ready, magnification: 1.4997 });

  // Someone else zooms to 2.50 from another dashboard.
  await reading(t, requests, {
    ...sending,
    magnification: 1.8,
    zoom_moving: true,
    desired_magnification: 2.5,
  });

  assert.equal(drawn(page).zoom, "1.80");
});

test("TestU1_21_02_AnAutofocusLeavesTheFocusSliderToTheCamera", async (t) => {
  const { page, requests } = await openControls(t);
  page.change(slider("focus", "80"));
  await respond(latest(requests, "PUT"), sending);

  page.click("autofocus");
  await respond(latest(requests, "POST"), {
    ...sending,
    focus_position: 0.7,
    focus_moving: true,
  });

  assert.equal(drawn(page).focus, "70");
});

test("TestU1_21_05_AnAnswerForAnotherCameraIsNotShown", async (t) => {
  const { page, requests } = await openControls(t);
  page.change(slider("focus", "80"));
  const focus = latest(requests, "PUT");
  closeOptics();
  openOptics("00000000-0000-0000-0000-0000000000c3", page.host);
  await respond(latest(requests, "GET"), { ...ready, focus_position: 0.4 });

  await respond(focus, sending);

  assert.equal(drawn(page).focus, "40");
});

test("TestU1_21_01_AZoomLeavesTheFocusSliderToTheAutofocus", async (t) => {
  const { page, requests } = await openControls(t);
  page.change(slider("focus", "80"));
  await respond(latest(requests, "PUT"), sending);

  page.change(slider("zoom", "1.5"));
  page.click("confirm-zoom");
  await respond(latest(requests, "PUT"), {
    ...sending,
    focus_position: 0.7,
    focus_moving: true,
  });

  assert.equal(drawn(page).focus, "70");
});

// A value field the operator typed in, still focused after Enter.
function focusedField(kind, value) {
  const field = {
    dataset: { optics: kind },
    value,
    inPanel: true,
    matches: (selector) => selector === "input",
    blur() {
      if (globalThis.document.activeElement === field)
        globalThis.document.activeElement = null;
    },
  };
  globalThis.document.activeElement = field;
  return field;
}

test("TestU1_21_03_AnEmptyFocusFieldSendsNothingAndShowsTheFocus", async (t) => {
  const { page, requests } = await openControls(t);
  const draws = page.panel.draws;

  page.change(focusedField("focus-value", ""));

  assert.equal(latest(requests, "PUT"), undefined);
  // Let go and redrawn, so the field shows the camera's focus again.
  assert.equal(globalThis.document.activeElement, null);
  assert.equal(page.panel.draws, draws + 1);
  assert.equal(drawn(page).focus, "63");
});

test("TestU1_21_03_AFocusFieldWithWhitespaceSendsNothing", async (t) => {
  const { page, requests } = await openControls(t);

  page.change(focusedField("focus-value", "  "));

  assert.equal(latest(requests, "PUT"), undefined);
  assert.equal(drawn(page).focus, "63");
});

test("TestU1_21_03_AFocusOf0EnteredOnPurposeIsSent", async (t) => {
  const { page, requests } = await openControls(t);

  page.change(focusedField("focus-value", "0"));

  assert.deepEqual(latest(requests, "PUT").body, { position: 0 });
});

test("TestU1_21_07_AnEmptyZoomFieldAsksNothingAndShowsTheZoom", async (t) => {
  const { page, requests } = await openControls(t);
  const draws = page.panel.draws;

  page.change(focusedField("zoom-value", ""));

  assert.equal(latest(requests, "PUT"), undefined);
  assert.doesNotMatch(page.panel.html, /alertdialog/);
  assert.equal(globalThis.document.activeElement, null);
  assert.equal(page.panel.draws, draws + 1);
  assert.equal(drawn(page).zoom, "1.28");
});

test("TestU1_21_07_AZoomEnteredInTheFieldIsStillAskedAbout", async (t) => {
  const { page, requests } = await openControls(t);

  page.change(focusedField("zoom-value", "2"));

  assert.equal(latest(requests, "PUT"), undefined);
  assert.match(page.panel.html, /Zoom to 2.00×\?/);
});

// ------------------------------------------------------------------
// A change Part 3 refused, across the readings
// ------------------------------------------------------------------

// The status line as last drawn.
function statusShown(page) {
  return page.panel.html.match(
    /class="optics-status [^"]*" role="status">([^<]*)</,
  )?.[1];
}

test("TestU1_21_11_AFocusPart3RefusedStaysShownAcrossReadings", async (t) => {
  const { page, requests } = await openControls(t);
  page.change(slider("focus", "80"));
  await respond(
    latest(requests, "PUT"),
    { detail: "The camera cannot be reached" },
    409,
  );

  await reading(t, requests, ready);
  await reading(t, requests, { ...ready, connected: false });

  assert.equal(
    statusShown(page),
    "Could not send the change: The camera cannot be reached",
  );
});

test("TestU1_21_11_ARefusedChangeIsNoLongerShownAfterTheLimit", async (t) => {
  const { page, requests } = await openControls(t);
  page.change(slider("focus", "80"));
  await respond(
    latest(requests, "PUT"),
    { detail: "Could not store zoom and focus" },
    503,
  );
  t.mock.timers.tick(WRITE_ERROR_MS - 2 * POLL_MS);

  await reading(t, requests, ready);

  assert.match(statusShown(page), /^Could not send the change: /);

  await reading(t, requests, ready);

  assert.equal(statusShown(page), "Ready");
});

test("TestU1_21_11_AChangeStoredAfterARefusedOneClearsItsError", async (t) => {
  const { page, requests } = await openControls(t);
  page.change(slider("focus", "80"));
  await respond(
    latest(requests, "PUT"),
    { detail: "The camera cannot be reached" },
    409,
  );

  page.change(slider("focus", "70"));
  await respond(latest(requests, "PUT"), sending);

  assert.equal(statusShown(page), "Sending to the camera…");
});

test("TestU1_21_11_EveryRefusedActionStaysShownAcrossAReading", async (t) => {
  for (const action of ["autofocus", "reset-focus", "zones-fit"]) {
    await t.test(action, async (t) => {
      const { page, requests } = await openControls(t, {
        ...ready,
        zones_need_check: true,
      });
      page.click(action);
      await respond(
        latest(requests, "POST"),
        { detail: "Could not store zoom and focus" },
        503,
      );

      await reading(t, requests, { ...ready, zones_need_check: true });

      assert.equal(
        statusShown(page),
        "Could not send the change: Could not store zoom and focus",
      );
    });
  }
});

test("TestU1_21_11_ARefusedChangeIsNotShownForTheNextCamera", async (t) => {
  const { page, requests } = await openControls(t);
  page.change(slider("focus", "80"));
  await respond(
    latest(requests, "PUT"),
    { detail: "The camera cannot be reached" },
    409,
  );

  closeOptics();
  openOptics("00000000-0000-0000-0000-0000000000c3", page.host);
  await respond(latest(requests, "GET"), ready);

  assert.equal(statusShown(page), "Ready");
});

// ------------------------------------------------------------------
// Escape in the controls
// ------------------------------------------------------------------

// A key pressed with the focus on target, as the page's keydown sees it.
// The default target is outside the controls.
function keydown(target = { closest: () => null }, key = "Escape") {
  return {
    key,
    target,
    prevented: false,
    preventDefault() {
      this.prevented = true;
    },
  };
}

// A Zoom or Focus value field in the panel, with what was typed in it.
function field(kind, value) {
  return {
    dataset: { optics: kind },
    value,
    closest: (selector) => (selector === ".optics-panel" ? {} : null),
  };
}

test("TestU1_21_07_EscapeCancelsAZoomWaitingForConfirmation", async (t) => {
  const { page, requests } = await openControls(t);
  page.change(slider("zoom", "1.57"));
  const event = keydown();

  const handled = opticsHandlesEscape(event);

  assert.equal(handled, true);
  assert.equal(event.prevented, true);
  assert.doesNotMatch(page.panel.html, /alertdialog/);
  assert.equal(drawn(page).zoom, "1.28");
  assert.equal(latest(requests, "PUT"), undefined);
});

test("TestU1_21_03_EscapeInTheFocusValuePutsItBack", async (t) => {
  const { requests } = await openControls(t);
  const typed = field("focus-value", "80");
  const event = keydown(typed);

  const handled = opticsHandlesEscape(event);

  assert.equal(handled, true);
  assert.equal(event.prevented, true);
  assert.equal(typed.value, "63");
  assert.equal(latest(requests, "PUT"), undefined);
});

test("TestU1_21_01_EscapeInTheZoomValuePutsItBack", async (t) => {
  const { requests } = await openControls(t);
  const typed = field("zoom-value", "2");

  assert.equal(opticsHandlesEscape(keydown(typed)), true);

  assert.equal(typed.value, "1.28");
  assert.equal(latest(requests, "PUT"), undefined);
});

test("TestU1_21_01_EscapeInTheZoomValuePutsBackAZoomOnItsWay", async (t) => {
  // A zoom to 1.57 that the camera has not reached yet is the value shown.
  const { page, requests } = await openControls(t);
  page.change(slider("zoom", "1.57"));
  page.click("confirm-zoom");
  await respond(latest(requests, "PUT"), sending);
  const typed = field("zoom-value", "2");

  assert.equal(opticsHandlesEscape(keydown(typed)), true);

  assert.equal(typed.value, "1.57");
  assert.equal(requests.filter((r) => r.method === "PUT").length, 1);
});

test("TestU1_21_07_EscapeInTheZoomValueWhileConfirmingCancelsBoth", async (t) => {
  const { page, requests } = await openControls(t);
  page.change(slider("zoom", "1.57"));
  const typed = field("zoom-value", "1.6");

  assert.equal(opticsHandlesEscape(keydown(typed)), true);

  assert.equal(typed.value, "1.28");
  assert.doesNotMatch(page.panel.html, /alertdialog/);
  assert.equal(latest(requests, "PUT"), undefined);
});

test("TestU1_21_07_EscapeElsewhereIsLeftToTheCamera", async (t) => {
  const { page } = await openControls(t);

  // Outside the controls, on a slider or a button in them, or another key.
  for (const target of [
    { closest: () => null },
    { ...slider("zoom"), closest: () => ({}) },
    { dataset: { opticsAction: "autofocus" }, closest: () => ({}) },
  ]) {
    const event = keydown(target);
    assert.equal(opticsHandlesEscape(event), false);
    assert.equal(event.prevented, false);
  }
  page.change(slider("zoom", "1.57"));
  assert.equal(opticsHandlesEscape(keydown(undefined, "Enter")), false);
  assert.match(page.panel.html, /alertdialog/);
});

test("TestU1_21_07_EscapeWithTheControlsClosedIsLeftToTheCamera", async (t) => {
  await openControls(t);
  closeOptics();

  assert.equal(opticsHandlesEscape(keydown(field("focus-value", "80"))), false);
});
