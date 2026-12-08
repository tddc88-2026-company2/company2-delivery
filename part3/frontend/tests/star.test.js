import { afterEach, mock, test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { STAR_ERROR_MS, initStars, toggleStar } from "../js/star.js";

const realFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = realFetch;
  delete globalThis.document;
  mock.timers.reset();
});

// inPanel: the star sits by the detail panel's title.
function fakeStar(pressed, { inPanel = false } = {}) {
  const attributes = { "aria-pressed": String(pressed) };
  return {
    dataset: { anomalyId: "a1" },
    textContent: pressed ? "★" : "☆",
    title: "",
    getAttribute: (name) => attributes[name],
    setAttribute: (name, value) => {
      attributes[name] = value;
    },
    closest: (selector) => (inPanel && selector === "#detailPanel" ? {} : null),
  };
}

// The page's and the detail panel's live regions for a failed star click.
function fakePage() {
  const page = {
    starError: { textContent: "" },
    detailStarError: { textContent: "" },
  };
  globalThis.document = { getElementById: (id) => page[id] };
  return page;
}

const indexHtml = readFileSync(
  new URL("../index.html", import.meta.url),
  "utf8",
);

function respondWith(status) {
  const methods = [];
  globalThis.fetch = async (url, options) => {
    methods.push(options.method);
    return new Response(status === 204 ? null : "", { status });
  };
  return methods;
}

test("TestU3_05_01_ClickingUnsavedStarSavesAndFillsStar", async () => {
  const methods = respondWith(204);
  const star = fakeStar(false);

  await toggleStar(star);

  assert.deepEqual(methods, ["PUT"]);
  assert.equal(star.getAttribute("aria-pressed"), "true");
  assert.equal(star.textContent, "★");
});

test("TestU3_05_03_ClickingSavedStarUnsavesAndEmptiesStar", async () => {
  const methods = respondWith(204);
  const star = fakeStar(true);

  await toggleStar(star);

  assert.deepEqual(methods, ["DELETE"]);
  assert.equal(star.getAttribute("aria-pressed"), "false");
  assert.equal(star.textContent, "☆");
});

test("a failed request leaves the star unchanged and says so", async (t) => {
  t.mock.method(console, "warn", () => {});
  respondWith(500);
  const star = fakeStar(false);

  await toggleStar(star);

  assert.equal(star.getAttribute("aria-pressed"), "false");
  assert.equal(star.textContent, "☆");
  assert.match(star.title, /Could not update/);
});

test("a failed unsave leaves the star filled and says so", async (t) => {
  t.mock.method(console, "warn", () => {});
  respondWith(500);
  const star = fakeStar(true);

  await toggleStar(star);

  assert.equal(star.getAttribute("aria-pressed"), "true");
  assert.equal(star.textContent, "★");
  assert.match(star.title, /Could not update/);
});

test("a network failure leaves the star unchanged and says so", async (t) => {
  t.mock.method(console, "warn", () => {});
  globalThis.fetch = async () => {
    throw new TypeError("Failed to fetch");
  };
  const star = fakeStar(false);

  await toggleStar(star);

  assert.equal(star.getAttribute("aria-pressed"), "false");
  assert.equal(star.textContent, "☆");
  assert.match(star.title, /Could not update/);
});

test("the request is sent for the anomaly on the star", async () => {
  let requested;
  globalThis.fetch = async (url) => {
    requested = url;
    return new Response(null, { status: 204 });
  };

  await toggleStar(fakeStar(false));

  assert.equal(requested, "/api/anomalies/a1/saved");
});

test("a successful click clears an earlier failure message", async (t) => {
  t.mock.method(console, "warn", () => {});
  const star = fakeStar(false);

  respondWith(500);
  await toggleStar(star);
  respondWith(204);
  await toggleStar(star);

  assert.equal(star.textContent, "★");
  assert.equal(star.title, "");
});

test("the star can be clicked again after a request finishes", async () => {
  const methods = respondWith(204);
  const star = fakeStar(false);

  await toggleStar(star);
  await toggleStar(star);

  assert.deepEqual(methods, ["PUT", "DELETE"]);
});

test("TestU3_05_01_ClickOnStarInAnomalyListSavesAnomaly", async () => {
  const methods = respondWith(204);
  const star = fakeStar(false);
  let click;
  initStars({
    addEventListener: (_type, listener) => {
      click = listener;
    },
  });

  click({
    target: { closest: (selector) => (selector === ".star" ? star : null) },
  });
  await new Promise(setImmediate);

  assert.deepEqual(methods, ["PUT"]);
  assert.equal(star.textContent, "★");
});

// Clicks a star in a list set up with initStars and returns the stars that
// onToggled was called with.
async function clickWithCallback(star) {
  const toggled = [];
  let click;
  initStars(
    {
      addEventListener: (_type, listener) => {
        click = listener;
      },
    },
    (button) => toggled.push(button),
  );
  click({ target: { closest: () => star } });
  await new Promise(setImmediate);
  return toggled;
}

test("onToggled runs after a successful click", async () => {
  respondWith(204);
  const star = fakeStar(false);

  assert.deepEqual(await clickWithCallback(star), [star]);
});

test("onToggled does not run after a failed click", async (t) => {
  t.mock.method(console, "warn", () => {});
  respondWith(500);

  assert.deepEqual(await clickWithCallback(fakeStar(false)), []);
});

test("initStars ignores clicks outside a star", () => {
  const methods = respondWith(204);
  let click;
  initStars({
    addEventListener: (_type, listener) => {
      click = listener;
    },
  });

  click({ target: { closest: () => null } });

  assert.deepEqual(methods, []);
});

// ---------- A failed click is shown and read out ----------

test("TestU3_05_01_FailedSaveShowsAVisibleMessage", async (t) => {
  t.mock.method(console, "warn", () => {});
  mock.timers.enable({ apis: ["setTimeout"] });
  const page = fakePage();
  respondWith(500);
  const star = fakeStar(false);

  await toggleStar(star);

  assert.equal(
    page.starError.textContent,
    "Could not save the anomaly. Try again.",
  );
  assert.equal(star.getAttribute("aria-pressed"), "false");
  assert.equal(star.textContent, "☆");
});

test("TestU3_05_03_FailedUnsaveShowsAVisibleMessage", async (t) => {
  t.mock.method(console, "warn", () => {});
  mock.timers.enable({ apis: ["setTimeout"] });
  const page = fakePage();
  respondWith(500);
  const star = fakeStar(true);

  await toggleStar(star);

  assert.equal(
    page.starError.textContent,
    "Could not remove the anomaly from Saved. Try again.",
  );
  assert.equal(star.getAttribute("aria-pressed"), "true");
  assert.equal(star.textContent, "★");
});

test("a lost connection shows the message too", async (t) => {
  t.mock.method(console, "warn", () => {});
  mock.timers.enable({ apis: ["setTimeout"] });
  const page = fakePage();
  globalThis.fetch = async () => {
    throw new TypeError("Failed to fetch");
  };

  await toggleStar(fakeStar(false));

  assert.match(page.starError.textContent, /Could not save the anomaly/);
});

test("a failed click on the detail panel's star shows the message in the panel", async (t) => {
  t.mock.method(console, "warn", () => {});
  mock.timers.enable({ apis: ["setTimeout"] });
  const page = fakePage();
  respondWith(500);

  await toggleStar(fakeStar(false, { inPanel: true }));

  assert.equal(
    page.detailStarError.textContent,
    "Could not save the anomaly. Try again.",
  );
  assert.equal(page.starError.textContent, "");
});

test("the message goes away after a few seconds", async (t) => {
  t.mock.method(console, "warn", () => {});
  mock.timers.enable({ apis: ["setTimeout"] });
  const page = fakePage();
  respondWith(500);
  await toggleStar(fakeStar(false));

  mock.timers.tick(STAR_ERROR_MS - 1);
  const justBefore = page.starError.textContent;
  mock.timers.tick(1);

  assert.match(justBefore, /Could not save/);
  assert.equal(page.starError.textContent, "");
});

test("a second failure shows its message for the full time again", async (t) => {
  t.mock.method(console, "warn", () => {});
  mock.timers.enable({ apis: ["setTimeout"] });
  const page = fakePage();
  respondWith(500);
  await toggleStar(fakeStar(false));
  mock.timers.tick(STAR_ERROR_MS - 1000);

  await toggleStar(fakeStar(true));
  mock.timers.tick(STAR_ERROR_MS - 1);

  assert.match(page.starError.textContent, /Could not remove/);
});

test("the next successful click hides the message", async (t) => {
  t.mock.method(console, "warn", () => {});
  mock.timers.enable({ apis: ["setTimeout"] });
  const page = fakePage();
  const star = fakeStar(false);
  respondWith(500);
  await toggleStar(star);

  respondWith(204);
  await toggleStar(star);

  assert.equal(page.starError.textContent, "");
  assert.equal(star.textContent, "★");
});

test("a successful click shows no message", async () => {
  const page = fakePage();
  respondWith(204);

  await toggleStar(fakeStar(false));

  assert.equal(page.starError.textContent, "");
  assert.equal(page.detailStarError.textContent, "");
});

test("a failed click from a list set up with initStars shows the message", async (t) => {
  t.mock.method(console, "warn", () => {});
  mock.timers.enable({ apis: ["setTimeout"] });
  const page = fakePage();
  respondWith(500);

  await clickWithCallback(fakeStar(false));

  assert.match(page.starError.textContent, /Could not save the anomaly/);
});

test("the star messages are live regions on the page and in the detail panel", () => {
  const panelStart = indexHtml.indexOf('id="detailPanel"');
  const panel = indexHtml.slice(
    panelStart,
    indexHtml.indexOf("</aside>", panelStart),
  );

  assert.match(indexHtml, /id="starError" role="status"/);
  assert.doesNotMatch(panel, /id="starError"/);
  assert.match(panel, /id="detailStarError" role="status"/);
});

test("the star messages stay in the page while empty, so they are read out", () => {
  assert.doesNotMatch(indexHtml, /id="starError"[^>]*hidden/);
  assert.doesNotMatch(indexHtml, /id="detailStarError"[^>]*hidden/);
});

// A normal event's star saves the event itself.
function fakeEventStar(pressed) {
  return { ...fakeStar(pressed), dataset: { eventId: "e1" } };
}

test("an event's star saves and unsaves the event", async () => {
  const calls = [];
  globalThis.fetch = async (url, options) => {
    calls.push(`${options.method} ${url}`);
    return new Response(null, { status: 204 });
  };
  const star = fakeEventStar(false);

  assert.equal(await toggleStar(star), true);
  assert.equal(star.getAttribute("aria-pressed"), "true");
  assert.equal(await toggleStar(star), true);

  assert.deepEqual(calls, [
    "PUT /api/events/e1/saved",
    "DELETE /api/events/e1/saved",
  ]);
});

test("a failed save of an event names the event", async (t) => {
  t.mock.method(console, "warn", () => {});
  mock.timers.enable({ apis: ["setTimeout"] });
  const page = fakePage();
  respondWith(500);

  await toggleStar(fakeEventStar(false));
  assert.equal(
    page.starError.textContent,
    "Could not save the event. Try again.",
  );

  await toggleStar(fakeEventStar(true));
  assert.equal(
    page.starError.textContent,
    "Could not remove the event from Saved. Try again.",
  );
});
