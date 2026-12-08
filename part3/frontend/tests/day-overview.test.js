import { afterEach, test } from "node:test";
import assert from "node:assert/strict";
import {
  addLiveAnomaly,
  initDayOverview,
  loadDay,
  shownDayFilters,
} from "../js/day-overview.js";
import {
  addDays,
  DAY_LIMIT,
  hourStart,
  severityCounts,
  splitHtml,
  stockholmDate,
} from "../js/day-view.js";

// The start page's elements (index.html) that js/day-overview.js uses.
const IDS = [
  "dayOverview",
  "dayWeekday",
  "dayDate",
  "dayPrev",
  "dayNext",
  "dayToday",
  "dayTotal",
  "dayTotalLabel",
  "daySplit",
  "dayNote",
  "dayBars",
  "dayAxis",
  "anomalyList",
  "dayHourFilter",
  "dayHourFilterText",
  "dayHourClear",
  "emptyState",
  "seeAllEventsLink",
  "anomalyError",
];

let page;
function fakePage() {
  page = Object.fromEntries(
    IDS.map((id) => [
      id,
      {
        hidden: false,
        disabled: false,
        textContent: "",
        innerHTML: "",
        addEventListener(type, listener) {
          this[type] = listener;
        },
        querySelector: () => null,
        querySelectorAll: () => [],
        setAttribute(name, value) {
          this[`@${name}`] = String(value);
        },
        getAttribute(name) {
          return this[`@${name}`] ?? null;
        },
      },
    ]),
  );
  globalThis.document = { getElementById: (id) => page[id] ?? null };
}

const realFetch = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = realFetch;
  delete globalThis.document;
});

// An anomaly at 10:00–10:59 in Stockholm (UTC+1 in November).
const at = (i) => ({
  anomaly_id: `a${i}`,
  anomaly_type: "significant_dwell_time",
  object_type: "human",
  observed_value: 40,
  score: 1,
  detected_at: new Date(
    Date.parse("2026-11-27T09:00:00Z") + i * 6000,
  ).toISOString(),
  camera_name: "Camera 1",
  location: "Entrance",
});

test("On a day longer than the list, the start page's headings give their hour's total", async (t) => {
  // The day has 600 anomalies, all at 10:00; one request lists 500.
  fakePage();
  t.mock.method(globalThis, "setInterval", () => 0);
  const requested = [];
  globalThis.fetch = async (url) => {
    requested.push(url);
    const path = new URL(url, "http://localhost").pathname;
    const answers = {
      "/api/anomalies": Array.from({ length: DAY_LIMIT }, (_, i) => at(i)),
      "/api/anomalies/hourly-counts": [{ hour: 10, count: 600 }],
      "/api/day-summary": { available: false },
    };
    return path in answers
      ? new Response(JSON.stringify(answers[path]))
      : new Response("", { status: 404 });
  };

  await initDayOverview();

  assert.ok(requested.some((url) => url.includes("/hourly-counts?")));
  assert.equal(page.dayTotal.textContent, "600");
  assert.match(
    page.anomalyList.innerHTML,
    /<span class="hour-count">500 of 600 anomalies<\/span>/,
  );
});

test("on a day longer than the list, the bars show the severities of all its anomalies", async (t) => {
  // 1000 anomalies at 10:xx: a quarter low, a quarter medium, half high.
  // The 500 listed, the newest, are all high (score 1).
  fakePage();
  t.mock.method(globalThis, "setInterval", () => 0);
  globalThis.fetch = async (url) => {
    const path = new URL(url, "http://localhost").pathname;
    const answers = {
      "/api/anomalies": Array.from({ length: DAY_LIMIT }, (_, i) => at(i)),
      "/api/anomalies/hourly-counts": Array.from({ length: 24 }, (_, hour) =>
        hour === 10
          ? { hour, count: 1000, high: 500, medium: 250, low: 250 }
          : { hour, count: 0, high: 0, medium: 0, low: 0 },
      ),
      "/api/day-summary": { available: false },
    };
    return path in answers
      ? new Response(JSON.stringify(answers[path]))
      : new Response("", { status: 404 });
  };

  await initDayOverview();

  assert.equal(page.dayTotal.textContent, "1000");
  const hours = page.dayBars.innerHTML.split("<li").slice(1);
  assert.match(
    hours[10],
    /day-seg low" style="height: 25%".*day-seg medium" style="height: 25%".*day-seg high" style="height: 50%"/,
  );
  assert.doesNotMatch(page.dayBars.innerHTML, /day-seg all|NaN/);
  // The list still holds only the newest 500.
  assert.match(
    page.anomalyList.innerHTML,
    /<span class="hour-count">500 of 1000 anomalies<\/span>/,
  );
});

test("a refresh of a busy day's counts recolours its bars", async (t) => {
  // The list holds 500 low anomalies at 10:xx; the counts first add 100
  // more low ones, then a refresh says those 100 are high.
  fakePage();
  t.mock.method(globalThis, "setInterval", () => 0);
  const low = (i) => ({ ...liveAt(i), score: 0.1 });
  let counts = { count: 600, high: 0, medium: 0, low: 600 };
  globalThis.fetch = async (url) => {
    const path = new URL(url, "http://localhost").pathname;
    if (path === "/api/anomalies") {
      return jsonResponse(Array.from({ length: DAY_LIMIT }, (_, i) => low(i)));
    }
    if (path === "/api/anomalies/hourly-counts") {
      return jsonResponse(
        Array.from({ length: 24 }, (_, hour) =>
          hour === 10
            ? { hour, ...counts }
            : { hour, count: 0, high: 0, medium: 0, low: 0 },
        ),
      );
    }
    return jsonResponse({ available: false });
  };

  await initDayOverview();
  page.dayToday.click();
  await settle();
  assert.doesNotMatch(page.dayBars.innerHTML, /day-seg high/);

  counts = { count: 601, high: 100, medium: 0, low: 501 };
  await addLiveAnomaly(low(DAY_LIMIT));

  const hours = page.dayBars.innerHTML.split("<li").slice(1);
  assert.match(
    hours[10],
    /day-seg low" style="height: [\d.]+%".*day-seg high" style="height: [\d.]+%"/,
  );
  const high = Number(hours[10].match(/high" style="height: ([\d.]+)%/)[1]);
  assert.ok(Math.abs(high - (100 / 601) * 100) < 1e-9);
});

test("a refresh that keeps an hour's count but changes its split recolours its bar", async (t) => {
  // The list holds 500 low anomalies at 10:xx and the counts say 600, all
  // low. A repeated push of a listed anomaly refreshes the counts, which
  // still say 600 but now 100 high: only the split differs.
  fakePage();
  t.mock.method(globalThis, "setInterval", () => 0);
  const low = (i) => ({ ...liveAt(i), score: 0.1 });
  let counts = { count: 600, high: 0, medium: 0, low: 600 };
  let countRequests = 0;
  globalThis.fetch = async (url) => {
    const path = new URL(url, "http://localhost").pathname;
    if (path === "/api/anomalies") {
      return jsonResponse(Array.from({ length: DAY_LIMIT }, (_, i) => low(i)));
    }
    if (path === "/api/anomalies/hourly-counts") {
      countRequests += 1;
      return jsonResponse(
        Array.from({ length: 24 }, (_, hour) =>
          hour === 10
            ? { hour, ...counts }
            : { hour, count: 0, high: 0, medium: 0, low: 0 },
        ),
      );
    }
    return jsonResponse({ available: false });
  };

  await initDayOverview();
  page.dayToday.click();
  await settle();
  assert.doesNotMatch(page.dayBars.innerHTML, /day-seg high/);
  assert.match(page.dayBars.innerHTML, /10:00: 600 anomalies/);
  const requestsBefore = countRequests;

  counts = { count: 600, high: 100, medium: 0, low: 500 };
  await addLiveAnomaly(low(0));

  assert.equal(countRequests, requestsBefore + 1);
  assert.equal(page.dayTotal.textContent, "600");
  const hours = page.dayBars.innerHTML.split("<li").slice(1);
  assert.match(
    hours[10],
    /day-seg low" style="height: [\d.]+%".*day-seg high" style="height: [\d.]+%"/,
  );
  const high = Number(hours[10].match(/high" style="height: ([\d.]+)%/)[1]);
  assert.ok(Math.abs(high - (100 / 600) * 100) < 1e-9);
  assert.match(
    hours[10],
    /title="10:00: 600 anomalies \(100 high, 0 medium, 500 low\)"/,
  );
});

// The day's split above the bars as text, e.g. "2 high, 0 medium, 1 low".
const shownSplit = () =>
  [...page.daySplit.innerHTML.matchAll(/class="pill (\w+)"[^>]*>(\d+) \1</g)]
    .map(([, severity, count]) => `${count} ${severity}`)
    .join(", ");

// A start page on today whose list holds list, and whose hour counts are
// answered from counts ({ hour: { count, high, medium, low } }), which a
// test may change; hours not in counts have none.
async function openBusyToday(t, list, counts) {
  fakePage();
  t.mock.method(globalThis, "setInterval", () => 0);
  globalThis.fetch = async (url) => {
    const path = new URL(url, "http://localhost").pathname;
    if (path === "/api/anomalies") return jsonResponse(list);
    if (path === "/api/anomalies/hourly-counts") {
      return jsonResponse(
        Array.from({ length: 24 }, (_, hour) => ({
          hour,
          ...(counts[hour] ?? { count: 0, high: 0, medium: 0, low: 0 }),
        })),
      );
    }
    return jsonResponse({ available: false });
  };
  await initDayOverview();
  page.dayToday.click();
  await settle();
}

test("on a day longer than the list, the split above the bars sums its hours' counts", async (t) => {
  // Arrange: 1200 anomalies, 1000 at 10:xx and 200 at 09:xx. The 500
  // listed, the newest, are all high.
  const counts = {
    9: { count: 200, high: 0, medium: 100, low: 100 },
    10: { count: 1000, high: 500, medium: 250, low: 250 },
  };

  // Act
  await openBusyToday(t, liveList(), counts);

  // Assert: the split covers all 1200, not only the 500 listed.
  assert.equal(page.dayTotal.textContent, "1200");
  assert.equal(shownSplit(), "500 high, 350 medium, 350 low");
  assert.match(page.daySplit.innerHTML, /<span class="pill high" title="/);
  assert.equal(
    page.dayNote.textContent,
    `The list shows the newest ${DAY_LIMIT}.`,
  );
});

test("a day longer than the list shows no split when its hours' counts lack severities", async (t) => {
  // Arrange: the counts give only each hour's count, as earlier versions did.
  const counts = { 10: { count: 600 } };

  // Act
  await openBusyToday(t, liveList(), counts);

  // Assert
  assert.equal(page.dayTotal.textContent, "600");
  assert.equal(page.daySplit.innerHTML, "");
});

test("a day longer than the list shows no split when its hours' severities do not add up to its total", async (t) => {
  // Arrange: 10:xx counts 1000, but its severities only 700.
  const counts = { 10: { count: 1000, high: 500, medium: 100, low: 100 } };

  // Act
  await openBusyToday(t, liveList(), counts);

  // Assert
  assert.equal(page.dayTotal.textContent, "1000");
  assert.equal(page.daySplit.innerHTML, "");
});

test("a day the list holds whole keeps the split of its listed anomalies", async (t) => {
  // Arrange: 3 high, 2 medium and 1 low anomaly. The day asks for no
  // hour counts, so the all-low answer to one must not be used.
  const list = [1, 1, 1, 0.8, 0.8, 0.6].map((score, i) => ({
    ...liveAt(i),
    score,
  }));
  const counts = { 10: { count: 6, high: 0, medium: 0, low: 6 } };

  // Act
  await openBusyToday(t, list, counts);

  // Assert
  assert.equal(page.dayTotal.textContent, "6");
  assert.equal(shownSplit(), "3 high, 2 medium, 1 low");
  assert.equal(page.daySplit.innerHTML, splitHtml(severityCounts(list)));
});

test("a busy day's split follows live anomalies and a refresh of its counts", async (t) => {
  // Arrange: 500 low anomalies listed at 10:xx, which counts 600, all low.
  const low = (i) => ({ ...liveAt(i), score: 0.1 });
  const counts = { 10: { count: 600, high: 0, medium: 0, low: 600 } };
  await openBusyToday(
    t,
    Array.from({ length: DAY_LIMIT }, (_, i) => low(i)),
    counts,
  );
  assert.equal(shownSplit(), "0 high, 0 medium, 600 low");

  // Act: a new high anomaly at 11:xx, which the counts already include.
  counts[11] = { count: 1, high: 1, medium: 0, low: 0 };
  const refreshing = addLiveAnomaly({ ...liveAt(DAY_LIMIT, 11), score: 1 });

  // Assert: the known minimum raises the split at once, as the bars.
  assert.equal(page.dayTotal.textContent, "601");
  assert.equal(shownSplit(), "1 high, 0 medium, 600 low");
  await refreshing;
  assert.equal(shownSplit(), "1 high, 0 medium, 600 low");

  // Act: a refresh keeps the counts but says 100 of 10:xx are high.
  counts[10] = { count: 600, high: 100, medium: 0, low: 500 };
  await addLiveAnomaly(low(0));

  // Assert
  assert.equal(page.dayTotal.textContent, "601");
  assert.equal(shownSplit(), "101 high, 0 medium, 500 low");
  assert.match(
    page.dayBars.innerHTML,
    /title="10:00: 600 anomalies \(100 high, 0 medium, 500 low\)"/,
  );
});

test("A day that one request lists whole asks for no hour totals", async (t) => {
  // 30 anomalies: the list holds them all, so there are no totals to add.
  fakePage();
  t.mock.method(globalThis, "setInterval", () => 0);
  const requested = [];
  globalThis.fetch = async (url) => {
    requested.push(url);
    const path = new URL(url, "http://localhost").pathname;
    const answers = {
      "/api/anomalies": Array.from({ length: 30 }, (_, i) => at(i)),
      "/api/day-summary": { available: false },
    };
    return path in answers
      ? new Response(JSON.stringify(answers[path]))
      : new Response("", { status: 404 });
  };

  await initDayOverview();

  assert.equal(
    requested.some((url) => url.includes("/hourly-counts?")),
    false,
  );
  assert.equal(page.dayTotal.textContent, "30");
  assert.match(
    page.anomalyList.innerHTML,
    /<span class="hour-count">30 anomalies<\/span>/,
  );
  assert.equal(page.anomalyError.hidden, true);
});

function liveAt(i, hour = 10) {
  return {
    ...at(i),
    detected_at: new Date(
      hourStart(stockholmDate(), hour).getTime() + i * 5000,
    ).toISOString(),
  };
}

function hourlyTotals(total, nextHour = 0) {
  return Array.from({ length: 24 }, (_, hour) => ({
    hour,
    count: hour === 10 ? total : hour === 11 ? nextHour : 0,
  }));
}

function jsonResponse(value) {
  return new Response(JSON.stringify(value));
}

function liveList(length = DAY_LIMIT) {
  return Array.from({ length }, (_, i) => liveAt(i));
}

test("A live anomaly already included in totals is not counted twice", async (t) => {
  fakePage();
  t.mock.method(globalThis, "setInterval", () => 0);

  const requested = [];

  globalThis.fetch = async (url) => {
    const path = new URL(url, "http://localhost").pathname;
    requested.push(path);

    if (path === "/api/anomalies") {
      return jsonResponse(liveList());
    }

    if (path === "/api/anomalies/hourly-counts") {
      return jsonResponse(hourlyTotals(501));
    }

    return jsonResponse({ available: false });
  };

  await initDayOverview();

  assert.equal(page.dayTotal.textContent, "501");

  const refreshing = addLiveAnomaly(liveAt(500));

  // The immediate count must already be correct.
  assert.equal(page.dayTotal.textContent, "501");

  await refreshing;

  assert.equal(page.dayTotal.textContent, "501");
  assert.match(page.dayBars.innerHTML, /10:00: 501 anomalies/);
  assert.match(
    page.anomalyList.innerHTML,
    /<span class="hour-count">501 anomalies<\/span>/,
  );

  assert.equal(requested.includes("/api/anomalies/count"), false);
});

test("A genuinely new anomaly raises the known minimum immediately", async (t) => {
  fakePage();
  t.mock.method(globalThis, "setInterval", () => 0);

  let total = 500;

  globalThis.fetch = async (url) => {
    const path = new URL(url, "http://localhost").pathname;

    if (path === "/api/anomalies") {
      return jsonResponse(liveList());
    }

    if (path === "/api/anomalies/hourly-counts") {
      return jsonResponse(hourlyTotals(total));
    }

    return jsonResponse({ available: false });
  };

  await initDayOverview();

  total = 501;

  const refreshing = addLiveAnomaly(liveAt(500));

  // No need to wait for the API when 501 anomalies are already known.
  assert.equal(page.dayTotal.textContent, "501");
  assert.match(page.dayBars.innerHTML, /10:00: 501 anomalies/);

  await refreshing;

  // A repeated WebSocket message must not duplicate the anomaly.
  await addLiveAnomaly(liveAt(500));

  assert.equal(page.dayTotal.textContent, "501");
  assert.match(
    page.anomalyList.innerHTML,
    /<span class="hour-count">501 anomalies<\/span>/,
  );
});

test("An anomaly in a previously empty hour raises the day's known minimum", async (t) => {
  fakePage();
  t.mock.method(globalThis, "setInterval", () => 0);

  let nextHour = 0;

  globalThis.fetch = async (url) => {
    const path = new URL(url, "http://localhost").pathname;

    if (path === "/api/anomalies") {
      return jsonResponse(liveList());
    }

    if (path === "/api/anomalies/hourly-counts") {
      return jsonResponse(hourlyTotals(800, nextHour));
    }

    return jsonResponse({ available: false });
  };

  await initDayOverview();

  assert.equal(page.dayTotal.textContent, "800");

  nextHour = 1;

  const refreshing = addLiveAnomaly(liveAt(500, 11));

  // The new hour contributes to the minimum even though the day's
  // loaded list contains fewer anomalies than the aggregate count.
  assert.equal(page.dayTotal.textContent, "801");
  assert.match(page.dayBars.innerHTML, /11:00: 1 anomaly/);

  await refreshing;

  assert.equal(page.dayTotal.textContent, "801");
});

test("A failed totals refresh retains the known minimum", async (t) => {
  fakePage();
  t.mock.method(globalThis, "setInterval", () => 0);
  t.mock.method(console, "warn", () => {});

  let fail = false;

  globalThis.fetch = async (url) => {
    const path = new URL(url, "http://localhost").pathname;

    if (path === "/api/anomalies") {
      return jsonResponse(liveList());
    }

    if (path === "/api/anomalies/hourly-counts") {
      return fail
        ? new Response("", { status: 503 })
        : jsonResponse(hourlyTotals(500));
    }

    return jsonResponse({ available: false });
  };

  await initDayOverview();

  fail = true;

  await addLiveAnomaly(liveAt(500));

  assert.equal(page.dayTotal.textContent, "501");
  assert.match(page.dayBars.innerHTML, /10:00: 501 anomalies/);
  assert.match(
    page.anomalyList.innerHTML,
    /<span class="hour-count">501 anomalies<\/span>/,
  );
});

test("Live anomalies received during a day load are retained", async (t) => {
  fakePage();
  t.mock.method(globalThis, "setInterval", () => 0);

  let resolveList;

  globalThis.fetch = async (url) => {
    const path = new URL(url, "http://localhost").pathname;

    if (path === "/api/anomalies") {
      return new Promise((resolve) => {
        resolveList = resolve;
      });
    }

    if (path === "/api/anomalies/hourly-counts") {
      return jsonResponse(hourlyTotals(501));
    }

    return jsonResponse({ available: false });
  };

  const loading = initDayOverview();

  addLiveAnomaly(liveAt(500));
  addLiveAnomaly(liveAt(500));

  resolveList(jsonResponse(liveList()));

  await loading;

  assert.equal(page.dayTotal.textContent, "501");
  assert.match(
    page.anomalyList.innerHTML,
    /<span class="hour-count">501 anomalies<\/span>/,
  );
});

test("Rapid live updates refresh totals without overlapping requests", async (t) => {
  fakePage();
  t.mock.method(globalThis, "setInterval", () => 0);

  let calls = 0;
  let resolveCounts;

  globalThis.fetch = async (url) => {
    const path = new URL(url, "http://localhost").pathname;

    if (path === "/api/anomalies") {
      return jsonResponse(liveList());
    }

    if (path === "/api/anomalies/hourly-counts") {
      calls += 1;

      if (calls === 2) {
        return new Promise((resolve) => {
          resolveCounts = resolve;
        });
      }

      return jsonResponse(hourlyTotals(calls === 1 ? 500 : 503));
    }

    return jsonResponse({ available: false });
  };

  await initDayOverview();

  const first = addLiveAnomaly(liveAt(500));
  const second = addLiveAnomaly(liveAt(501));
  const third = addLiveAnomaly(liveAt(502));

  assert.equal(calls, 2);
  assert.equal(page.dayTotal.textContent, "503");

  resolveCounts(jsonResponse(hourlyTotals(501)));

  await Promise.all([first, second, third]);

  assert.equal(calls, 3);
  assert.equal(page.dayTotal.textContent, "503");
  assert.match(page.dayBars.innerHTML, /10:00: 503 anomalies/);
});

test("A stale count refresh cannot overwrite a reloaded day", async (t) => {
  fakePage();
  t.mock.method(globalThis, "setInterval", () => 0);

  let calls = 0;
  let resolveCounts;

  globalThis.fetch = async (url) => {
    const path = new URL(url, "http://localhost").pathname;

    if (path === "/api/anomalies") {
      return jsonResponse(liveList());
    }

    if (path === "/api/anomalies/hourly-counts") {
      calls += 1;

      if (calls === 2) {
        return new Promise((resolve) => {
          resolveCounts = resolve;
        });
      }

      return jsonResponse(hourlyTotals(calls === 1 ? 500 : 600));
    }

    return jsonResponse({ available: false });
  };

  await initDayOverview();

  const refreshing = addLiveAnomaly(liveAt(500));

  await loadDay();

  assert.equal(page.dayTotal.textContent, "600");

  resolveCounts(jsonResponse(hourlyTotals(501)));

  await refreshing;

  assert.equal(page.dayTotal.textContent, "600");
  assert.match(page.dayBars.innerHTML, /10:00: 600 anomalies/);
});

test("Live updates on a non-truncated day need no count request", async (t) => {
  fakePage();
  t.mock.method(globalThis, "setInterval", () => 0);

  const requested = [];

  globalThis.fetch = async (url) => {
    const path = new URL(url, "http://localhost").pathname;
    requested.push(path);

    if (path === "/api/anomalies") {
      return jsonResponse(liveList(30));
    }

    return jsonResponse({ available: false });
  };

  await initDayOverview();

  await addLiveAnomaly(liveAt(30));
  await addLiveAnomaly(liveAt(30));

  assert.equal(page.dayTotal.textContent, "31");
  assert.match(page.dayBars.innerHTML, /10:00: 31 anomalies/);
  assert.equal(
    requested.includes("/api/anomalies/hourly-counts"),
    false,
  );
});

test("A partially listed hour reconciles its count with the database", async (t) => {
  fakePage();
  t.mock.method(globalThis, "setInterval", () => 0);

  let total = 800;

  globalThis.fetch = async (url) => {
    const path = new URL(url, "http://localhost").pathname;

    if (path === "/api/anomalies") {
      return jsonResponse(liveList());
    }

    if (path === "/api/anomalies/hourly-counts") {
      return jsonResponse(hourlyTotals(total));
    }

    return jsonResponse({ available: false });
  };

  await initDayOverview();

  total = 801;
  const refreshing = addLiveAnomaly(liveAt(500));

  // The list alone cannot establish whether the new anomaly
  // was already included in the previously fetched total.
  assert.equal(page.dayTotal.textContent, "800");

  await refreshing;

  assert.equal(page.dayTotal.textContent, "801");
  assert.match(page.dayBars.innerHTML, /10:00: 801 anomalies/);
  assert.match(
    page.anomalyList.innerHTML,
    /<span class="hour-count">501 of 801 anomalies<\/span>/,
  );
});

// A click on the bar of hour in #dayBars.
const barClick = (hour) => ({
  target: { closest: () => ({ dataset: { hour: String(hour) } }) },
});

test("The Event log link follows the start page's day and selected hour", async (t) => {
  fakePage();
  t.mock.method(globalThis, "setInterval", () => 0);
  globalThis.fetch = async (url) => {
    const path = new URL(url, "http://localhost").pathname;
    const answers = {
      "/api/anomalies": Array.from({ length: 30 }, (_, i) => at(i)),
      "/api/day-summary": { available: false },
    };
    return path in answers
      ? new Response(JSON.stringify(answers[path]))
      : new Response("", { status: 404 });
  };
  await initDayOverview();
  const yesterday = addDays(stockholmDate(), -1);

  // Today, no hour selected: the whole day.
  assert.deepEqual(shownDayFilters(), { date: stockholmDate() });

  // "← Previous day", then the bar of 10:00.
  page.dayPrev.click();
  await loadDay();
  assert.deepEqual(shownDayFilters(), { date: yesterday });
  page.dayBars.click(barClick(10));
  assert.deepEqual(shownDayFilters(), {
    date: yesterday,
    start_time: "10:00",
    end_time: "10:59",
  });

  // "Show all hours" goes back to the whole day.
  page.dayHourClear.click();
  assert.deepEqual(shownDayFilters(), { date: yesterday });
});

// A fake API for reloading a failed day. Each /anomalies request gets mode's answer: "ok"
// lists 30 anomalies, "fail" answers 503 and "hold" waits for release().
function fakeDayApi() {
  const api = {
    mode: "ok",
    requests: 0,
    held: [],
    release(list = liveList(30)) {
      api.held.shift()(jsonResponse(list));
    },
  };
  globalThis.fetch = async (url) => {
    const path = new URL(url, "http://localhost").pathname;
    if (path !== "/api/anomalies") return jsonResponse({ available: false });
    api.requests += 1;
    if (api.mode === "fail") return new Response("", { status: 503 });
    if (api.mode === "hold")
      return new Promise((resolve) => api.held.push(resolve));
    return jsonResponse(liveList(30));
  };
  return api;
}

// Lets a load started by a click finish.
const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

// The start page on today with its 30 anomalies loaded. Earlier tests
// may have left the page on another day.
async function openToday(t) {
  fakePage();
  let tick = null;
  t.mock.method(globalThis, "setInterval", (fn) => {
    tick = fn;
    return 0;
  });
  t.mock.method(console, "warn", () => {});
  const api = fakeDayApi();
  await initDayOverview();
  page.dayToday.click();
  await settle();
  assert.equal(page.dayTotal.textContent, "30");
  return { api, tick: () => tick() };
}

// Today's load has failed: "Could not load anomalies." is shown.
async function failToday(api) {
  api.mode = "fail";
  await loadDay();
  assert.equal(page.anomalyError.hidden, false);
}

test("Another day shows no numbers of the day left while it loads", async (t) => {
  // Arrange
  const { api } = await openToday(t);
  api.mode = "hold";

  // Act: "‹ Previous", whose answer has not come yet.
  page.dayPrev.click();

  // Assert: no total, split or bars of today, and the section is busy.
  assert.equal(page.dayTotal.textContent, "–");
  assert.equal(page.daySplit.innerHTML, "");
  assert.doesNotMatch(page.dayBars.innerHTML, /day-bar|day-seg/);
  assert.match(page.dayBars.innerHTML, /no-anomalies/);
  assert.equal(page.dayOverview.getAttribute("aria-busy"), "true");

  // The answer fills the day and the section is no longer busy.
  api.release(liveList(12));
  await settle();
  assert.equal(page.dayTotal.textContent, "12");
  assert.match(page.dayBars.innerHTML, /class="day-bar"/);
  assert.equal(page.dayOverview.getAttribute("aria-busy"), "false");
});

test("A failed day load shows – and no bars instead of 0 anomalies", async (t) => {
  // Arrange
  const { api } = await openToday(t);
  api.mode = "fail";

  // Act
  page.dayPrev.click();
  await settle();

  // Assert
  assert.equal(page.dayTotal.textContent, "–");
  assert.equal(page.daySplit.innerHTML, "");
  assert.equal(page.dayBars.innerHTML, "");
  assert.equal(page.anomalyError.hidden, false);
  assert.equal(page.emptyState.hidden, true);
  assert.equal(page.seeAllEventsLink.hidden, true);
  assert.equal(page.dayOverview.getAttribute("aria-busy"), "false");
  // A past day: Next and Today lead to today as usual.
  assert.equal(page.dayNext.disabled, false);
  assert.equal(page.dayToday.disabled, false);
});

test("Choosing a failed today again with Today loads it", async (t) => {
  // Arrange
  const { api } = await openToday(t);
  await failToday(api);
  // Today and Next stay usable on a failed today.
  assert.equal(page.dayToday.disabled, false);
  assert.equal(page.dayNext.disabled, false);
  api.mode = "ok";
  const before = api.requests;

  // Act
  page.dayToday.click();
  await settle();

  // Assert
  assert.equal(api.requests, before + 1);
  assert.equal(page.dayTotal.textContent, "30");
  assert.equal(page.anomalyError.hidden, true);
  assert.equal(page.dayToday.disabled, true);
  assert.equal(page.dayNext.disabled, true);

  // A loaded day chosen again is not loaded again.
  page.dayToday.click();
  await settle();
  assert.equal(api.requests, before + 1);
});

test("Next on a failed today loads today, not tomorrow", async (t) => {
  // Arrange
  const { api } = await openToday(t);
  await failToday(api);
  api.mode = "ok";
  const today = page.dayDate.textContent;

  // Act
  page.dayNext.click();
  await settle();

  // Assert
  assert.equal(page.dayDate.textContent, today);
  assert.equal(page.dayTotal.textContent, "30");
  assert.equal(page.anomalyError.hidden, true);
  assert.deepEqual(shownDayFilters(), { date: stockholmDate() });
});

test("A push after a failed load loads the day again and keeps the push", async (t) => {
  // Arrange
  const { api } = await openToday(t);
  await failToday(api);
  api.mode = "hold";
  const before = api.requests;

  // Act: two pushes for today; the first starts the reload.
  const reloading = addLiveAnomaly(liveAt(30));
  addLiveAnomaly(liveAt(31));
  api.release(liveList(30));
  await reloading;

  // Assert: one reload, and both pushes are listed with the day.
  assert.equal(api.requests, before + 1);
  assert.equal(page.dayTotal.textContent, "32");
  assert.match(
    page.anomalyList.innerHTML,
    /<span class="hour-count">32 anomalies<\/span>/,
  );
  assert.equal(page.anomalyError.hidden, true);
});

test("A push for another day after a failed load loads nothing", async (t) => {
  // Arrange
  const { api } = await openToday(t);
  await failToday(api);
  const before = api.requests;

  // Act: an anomaly of 27 November, not the shown day.
  await addLiveAnomaly(at(0));

  // Assert
  assert.equal(api.requests, before);
  assert.equal(page.anomalyError.hidden, false);
});

test("The minute timer quietly loads a failed day again", async (t) => {
  // Arrange
  const { api, tick } = await openToday(t);
  await failToday(api);
  api.mode = "hold";

  // Act
  tick();

  // Assert: the error stays until the answer comes, then the day shows.
  assert.equal(page.anomalyError.hidden, false);
  assert.equal(page.dayTotal.textContent, "–");
  api.release();
  await settle();
  assert.equal(page.anomalyError.hidden, true);
  assert.equal(page.dayTotal.textContent, "30");

  // A loaded day is not loaded again by the timer.
  const before = api.requests;
  tick();
  await settle();
  assert.equal(api.requests, before);
});

test("A reconnect still loads a failed day again", async (t) => {
  // Arrange
  const { api } = await openToday(t);
  await failToday(api);
  api.mode = "ok";

  // Act: the feed's reconnect callback in js/main.js.
  await loadDay();

  // Assert
  assert.equal(page.dayTotal.textContent, "30");
  assert.equal(page.anomalyError.hidden, true);
  assert.equal(page.dayOverview.getAttribute("aria-busy"), "false");
});

// The day before today has no anomalies: "No anomalies on this day." is
// shown.
async function openEmptyYesterday(api) {
  api.mode = "hold";
  page.dayPrev.click();
  api.release([]);
  await settle();
  assert.equal(page.emptyState.hidden, false);
}

test("An empty day's empty state is hidden while the next day loads", async (t) => {
  // Arrange
  const { api } = await openToday(t);
  await openEmptyYesterday(api);

  // Act: "‹ Previous", whose answer has not come yet.
  page.dayPrev.click();

  // Assert: the new day is not said to be empty before its answer.
  assert.equal(page.emptyState.hidden, true);
  assert.equal(page.anomalyList.innerHTML, "");
  assert.equal(page.dayOverview.getAttribute("aria-busy"), "true");

  // The day's anomalies arrive and the empty state stays hidden.
  api.release(liveList(12));
  await settle();
  assert.equal(page.emptyState.hidden, true);
  assert.equal(page.dayTotal.textContent, "12");
});

test("A day that loads with no anomalies still shows the empty state", async (t) => {
  // Arrange
  const { api } = await openToday(t);
  await openEmptyYesterday(api);
  page.dayPrev.click();
  assert.equal(page.emptyState.hidden, true);

  // Act: the day's answer has no anomalies.
  api.release([]);
  await settle();

  // Assert
  assert.equal(page.emptyState.hidden, false);
  assert.equal(page.dayTotal.textContent, "0");
  assert.equal(page.anomalyError.hidden, true);
});

test("A failed load after an empty day shows only the error", async (t) => {
  // Arrange
  const { api } = await openToday(t);
  await openEmptyYesterday(api);
  api.mode = "fail";

  // Act
  page.dayPrev.click();
  await settle();

  // Assert
  assert.equal(page.anomalyError.hidden, false);
  assert.equal(page.emptyState.hidden, true);
});

test("Show all hours while a new day loads does not say it is empty", async (t) => {
  // Arrange: the bar of 10:00 is selected on today, then "‹ Previous",
  // whose answer has not come yet.
  const { api } = await openToday(t);
  page.dayBars.click(barClick(10));
  assert.equal(page.dayHourFilter.hidden, false);
  api.mode = "hold";
  page.dayPrev.click();

  // Assert: the old day's hour filter is not shown under the new day.
  assert.equal(page.dayHourFilter.hidden, true);

  // Act: "Show all hours" before the answer.
  page.dayHourClear.click();

  // Assert
  assert.equal(page.emptyState.hidden, true);
  assert.equal(page.dayOverview.getAttribute("aria-busy"), "true");

  // An empty answer then shows the empty state.
  api.release([]);
  await settle();
  assert.equal(page.emptyState.hidden, false);
});
