import { test } from "node:test";
import assert from "node:assert/strict";
import {
  DEFAULT_SORT,
  apiQuery,
  axisTop,
  barListHtml,
  bucketLabel,
  bucketText,
  chips,
  chipsHtml,
  chosenPeriodDays,
  countChange,
  countsText,
  daysBetween,
  defaultState,
  emptyText,
  entryName,
  EVENT_LOG_DETECTED_NOTE,
  eventLogLink,
  eventLogNote,
  eventLogValues,
  eventTypesHtml,
  filterName,
  filterOptions,
  fmtCount,
  fmtRange,
  fmtRate,
  fmtShare,
  hasFilters,
  heatmapHtml,
  histogramHtml,
  histogramPosition,
  isIsoDate,
  leftOutText,
  measureValue,
  nextSort,
  parseThreshold,
  periodFor,
  periodText,
  weekdayOf,
  pointsChange,
  queryFromState,
  rate,
  sliderStep,
  sortEventTypes,
  stateFromQuery,
  thresholdNumber,
  tiles,
  tilesHtml,
  timeText,
  toggledFilter,
  topRows,
  trendHtml,
  trendLegendHtml,
  whatIfCase,
  whatIfMessage,
  whatIfQuery,
  whatIfResult,
  whatIfStart,
  withoutFilter,
  withoutFilters,
  zoneMapHtml,
  NO_ZONE,
} from "../js/statistics-view.js";

const TODAY = "2026-11-23";
const CAMERA = "00000000-0000-0000-0000-0000000000c1";
const OTHER_CAMERA = "00000000-0000-0000-0000-0000000000c2";
const ZONE = "00000000-0000-0000-0000-0000000000f1";
// A space that does not break, as fmtCount writes thousands.
const NBSP = " ";

const state = (values = {}) => ({ ...defaultState(TODAY), ...values });

const totals = (events, anomalies, high = 0, followedUp = 0) => ({
  events,
  anomalies,
  high,
  medium: 0,
  low: anomalies - high,
  followed_up: followedUp,
});

// An answer of GET /statistics with two cameras, a zone, two object
// types and three event types.
const data = (values = {}) => ({
  period: {
    from: "2026-11-17",
    to: "2026-11-23",
    previous_from: "2026-11-10",
    previous_to: "2026-11-16",
    bucket: "day",
  },
  totals: totals(3400, 143, 21, 39),
  previous_totals: totals(3360, 121, 24, 25),
  trend: [],
  heatmap: [],
  cameras: [
    { camera_id: CAMERA, name: "Entrance", events: 1200, anomalies: 143 },
    { camera_id: OTHER_CAMERA, name: null, events: 900, anomalies: 20 },
  ],
  zones: [
    {
      zone_id: ZONE,
      name: "Doorway",
      camera_id: CAMERA,
      camera_name: "Entrance",
      events: 700,
      anomalies: 61,
    },
    {
      zone_id: null,
      name: null,
      camera_id: null,
      camera_name: null,
      events: 400,
      anomalies: 30,
    },
  ],
  object_types: [
    { object_type: "human", events: 2500, anomalies: 98 },
    { object_type: "unknown", events: 90, anomalies: 5 },
  ],
  event_types: [
    {
      event_type_id: 1,
      name: "Loitering",
      events: 1204,
      anomalies: 58,
      high: 6,
      medium: 17,
      low: 35,
      followed_up: 18,
      measurable: true,
    },
    {
      event_type_id: 7,
      name: "Fast movement",
      events: 890,
      anomalies: 44,
      high: 2,
      medium: 9,
      low: 33,
      followed_up: 4,
      measurable: true,
    },
    {
      event_type_id: 2,
      name: "Object left behind",
      events: 25,
      anomalies: 25,
      high: 25,
      medium: 0,
      low: 0,
      followed_up: 18,
      measurable: false,
    },
  ],
  what_if: null,
  ...values,
});

const whatIf = (values = {}) => ({
  unit: "seconds",
  measured: 1204,
  unmeasured: 3,
  flagged: 58,
  min: 2,
  max: 802,
  typical_threshold: 180,
  distribution: [
    { from: 2, to: 202, events: 900 },
    { from: 202, to: 402, events: 200 },
    { from: 402, to: 602, events: 0 },
    { from: 602, to: 802, events: 104 },
  ],
  ...values,
});

// ---------- U3-35-07 and U3-35-09: the period ----------

test("TestU3_35_07_WithoutAPeriodTheLast7DaysAreShown", () => {
  const shown = stateFromQuery("", TODAY);

  assert.equal(shown.from, "2026-11-17");
  assert.equal(shown.to, "2026-11-23");
  assert.equal(shown.measure, "anomalies");
  assert.equal(hasFilters(shown), false);
});

test("TestU3_35_09_EachPeriodButtonEndsToday", () => {
  assert.deepEqual(periodFor(1, TODAY), { from: TODAY, to: TODAY });
  assert.deepEqual(periodFor(7, TODAY), { from: "2026-11-17", to: TODAY });
  assert.deepEqual(periodFor(30, TODAY), { from: "2026-10-25", to: TODAY });
  assert.deepEqual(periodFor(90, TODAY), { from: "2026-08-26", to: TODAY });
});

test("TestU3_35_09_TheButtonOfThePeriodIsChosen", () => {
  assert.equal(chosenPeriodDays(state(), TODAY), 7);
  assert.equal(chosenPeriodDays(state(periodFor(1, TODAY)), TODAY), 1);
  assert.equal(chosenPeriodDays(state(periodFor(90, TODAY)), TODAY), 90);
  // A single earlier day, as after a click on its bar, is no button's.
  assert.equal(
    chosenPeriodDays(state({ from: "2026-11-19", to: "2026-11-19" }), TODAY),
    null,
  );
});

test("TestU3_35_09_ThePeriodIsWrittenWithThePeriodBefore", () => {
  assert.equal(
    periodText(data().period),
    "17 Nov – 23 Nov 2026 compared with 10 Nov – 16 Nov 2026",
  );
  // A period that is not over is compared up to the same time of day.
  assert.equal(
    periodText({ ...data().period, in_progress: true }),
    "17 Nov – 23 Nov 2026 compared with 10 Nov – 16 Nov 2026, up to the same time of day",
  );
  assert.equal(fmtRange("2026-11-19", "2026-11-19"), "19 Nov 2026");
  assert.equal(
    fmtRange("2025-12-30", "2026-01-05"),
    "30 Dec 2025 – 5 Jan 2026",
  );
});

test("Dates are checked and counted", () => {
  assert.equal(isIsoDate("2026-11-17"), true);
  assert.equal(isIsoDate("2026-02-30"), false);
  assert.equal(isIsoDate("17-11-2026"), false);
  assert.equal(isIsoDate(null), false);
  assert.equal(daysBetween("2026-11-17", "2026-11-23"), 6);
  // Across the change to winter time, when a day has 25 hours.
  assert.equal(daysBetween("2026-10-24", "2026-10-26"), 2);
});

// ---------- U3-35-16: the state in the address ----------

test("TestU3_35_16_TheStateRoundTripsThroughTheQuery", () => {
  const shown = state({
    from: "2026-11-01",
    to: "2026-11-20",
    camera: CAMERA,
    zone: ZONE,
    type: 1,
    object: "human",
    weekday: 2,
    hour: 2,
    measure: "rate",
    threshold: 120,
  });

  const query = queryFromState(shown);

  assert.equal(
    query,
    `from=2026-11-01&to=2026-11-20&camera=${CAMERA}&zone=${ZONE}&type=1` +
      "&object=human&weekday=2&hour=2&measure=rate&threshold=120",
  );
  assert.deepEqual(stateFromQuery(`?${query}`, TODAY), shown);
});

test("No zone is kept in the address and sent as outside_zones", () => {
  const shown = state({ zone: NO_ZONE });

  assert.equal(NO_ZONE, "none");
  assert.equal(
    queryFromState(shown),
    "from=2026-11-17&to=2026-11-23&zone=none",
  );
  assert.deepEqual(stateFromQuery("?zone=none", TODAY).zone, NO_ZONE);
  assert.equal(
    apiQuery(shown),
    "from=2026-11-17&to=2026-11-23&outside_zones=true",
  );
  assert.equal(
    whatIfQuery({ ...shown, type: 1 }, 5),
    "from=2026-11-17&to=2026-11-23&event_type_id=1&outside_zones=true&threshold=5",
  );
});

test("A click on No zone sets it as a filter and a second removes it", () => {
  const chosen = toggledFilter(state(), "zone", "none");

  assert.equal(chosen.zone, NO_ZONE);
  assert.deepEqual(chips(chosen, data()), [
    { key: "zone", text: "Zone: No zone" },
  ]);
  assert.equal(filterName("zone", NO_ZONE, data({ zones: [] })), "No zone");
  assert.equal(toggledFilter(chosen, "zone", "none").zone, null);
  const pressed = barListHtml("zone", data().zones, "anomalies", chosen);
  assert.match(pressed, /data-value="none" aria-pressed="true"/);
});

test("TestU3_35_16_ValuesThatAreNotSetAreLeftOut", () => {
  assert.equal(queryFromState(state()), "from=2026-11-17&to=2026-11-23");
});

test("TestU3_35_16_AValueThatIsNotValidIsIgnored", () => {
  const shown = stateFromQuery(
    "?from=2026-11-20&to=2026-11-01&camera=entrance&zone=1&type=one" +
      "&weekday=8&hour=2&measure=money&threshold=120",
    TODAY,
  );

  // Not a period: the last 7 days.
  assert.deepEqual(shown, state());
});

test("TestU3_35_16_APeriodOver90DaysIsIgnored", () => {
  assert.equal(
    stateFromQuery("?from=2026-08-26&to=2026-11-23", TODAY).from,
    "2026-08-26",
  );
  assert.equal(
    stateFromQuery("?from=2026-08-25&to=2026-11-23", TODAY).from,
    "2026-11-17",
  );
});

test("TestU3_35_16_AWeekdayNeedsItsHour", () => {
  const shown = stateFromQuery("?weekday=2", TODAY);

  assert.equal(shown.weekday, null);
  assert.equal(shown.hour, null);
  assert.equal(stateFromQuery("?weekday=7&hour=0", TODAY).hour, 0);
});

test("TestU3_35_27_AThresholdInTheAddressNeedsAnEventType", () => {
  assert.equal(stateFromQuery("?threshold=120", TODAY).threshold, null);
  assert.equal(stateFromQuery("?type=1&threshold=120", TODAY).threshold, 120);
  assert.equal(stateFromQuery("?type=1&threshold=-5", TODAY).threshold, null);
  assert.equal(stateFromQuery("?type=1&threshold=x", TODAY).threshold, null);
});

test("TestU3_35_05_TheApiIsAskedWithThePeriodAndTheFilters", () => {
  const shown = state({
    camera: CAMERA,
    zone: ZONE,
    type: 1,
    object: "unknown",
    weekday: 2,
    hour: 0,
    measure: "rate",
    threshold: 120,
  });

  assert.equal(
    apiQuery(shown),
    `from=2026-11-17&to=2026-11-23&camera_id=${CAMERA}&zone_id=${ZONE}` +
      "&event_type_id=1&object_type=unknown&weekday=2&hour=0",
  );
  assert.equal(apiQuery(state()), "from=2026-11-17&to=2026-11-23");
  assert.equal(
    whatIfQuery(state({ type: 1 }), 0.5),
    "from=2026-11-17&to=2026-11-23&event_type_id=1&threshold=0.5",
  );
});

// ---------- U3-35-13: filters ----------

test("TestU3_35_13_AClickSetsTheFilterAndASecondRemovesIt", () => {
  const chosen = toggledFilter(state(), "camera", CAMERA);

  assert.equal(chosen.camera, CAMERA);
  assert.equal(hasFilters(chosen), true);
  assert.equal(toggledFilter(chosen, "camera", CAMERA).camera, null);
  // Another value replaces the chosen one.
  assert.equal(
    toggledFilter(chosen, "camera", OTHER_CAMERA).camera,
    OTHER_CAMERA,
  );
});

test("TestU3_35_13_ACellSetsWeekdayAndHourTogether", () => {
  const chosen = toggledFilter(state(), "time", "2-14");

  assert.deepEqual([chosen.weekday, chosen.hour], [2, 14]);
  const again = toggledFilter(chosen, "time", "2-14");
  assert.deepEqual([again.weekday, again.hour], [null, null]);
  const other = toggledFilter(chosen, "time", "7-0");
  assert.deepEqual([other.weekday, other.hour], [7, 0]);
});

test("TestU3_35_13_AnEventTypeFromAClickIsANumber", () => {
  assert.equal(toggledFilter(state(), "type", "7").type, 7);
  assert.equal(toggledFilter(state({ type: 7 }), "type", "7").type, null);
});

test("TestU3_35_13_ClearFiltersKeepsThePeriodAndTheMeasure", () => {
  const shown = state({
    from: "2026-11-19",
    to: "2026-11-19",
    camera: CAMERA,
    zone: ZONE,
    type: 1,
    object: "human",
    weekday: 4,
    hour: 14,
    measure: "events",
    threshold: 60,
  });

  assert.deepEqual(
    withoutFilters(shown),
    state({ from: "2026-11-19", to: "2026-11-19", measure: "events" }),
  );
});

test("TestU3_35_27_TheThresholdGoesWhenTheEventTypeChanges", () => {
  const shown = state({ type: 1, camera: CAMERA, threshold: 60 });

  assert.equal(toggledFilter(shown, "type", "7").threshold, null);
  assert.equal(withoutFilter(shown, "type").threshold, null);
  // Another filter keeps it.
  assert.equal(withoutFilter(shown, "camera").threshold, 60);
  assert.equal(toggledFilter(shown, "object", "human").threshold, 60);
});

test("TestU3_35_13_AChipNamesEachChosenFilter", () => {
  const shown = state({
    camera: CAMERA,
    zone: ZONE,
    object: "unknown",
    type: 1,
    weekday: 2,
    hour: 2,
  });

  assert.deepEqual(chips(shown, data()), [
    { key: "camera", text: "Camera: Entrance" },
    { key: "zone", text: "Zone: Doorway (Entrance)" },
    { key: "object", text: "Object type: Object" },
    { key: "type", text: "Event type: Loitering" },
    { key: "time", text: "Tuesday 02:00–03:00" },
  ]);
  assert.deepEqual(chips(state(), data()), []);
});

test("TestU3_35_13_AChipRemovesItsFilterAndEscapesItsName", () => {
  const html = chipsHtml([{ key: "camera", text: "Camera: <b>Yard</b>" }]);

  assert.match(html, /data-clear="camera"/);
  assert.match(html, /aria-label="Remove the filter Camera: &lt;b&gt;Yard/);
  assert.doesNotMatch(html, /<b>Yard/);
});

test("TestU3_35_13_AFilterWithoutEventsIsStillNamed", () => {
  assert.equal(filterName("type", 99, data()), "Event type 99");
  assert.equal(filterName("object", "bike", data()), "Bike");
  assert.equal(filterName("zone", ZONE, data({ zones: [] })), "Zone");
  assert.match(filterName("camera", CAMERA, data({ cameras: [] })), /00c1$/);
});

test("TestU3_35_13_TheDropdownsOfferTheValuesWithEvents", () => {
  // "Yard" sorts after "No zone" by name, so it shows that No zone is
  // put last on purpose.
  const yard = {
    zone_id: "00000000-0000-0000-0000-0000000000f2",
    name: "Yard",
    camera_id: CAMERA,
    camera_name: "Entrance",
    events: 50,
    anomalies: 2,
  };
  const options = filterOptions(
    data({ zones: [...data().zones, yard] }),
    state(),
  );

  // A camera without a name is told apart by the end of its id.
  assert.deepEqual(options.camera, [
    { value: OTHER_CAMERA, label: "Camera …00c2" },
    { value: CAMERA, label: "Entrance" },
  ]);
  // A zone is named with its camera, and "No zone" comes last.
  assert.deepEqual(options.zone, [
    { value: ZONE, label: "Doorway (Entrance)" },
    { value: yard.zone_id, label: "Yard (Entrance)" },
    { value: "none", label: "No zone" },
  ]);
  assert.deepEqual(
    options.object.map((option) => option.label),
    ["Human", "Object"],
  );
  assert.deepEqual(
    options.type.map((option) => option.value),
    ["7", "1", "2"],
  );
});

test("TestU3_35_13_AChosenValueWithoutEventsIsStillOffered", () => {
  const options = filterOptions(data(), state({ object: "bike", type: 99 }));

  assert.deepEqual(options.object[0], { value: "bike", label: "Bike" });
  assert.deepEqual(options.type[0], { value: "99", label: "Event type 99" });
});

// ---------- U3-35-08: tiles ----------

test("Numbers are written for reading", () => {
  assert.equal(fmtCount(1204), `1${NBSP}204`);
  assert.equal(fmtCount(38410), `38${NBSP}410`);
  assert.equal(fmtCount(143), "143");
  assert.equal(rate(143, 3400).toFixed(3), "4.206");
  assert.equal(rate(0, 0), null);
  assert.equal(fmtRate(4.206), "4.2%");
  assert.equal(fmtRate(null), "–");
  assert.equal(fmtShare(27.3), "27%");
  assert.equal(fmtShare(null), "–");
});

test("TestU3_35_08_ACountChangesInPercentOfThePreviousValue", () => {
  assert.deepEqual(countChange(143, 121), {
    text: "▲ 18% (121)",
    direction: 1,
  });
  assert.deepEqual(countChange(21, 24), {
    text: "▼ 13% (24)",
    direction: -1,
  });
  assert.deepEqual(countChange(1410, 855).text, "▲ 65% (855)");
});

test("TestU3_35_08_NewAndNoChangeAreWrittenInWords", () => {
  assert.deepEqual(countChange(5, 0), { text: "New (0)", direction: 1 });
  assert.deepEqual(countChange(0, 0), { text: "No change", direction: 0 });
  assert.deepEqual(countChange(7, 7), { text: "No change", direction: 0 });
  // A change too small for a whole percent is still a change.
  assert.equal(countChange(1001, 1000).text, `▲ <1% (1${NBSP}000)`);
});

test("TestU3_35_08_ARateChangesInPercentagePoints", () => {
  assert.deepEqual(pointsChange(4.206, 3.601, 1), {
    text: "▲ 0.6 pts (3.6%)",
    direction: 1,
  });
  assert.deepEqual(pointsChange(27.3, 20.7, 0), {
    text: "▲ 6 pts (21%)",
    direction: 1,
  });
  assert.equal(pointsChange(3.0, 4.5, 1).text, "▼ 1.5 pts (4.5%)");
  assert.equal(pointsChange(4.21, 4.24, 1).text, "No change");
});

test("TestU3_35_08_ARateWithoutAValueHasNoChangeText", () => {
  assert.equal(pointsChange(null, 4.2, 1).text, "");
  assert.equal(pointsChange(4.2, null, 1).text, "");
});

test("TestU3_35_08_TheFourTilesShowValueChangeAndPreviousValue", () => {
  const shown = tiles(data().totals, data().previous_totals);

  assert.deepEqual(
    shown.map((tile) => [tile.label, tile.value, tile.change.text]),
    [
      ["Anomalies", "143", "▲ 18% (121)"],
      ["Anomaly rate", "4.2%", "▲ 0.6 pts (3.6%)"],
      ["High severity", "21", "▼ 13% (24)"],
      ["Followed up", "27%", "▲ 6 pts (21%)"],
    ],
  );
  // A rise in anomalies is shown as worse and a fall as better; Followed
  // up is never coloured.
  assert.deepEqual(
    shown.map((tile) => tile.change.tone),
    ["worse", "worse", "better", "neutral"],
  );
});

test("TestU3_35_08_APeriodWithoutEventsShowsDashes", () => {
  const shown = tiles(totals(0, 0), totals(0, 0));

  assert.deepEqual(
    shown.map((tile) => [tile.value, tile.change.text]),
    [
      ["0", "No change"],
      ["–", ""],
      ["0", "No change"],
      ["–", ""],
    ],
  );
  assert.match(tilesHtml(totals(0, 0), totals(0, 0)), /stats-tile-value">–</);
});

// ---------- U3-35-14: the measure ----------

test("TestU3_35_14_AnEntrysValueFollowsTheMeasure", () => {
  const entry = { events: 240, anomalies: 12 };

  assert.equal(measureValue(entry, "anomalies"), 12);
  assert.equal(measureValue(entry, "events"), 240);
  assert.equal(measureValue(entry, "rate"), 5);
  assert.equal(measureValue({ events: 0, anomalies: 0 }, "rate"), null);
  assert.equal(countsText(entry), "12 anomalies of 240 events (5.0%)");
  assert.equal(
    countsText({ events: 1, anomalies: 1 }),
    "1 anomaly of 1 event (100.0%)",
  );
  assert.equal(
    countsText({ events: 0, anomalies: 0 }),
    "0 anomalies of 0 events",
  );
});

// ---------- U3-35-10: over time ----------

const bucket = (name, events, high, medium, low, before = [0, 0]) => ({
  bucket: name,
  events,
  anomalies: high + medium + low,
  high,
  medium,
  low,
  previous_events: before[0],
  previous_anomalies: before[1],
});

test("TestU3_35_10_TheAxisEndsAtARoundNumberAboveTheHighest", () => {
  assert.equal(axisTop(0), 2);
  assert.equal(axisTop(1), 2);
  assert.equal(axisTop(3), 4);
  assert.equal(axisTop(5), 6);
  assert.equal(axisTop(37), 40);
  assert.equal(axisTop(1223), 2000);
  assert.equal(axisTop(8776), 10000);
  // A rate's axis is not rounded to a whole number.
  assert.equal(axisTop(0, false), 1);
  assert.equal(axisTop(4.2, false), 5);
  assert.equal(axisTop(100, false), 100);
});

test("TestU3_35_10_ABucketIsNamedByItsDayOrItsHour", () => {
  assert.equal(bucketText("2026-11-17", "day"), "17 Nov 2026");
  assert.equal(bucketText("14", "hour"), "14:00–15:00");
  assert.equal(bucketText("23", "hour"), "23:00–24:00");
  assert.equal(bucketLabel("2026-11-17", "day", 0, 7), "17 Nov");
  assert.equal(bucketLabel("05", "hour", 5, 7), "05");
  // With more than 14 buckets only every seventh is written.
  assert.equal(bucketLabel("07", "hour", 7, 24), "07");
  assert.equal(bucketLabel("08", "hour", 8, 24), "");
});

test("TestU3_35_10_ADaysBarIsStackedBySeverityAndOpensTheDay", () => {
  const html = trendHtml(
    [
      bucket("2026-11-17", 480, 2, 5, 9, [470, 14]),
      bucket("2026-11-18", 500, 0, 0, 20, [0, 0]),
    ],
    "day",
    "anomalies",
  );

  // The highest value is 20, so the axis ends at 20.
  assert.match(html, /<span>20<\/span><span>10<\/span><span>0<\/span>/);
  // Low first: the stack grows from the bottom.
  assert.match(
    html,
    /stats-seg low" style="height: 45%".*stats-seg medium" style="height: 25%".*stats-seg high" style="height: 10%"/,
  );
  assert.match(
    html,
    /<button type="button" class="stats-bar" data-day="2026-11-17" title="17 Nov 2026: 16 anomalies of 480 events \(3\.3%\)"/,
  );
  // The previous period's line: 14 of 20 is 70% up, so y is 30.
  assert.match(html, /<polyline points="0\.5,30 1\.5,100"/);
  assert.match(html, /<li>17 Nov<\/li><li>18 Nov<\/li>/);
});

test("TestU3_35_10_AnHoursBarCannotBeClicked", () => {
  const html = trendHtml([bucket("14", 10, 1, 0, 0)], "hour", "anomalies");

  assert.doesNotMatch(html, /<button/);
  assert.match(html, /role="img" title="14:00–15:00: 1 anomaly of 10 events/);
});

test("TestU3_35_14_InAnotherMeasureABarIsOneColour", () => {
  const trend = [bucket("2026-11-17", 400, 2, 5, 13, [200, 4])];

  const events = trendHtml(trend, "day", "events");
  const rates = trendHtml(trend, "day", "rate");

  assert.match(events, /stats-seg all" style="height: 100%"/);
  assert.doesNotMatch(events, /stats-seg (high|medium|low)/);
  assert.match(events, /<span>400<\/span><span>200<\/span><span>0<\/span>/);
  // 20 of 400 is 5%; before it was 4 of 200, 2%.
  assert.match(rates, /<span>5%<\/span><span>2\.5%<\/span><span>0%<\/span>/);
  assert.match(rates, /<polyline points="0\.5,60"/);
  assert.match(trendLegendHtml("anomalies"), /High.*Medium.*Low.*Previous/);
  assert.match(trendLegendHtml("rate"), /Anomaly rate.*Previous period/);
});

// ---------- U3-35-11: weekday and hour ----------

const cells = (filled = {}) =>
  Array.from({ length: 168 }, (_, index) => {
    const weekday = Math.floor(index / 24) + 1;
    const hour = index % 24;
    return {
      weekday,
      hour,
      events: 0,
      anomalies: 0,
      ...filled[`${weekday}-${hour}`],
    };
  });

test("TestU3_35_11_ACellIsStrongerTheHigherItsValue", () => {
  const html = heatmapHtml(
    cells({
      "2-2": { events: 240, anomalies: 12 },
      "6-17": { events: 100, anomalies: 3 },
    }),
    "anomalies",
  );

  assert.equal(html.match(/class="stats-cell"/g).length, 168);
  assert.match(
    html,
    /data-filter="time" data-value="2-2" style="--strength: 1" aria-pressed="false" title="Tuesday 02:00–03:00: 12 anomalies of 240 events \(5\.0%\)"/,
  );
  assert.match(html, /data-value="6-17" style="--strength: 0\.25"/);
  assert.match(html, /data-value="1-0" style="--strength: 0"/);
  assert.match(html, />Mon<.*>Sun</);
});

test("TestU3_35_11_TheStrengthFollowsTheMeasure", () => {
  const filled = {
    "2-2": { events: 240, anomalies: 12 },
    "6-17": { events: 100, anomalies: 10 },
  };

  // 5% against 10%: in measure rate Saturday is the strongest.
  const rates = heatmapHtml(cells(filled), "rate");
  assert.match(rates, /data-value="2-2" style="--strength: 0\.5"/);
  assert.match(rates, /data-value="6-17" style="--strength: 1"/);
  // A cell without events has no rate and no colour.
  assert.match(rates, /data-value="1-0" style="--strength: 0"/);
});

test("TestU3_35_13_TheChosenCellIsPressed", () => {
  const html = heatmapHtml(cells(), "anomalies", { weekday: 2, hour: 2 });

  assert.equal(html.match(/aria-pressed="true"/g).length, 1);
  assert.match(html, /data-value="2-2"[^>]*aria-pressed="true"/);
  assert.equal(timeText(7, 23), "Sunday 23:00–24:00");
});

// ---------- U3-35-12: bar lists and the table ----------

const many = (count) =>
  Array.from({ length: count }, (_, index) => ({
    object_type: `type${index + 1}`,
    events: 100,
    anomalies: count - index,
  }));

test("TestU3_35_12_AListShowsThe8HighestAndAddsTheRestTogether", () => {
  const { rows, other } = topRows("object", many(11), "anomalies");

  assert.deepEqual(
    rows.map((row) => row.object_type),
    ["type1", "type2", "type3", "type4", "type5", "type6", "type7", "type8"],
  );
  // The rest have 3, 2 and 1 anomalies of 100 events each.
  assert.deepEqual(other, { count: 3, events: 300, anomalies: 6 });
  assert.equal(topRows("object", many(8), "anomalies").other, null);
});

test("TestU3_35_12_AListIsSortedByTheMeasure", () => {
  const entries = [
    { object_type: "human", events: 1000, anomalies: 50 },
    { object_type: "car", events: 100, anomalies: 20 },
  ];
  const first = (measure) =>
    topRows("object", entries, measure).rows[0].object_type;

  assert.equal(first("anomalies"), "human");
  assert.equal(first("events"), "human");
  // 5% against 20%.
  assert.equal(first("rate"), "car");
});

test("TestU3_35_13_TheChosenRowIsShownEvenBelowThe8Highest", () => {
  const { rows, other } = topRows("object", many(11), "anomalies", "type10");

  assert.equal(rows.length, 8);
  assert.equal(rows.at(-1).object_type, "type10");
  assert.equal(
    rows.some((row) => row.object_type === "type8"),
    false,
  );
  assert.equal(other.count, 3);
});

test("TestU3_35_12_ARowHasItsNameBarAndValue", () => {
  const html = barListHtml("camera", data().cameras, "anomalies", state());

  assert.match(
    html,
    /<button type="button" class="stats-row" data-filter="camera" data-value="00000000-0000-0000-0000-0000000000c1" aria-pressed="false" title="Entrance: 143 anomalies of 1 200 events \(11\.9%\)">/,
  );
  assert.match(html, /stats-row-name">Entrance<.*width: 100%.*>143</);
  // 20 of the highest value, 143.
  assert.match(html, /stats-row-name">Camera …00c2<.*width: 13\.99%.*>20</);
});

test("TestU3_35_14_ARowsValueFollowsTheMeasure", () => {
  const rates = barListHtml("camera", data().cameras, "rate", state());
  const events = barListHtml("camera", data().cameras, "events", state());

  assert.match(rates, /stats-row-value">11\.9%</);
  assert.match(events, /stats-row-value">1 200</);
});

test("TestU3_35_13_TheOtherRowsFadeWhileAListsFilterIsSet", () => {
  const html = barListHtml(
    "camera",
    data().cameras,
    "anomalies",
    state({ camera: CAMERA }),
  );

  assert.match(html, /class="stats-row" [^>]*aria-pressed="true"/);
  assert.match(html, /class="stats-row faded" [^>]*aria-pressed="false"/);
});

test("TestU3_35_12_OtherCannotBeClickedButNoZoneCan", () => {
  const zones = barListHtml("zone", data().zones, "anomalies", state());
  const objects = barListHtml("object", many(9), "anomalies", state());

  // "No zone" filters on the events without a zone.
  assert.match(
    zones,
    /<button type="button" class="stats-row" data-filter="zone" data-value="none" aria-pressed="false" title="No zone: [^"]*"><span class="stats-row-name">No zone<\/span>/,
  );
  assert.equal(zones.match(/<button/g).length, 2);
  assert.match(objects, /<span class="stats-row"[^>]*>.*Other \(1\)/);
  assert.equal(objects.match(/<button/g).length, 8);
});

test("A row's tooltip holds the full name of its zone and camera", () => {
  // A long name is cut off with an ellipsis, and hovering the row
  // shows the full name, so zones of the same name on two cameras can be
  // told apart.
  const zones = [
    {
      zone_id: ZONE,
      name: "Pedestrian path right",
      camera_id: CAMERA,
      camera_name: "Developer camera 1",
      events: 10,
      anomalies: 2,
    },
  ];

  const html = barListHtml("zone", zones, "anomalies", state());

  assert.match(
    html,
    /title="Pedestrian path right \(Developer camera 1\): 2 anomalies of 10 events \(20\.0%\)"><span class="stats-row-name">Pedestrian path right \(Developer camera 1\)<\/span>/,
  );
});

test("TestU3_35_12_AZoneIsNamedAloneWhenItsCameraIsChosen", () => {
  const html = barListHtml(
    "zone",
    data().zones,
    "anomalies",
    state({ camera: CAMERA }),
  );

  assert.match(html, /stats-row-name">Doorway</);
});

test("TestU3_35_12_AnEmptyListSaysSo", () => {
  assert.match(
    barListHtml("object", [], "anomalies", state()),
    /Nothing in this period\./,
  );
});

// Object types are named as in the rest of the dashboard.
const OBJECT_TYPES = [
  { object_type: "human", events: 30, anomalies: 3 },
  { object_type: "vehicleother", events: 20, anomalies: 2 },
  { object_type: "unknown", events: 10, anomalies: 1 },
];

test("TestU3_35_12_ObjectTypesUseTheDashboardsLabels", () => {
  // Arrange
  const shown = data({ object_types: OBJECT_TYPES });

  // Act
  const html = barListHtml("object", OBJECT_TYPES, "events", state());
  const options = filterOptions(shown, state());

  // Assert
  assert.deepEqual(
    [...html.matchAll(/stats-row-name">([^<]*)</g)].map((match) => match[1]),
    ["Human", "Other vehicle", "Object"],
  );
  assert.deepEqual(options.object, [
    { value: "human", label: "Human" },
    { value: "unknown", label: "Object" },
    { value: "vehicleother", label: "Other vehicle" },
  ]);
  assert.doesNotMatch(html, /Vehicleother|Unknown/);
});

test("TestU3_35_12_AnObjectTypeChipUsesTheLabelButFiltersOnTheRawType", () => {
  // Arrange
  const shown = data({ object_types: OBJECT_TYPES });
  const other = state({ object: "vehicleother" });
  const unknown = state({ object: "unknown" });

  // Act
  const html = barListHtml("object", OBJECT_TYPES, "events", other);

  // Assert
  assert.deepEqual(chips(other, shown), [
    { key: "object", text: "Object type: Other vehicle" },
  ]);
  assert.deepEqual(chips(unknown, shown), [
    { key: "object", text: "Object type: Object" },
  ]);
  assert.match(html, /data-value="vehicleother" aria-pressed="true"/);
  assert.match(apiQuery(other), /object_type=vehicleother/);
  assert.match(apiQuery(unknown), /object_type=unknown/);
});

test("TestU3_35_12_AnObjectTypeWithoutEventsOrNameIsStillLabelled", () => {
  // A chosen type missing from the answer, and an empty type.
  assert.equal(filterName("object", "vehicleother", data()), "Other vehicle");
  assert.equal(filterName("object", "unknown", data()), "Object");
  assert.equal(entryName("object", { object_type: null }), "Object");
  assert.equal(entryName("object", { object_type: "" }), "Object");
});

test("TestU3_35_12_NamesAreEscaped", () => {
  const html = barListHtml(
    "camera",
    [{ camera_id: CAMERA, name: "<img src=x>", events: 1, anomalies: 1 }],
    "anomalies",
    state(),
  );

  assert.doesNotMatch(html, /<img/);
  assert.match(html, /&lt;img src=x&gt;/);
});

test("TestU3_35_12_TheTableStartsSortedByAnomalies", () => {
  const names = (sort) =>
    sortEventTypes(data().event_types, sort).map((entry) => entry.name);

  assert.deepEqual(DEFAULT_SORT, { column: "anomalies", descending: true });
  assert.deepEqual(names(DEFAULT_SORT), [
    "Loitering",
    "Fast movement",
    "Object left behind",
  ]);
  // 100%, 4.9% and 4.8%.
  assert.deepEqual(names({ column: "rate", descending: true }), [
    "Object left behind",
    "Fast movement",
    "Loitering",
  ]);
  // 72%, 31% and 9%.
  assert.deepEqual(names({ column: "followed", descending: false }), [
    "Fast movement",
    "Loitering",
    "Object left behind",
  ]);
  assert.deepEqual(
    names({ column: "severity", descending: true })[0],
    "Object left behind",
  );
  assert.deepEqual(names({ column: "name", descending: false }), [
    "Fast movement",
    "Loitering",
    "Object left behind",
  ]);
});

test("TestU3_35_12_AHeadingSortsAndASecondClickReverses", () => {
  const events = nextSort(DEFAULT_SORT, "events");

  assert.deepEqual(events, { column: "events", descending: true });
  assert.deepEqual(nextSort(events, "events"), {
    column: "events",
    descending: false,
  });
  // Names start from A.
  assert.deepEqual(nextSort(events, "name"), {
    column: "name",
    descending: false,
  });
  assert.deepEqual(nextSort(events, "nothing"), events);
});

test("TestU3_35_12_TheTableShowsEveryColumn", () => {
  const html = eventTypesHtml(data().event_types, DEFAULT_SORT, null);

  assert.match(
    html,
    /<th scope="col" aria-sort="descending" class="num"><button type="button" data-sort="anomalies">Anomalies ▼<\/button>/,
  );
  assert.match(
    html,
    /aria-sort="none"><button type="button" data-sort="name">/,
  );
  assert.match(
    html,
    /data-value="1" aria-pressed="false">Loitering<\/button><\/th><td class="num">1 204<\/td><td class="num">58<\/td><td class="num">4\.8%<\/td>/,
  );
  // The severity bar says its numbers in words too.
  assert.match(html, /aria-label="6 high, 17 medium, 35 low"/);
  // 18 of 58 followed up.
  assert.match(html, /<td class="num">31%<\/td>/);
});

test("TestU3_35_13_TheChosenEventTypeIsMarkedAndTheOthersFade", () => {
  const html = eventTypesHtml(data().event_types, DEFAULT_SORT, 7);

  assert.match(html, /<tr data-filter="type" data-value="7" class="chosen">/);
  assert.match(html, /<tr data-filter="type" data-value="1" class="faded">/);
  assert.match(html, /data-value="7" aria-pressed="true">Fast movement/);
});

test("TestU3_35_12_AnEventTypeWithoutAnomaliesShowsDashes", () => {
  const html = eventTypesHtml(
    [
      {
        event_type_id: 9,
        name: "Sudden movement",
        events: 522,
        anomalies: 0,
        high: 0,
        medium: 0,
        low: 0,
        followed_up: 0,
        measurable: true,
      },
    ],
    DEFAULT_SORT,
    null,
  );

  assert.match(
    html,
    /<td class="num">0\.0%<\/td><td>–<\/td><td class="num">–</,
  );
});

// ---------- U3-35-15: zones of the camera ----------

const square = (left) => [
  { x: left, y: 0 },
  { x: left + 0.5, y: 0 },
  { x: left + 0.5, y: 1 },
  { x: left, y: 1 },
];
const drawn = [
  { zone_id: ZONE, name: "Doorway", polygon: square(0) },
  { zone_id: "z2", name: "Stairs", polygon: square(0.5) },
  { zone_id: "z3", name: "Empty <zone>", polygon: square(0.25) },
];
const zoneStats = [
  { zone_id: ZONE, events: 700, anomalies: 61 },
  { zone_id: "z2", events: 100, anomalies: 12 },
  { zone_id: "removed", events: 5, anomalies: 5 },
  { zone_id: null, events: 400, anomalies: 30 },
];

test("TestU3_35_15_AZoneIsFilledMoreStronglyTheHigherItsValue", () => {
  const html = zoneMapHtml(drawn, zoneStats, "anomalies", null, "<img />");

  assert.match(html, /^<div class="stats-zone-map"><img \/><svg/);
  assert.match(
    html,
    /<polygon data-filter="zone" data-value="00000000-0000-0000-0000-0000000000f1" points="0,0 50,0 50,100 0,100" style="fill-opacity: 0\.7" \/>/,
  );
  // 12 of the highest value, 61.
  assert.match(html, /data-value="z2"[^>]*style="fill-opacity: 0\.138"/);
  // A zone without events has its outline only and the value 0.
  assert.match(html, /data-value="z3"[^>]*style="fill-opacity: 0"/);
  assert.match(html, /Empty &lt;zone&gt; <b>0<\/b>/);
  // A removed zone is not drawn.
  assert.doesNotMatch(html, /data-value="removed"/);
});

test("TestU3_35_15_AZonesLabelFiltersOnItAndSaysItsValue", () => {
  const html = zoneMapHtml(drawn, zoneStats, "anomalies", ZONE, "");

  assert.match(
    html,
    /<button type="button" class="stats-zone" data-filter="zone" data-value="00000000-0000-0000-0000-0000000000f1" style="left: 25%; top: 50%" aria-pressed="true" title="Doorway: 61 anomalies of 700 events \(8\.7%\)">Doorway <b>61<\/b><\/button>/,
  );
  assert.match(html, /<polygon [^>]*class="chosen"/);
  assert.equal(html.match(/aria-pressed="false"/g).length, 2);
});

test("TestU3_35_14_AZonesValueFollowsTheMeasure", () => {
  const html = zoneMapHtml(drawn, zoneStats, "rate", null, "");

  // 8.7% against 12%: Stairs is the strongest.
  assert.match(html, /data-value="z2"[^>]*style="fill-opacity: 0\.7"/);
  assert.match(html, /Stairs <b>12\.0%<\/b>/);
  assert.match(html, /Empty &lt;zone&gt; <b>–<\/b>/);
});

test("TestU3_35_15_ACameraWithoutZonesSaysSo", () => {
  assert.match(
    zoneMapHtml([], zoneStats, "anomalies", null, ""),
    /This camera has no zones\./,
  );
  // A zone that does not fit the image is not drawn.
  assert.match(
    zoneMapHtml(
      [{ zone_id: "bad", name: "Bad", polygon: [{ x: 2, y: 0 }] }],
      zoneStats,
      "anomalies",
      null,
      "",
    ),
    /This camera has no zones\./,
  );
});

// ---------- U3-35-17: the Event log ----------

test("TestU3_35_17_TheEventLogGetsThePeriodAndTheFilters", () => {
  const { values, missing } = eventLogValues(
    state({ camera: CAMERA, zone: ZONE, type: 1 }),
  );

  assert.deepEqual(values, {
    start_date: "2026-11-17",
    end_date: "2026-11-23",
    camera_id: CAMERA,
    zone_id: ZONE,
    event_type_id: 1,
  });
  assert.deepEqual(missing, []);
  assert.equal(eventLogNote(missing), "");
});

test("The Event log says it cannot filter on No zone", () => {
  const { values, missing } = eventLogValues(state({ zone: NO_ZONE }));

  assert.equal(values.zone_id, undefined);
  assert.equal(
    eventLogNote(missing),
    "The Event log does not filter on events without a zone.",
  );
});

test("TestU3_35_17_AnHourIsCarriedOverForASingleDay", () => {
  const { values, missing } = eventLogValues(
    state({ from: "2026-11-19", to: "2026-11-19", weekday: 4, hour: 9 }),
  );

  assert.equal(values.start_time, "09:00");
  assert.equal(values.end_time, "09:59");
  assert.deepEqual(missing, []);
});

test("TestU3_35_17_AnHourOfAnotherWeekdayIsNotCarriedOver", () => {
  // 19 Nov 2026 is a Thursday (4): Tuesday 02:00 has no events on it.
  assert.equal(weekdayOf("2026-11-19"), 4);
  assert.equal(weekdayOf("2026-11-22"), 7);
  const { values, missing } = eventLogValues(
    state({ from: "2026-11-19", to: "2026-11-19", weekday: 2, hour: 2 }),
  );

  assert.equal(values.start_time, undefined);
  assert.equal(values.end_time, undefined);
  assert.deepEqual(missing, ["weekday", "hour of the day"]);
});

test("TestU3_35_17_WhatCannotBeCarriedOverIsSaid", () => {
  const several = eventLogValues(
    state({ object: "human", weekday: 2, hour: 2 }),
  );

  assert.equal(several.values.start_time, undefined);
  assert.equal(
    eventLogNote(several.missing),
    "The Event log does not filter on object type, weekday or hour of the day.",
  );
  assert.equal(
    eventLogNote(eventLogValues(state({ object: "human" })).missing),
    "The Event log does not filter on object type.",
  );
  assert.equal(
    eventLogNote(eventLogValues(state({ weekday: 2, hour: 2 })).missing),
    "The Event log does not filter on weekday or hour of the day.",
  );
});

test("TestU3_35_17_TheEventLogLinkIsOffWithoutAnomalies", () => {
  // An event type with events but no anomalies.
  assert.deepEqual(
    eventLogLink(
      state({ type: 3, object: "human" }),
      data({ totals: totals(40, 0) }),
    ),
    { disabled: true, note: "No anomalies to show for these filters." },
  );
});

test("TestU3_35_17_TheEventLogLinkSaysItCountsByDetectionTime", () => {
  // Always beside the link, after what is not carried over.
  const detected =
    "The Event log lists each anomaly by when it was detected, and one event can have several, so its count can differ slightly.";
  assert.equal(EVENT_LOG_DETECTED_NOTE, detected);
  assert.deepEqual(eventLogLink(state({ type: 1 }), data()), {
    disabled: false,
    note: detected,
  });
  assert.deepEqual(eventLogLink(state({ object: "human" }), data()), {
    disabled: false,
    note: `The Event log does not filter on object type. ${detected}`,
  });
  assert.deepEqual(
    eventLogLink(state({ zone: NO_ZONE, weekday: 2, hour: 2 }), data()),
    {
      disabled: false,
      note: `The Event log does not filter on events without a zone, weekday or hour of the day. ${detected}`,
    },
  );
});

// ---------- U3-35-18: empty ----------

test("TestU3_35_18_APeriodWithoutEventsSaysSo", () => {
  const empty = data({ totals: totals(0, 0) });

  assert.equal(emptyText(state(), empty), "No events in this period.");
  assert.equal(
    emptyText(state({ object: "human" }), empty),
    "No events match the filters.",
  );
  assert.equal(emptyText(state(), data()), null);
});

// ---------- U3-35-24 to U3-35-26: what if ----------

test("TestU3_35_26_TheCardSaysWhatToChooseOrWhyItCannotBeTried", () => {
  assert.equal(whatIfCase(state(), data()), "none");
  assert.equal(whatIfCase(state({ type: 2 }), data()), "fixed");
  assert.equal(
    whatIfCase(
      state({ type: 1 }),
      data({ what_if: whatIf({ measured: 0, min: null, max: null }) }),
    ),
    "empty",
  );
  assert.equal(
    whatIfCase(state({ type: 1 }), data({ what_if: whatIf() })),
    "controls",
  );
  assert.equal(
    whatIfMessage("none", ""),
    "Choose an event type to try another threshold.",
  );
  assert.equal(
    whatIfMessage("fixed", "Object left behind"),
    "Object left behind has no threshold that can be tried here.",
  );
  assert.equal(
    whatIfMessage("empty", "Loitering"),
    "No measured values in this period.",
  );
  assert.equal(whatIfMessage("controls", "Loitering"), undefined);
});

test("TestU3_35_24_TheCardStartsAtTheAddressThenTheTypicalThreshold", () => {
  assert.equal(whatIfStart(state({ type: 1, threshold: 60 }), whatIf()), 60);
  assert.equal(whatIfStart(state({ type: 1 }), whatIf()), 180);
  assert.equal(
    whatIfStart(state({ type: 1 }), whatIf({ typical_threshold: null })),
    802,
  );
});

test("TestU3_35_24_TheSliderHas200Steps", () => {
  assert.equal(sliderStep(whatIf()), 4);
  assert.equal(sliderStep(whatIf({ min: 7, max: 7 })), 0);
  assert.equal(thresholdNumber(88.6794969), 88.68);
  assert.equal(thresholdNumber(0.50001), 0.5);
});

test("TestU3_35_24_AThresholdMustBeANumberAbove0", () => {
  assert.equal(parseThreshold("120"), 120);
  assert.equal(parseThreshold(" 0,5 "), 0.5);
  assert.equal(parseThreshold(""), null);
  assert.equal(parseThreshold("abc"), null);
  assert.equal(parseThreshold("0"), null);
  assert.equal(parseThreshold("-5"), null);
  assert.equal(parseThreshold("Infinity"), null);
});

test("TestU3_35_24_TheHistogramMarksTheBinsAboveTheThreshold", () => {
  const html = histogramHtml(whatIf(), 300);

  assert.match(html, /style="--bins: 4"/);
  // The bin the line crosses, 202 to 402, is not marked.
  assert.equal(html.match(/<li class="above"/g).length, 2);
  assert.match(
    html,
    /<li title="2 s–3 min 22 s: 900 events"><i style="height: 100%"><\/i><span class="visually-hidden">2 s–3 min 22 s: 900 events<\/span><\/li>/,
  );
  assert.match(
    html,
    /<li title="[^"]*: 200 events"><i style="height: 22\.22%"/,
  );
  // A bin without events has no bar.
  assert.match(
    html,
    /<li class="above" title="[^"]*: 0 events"><i style="height: 0%"/,
  );
  // 300 is 37.25% of the way from 2 to 802.
  assert.match(
    html,
    /stats-hist-line tried" style="left: 37\.25%"><span>Tried: 5 min<\/span>/,
  );
  assert.match(
    html,
    /stats-hist-line typical" style="left: 22\.25%"><span>Typical now: 3 min<\/span>/,
  );
  assert.match(html, /<span>2 s<\/span><span>13 min 22 s<\/span>/);
});

test("TestU3_35_24_ABinWithFewEventsStillShows", () => {
  const html = histogramHtml(
    whatIf({
      distribution: [
        { from: 2, to: 402, events: 15000 },
        { from: 402, to: 802, events: 1 },
      ],
    }),
    100,
  );

  assert.match(
    html,
    /<li class="above" title="[^"]*: 1 event"><i style="height: 1\.5%"/,
  );
});

test("TestU3_35_24_ALinesTextTurnsNearTheRightEdge", () => {
  const html = histogramHtml(whatIf({ typical_threshold: null }), 700);

  assert.match(html, /stats-hist-line tried flip" style="left: 87\.25%"/);
  assert.doesNotMatch(html, /typical/);
  assert.equal(histogramPosition(5000, whatIf()), 100);
  assert.equal(histogramPosition(1, whatIf()), 0);
  // One value: the line is at an edge.
  assert.equal(histogramPosition(9, whatIf({ min: 7, max: 7 })), 100);
  assert.equal(histogramPosition(5, whatIf({ min: 7, max: 7 })), 0);
});

test("TestU3_35_24_TheResultSaysHowManyWouldHaveBeenFlagged", () => {
  const result = {
    threshold: 120,
    unit: "seconds",
    measured: 1204,
    unmeasured: 3,
    flagged: 58,
    would_flag: 97,
  };

  assert.deepEqual(whatIfResult(result), {
    text: `With a threshold of 2 min, 97 of 1${NBSP}204 events would have been flagged. 58 were flagged.`,
    difference: "39 more",
    tone: "worse",
  });
  assert.deepEqual(
    [
      whatIfResult({ ...result, would_flag: 46 }).difference,
      whatIfResult({ ...result, would_flag: 46 }).tone,
    ],
    ["12 fewer", "better"],
  );
  assert.deepEqual(
    [
      whatIfResult({ ...result, would_flag: 58 }).difference,
      whatIfResult({ ...result, would_flag: 58 }).tone,
    ],
    ["the same number", "neutral"],
  );
});

test("TestU3_35_24_TheResultIsWrittenInTheEventTypesUnit", () => {
  const result = whatIfResult({
    threshold: 0.5,
    unit: "normalised_image_units_per_s2",
    measured: 1,
    unmeasured: 0,
    flagged: 1,
    would_flag: 1,
  });

  assert.equal(
    result.text,
    "With a threshold of 0.5 image units/s², 1 of 1 event would have been flagged. 1 was flagged.",
  );
});

test("TestU3_35_25_EventsWithoutAStoredValueAreCounted", () => {
  assert.equal(
    leftOutText(3),
    "3 events have no stored value and are left out.",
  );
  assert.equal(leftOutText(1), "1 event has no stored value and is left out.");
  assert.equal(leftOutText(0), "");
});

// ---------- U3-35-19: accessible text ----------

test("TestU3_35_19_EveryClickableMarkIsAButtonWithItsValueAsText", () => {
  const bars = trendHtml([bucket("2026-11-17", 480, 2, 5, 9)], "day", "rate");
  const heat = heatmapHtml(
    cells({ "2-2": { events: 240, anomalies: 12 } }),
    "events",
  );
  const list = barListHtml("object", data().object_types, "rate", state());
  const table = eventTypesHtml(data().event_types, DEFAULT_SORT, null);
  const zones = zoneMapHtml(drawn, zoneStats, "events", null, "");

  for (const html of [bars, heat, list, table, zones])
    assert.match(html, /<button type="button"/);
  assert.match(bars, /aria-label="17 Nov 2026: 16 anomalies of 480 events/);
  assert.match(heat, /aria-label="Tuesday 02:00–03:00: 12 anomalies of 240/);
  assert.match(list, /title="Human: 98 anomalies of 2 500 events/);
  assert.match(zones, /title="Doorway: 61 anomalies of 700 events/);
});
