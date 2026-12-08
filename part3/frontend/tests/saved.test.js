import { afterEach, beforeEach, test } from "node:test";
import assert from "node:assert/strict";
import {
  initSaved,
  isShowingAllSaved,
  loadSaved,
  onSavedViewChange,
  onStarToggled,
  savedCard,
} from "../js/saved.js";

const realFetch = globalThis.fetch;
const anomaly = {
  anomaly_id: "00000000-0000-0000-0000-000000000401",
  anomaly_type: "unusually_long_duration",
  score_method: "percentile",
  object_type: "vehicle",
  observed_value: 121,
  score: 0.82,
  detected_at: "2026-09-20T20:09:15Z",
  camera_name: "Entrance camera",
  location: "Main entrance",
  saved: true,
};

let page;
let clickStar;

function fakeButton() {
  return {
    disabled: false,
    addEventListener(type, listener) {
      this.click = listener;
    },
    focus() {
      page.focused = this;
    },
  };
}

function fakeStar(anomalyId) {
  const attributes = { "aria-pressed": "true" };
  const card = {
    removed: false,
    remove() {
      this.removed = true;
    },
  };
  return {
    card,
    dataset: { anomalyId },
    textContent: "★",
    title: "",
    focus() {
      page.focused = this;
    },
    getAttribute: (name) => attributes[name],
    setAttribute: (name, value) => {
      attributes[name] = value;
    },
  };
}

function starClick(star) {
  return {
    target: {
      closest: (selector) => (selector === ".star" ? star : null),
    },
  };
}

function anomalies(count) {
  return JSON.stringify(Array(count).fill(anomaly));
}

// Answers each saved list request from pages, and any save or unsave with 204.
// Returns the list URLs requested.
function respondWithPages(pages) {
  const requested = [];
  globalThis.fetch = async (url, options) => {
    if (options?.method) return new Response(null, { status: 204 });
    // The total, loaded after the list, is left unknown here so
    // the labels stay "Page N"; its own tests answer it.
    if (url.startsWith("/api/events/count")) return new Response("{}");
    requested.push(url);
    const offset = Number(new URL(url, "http://x").searchParams.get("offset"));
    return new Response(anomalies(pages[offset / 50] ?? 0));
  };
  return requested;
}

beforeEach(() => {
  const clickListeners = [];
  page = {
    savedView: { hidden: false },
    savedList: {
      innerHTML: "",
      addEventListener: (type, listener) => {
        if (type === "click") clickListeners.push(listener);
      },
      querySelector: () => null,
    },
    savedHead: { hidden: true },
    savedEmpty: { hidden: true },
    savedError: { hidden: true },
    savedPager: { hidden: true },
    savedPageLabel: { textContent: "" },
    savedPrev: fakeButton(),
    savedNext: fakeButton(),
    savedRetry: fakeButton(),
    savedNav: fakeButton(),
    savedAllEvents: {
      ...fakeButton(),
      attributes: {},
      setAttribute(name, value) {
        this.attributes[name] = value;
      },
    },
    savedEmptyTitle: { textContent: "" },
    savedNoMatchesTitle: { textContent: "" },
    savedErrorText: { textContent: "" },
  };
  globalThis.document = {
    body: {},
    getElementById: (id) => page[id],
    querySelector: () => page.savedNav,
    querySelectorAll: () => [],
  };
  clickStar = async (star) => {
    clickListeners.forEach((listener) => listener(starClick(star)));
    await new Promise(setImmediate);
  };
  initSaved(() => {});
});

afterEach(() => {
  globalThis.fetch = realFetch;
  delete globalThis.document;
});

function shownCards() {
  return page.savedList.innerHTML.match(/<article/g)?.length ?? 0;
}

test("TestU3_05_02_SavedPageAsksOnlyForSavedAnomalies", async () => {
  const requested = respondWithPages([1]);

  await loadSaved(0);

  assert.deepEqual(requested, ["/api/events?saved=true&limit=51&offset=0"]);
  assert.match(page.savedList.innerHTML, /Vehicle stayed 2 min 1 s/);
  assert.match(page.savedList.innerHTML, /class="star"/);
  assert.match(page.savedList.innerHTML, /aria-pressed="true"/);
  assert.equal(page.savedHead.hidden, false);
  assert.equal(page.savedEmpty.hidden, true);
});

test("TestU3_05_02_SavedPageWithNothingSavedShowsEmptyState", async () => {
  respondWithPages([0]);

  await loadSaved(0);

  assert.equal(page.savedList.innerHTML, "");
  assert.equal(page.savedHead.hidden, true);
  assert.equal(page.savedEmpty.hidden, false);
  assert.equal(page.savedPager.hidden, true);
});

test("a failed load shows the error, not the empty state", async (t) => {
  t.mock.method(console, "warn", () => {});
  page.savedList.innerHTML = "old cards";
  globalThis.fetch = async () => new Response("", { status: 500 });

  await loadSaved(0);

  assert.equal(page.savedList.innerHTML, "");
  assert.equal(page.savedHead.hidden, true);
  assert.equal(page.savedEmpty.hidden, true);
  assert.equal(page.savedPager.hidden, true);
  assert.equal(page.savedError.hidden, false);
});

// No "… saved" count next to "Could not load saved anomalies."
test("a failed load hides the count, and the next load shows it again", async (t) => {
  // Arrange: a load that shows "101 saved · 3 pages".
  t.mock.method(console, "warn", () => {});
  page.savedFound = { hidden: true, textContent: "" };
  let fail = false;
  globalThis.fetch = async (url) => {
    if (url.startsWith("/api/events/count"))
      return new Response(JSON.stringify({ total: 101 }));
    if (fail) return new Response("", { status: 500 });
    return new Response(anomalies(51));
  };
  await loadSaved(0);
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(page.savedFound.hidden, false);

  // Act: the list fails on the server.
  fail = true;
  await loadSaved(0);

  // Assert: the error, and no count next to it.
  assert.equal(page.savedError.hidden, false);
  assert.equal(page.savedFound.hidden, true);

  // Act: the next load succeeds.
  fail = false;
  await loadSaved(0);
  await new Promise((resolve) => setImmediate(resolve));

  // Assert: the count is back.
  assert.equal(page.savedError.hidden, true);
  assert.equal(page.savedFound.hidden, false);
  assert.equal(page.savedFound.textContent, "101 saved · 3 pages");
});

test("a count answered after a failed load does not bring it back", async (t) => {
  // Arrange: the first load's count is held back.
  t.mock.method(console, "warn", () => {});
  page.savedFound = { hidden: true, textContent: "" };
  let fail = false;
  let answerCount;
  const held = new Promise((resolve) => {
    answerCount = resolve;
  });
  globalThis.fetch = async (url) => {
    if (url.startsWith("/api/events/count")) {
      await held;
      return new Response(JSON.stringify({ total: 101 }));
    }
    if (fail) return new Response("", { status: 500 });
    return new Response(anomalies(51));
  };
  await loadSaved(0);

  // Act: a later load fails, then the first load's count arrives.
  fail = true;
  await loadSaved(0);
  answerCount();
  await new Promise((resolve) => setImmediate(resolve));

  // Assert
  assert.equal(page.savedError.hidden, false);
  assert.equal(page.savedFound.hidden, true);
});

test("a successful load clears an earlier error", async (t) => {
  t.mock.method(console, "warn", () => {});
  globalThis.fetch = async () => new Response("", { status: 500 });
  await loadSaved(0);

  respondWithPages([1]);
  await loadSaved(0);

  assert.equal(page.savedError.hidden, true);
  assert.equal(page.savedPager.hidden, false);
});

test("an older response does not replace the latest one", async () => {
  const responses = [];
  globalThis.fetch = () =>
    new Promise((resolve) => {
      responses.push(resolve);
    });

  const first = loadSaved(0);
  const second = loadSaved(0);
  responses[1](new Response("[]"));
  await second;
  responses[0](new Response(anomalies(1)));
  await first;

  assert.equal(page.savedList.innerHTML, "");
  assert.equal(page.savedEmpty.hidden, false);
});

test("TestU3_05_02_FirstPageShows50AndOffersTheNextPage", async () => {
  respondWithPages([51]);

  await loadSaved(0);

  assert.equal(shownCards(), 50);
  assert.equal(page.savedPageLabel.textContent, "Page 1");
  assert.equal(page.savedPrev.disabled, true);
  assert.equal(page.savedNext.disabled, false);
});

test("exactly 50 saved anomalies have no next page", async () => {
  respondWithPages([50]);

  await loadSaved(0);

  assert.equal(shownCards(), 50);
  assert.equal(page.savedNext.disabled, true);
});

test("TestU3_05_02_NextAndPreviousMoveBetweenPages", async () => {
  const requested = respondWithPages([51, 2]);
  await loadSaved(0);

  await page.savedNext.click();

  assert.match(requested.at(-1), /limit=51&offset=50$/);
  assert.equal(shownCards(), 2);
  assert.equal(page.savedPageLabel.textContent, "Page 2");
  assert.equal(page.savedPrev.disabled, false);
  assert.equal(page.savedNext.disabled, true);

  await page.savedPrev.click();

  assert.match(requested.at(-1), /limit=51&offset=0$/);
  assert.equal(page.savedPageLabel.textContent, "Page 1");
});

test("reopening the page reloads the page it was on", async () => {
  const requested = respondWithPages([51, 2]);
  await loadSaved(1);

  await loadSaved();

  assert.match(requested.at(-1), /offset=50$/);
  assert.equal(page.savedPageLabel.textContent, "Page 2");
});

test("TestU3_05_03_UnsavingRemovesTheCardAndReloadsThePage", async () => {
  const requested = respondWithPages([51, 2]);
  await loadSaved(1);
  const star = fakeStar("a1");
  page.savedList.querySelector = () => star.card;

  await clickStar(star);

  assert.equal(star.card.removed, true);
  assert.equal(requested.length, 2);
  assert.match(requested.at(-1), /offset=50$/);
  assert.equal(page.savedPageLabel.textContent, "Page 2");
});

test("TestU3_05_03_UnsavingTheLastAnomalyShowsEmptyState", async () => {
  const pages = [1];
  respondWithPages(pages);
  await loadSaved(0);

  pages[0] = 0;
  await clickStar(fakeStar("a1"));

  assert.equal(page.savedEmpty.hidden, false);
  assert.equal(page.savedHead.hidden, true);
  assert.equal(page.savedPager.hidden, true);
});

test("unsaving the only anomaly on the last page steps back a page", async () => {
  const pages = [51, 1];
  const requested = respondWithPages(pages);
  await loadSaved(1);

  pages.splice(0, 2, 50, 0);
  await clickStar(fakeStar("a1"));

  assert.match(requested.at(-1), /offset=0$/);
  assert.equal(shownCards(), 50);
  assert.equal(page.savedPageLabel.textContent, "Page 1");
  assert.equal(page.savedNext.disabled, true);
  assert.equal(page.savedEmpty.hidden, true);
});

test("TestU3_05_03_UnsavingEmptiesTheAnomalysStarInTheOtherLists", async () => {
  respondWithPages([0]);
  const otherStar = fakeStar("a1");
  let selector;
  globalThis.document.querySelectorAll = (s) => {
    selector = s;
    return [otherStar];
  };

  await clickStar(fakeStar("a1"));

  assert.equal(selector, '.star[data-anomaly-id="a1"]');
  assert.equal(otherStar.getAttribute("aria-pressed"), "false");
  assert.equal(otherStar.textContent, "☆");
});

test("TestU3_05_01_SavingFillsTheAnomalysStarInTheOtherLists", () => {
  const otherStar = fakeStar("a1");
  otherStar.setAttribute("aria-pressed", "false");
  otherStar.textContent = "☆";
  globalThis.document.querySelectorAll = () => [otherStar];

  onStarToggled(fakeStar("a1"));

  assert.equal(otherStar.getAttribute("aria-pressed"), "true");
  assert.equal(otherStar.textContent, "★");
});

test("TestU3_05_03_UnsavingInTheAnomalyListRemovesTheSavedCard", () => {
  const requested = respondWithPages([0]);
  page.savedView.hidden = true;
  const star = fakeStar("a1");
  star.setAttribute("aria-pressed", "false");
  const savedCard = fakeStar("a1").card;
  let selector;
  page.savedList.querySelector = (s) => {
    selector = s;
    return savedCard;
  };

  onStarToggled(star);

  assert.equal(selector, '.card[data-anomaly-id="a1"]');
  assert.equal(savedCard.removed, true);
  // The Saved page is closed, so it reloads when it next opens.
  assert.deepEqual(requested, []);
});

test("a failed save of a stale star changes no other list", async (t) => {
  t.mock.method(console, "warn", () => {});
  globalThis.fetch = async () => new Response("", { status: 500 });
  const stale = fakeStar("a1");
  stale.setAttribute("aria-pressed", "false");
  stale.textContent = "☆";
  const otherStar = fakeStar("a1");
  const savedCard = fakeStar("a1").card;
  globalThis.document.querySelectorAll = () => [stale, otherStar];
  page.savedList.querySelector = () => savedCard;

  await clickStar(stale);

  assert.equal(otherStar.getAttribute("aria-pressed"), "true");
  assert.equal(otherStar.textContent, "★");
  assert.equal(savedCard.removed, false);
  assert.match(stale.title, /Could not update/);
});

test("syncing a star clears its earlier failure message", () => {
  const otherStar = fakeStar("a1");
  otherStar.setAttribute("aria-pressed", "false");
  otherStar.title = "Could not update. Try again";
  globalThis.document.querySelectorAll = () => [otherStar];

  onStarToggled(fakeStar("a1"));

  assert.equal(otherStar.title, "");
  assert.equal(otherStar.textContent, "★");
});

test("a star that stays filled keeps the saved card", () => {
  const savedCard = fakeStar("a1").card;
  page.savedList.querySelector = () => savedCard;

  onStarToggled(fakeStar("a1"));

  assert.equal(savedCard.removed, false);
});

test("unsaving an anomaly not on the current saved page changes nothing", () => {
  page.savedView.hidden = true;
  const star = fakeStar("a1");
  star.setAttribute("aria-pressed", "false");

  assert.doesNotThrow(() => onStarToggled(star));
});

test("Retry loads the saved anomalies again", async (t) => {
  t.mock.method(console, "warn", () => {});
  globalThis.fetch = async () => new Response("", { status: 500 });
  await loadSaved(0);
  assert.equal(page.savedError.hidden, false);

  respondWithPages([1]);
  await page.savedRetry.click();

  assert.equal(page.savedError.hidden, true);
  assert.equal(shownCards(), 1);
});

// Unsaves the focused star. The list holds beforeStars until the reload and
// afterStars from then on; focus falls to the body when the card is removed.
async function unsaveFocused(star, beforeStars, afterStars) {
  star.setAttribute("aria-pressed", "false");
  const lists = [beforeStars, afterStars];
  page.savedList.querySelectorAll = () => lists.shift();
  globalThis.document.activeElement = star;
  const done = onStarToggled(star);
  globalThis.document.activeElement = globalThis.document.body;
  await done;
}

test("unsaving with focus moves it to the star now in that place", async () => {
  respondWithPages([2]);
  const [a, b, c] = ["a", "b", "c"].map(fakeStar);
  const [newA, newC] = ["a", "c"].map(fakeStar);

  await unsaveFocused(b, [a, b, c], [newA, newC]);

  assert.equal(page.focused, newC);
});

test("unsaving the last card with focus moves it to the star before", async () => {
  respondWithPages([1]);
  const [a, b] = ["a", "b"].map(fakeStar);
  const newA = fakeStar("a");

  await unsaveFocused(b, [a, b], [newA]);

  assert.equal(page.focused, newA);
});

test("unsaving the only card with focus moves it to the Saved button", async () => {
  respondWithPages([0]);
  const a = fakeStar("a");

  await unsaveFocused(a, [a], []);

  assert.equal(page.focused, page.savedNav);
});

test("a failed reload after unsaving moves focus to Retry", async (t) => {
  t.mock.method(console, "warn", () => {});
  globalThis.fetch = async () => new Response("", { status: 500 });
  const a = fakeStar("a");

  await unsaveFocused(a, [a], []);

  assert.equal(page.focused, page.savedRetry);
});

test("unsaving leaves focus alone if the star did not have it", async () => {
  respondWithPages([0]);
  const star = fakeStar("a");
  star.setAttribute("aria-pressed", "false");

  await onStarToggled(star);

  assert.equal(page.focused, undefined);
});

test("unsaving leaves focus alone if the user moved on", async () => {
  respondWithPages([0]);
  const a = fakeStar("a");
  a.setAttribute("aria-pressed", "false");
  page.savedList.querySelectorAll = () => [a];
  globalThis.document.activeElement = a;
  const done = onStarToggled(a);
  globalThis.document.activeElement = fakeButton();
  await done;

  assert.equal(page.focused, undefined);
});

test("a failed unsave keeps the card and does not reload", async (t) => {
  t.mock.method(console, "warn", () => {});
  let lists = 0;
  globalThis.fetch = async (url, options) => {
    if (options?.method) return new Response("", { status: 500 });
    lists++;
    return new Response("[]");
  };
  const star = fakeStar("a1");
  page.savedList.querySelector = () => star.card;

  await clickStar(star);

  assert.equal(star.card.removed, false);
  assert.equal(lists, 0);
  assert.equal(star.textContent, "★");
  assert.match(star.title, /Could not update/);
});

// The number of pages of saved anomalies.
test("Saved shows how many pages there are", async () => {
  page.savedFound = { hidden: true, textContent: "" };
  const counted = [];
  globalThis.fetch = async (url) => {
    if (url.startsWith("/api/events/count")) {
      counted.push(url);
      return new Response(JSON.stringify({ total: 101 }));
    }
    return new Response(anomalies(51));
  };

  await loadSaved(0);
  await new Promise((resolve) => setImmediate(resolve));

  assert.deepEqual(counted, ["/api/events/count?saved=true"]);
  assert.equal(page.savedPageLabel.textContent, "Page 1 of 3");
  assert.equal(page.savedFound.textContent, "101 saved · 3 pages");
  assert.equal(page.savedFound.hidden, false);
});

// Saved normal events are listed with the saved anomalies.
const normalEvent = {
  event_id: "00000000-0000-0000-0000-000000000202",
  event_type: "Loitering",
  object_type: "human",
  occurred_at: "2026-09-20T20:05:00Z",
  camera_name: "Entrance camera",
  location: "Main entrance",
  saved: true,
};

test("a saved normal event is listed with its own star", async () => {
  globalThis.fetch = async (url) =>
    new Response(
      url.startsWith("/api/events/count")
        ? "{}"
        : JSON.stringify([anomaly, normalEvent]),
    );

  await loadSaved(0);

  assert.equal(shownCards(), 2);
  assert.match(page.savedList.innerHTML, /Vehicle stayed 2 min 1 s/);
  assert.match(
    page.savedList.innerHTML,
    /<article class="card normal-event" data-event-id="00000000-0000-0000-0000-000000000202"/,
  );
  assert.match(
    page.savedList.innerHTML,
    /data-event-id="00000000-0000-0000-0000-000000000202" aria-label="Save event" aria-pressed="true"/,
  );
});

test("a saved anomaly shows when it was detected, as in the anomaly list", () => {
  // Stockholm is UTC+2 in September. The anomaly was detected at
  // 20:09:15Z, after its event (U3-05-02, 02-b).
  const html = savedCard({ ...anomaly, occurred_at: "2026-09-20T20:05:00Z" });
  assert.match(html, /<b>22:09<\/b>/);
  assert.doesNotMatch(html, /22:05/);
});

test("a saved normal event shows when it happened", () => {
  assert.match(savedCard(normalEvent), /<b>22:05<\/b>/);
});

test("selecting a saved normal event opens it as an event", () => {
  const listeners = [];
  page.savedList.addEventListener = (type, listener) => {
    if (type === "click") listeners.push(listener);
  };
  const opened = [];
  initSaved(
    (id) => opened.push(`anomaly ${id}`),
    (id) => opened.push(`event ${id}`),
  );

  const card = { dataset: { eventId: normalEvent.event_id } };
  listeners.forEach((listener) =>
    listener({
      type: "click",
      target: {
        closest: (selector) => (selector === "[data-event-id]" ? card : null),
      },
    }),
  );

  assert.deepEqual(opened, [`event ${normalEvent.event_id}`]);
});

// Lets the count, loaded after the list without being awaited, finish
// before the test ends and the fake page is removed.
async function settle() {
  for (let i = 0; i < 10; i++) {
    await new Promise((resolve) => setImmediate(resolve));
  }
}

// Events shown, as in the Event log; Saved starts at All events.
test("Saved starts at All events, every saved item", () => {
  assert.equal(isShowingAllSaved(), true);
  assert.equal(page.savedAllEvents.attributes["aria-pressed"], "true");
  assert.equal(
    page.savedEmptyTitle.textContent,
    "No saved anomalies or events.",
  );
});

test("Anomalies lists and counts only the saved anomalies", async () => {
  page.savedFound = { hidden: true, textContent: "" };
  const requested = [];
  globalThis.fetch = async (url) => {
    requested.push(url);
    if (url.includes("/count")) {
      return new Response(JSON.stringify({ total: 1 }));
    }
    return new Response(anomalies(1));
  };

  await page.savedAllEvents.click();
  await settle();

  assert.equal(isShowingAllSaved(), false);
  assert.equal(page.savedAllEvents.attributes["aria-pressed"], "false");
  assert.deepEqual(requested, [
    "/api/anomalies?saved=true&limit=51&offset=0",
    "/api/anomalies/count?saved=true",
  ]);
  assert.equal(page.savedEmptyTitle.textContent, "No saved anomalies.");
  assert.equal(
    page.savedNoMatchesTitle.textContent,
    "No saved anomalies match the filters.",
  );
  assert.equal(
    page.savedErrorText.textContent,
    "Could not load saved anomalies.",
  );

  // And back to every saved item, from the first page.
  requested.length = 0;
  await page.savedAllEvents.click();
  await settle();
  assert.deepEqual(requested, [
    "/api/events?saved=true&limit=51&offset=0",
    "/api/events/count?saved=true",
  ]);
});

test("Leaving Saved goes back to All events", async () => {
  respondWithPages([1]);
  await page.savedAllEvents.click();
  await settle();
  assert.equal(isShowingAllSaved(), false);

  onSavedViewChange("eventLog", "saved");

  assert.equal(isShowingAllSaved(), true);
  assert.equal(page.savedAllEvents.attributes["aria-pressed"], "true");
});
