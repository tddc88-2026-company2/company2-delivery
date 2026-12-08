import { test } from "node:test";
import assert from "node:assert/strict";
import {
  addDays,
  dayBounds,
  dayHeading,
  dayListHtml,
  dayLogFilters,
  dayQuery,
  followedDay,
  groupByHour,
  hourBounds,
  hourStart,
  hourAxisHtml,
  hourBarLabel,
  hourBarsHtml,
  hourCounts,
  hourCountText,
  hourFilterText,
  hourIsIncomplete,
  hourStacks,
  isHourOpen,
  isOnDay,
  minuteBounds,
  OPEN_HOURS,
  severityCounts,
  severityShares,
  splitHtml,
  stockholmDate,
  stockholmHour,
  stockholmMidnight,
  summedSeverityCounts,
  visibleGroups,
} from "../js/day-view.js";

// An anomaly detected at a UTC time with a score (1 high, 0.8 medium,
// 0.6 low, as severityLabel in format.js).
const at = (detectedAt, score = 1, id = detectedAt) => ({
  anomaly_id: id,
  anomaly_type: "significant_dwell_time",
  object_type: "human",
  observed_value: 40,
  score,
  detected_at: detectedAt,
  camera_name: "Camera 1",
  location: "Entrance",
});

test("A Stockholm day starts at 23:00 UTC in winter", () => {
  assert.equal(
    stockholmMidnight("2026-11-20").toISOString(),
    "2026-11-19T23:00:00.000Z",
  );
});

test("A Stockholm day starts at 22:00 UTC in summer", () => {
  assert.equal(
    stockholmMidnight("2026-07-01").toISOString(),
    "2026-06-30T22:00:00.000Z",
  );
});

test("The days summer time starts and ends begin at the right moment", () => {
  // Clocks go forward on 29 March and back on 25 October 2026, at night.
  assert.equal(
    stockholmMidnight("2026-03-29").toISOString(),
    "2026-03-28T23:00:00.000Z",
  );
  assert.equal(
    stockholmMidnight("2026-10-25").toISOString(),
    "2026-10-24T22:00:00.000Z",
  );
});

test("Day bounds cover the whole day, also when it is 23 or 25 hours", () => {
  assert.deepEqual(dayBounds("2026-11-20"), {
    start: "2026-11-19T23:00:00.000Z",
    end: "2026-11-20T22:59:59.999Z",
  });
  // 29 March has 23 hours, 25 October 25.
  assert.deepEqual(dayBounds("2026-03-29"), {
    start: "2026-03-28T23:00:00.000Z",
    end: "2026-03-29T21:59:59.999Z",
  });
  assert.deepEqual(dayBounds("2026-10-25"), {
    start: "2026-10-24T22:00:00.000Z",
    end: "2026-10-25T22:59:59.999Z",
  });
});

test("The day query asks for the day's anomalies with the limit", () => {
  const query = dayQuery("2026-11-20", 500);
  assert.equal(query.get("start_time"), "2026-11-19T23:00:00.000Z");
  assert.equal(query.get("end_time"), "2026-11-20T22:59:59.999Z");
  assert.equal(query.get("limit"), "500");
});

test("Moments are dated and timed in Stockholm, not UTC", () => {
  const lateEvening = new Date("2026-11-20T23:30:00Z");
  assert.equal(stockholmDate(lateEvening), "2026-11-21");
  assert.equal(stockholmHour(lateEvening), 0);
  assert.equal(stockholmHour(new Date("2026-07-01T14:05:00Z")), 16);
});

test("Adding days crosses months and years", () => {
  assert.equal(addDays("2026-11-30", 1), "2026-12-01");
  assert.equal(addDays("2027-01-01", -1), "2026-12-31");
  assert.equal(addDays("2026-03-29", 1), "2026-03-30");
});

test("The heading names the weekday and the date", () => {
  assert.deepEqual(dayHeading("2026-11-20"), {
    weekday: "Friday",
    day: "20 Nov",
  });
});

test("An anomaly belongs to the Stockholm day it was detected on", () => {
  assert.equal(isOnDay(at("2026-11-20T22:59:00Z"), "2026-11-20"), true);
  assert.equal(isOnDay(at("2026-11-20T23:00:00Z"), "2026-11-20"), false);
});

test("The counts split the day's anomalies by severity", () => {
  const counts = severityCounts([
    at("2026-11-20T15:00:00Z", 1),
    at("2026-11-20T15:01:00Z", 1),
    at("2026-11-20T15:02:00Z", 0.8),
    at("2026-11-20T15:03:00Z", 0.6),
  ]);
  assert.deepEqual(counts, { total: 4, high: 2, medium: 1, low: 1 });
});

test("a day's split sums its hours' counts per severity", () => {
  // Arrange
  const totals = {
    total: 1200,
    hours: [
      { hour: 9, total: 200, high: 0, medium: 100, low: 100 },
      { hour: 10, total: 1000, high: 500, medium: 250, low: 250 },
      { hour: 11, total: 0, high: 0, medium: 0, low: 0 },
    ],
  };

  // Act
  const counts = summedSeverityCounts(totals);

  // Assert
  assert.deepEqual(counts, { total: 1200, high: 500, medium: 350, low: 350 });
});

test("a day's split is unknown when its hours' counts lack severities or miss some", () => {
  // Arrange
  const missing = { total: 600, hours: [{ hour: 10, total: 600 }] };
  const partial = {
    total: 1000,
    hours: [{ hour: 10, total: 1000, high: 500, medium: 100, low: 100 }],
  };
  const empty = {
    total: 0,
    hours: [{ hour: 10, total: 0, high: 0, medium: 0, low: 0 }],
  };

  // Act
  const results = [missing, partial, empty].map(summedSeverityCounts);

  // Assert
  assert.deepEqual(results, [null, null, null]);
});

test("Each Stockholm hour gets its own count per severity", () => {
  const stacks = hourStacks([
    at("2026-11-20T15:10:00Z", 1),
    at("2026-11-20T15:50:00Z", 0.6),
    at("2026-11-20T07:00:00Z", 0.8),
  ]);
  assert.equal(stacks.length, 24);
  assert.deepEqual(stacks[16], {
    hour: 16,
    total: 2,
    high: 1,
    medium: 0,
    low: 1,
  });
  assert.equal(stacks[8].medium, 1);
  assert.equal(stacks[0].total, 0);
});

test("Hour groups are newest first, and so are the anomalies in each", () => {
  const groups = groupByHour([
    at("2026-11-20T07:10:00Z", 1, "a"),
    at("2026-11-20T15:20:00Z", 1, "b"),
    at("2026-11-20T15:40:00Z", 1, "c"),
  ]);
  assert.deepEqual(
    groups.map((g) => [g.hour, g.anomalies.map((a) => a.anomaly_id)]),
    [
      [16, ["c", "b"]],
      [8, ["a"]],
    ],
  );
});

test("Only the newest hour is open until the user opens or folds one", () => {
  assert.equal(OPEN_HOURS, 1);
  assert.equal(isHourOpen(0, 16), true);
  assert.equal(isHourOpen(1, 15), false);
  assert.equal(isHourOpen(2, 13), false);
  const toggled = new Map([
    [16, false],
    [13, true],
  ]);
  assert.equal(isHourOpen(0, 16, toggled), false);
  assert.equal(isHourOpen(2, 13, toggled), true);
});

test("Open hours list their cards; folded ones show a count and dots", () => {
  const html = dayListHtml(
    groupByHour([
      at("2026-11-20T15:20:00Z", 1, "new"),
      at("2026-11-20T14:20:00Z", 0.8, "mid"),
      at("2026-11-20T08:20:00Z", 0.6, "old"),
    ]),
  );
  const groups = html.split('<section class="hour-group');
  assert.match(groups[1], /^ open" data-hour="16"/);
  assert.match(groups[1], /aria-expanded="true"/);
  assert.match(groups[1], /data-anomaly-id="new"/);
  // The hour before the newest is folded too.
  assert.match(groups[2], /^" data-hour="15"/);
  assert.match(groups[2], /aria-expanded="false"/);
  assert.match(groups[3], /^" data-hour="9"/);
  assert.match(groups[3], /aria-expanded="false"/);
  assert.match(groups[3], /1 anomaly</);
  assert.match(groups[3], /<i class="low"><\/i>/);
  assert.match(groups[3], /id="dayHour09" hidden>/);
});

test("An hour heading says how many of the hour's anomalies are listed", () => {
  assert.equal(hourCountText(1), "1 anomaly");
  assert.equal(hourCountText(25), "25 anomalies");
  assert.equal(hourCountText(25, { total: 25 }), "25 anomalies");
  assert.equal(hourCountText(25, { total: 150 }), "25 of 150 anomalies");
  assert.equal(hourCountText(1, { total: 2 }), "1 of 2 anomalies");
  // No total, as when an hour has no bar total, counts what is listed.
  assert.equal(hourCountText(25, { total: undefined }), "25 anomalies");
  // A total below the rows listed, such as after anomalies were removed
  // in between, never counts fewer than the cards shown.
  assert.equal(hourCountText(50, { total: 48 }), "50 anomalies");
  assert.equal(hourCountText(1, { events: true }), "1 event");
  assert.equal(
    hourCountText(50, { total: 600, events: true }),
    "50 of 600 events",
  );
});

test("On a day longer than the list, a heading gives its whole hour as its bar", () => {
  // 09:00 has 17 anomalies, of which the list holds the newest 4; the
  // one at 10:00 is all of that hour.
  const listed = [
    at("2026-11-27T09:10:00Z", 1, "b"),
    ...[0, 1, 2, 3].map((m) => at(`2026-11-27T08:5${m}:00Z`, 1, `a${m}`)),
  ];
  const hours = [
    { hour: 9, total: 17 },
    { hour: 10, total: 1 },
  ];
  const countOf = (html, hour) =>
    html.match(
      new RegExp(
        `data-hour="${hour}"[\\s\\S]*?<span class="hour-count">(.*?)</span>`,
      ),
    )[1];

  const html = dayListHtml(groupByHour(listed), new Map(), hours);

  assert.equal(countOf(html, 9), "4 of 17 anomalies");
  assert.equal(countOf(html, 10), "1 anomaly");
  assert.equal(html.match(/<article /g).length, 5);
  // Without the totals, the heading counts the listed anomalies.
  assert.equal(countOf(dayListHtml(groupByHour(listed)), 9), "4 anomalies");
});

test("A new hour opens and the one before it folds unless the user opened it", () => {
  const earlier = [at("2026-11-20T14:20:00Z", 0.8, "mid")];
  const live = [at("2026-11-20T15:20:00Z", 1, "new"), ...earlier];
  const openHours = (html) =>
    [
      ...html.matchAll(/<section class="hour-group open" data-hour="(\d+)"/g),
    ].map((m) => Number(m[1]));

  // Before the live anomaly, 15 is the newest hour and open.
  assert.deepEqual(openHours(dayListHtml(groupByHour(earlier))), [15]);
  // A live anomaly at 16 makes 16 the newest: it opens and 15 folds.
  assert.deepEqual(openHours(dayListHtml(groupByHour(live))), [16]);
  // An hour the user opened stays open.
  assert.deepEqual(
    openHours(dayListHtml(groupByHour(live), new Map([[15, true]]))),
    [16, 15],
  );
});

test("Bars are split by severity and measured against the busiest hour", () => {
  const stacks = hourStacks([
    at("2026-11-20T15:10:00Z", 1),
    at("2026-11-20T15:20:00Z", 0.6),
    at("2026-11-20T09:20:00Z", 0.6),
  ]);
  const html = hourBarsHtml(stacks);
  const hours = html.split("<li");
  assert.equal(hours.length, 25);
  assert.match(
    hours[17],
    /day-seg low" style="height: 50%".*day-seg high" style="height: 50%"/,
  );
  assert.match(
    hours[17],
    /title="16:00: 2 anomalies \(1 high, 0 medium, 1 low\)"/,
  );
  assert.match(
    hours[11],
    /title="10:00: 1 anomaly \(0 high, 0 medium, 1 low\)"/,
  );
  assert.match(hours[1], /class="day-hour no-anomalies"/);
});

test("On today the current hour is marked and later hours faded", () => {
  const html = hourBarsHtml(hourStacks([]), { currentHour: 16 });
  const hours = html.split("<li").slice(1);
  assert.match(hours[15], /class="day-hour no-anomalies"/);
  assert.match(hours[16], /class="day-hour no-anomalies now"/);
  assert.match(hours[17], /class="day-hour no-anomalies later"/);
});

test("With totals only, each bar is one colour", () => {
  const stacks = Array.from({ length: 24 }, (_, hour) => ({
    hour,
    total: hour === 16 ? 600 : 0,
  }));
  const html = hourBarsHtml(stacks);
  assert.match(html, /day-seg all" style="height: 100%"/);
  assert.doesNotMatch(html, /day-seg high/);
  // Without a split, the label gives only the count.
  assert.match(html, /title="16:00: 600 anomalies"/);
  assert.match(
    html,
    /<span class="visually-hidden">16:00: 600 anomalies<\/span>/,
  );
});

// The per-hour counts of /anomalies/hourly-counts, as the start page
// keeps them on a day with more anomalies than one request lists.
const countedHours = (counted) =>
  Array.from({ length: 24 }, (_, hour) => ({
    hour,
    total: 0,
    high: 0,
    medium: 0,
    low: 0,
    ...counted[hour],
  }));

test("an hour of 25% low, 50% medium and 25% high fills its bar so", () => {
  const hour = { hour: 9, total: 4, high: 1, medium: 2, low: 1 };

  assert.deepEqual(severityShares(hour), [
    { severity: "low", percent: 25 },
    { severity: "medium", percent: 50 },
    { severity: "high", percent: 25 },
  ]);
  // The busiest hour's bar is full height, split 25/50/25 from the
  // bottom up.
  const html = hourBarsHtml(countedHours({ 9: hour })).split("<li")[10];
  assert.match(
    html,
    /day-seg low" style="height: 25%".*day-seg medium" style="height: 50%".*day-seg high" style="height: 25%"/,
  );
});

test("a busy day's bars keep the severity split of all the hour's anomalies", () => {
  // 1000 anomalies at 10:xx, half of them high, and 500 at 11:xx. The
  // list holds only the newest 500, but the bars use the counts.
  const stacks = countedHours({
    10: { total: 1000, high: 500, medium: 250, low: 250 },
    11: { total: 500, high: 0, medium: 100, low: 400 },
  });

  const hours = hourBarsHtml(stacks).split("<li").slice(1);

  assert.doesNotMatch(hours.join(""), /day-seg all/);
  // The height still shows the count: 11:xx is half as high as 10:xx.
  assert.match(
    hours[10],
    /day-seg low" style="height: 25%".*day-seg medium" style="height: 25%".*day-seg high" style="height: 50%"/,
  );
  assert.match(
    hours[11],
    /day-seg low" style="height: 40%".*day-seg medium" style="height: 10%"/,
  );
  assert.doesNotMatch(hours[11], /day-seg high/);
  assert.match(
    hours[10],
    /title="10:00: 1000 anomalies \(500 high, 250 medium, 250 low\)"/,
  );
  assert.match(
    hours[11],
    /title="11:00: 500 anomalies \(0 high, 100 medium, 400 low\)"/,
  );
});

test("a bar's title and hidden text name its split when it is known", () => {
  const hour = { hour: 10, total: 1000, high: 500, medium: 250, low: 250 };
  const text = "10:00: 1000 anomalies (500 high, 250 medium, 250 low)";

  assert.equal(hourBarLabel(hour), text);
  const html = hourBarsHtml(countedHours({ 10: hour })).split("<li")[11];
  assert.ok(html.includes(`title="${text}"`));
  assert.ok(html.includes(`<span class="visually-hidden">${text}</span>`));

  // Without counts per severity, or with counts that do not make up the
  // hour's count, only the count is given.
  assert.equal(hourBarLabel({ hour: 10, total: 600 }), "10:00: 600 anomalies");
  assert.equal(
    hourBarLabel({ hour: 10, total: 600, high: 1, medium: 0, low: 0 }),
    "10:00: 600 anomalies",
  );
  // An empty hour has no split to give.
  assert.equal(
    hourBarLabel({ hour: 3, total: 0, high: 0, medium: 0, low: 0 }),
    "03:00: 0 anomalies",
  );
});

test("empty hours and days have no shares and draw no bar", () => {
  assert.deepEqual(severityShares({ hour: 3, total: 0 }), []);
  assert.deepEqual(
    severityShares({ hour: 3, total: 0, high: 0, medium: 0, low: 0 }),
    [],
  );

  for (const stacks of [hourStacks([]), countedHours({})]) {
    const html = hourBarsHtml(stacks);
    assert.doesNotMatch(html, /day-seg|NaN|Infinity|day-bar/);
    assert.equal(html.match(/class="day-hour no-anomalies"/g).length, 24);
  }
});

test("The axis labels every third hour", () => {
  const labels = hourAxisHtml()
    .split("</span>")
    .filter(Boolean)
    .map((s) => s.replace("<span>", ""));
  assert.equal(labels.length, 24);
  assert.deepEqual(labels.filter(Boolean), [
    "00",
    "03",
    "06",
    "09",
    "12",
    "15",
    "18",
    "21",
  ]);
});

test("The split names each severity's count with its meaning", () => {
  const html = splitHtml({ total: 3, high: 2, medium: 0, low: 1 });
  assert.match(html, /<span class="pill high" title="[^"]+">2 high<\/span>/);
  assert.match(html, /<span class="pill medium" title="[^"]+">0 medium/);
  assert.match(html, /<span class="pill low" title="[^"]+">1 low/);
});

test("each severity's title says how far above its threshold it is", () => {
  const html = splitHtml({ total: 0, high: 0, medium: 0, low: 0 });
  const pillTitle = /class="pill (\w+)" title="([^"]+)"/g;
  const titles = {};
  for (const [, severity, title] of html.matchAll(pillTitle)) {
    titles[severity] = title;
  }
  assert.match(titles.high, /^Far above its threshold, by its usual spread/);
  assert.match(titles.medium, /^Clearly above its threshold\./);
  assert.match(titles.low, /^Just above its threshold\./);
  // Events without a measured value get their rule's or type's severity,
  // so a bag left behind is not explained as far above anything.
  for (const title of Object.values(titles)) {
    assert.match(title, /without a measured value .* Flag rule or event type/);
    assert.doesNotMatch(title, /99 out of 100/);
  }
});

test("An hour with anomalies is a button; an empty hour is not", () => {
  const html = hourBarsHtml(hourStacks([at("2026-11-20T15:10:00Z", 1)]));
  const hours = html.split("<li").slice(1);
  assert.match(
    hours[16],
    /<button type="button" class="day-bar" data-hour="16" aria-pressed="false">/,
  );
  assert.doesNotMatch(hours[15], /<button/);
});

test("The selected hour is pressed and the other hours are dimmed", () => {
  const stacks = hourStacks([
    at("2026-11-20T15:10:00Z", 1),
    at("2026-11-20T08:10:00Z", 1),
  ]);
  const hours = hourBarsHtml(stacks, { selectedHour: 16 })
    .split("<li")
    .slice(1);
  assert.match(hours[16], /class="day-hour selected"/);
  assert.match(hours[16], /aria-pressed="true"/);
  assert.match(hours[9], /class="day-hour dimmed"/);
  assert.match(hours[9], /aria-pressed="false"/);
});

test("With an hour selected, only that hour's group is listed", () => {
  const groups = groupByHour([
    at("2026-11-20T15:10:00Z", 1, "a"),
    at("2026-11-20T08:10:00Z", 1, "b"),
  ]);
  assert.equal(visibleGroups(groups).length, 2);
  assert.deepEqual(
    visibleGroups(groups, 9).map((g) => g.hour),
    [9],
  );
  assert.deepEqual(visibleGroups(groups, 3), []);
});

test("An hour the list holds only part of is incomplete", () => {
  // 15:50 Stockholm, then 16:10 and 16:20; the bars count 3 and 2.
  const hours = [
    { hour: 15, total: 3 },
    { hour: 16, total: 2 },
  ];
  const anomalies = [
    at("2026-11-20T15:20:00Z", 1, "a"),
    at("2026-11-20T15:10:00Z", 1, "b"),
    at("2026-11-20T14:50:00Z", 1, "c"),
  ];
  // Partly listed: one of three.
  assert.equal(hourIsIncomplete(anomalies, hours, 15), true);
  // Fully listed.
  assert.equal(hourIsIncomplete(anomalies, hours, 16), false);
  // Not listed at all.
  assert.equal(hourIsIncomplete([], hours, 16), true);
});

test("An hour without a bar, or a day without totals, is complete", () => {
  const anomalies = [at("2026-11-20T15:10:00Z")];
  assert.equal(hourIsIncomplete(anomalies, [{ hour: 16, total: 1 }], 9), false);
  assert.equal(hourIsIncomplete(anomalies, null, 16), false);
  // More listed than counted (a live anomaly before the counts caught up).
  assert.equal(
    hourIsIncomplete(anomalies, [{ hour: 16, total: 0 }], 16),
    false,
  );
});

test("An hour's counts are the listed anomalies and its bar's total", () => {
  const anomalies = [
    at("2026-11-20T15:20:00Z", 1, "a"),
    at("2026-11-20T14:50:00Z", 1, "b"),
  ];
  assert.deepEqual(hourCounts(anomalies, [{ hour: 16, total: 4 }], 16), {
    listed: 1,
    total: 4,
  });
  assert.deepEqual(hourCounts(anomalies, null, 15), {
    listed: 1,
    total: null,
  });
});

test("The hour line names the selected hour", () => {
  assert.equal(hourFilterText(9), "Showing 09:00–09:59");
  // A complete hour, or one without a bar, gets no count.
  assert.equal(
    hourFilterText(14, { listed: 100, total: 100 }),
    "Showing 14:00–14:59",
  );
  assert.equal(
    hourFilterText(14, { listed: 3, total: null }),
    "Showing 14:00–14:59",
  );
});

test("An hour cut short says how many it shows and where the rest are", () => {
  assert.equal(
    hourFilterText(14, { listed: 500, total: 732 }),
    "Showing the newest 500 of 732 at 14:00–14:59. The Event log lists them all.",
  );
});

test("Without a selected hour, the Event log link filters on the shown day", () => {
  assert.deepEqual(dayLogFilters("2026-11-28", null), { date: "2026-11-28" });
  assert.deepEqual(dayLogFilters("2026-11-28"), { date: "2026-11-28" });
});

test("With a selected hour, the Event log link filters on that hour of the day", () => {
  for (const [hour, start, end] of [
    [14, "14:00", "14:59"],
    [7, "07:00", "07:59"],
    // Midnight is an hour, not "no hour".
    [0, "00:00", "00:59"],
    [23, "23:00", "23:59"],
  ]) {
    assert.deepEqual(dayLogFilters("2026-11-28", hour), {
      date: "2026-11-28",
      start_time: start,
      end_time: end,
    });
  }
});

test("An hour whose own anomalies could not be fetched says so", () => {
  assert.equal(
    hourFilterText(14, null, { failed: true }),
    "Could not load all of 14:00–14:59.",
  );
  // The failure wins over earlier counts.
  assert.equal(
    hourFilterText(14, { listed: 500, total: 732 }, { failed: true }),
    "Could not load all of 14:00–14:59.",
  );
});

test("An hour's bounds are Stockholm's hour, in winter and in summer", () => {
  assert.deepEqual(hourBounds("2026-11-20", 16), {
    start: "2026-11-20T15:00:00.000Z",
    end: "2026-11-20T15:59:59.999Z",
  });
  assert.deepEqual(hourBounds("2026-07-01", 0), {
    start: "2026-06-30T22:00:00.000Z",
    end: "2026-06-30T22:59:59.999Z",
  });
  assert.equal(hourBounds("2026-11-20", 23).end, "2026-11-20T22:59:59.999Z");
});

test("The hour summer time skips has no bounds", () => {
  // 29 March 2026: the clocks go from 02:00 to 03:00.
  assert.equal(hourStart("2026-03-29", 2), null);
  assert.equal(hourBounds("2026-03-29", 2), null);
  assert.deepEqual(hourBounds("2026-03-29", 1), {
    start: "2026-03-29T00:00:00.000Z",
    end: "2026-03-29T00:59:59.999Z",
  });
  assert.equal(
    hourStart("2026-03-29", 3).toISOString(),
    "2026-03-29T01:00:00.000Z",
  );
});

test("A minute's bounds are Stockholm's minute, in winter and in summer", () => {
  // The Event log's start and end.
  assert.deepEqual(minuteBounds("2026-11-21", "19:00"), {
    start: "2026-11-21T18:00:00.000Z",
    end: "2026-11-21T18:00:59.999Z",
  });
  assert.deepEqual(minuteBounds("2026-07-01", "00:00"), {
    start: "2026-06-30T22:00:00.000Z",
    end: "2026-06-30T22:00:59.999Z",
  });
  // A day's first and last minute are dayBounds' ends.
  assert.equal(
    minuteBounds("2026-11-20", "00:00").start,
    dayBounds("2026-11-20").start,
  );
  assert.equal(
    minuteBounds("2026-11-20", "23:59").end,
    dayBounds("2026-11-20").end,
  );
});

test("A minute on a summer time night covers what the clock shows", () => {
  // 29 March 2026: 02:30 never happens, so it stands at 03:00, the
  // start just after the jump and the end just before it.
  assert.deepEqual(minuteBounds("2026-03-29", "02:30"), {
    start: "2026-03-29T01:00:00.000Z",
    end: "2026-03-29T00:59:59.999Z",
  });
  // 25 October 2026: 02:30 happens twice, and the minute covers both.
  assert.deepEqual(minuteBounds("2026-10-25", "02:30"), {
    start: "2026-10-25T00:30:00.000Z",
    end: "2026-10-25T01:30:59.999Z",
  });
});

test("When summer time ends, both 02:xx hours are one hour group", () => {
  // 25 October 2026: 02:00–02:59 comes twice, at 00:xx and 01:xx UTC. The
  // backend's hourly counts also count both as hour 2.
  const groups = groupByHour([
    at("2026-10-25T00:30:00Z", 1, "first 02:30"),
    at("2026-10-25T01:30:00Z", 1, "second 02:30"),
  ]);
  assert.deepEqual(
    groups.map((g) => [g.hour, g.anomalies.length]),
    [[2, 2]],
  );
  assert.deepEqual(hourBounds("2026-10-25", 2), {
    start: "2026-10-25T00:00:00.000Z",
    end: "2026-10-25T01:59:59.999Z",
  });
});

test("A page on today moves on after midnight; another day stays", () => {
  assert.equal(
    followedDay("2026-11-20", "2026-11-20", "2026-11-21"),
    "2026-11-21",
  );
  assert.equal(
    followedDay("2026-11-18", "2026-11-20", "2026-11-21"),
    "2026-11-18",
  );
  assert.equal(
    followedDay("2026-11-20", "2026-11-20", "2026-11-20"),
    "2026-11-20",
  );
});
