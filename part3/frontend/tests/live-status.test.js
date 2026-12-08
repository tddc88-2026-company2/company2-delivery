import { afterEach, test } from "node:test";
import assert from "node:assert/strict";
import {
  cameraCounts,
  renderLiveStatus,
  updateLiveStatus,
} from "../js/live-status.js";

test("Counts online cameras out of all cameras", () => {
  assert.deepEqual(
    cameraCounts([
      { status: "online" },
      { status: "offline" },
      { status: "unknown" },
    ]),
    { online: 1, total: 3 },
  );
  assert.deepEqual(cameraCounts([]), { online: 0, total: 0 });
});

function fakeIndicator() {
  const label = { textContent: "" };
  const attributes = {};
  return {
    label,
    attributes,
    dataset: {},
    title: "",
    querySelector: (selector) => (selector === ".live-label" ? label : null),
    setAttribute: (name, value) => (attributes[name] = value),
  };
}

// The count is a link to the Cameras page. Its name starts with the
// count shown, so voice control can click it by what is on screen.
test("The link to the cameras is named with the online count", () => {
  const el = fakeIndicator();

  renderLiveStatus(el, { online: 0, total: 2 });

  assert.equal(
    el.attributes["aria-label"],
    "0/2 cameras online, go to Cameras",
  );
  assert.ok(el.attributes["aria-label"].startsWith(el.label.textContent));
});

test("Green with the count when every camera is online", () => {
  const el = fakeIndicator();

  renderLiveStatus(el, { online: 2, total: 2 });

  assert.equal(el.dataset.state, "online");
  assert.equal(el.label.textContent, "2/2");
  assert.equal(el.title, "2 of 2 cameras online");
});

test("Red with the count when at least one camera is offline", () => {
  const el = fakeIndicator();

  renderLiveStatus(el, { online: 1, total: 2 });
  assert.equal(el.dataset.state, "offline");
  assert.equal(el.label.textContent, "1/2");

  renderLiveStatus(el, { online: 0, total: 2 });
  assert.equal(el.dataset.state, "offline");
  assert.equal(el.label.textContent, "0/2");
});

test("Red when there are no cameras", () => {
  const el = fakeIndicator();

  renderLiveStatus(el, { online: 0, total: 0 });

  assert.equal(el.dataset.state, "offline");
  assert.equal(el.label.textContent, "0/0");
});

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
});

test("The indicator follows the camera status from the API", async () => {
  const el = fakeIndicator();
  let requested;
  globalThis.fetch = async (url) => {
    requested = url;
    return new Response(
      JSON.stringify([{ status: "online" }, { status: "offline" }]),
    );
  };

  await updateLiveStatus(el);

  assert.equal(requested, "/api/cameras");
  assert.equal(el.label.textContent, "1/2");
  assert.equal(el.dataset.state, "offline");
});

test("A failed camera status request shows red without a count", async () => {
  const el = fakeIndicator();
  globalThis.fetch = async () => new Response("", { status: 503 });

  await updateLiveStatus(el);

  assert.equal(el.dataset.state, "offline");
  assert.equal(el.label.textContent, "–");
  assert.equal(el.title, "Camera status unavailable");
  assert.equal(
    el.attributes["aria-label"],
    "Camera status unavailable, go to Cameras",
  );
});
