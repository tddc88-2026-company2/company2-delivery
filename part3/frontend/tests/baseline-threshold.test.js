import { readFileSync } from "node:fs";
import { afterEach, test } from "node:test";
import assert from "node:assert/strict";
import {
  baselineFacts,
  changeBody,
  closeThresholdPanel,
  confirmText,
  currentChoice,
  filterSelector,
  initThresholdPanel,
  onThresholdViewChange,
  openBaselineThreshold,
  openChangeAllThreshold,
  parseThresholdValue,
  resetThreshold,
  rowSelector,
  statsHtml,
  submitThreshold,
  selectedSeverity,
  thresholdChoices,
} from "../js/baseline-threshold.js";
import {
  changeAllBlocker,
  changeAllLabel,
  thresholdNow,
} from "../js/baselines.js";

const baseline = {
  baseline_id: "b1",
  camera_id: "cam-1",
  camera_name: "Entrance camera",
  location: null,
  channel_id: "1",
  zone_id: null,
  zone_name: null,
  event_type_id: 1,
  event_type: "Loitering",
  metric_name: "stationary_duration",
  unit: "seconds",
  object_type: "human",
  weekday: 5,
  time_slot: 30,
  statistics: { p95: 45, p99: 70 },
  default_threshold: 70,
  threshold: 70,
  flagged: true,
  changed: false,
  is_boolean: false,
  rule: null,
};

const bag = {
  ...baseline,
  baseline_id: "b2",
  zone_id: "zone-1",
  zone_name: "Checkout",
  event_type_id: 2,
  event_type: "Object left behind",
  metric_name: "occurrence_rate",
  unit: "events_per_30min",
  object_type: "bag",
  statistics: { avg: 1.4 },
  default_threshold: null,
  threshold: null,
  is_boolean: true,
};

// ------------------------------------------------------------------
// What the panel shows and sends
// ------------------------------------------------------------------

test("TestU3_24_01_TheRowShowsTheThresholdThatAppliesNow", () => {
  assert.equal(thresholdNow(baseline), "1 min 10 s (P99)");
  assert.equal(
    thresholdNow({
      ...baseline,
      threshold: 20,
      changed: true,
      rule: { mode: "value", value: 20 },
    }),
    "20 s (your value)",
  );
  assert.equal(
    thresholdNow({
      ...baseline,
      threshold: 45,
      changed: true,
      rule: { mode: "p95" },
    }),
    "45 s (P95)",
  );
  assert.equal(thresholdNow({ ...bag, flagged: false }), "Not flagged");
  // Flagged names the severity: the Flag rule's, else the event
  // type's default, else low.
  assert.equal(thresholdNow(bag), "Flagged as low severity");
  assert.equal(
    thresholdNow({ ...bag, default_severity: "medium" }),
    "Flagged as medium severity",
  );
  assert.equal(
    thresholdNow({
      ...bag,
      default_severity: "medium",
      rule: { mode: "flag", severity: "high" },
    }),
    "Flagged as high severity",
  );
  assert.equal(
    thresholdNow({
      ...bag,
      default_severity: "high",
      rule: { mode: "flag", severity: null },
    }),
    "Flagged as high severity",
  );
  assert.equal(
    thresholdNow({ ...baseline, threshold: null, default_threshold: null }),
    "Not adjustable",
  );
});

test("TestU3_24_01_ThePanelShowsTheContextAndPercentiles", () => {
  const facts = baselineFacts(baseline);
  for (const value of [
    "Entrance camera",
    "Outside zones",
    "Friday",
    "15:00–15:30",
    "Loitering",
    "Stationary duration",
    "Human",
  ]) {
    assert.ok(facts.includes(`<td>${value}</td>`), value);
  }
  const stats = statsHtml(baseline);
  assert.match(stats, /<span>P95<\/span><b>45 s<\/b>/);
  assert.match(stats, /<span>P99<\/span><b>1 min 10 s<\/b>/);
  assert.match(statsHtml(bag), /about 1\.4 per half hour/);
});

test("TestU3_24_02_ThresholdChoicesShowEachValue", () => {
  const choices = thresholdChoices({ isBoolean: false, baseline });
  assert.deepEqual(
    choices.map((c) => [c.mode, c.hint]),
    [
      ["default", "1 min 10 s (P99)"],
      ["p95", "45 s"],
      ["p99", "1 min 10 s"],
      ["value", ""],
    ],
  );
});

test("TestU3_24_05_ABooleanEventChoosesFlagOrDontFlag", () => {
  const choices = thresholdChoices({ isBoolean: true, baseline: bag });
  assert.deepEqual(
    choices.map((c) => [c.mode, c.label]),
    [
      ["flag", "Flag"],
      ["ignore", "Don't flag"],
    ],
  );
  assert.equal(currentChoice({ isBoolean: true, baseline: bag }), "flag");
  assert.equal(
    currentChoice({
      isBoolean: true,
      baseline: { ...bag, rule: { mode: "ignore" } },
    }),
    "ignore",
  );
});

test("Change all filtered offers each baseline's own values", () => {
  const choices = thresholdChoices({ isBoolean: false, baseline: null });
  assert.equal(choices[1].hint, "Each baseline's P95");
});

test("TestU3_24_03_AValueIsReadAsANumber", () => {
  assert.equal(parseThresholdValue(" 45 ", "seconds"), 45);
  assert.equal(parseThresholdValue("2,5", "seconds"), 2.5);
  assert.equal(parseThresholdValue("180", "degrees"), 180);
  // 0 flags every value above 0, such as every entry into a zone.
  assert.equal(parseThresholdValue("0", "objects"), 0);
});

test("TestU3_24_04_AnInvalidValueIsRefusedWithAMessage", () => {
  for (const [text, message] of [
    ["", /Enter a threshold value/],
    ["abc", /Enter a number/],
    ["Infinity", /Enter a number/],
    ["-3", /0 or more/],
  ]) {
    assert.throws(() => parseThresholdValue(text, "seconds"), message, text);
  }
  assert.throws(() => parseThresholdValue("181", "degrees"), /180/);
});

test("TestU3_24_02_OneBaselineIsItsWholeContext", () => {
  assert.deepEqual(rowSelector(baseline), {
    camera_id: "cam-1",
    channel_id: "1",
    outside_zones: true,
    event_type_id: 1,
    metric_name: "stationary_duration",
    object_type: "human",
    weekdays: [5],
    slot_from: 30,
    slot_to: 30,
  });
  assert.equal(rowSelector(bag).zone_id, "zone-1");
  assert.equal(rowSelector(bag).outside_zones, undefined);
});

test("Change all filtered sends the filters as the selector", () => {
  const params = new URLSearchParams(
    "event_type_id=1&weekdays=1,2,3,4,5&slot_from=20&slot_to=25&outside_zones=true&object_type=human",
  );
  assert.deepEqual(filterSelector(params), {
    event_type_id: 1,
    weekdays: [1, 2, 3, 4, 5],
    slot_from: 20,
    slot_to: 25,
    outside_zones: true,
    object_type: "human",
  });
});

test("A value is only sent with mode value", () => {
  assert.deepEqual(changeBody({ event_type_id: 1 }, "value", 20), {
    selector: { event_type_id: 1 },
    mode: "value",
    value: 20,
  });
  assert.deepEqual(changeBody({ event_type_id: 1 }, "p95", 20), {
    selector: { event_type_id: 1 },
    mode: "p95",
  });
});

// A severity goes only with Flag; Flag keeps the rule's severity,
// and is low without one.
test("A severity is only sent with mode flag", () => {
  assert.deepEqual(
    changeBody({ event_type_id: 2 }, "flag", undefined, "high"),
    {
      selector: { event_type_id: 2 },
      mode: "flag",
      severity: "high",
    },
  );
  assert.deepEqual(
    changeBody({ event_type_id: 2 }, "ignore", undefined, "high"),
    {
      selector: { event_type_id: 2 },
      mode: "ignore",
    },
  );
});

test("The confirmation says how many baselines change", () => {
  assert.match(
    confirmText({ baselines: 48, replaced_rules: 3 }),
    /^This covers everything the filters match: the 48 baselines shown, and every other time and zone in the filters, also before a baseline is learned there\. It replaces 3 earlier changes\./,
  );
  assert.match(
    confirmText({ baselines: 1, replaced_rules: 0 }),
    /^This covers everything the filters match: the 1 baseline shown, /,
  );
});

test("Change all filtered needs one event type and every baseline", () => {
  assert.match(changeAllBlocker({ eventType: "" }), /Choose an event type/);
  assert.match(
    changeAllBlocker({ eventType: "1", changed: true }),
    /Show only changed/,
  );
  assert.equal(changeAllBlocker({ eventType: "1", changed: false }), "");
  assert.equal(changeAllLabel(96), "Change all 96 filtered");
  assert.equal(changeAllLabel(null), "Change all filtered");
});

// ------------------------------------------------------------------
// The panel
// ------------------------------------------------------------------

const realFetch = globalThis.fetch;
let page;
let posts;

afterEach(() => {
  closeThresholdPanel();
  globalThis.fetch = realFetch;
  delete globalThis.document;
});

function fakeElement(extra = {}) {
  return {
    hidden: false,
    textContent: "",
    innerHTML: "",
    value: "",
    disabled: false,
    addEventListener(type, listener) {
      this[type] = listener;
    },
    focus() {},
    ...extra,
  };
}

// The radio inputs render as HTML; selectMode stands in for the user's
// click by answering the checked-input query.
function fakePanel() {
  let mode = null;
  page = {};
  for (const id of [
    "thresholdPanel",
    "thresholdScrim",
    "thresholdTitle",
    "thresholdMeta",
    "thresholdContext",
    "thresholdUsual",
    "thresholdFacts",
    "thresholdStats",
    "thresholdNow",
    "thresholdChoiceTitle",
    "thresholdValueField",
    "thresholdValueLabel",
    "thresholdValue",
    "thresholdSeverityField",
    "thresholdSeverity",
    "thresholdError",
    "thresholdConfirm",
    "thresholdNote",
    "thresholdSave",
    "thresholdReset",
    "thresholdCancel",
    "thresholdClose",
    "thresholdForm",
  ]) {
    page[id] = fakeElement();
  }
  page.thresholdChoices = fakeElement({
    querySelector: () => (mode ? { value: mode } : null),
  });
  // The severity radios: value is the checked one, as the user's click
  // or the panel leaves it.
  page.thresholdSeverity = fakeElement({
    querySelector() {
      return this.value ? { value: this.value } : null;
    },
    querySelectorAll() {
      const field = this;
      return ["low", "medium", "high"].map((value) => ({
        value,
        set checked(on) {
          if (on) field.value = value;
        },
      }));
    },
  });
  page.selectMode = (next) => {
    mode = next;
    page.thresholdChoices.change();
  };
  globalThis.document = {
    getElementById: (id) => page[id],
    addEventListener() {},
    activeElement: null,
  };
}

function respond(status = 201, body = {}) {
  posts = [];
  globalThis.fetch = async (url, options) => {
    posts.push({ url, body: JSON.parse(options.body) });
    return new Response(JSON.stringify(body), { status });
  };
}

test("TestU3_24_03_SavingAValuePostsOneRuleAndReloads", async () => {
  fakePanel();
  respond(201, { override_id: "r1" });
  const saved = [];
  initThresholdPanel((message) => saved.push(message));
  openBaselineThreshold(baseline);
  assert.equal(page.thresholdPanel.hidden, false);
  assert.equal(page.thresholdReset.hidden, true); // nothing to reset

  page.selectMode("value");
  assert.equal(page.thresholdValueField.hidden, false);
  assert.equal(page.thresholdValueLabel.textContent, "Your value, in seconds");
  page.thresholdValue.value = "20";
  await submitThreshold();

  assert.deepEqual(posts, [
    {
      url: "/api/threshold-overrides",
      body: { selector: rowSelector(baseline), mode: "value", value: 20 },
    },
  ]);
  assert.equal(page.thresholdPanel.hidden, true);
  // The lists reload; no message is shown.
  assert.equal(saved.length, 1);
});

test("TestU3_24_04_AnInvalidValueShowsAnErrorAndSavesNothing", async () => {
  fakePanel();
  respond();
  initThresholdPanel();
  openBaselineThreshold(baseline);
  page.selectMode("value");
  page.thresholdValue.value = "-1";

  await submitThreshold();

  assert.equal(posts.length, 0);
  assert.equal(page.thresholdError.hidden, false);
  assert.match(page.thresholdError.textContent, /0 or more/);
  assert.equal(page.thresholdPanel.hidden, false);
});

test("TestU3_24_04_TheApisRefusalIsShown", async () => {
  fakePanel();
  respond(422, { detail: "a direction deviates at most 180°" });
  initThresholdPanel();
  openBaselineThreshold({ ...baseline, unit: "degrees" });
  page.selectMode("p95");

  await submitThreshold();

  assert.equal(
    page.thresholdError.textContent,
    "a direction deviates at most 180°",
  );
  assert.equal(page.thresholdPanel.hidden, false);
});

test("TestU3_24_05_DontFlagIsSavedForABooleanEvent", async () => {
  fakePanel();
  respond();
  initThresholdPanel();
  openBaselineThreshold(bag);
  assert.equal(page.thresholdChoiceTitle.textContent, "Flag these events");

  page.selectMode("ignore");
  await submitThreshold();

  assert.deepEqual(posts[0].body, {
    selector: rowSelector(bag),
    mode: "ignore",
  });
});

// Flag shows the severity, starting at the rule's, and saves the one
// chosen; Don't flag hides it.
test("Flag saves the chosen severity for a boolean event", async () => {
  fakePanel();
  respond();
  initThresholdPanel();
  openBaselineThreshold({
    ...bag,
    changed: true,
    rule: { mode: "flag", severity: "high" },
  });
  page.selectMode("flag");
  assert.equal(page.thresholdSeverityField.hidden, false);
  assert.equal(page.thresholdSeverity.value, "high");
  page.selectMode("ignore");
  assert.equal(page.thresholdSeverityField.hidden, true);

  page.selectMode("flag");
  page.thresholdSeverity.value = "medium";
  await submitThreshold();

  assert.deepEqual(posts[0].body, {
    selector: rowSelector(bag),
    mode: "flag",
    severity: "medium",
  });
});

// Before any baseline, Flag starts at the event type's default
// severity from the filter options, such as high for a possible fall.
test("A rule without baselines starts at the event type's severity", () => {
  fakePanel();
  initThresholdPanel();
  openChangeAllThreshold({
    params: new URLSearchParams("event_type_id=22"),
    isBoolean: true,
    defaultSeverity: "high",
    noBaselines: true,
    eventType: "Possible fall",
  });

  page.selectMode("flag");
  assert.equal(page.thresholdSeverityField.hidden, false);
  assert.equal(page.thresholdSeverity.value, "high");
});

test("TestU3_24_02_ChangeAllFilteredConfirmsWithTheNumberFirst", async () => {
  fakePanel();
  respond(201, { baselines: 48, replaced_rules: 1, is_boolean: false });
  initThresholdPanel();
  openChangeAllThreshold({
    params: new URLSearchParams("event_type_id=1&weekdays=6,7"),
    isBoolean: false,
    unit: "seconds",
    total: 48,
    eventType: "Loitering",
  });
  assert.equal(page.thresholdTitle.textContent, "Change 48 baselines");
  assert.equal(page.thresholdContext.hidden, true);

  page.selectMode("p99");
  await submitThreshold();
  assert.equal(posts.length, 1);
  assert.equal(posts[0].url, "/api/threshold-overrides/preview");
  assert.match(page.thresholdConfirm.textContent, /the 48 baselines shown/);
  assert.equal(page.thresholdSave.textContent, "Confirm");

  await submitThreshold();
  assert.equal(posts.length, 2);
  assert.equal(posts[1].url, "/api/threshold-overrides");
  assert.deepEqual(posts[1].body, {
    selector: { event_type_id: 1, weekdays: [6, 7] },
    mode: "p99",
  });
  assert.equal(page.thresholdPanel.hidden, true);
});

test("Changing the choice after the confirmation asks again", async () => {
  fakePanel();
  respond(201, { baselines: 48, replaced_rules: 0 });
  initThresholdPanel();
  openChangeAllThreshold({
    params: new URLSearchParams("event_type_id=1"),
    isBoolean: false,
    unit: "seconds",
    total: 48,
  });
  page.selectMode("p99");
  await submitThreshold();
  page.selectMode("p95");
  assert.equal(page.thresholdConfirm.hidden, true);
  assert.equal(page.thresholdSave.textContent, "Save");
});

// Changing the severity after the confirmation asks again, so the
// severity confirmed is the one the confirmation was about.
test("Changing the severity after the confirmation asks again", async () => {
  fakePanel();
  respond(201, { baselines: 48, replaced_rules: 0, is_boolean: true });
  initThresholdPanel();
  openChangeAllThreshold({
    params: new URLSearchParams("event_type_id=2"),
    isBoolean: true,
    defaultSeverity: "medium",
    total: 48,
  });
  page.selectMode("flag");
  page.thresholdSeverity.value = "high";
  await submitThreshold();
  assert.equal(page.thresholdSave.textContent, "Confirm");

  page.thresholdSeverity.value = "low";
  page.thresholdSeverity.change();
  assert.equal(page.thresholdConfirm.hidden, true);
  assert.equal(page.thresholdSave.textContent, "Save");
});

// The severity is chosen only with Flag, never for a threshold.
test("The severity field is hidden for a threshold", () => {
  fakePanel();
  initThresholdPanel();
  openBaselineThreshold(baseline);
  for (const mode of ["default", "p95", "p99", "value"]) {
    page.selectMode(mode);
    assert.equal(page.thresholdSeverityField.hidden, true, mode);
  }
});

test("Reset to default saves the default for one baseline", async () => {
  fakePanel();
  respond();
  initThresholdPanel();
  openBaselineThreshold({
    ...baseline,
    changed: true,
    rule: { mode: "p95" },
  });
  assert.equal(page.thresholdReset.hidden, false);

  await resetThreshold();

  assert.deepEqual(posts[0].body, {
    selector: rowSelector(baseline),
    mode: "default",
  });
});

test("Reset of all filtered baselines is confirmed first", async () => {
  fakePanel();
  respond(201, { baselines: 10, replaced_rules: 2 });
  initThresholdPanel();
  openChangeAllThreshold({
    params: new URLSearchParams("event_type_id=2"),
    isBoolean: true,
    unit: "events_per_30min",
    total: 10,
  });

  await resetThreshold();
  assert.equal(posts[0].url, "/api/threshold-overrides/preview");
  assert.match(
    page.thresholdConfirm.textContent,
    /^This resets everything the filters match: the 10 baselines shown/,
  );
  assert.equal(page.thresholdReset.textContent, "Confirm reset");

  await resetThreshold();
  assert.equal(posts[1].url, "/api/threshold-overrides");
  assert.equal(posts[1].body.mode, "default");
});

// The zone counts take a threshold in objects.
test("TestU3_24_03_ZoneCountsTakeAThresholdInObjects", () => {
  const crowd = {
    ...baseline,
    event_type_id: 14,
    event_type: "Sudden crowd disappearance",
    metric_name: "crowd_disappearance_decrease",
    unit: "objects_per_20s_window",
    statistics: { p95: 3, p99: 4 },
    default_threshold: 4,
    threshold: 4,
  };
  assert.equal(thresholdNow(crowd), "4 objects within 20 s (P99)");
  const occupancy = {
    ...crowd,
    event_type_id: 13,
    event_type: "Zone occupancy",
    metric_name: "max_zone_occupancy",
    unit: "objects",
    threshold: 6,
    changed: true,
    rule: { override_id: "r1", mode: "value", value: 6 },
  };
  assert.equal(thresholdNow(occupancy), "6 objects (your value)");

  fakePanel();
  respond();
  initThresholdPanel();
  openBaselineThreshold(crowd);
  assert.equal(page.thresholdSave.disabled, false);
  page.selectMode("value");
  assert.equal(
    page.thresholdValueLabel.textContent,
    "Your value, in objects leaving within 20 seconds",
  );
  closeThresholdPanel();
});

test("A baseline Part 2 does not adjust cannot get a threshold", () => {
  const unevaluated = {
    ...baseline,
    unit: "degrees",
    default_threshold: null,
    threshold: null,
  };
  assert.equal(thresholdNow(unevaluated), "Not adjustable");
  fakePanel();
  respond();
  initThresholdPanel();
  openBaselineThreshold(unevaluated);
  assert.equal(page.thresholdSave.disabled, true);
  assert.match(
    page.thresholdError.textContent,
    /does not use an adjustable threshold/,
  );
  closeThresholdPanel();
  openBaselineThreshold(baseline);
  assert.equal(page.thresholdSave.disabled, false);
});

// ------------------------------------------------------------------
// Leaving Baselines
// ------------------------------------------------------------------

// The row that had focus when the panel opened; counts focus() calls.
function focusedRow() {
  const row = { focused: 0 };
  row.focus = () => {
    row.focused += 1;
  };
  globalThis.document.activeElement = row;
  return row;
}

test("Back to another view closes the panel and scrim without saving or moving focus", () => {
  // Arrange
  fakePanel();
  respond();
  initThresholdPanel();
  const row = focusedRow();
  openBaselineThreshold(baseline);
  page.selectMode("value");
  page.thresholdValue.value = "20"; // half-typed, discarded as by Cancel

  // Act
  onThresholdViewChange("eventLog", "baselines");

  // Assert
  assert.equal(page.thresholdPanel.hidden, true);
  assert.equal(page.thresholdScrim.hidden, true);
  assert.deepEqual(posts, []);
  assert.equal(row.focused, 0);
});

test("Any view but Baselines closes the Change all panel", () => {
  for (const view of ["cameras", "zonesLines", "saved", "statistics"]) {
    // Arrange
    fakePanel();
    respond();
    initThresholdPanel();
    openChangeAllThreshold({
      isBoolean: false,
      unit: "seconds",
      total: 3,
      params: new URLSearchParams({ event_type: "loitering" }),
    });

    // Act
    onThresholdViewChange(view, "baselines");

    // Assert
    assert.equal(page.thresholdPanel.hidden, true, view);
    assert.equal(page.thresholdScrim.hidden, true, view);
  }
});

test("Staying on Baselines keeps the panel open", () => {
  // Arrange
  fakePanel();
  respond();
  initThresholdPanel();
  openBaselineThreshold(baseline);

  // Act: the router runs again for Baselines itself.
  onThresholdViewChange("baselines", "baselines");

  // Assert
  assert.equal(page.thresholdPanel.hidden, false);
  assert.equal(page.thresholdScrim.hidden, false);
});

test("A view change with no panel open does nothing", () => {
  // Arrange
  fakePanel();
  initThresholdPanel();
  const row = focusedRow();

  // Act
  onThresholdViewChange("eventLog", "baselines");
  onThresholdViewChange("eventLog");

  // Assert
  assert.equal(row.focused, 0);
  assert.equal(page.thresholdPanel.hidden, false); // untouched fake
});

test("A row opens again after coming back to Baselines", async () => {
  // Arrange
  fakePanel();
  respond(201, { override_id: "r1" });
  initThresholdPanel();
  openBaselineThreshold(baseline);
  onThresholdViewChange("eventLog", "baselines");

  // Act
  onThresholdViewChange("baselines", "eventLog");
  openBaselineThreshold(baseline);
  page.selectMode("value");
  page.thresholdValue.value = "20";
  await submitThreshold();

  // Assert
  assert.equal(posts.length, 1);
  assert.equal(page.thresholdPanel.hidden, true);
});

test("A save that fails after leaving Baselines does not show the panel again", async () => {
  // Arrange
  fakePanel();
  respond(500, { detail: "Database down" });
  initThresholdPanel();
  openBaselineThreshold(baseline);
  page.selectMode("value");
  page.thresholdValue.value = "20";

  // Act: leave while the save is under way.
  const saving = submitThreshold();
  onThresholdViewChange("eventLog", "baselines");
  await saving;

  // Assert
  assert.equal(page.thresholdPanel.hidden, true);
  assert.equal(page.thresholdScrim.hidden, true);
  assert.equal(page.thresholdError.hidden, true);
});

test("A save that ends after leaving and coming back keeps the new panel open", async () => {
  // Arrange
  fakePanel();
  respond(201, { override_id: "r1" });
  const saved = [];
  initThresholdPanel(() => saved.push(true));
  openBaselineThreshold(baseline);
  page.selectMode("value");
  page.thresholdValue.value = "20";

  // Act: leave, come back and open the row again before the answer.
  const saving = submitThreshold();
  onThresholdViewChange("eventLog", "baselines");
  openBaselineThreshold(baseline);
  await saving;

  // Assert: the lists reload, but the panel the user opened stays.
  assert.equal(saved.length, 1);
  assert.equal(page.thresholdPanel.hidden, false);
  assert.equal(page.thresholdSave.disabled, false);
});

test("Severity is three radio options in a row, not a dropdown", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  const field = html.match(
    /<fieldset[^>]*id="thresholdSeverityField"[\s\S]*?<\/fieldset>/,
  )?.[0];
  assert.ok(field, "the severity fieldset exists");
  assert.match(field, /<legend>Severity<\/legend>/);
  assert.doesNotMatch(field, /<select/);
  assert.deepEqual(
    [...field.matchAll(/name="thresholdSeverity" value="(\w+)"/g)].map(
      (m) => m[1],
    ),
    ["low", "medium", "high"],
  );
});

test("selectedSeverity reads the checked option, low without one", () => {
  const checked = (value) => ({
    querySelector: () => (value ? { value } : null),
  });
  assert.equal(selectedSeverity(checked("high")), "high");
  assert.equal(selectedSeverity(checked(null)), "low");
});

// ------------------------------------------------------------------
// A late preview
// ------------------------------------------------------------------

// Like respond(), but each answer waits until answer() is called, as a
// slow preview does.
function respondLater(status = 201, body = {}) {
  posts = [];
  const held = [];
  globalThis.fetch = (url, options) => {
    posts.push({ url, body: JSON.parse(options.body) });
    return new Promise((resolve) => {
      held.push(() => resolve(new Response(JSON.stringify(body), { status })));
    });
  };
  return {
    answer() {
      for (const release of held.splice(0)) release();
    },
  };
}

function changeAll(params = "event_type_id=1") {
  return {
    params: new URLSearchParams(params),
    isBoolean: false,
    unit: "seconds",
    total: 48,
    eventType: "Loitering",
  };
}

test("A preview that answers after the panel closed changes nothing", async () => {
  // Arrange
  fakePanel();
  const slow = respondLater(201, { baselines: 48, replaced_rules: 0 });
  initThresholdPanel();
  openChangeAllThreshold(changeAll());
  page.selectMode("p99");
  const asking = submitThreshold();

  // Act
  closeThresholdPanel();
  slow.answer();
  await asking;

  // Assert: no confirmation and no error, not even a hidden one.
  assert.equal(page.thresholdConfirm.hidden, true);
  assert.equal(page.thresholdSave.textContent, "Save");
  assert.equal(page.thresholdError.textContent, "");
});

test("A late preview does not ask to confirm on a single baseline opened since", async () => {
  // Arrange
  fakePanel();
  const slow = respondLater(201, { baselines: 48, replaced_rules: 0 });
  initThresholdPanel();
  openChangeAllThreshold(changeAll());
  page.selectMode("p99");
  const asking = submitThreshold();

  // Act
  closeThresholdPanel();
  openBaselineThreshold(baseline);
  slow.answer();
  await asking;

  // Assert
  assert.equal(page.thresholdConfirm.hidden, true);
  assert.equal(page.thresholdConfirm.textContent, "");
  assert.equal(page.thresholdSave.textContent, "Save");
  assert.equal(page.thresholdSave.disabled, false);
  assert.equal(page.thresholdReset.disabled, false);
});

test("A late preview for other filters is not confirmed for the new ones", async () => {
  // Arrange
  fakePanel();
  const slow = respondLater(201, { baselines: 48, replaced_rules: 0 });
  initThresholdPanel();
  openChangeAllThreshold(changeAll("event_type_id=1"));
  page.selectMode("p99");
  const asking = submitThreshold();

  // Act: other filters, Change all again, then the first preview answers.
  closeThresholdPanel();
  openChangeAllThreshold(changeAll("event_type_id=1&weekdays=6"));
  slow.answer();
  await asking;

  // Assert: Save asks for the new filters' own preview, it does not save.
  assert.equal(page.thresholdConfirm.hidden, true);
  assert.equal(page.thresholdSave.textContent, "Save");
  page.selectMode("p95");
  const again = submitThreshold();
  slow.answer();
  await again;
  assert.equal(posts.length, 2);
  assert.equal(posts[1].url, "/api/threshold-overrides/preview");
  assert.deepEqual(posts[1].body.selector, {
    event_type_id: 1,
    weekdays: [6],
  });
});

test("Save twice while the preview runs asks once", async () => {
  // Arrange
  fakePanel();
  const slow = respondLater(201, { baselines: 48, replaced_rules: 0 });
  initThresholdPanel();
  openChangeAllThreshold(changeAll());
  page.selectMode("p99");

  // Act
  const asking = submitThreshold();
  const second = submitThreshold();
  const reset = resetThreshold();

  // Assert: one preview, Save and Reset disabled until it answers.
  assert.equal(posts.length, 1);
  assert.equal(page.thresholdSave.disabled, true);
  assert.equal(page.thresholdReset.disabled, true);
  slow.answer();
  await Promise.all([asking, second, reset]);
  assert.equal(posts.length, 1);
  assert.equal(page.thresholdSave.disabled, false);
  assert.equal(page.thresholdReset.disabled, false);
  assert.equal(page.thresholdSave.textContent, "Confirm");
});

test("A late preview leaves a locked baseline's Save disabled", async () => {
  // Arrange
  fakePanel();
  const slow = respondLater(201, { baselines: 48, replaced_rules: 0 });
  initThresholdPanel();
  openChangeAllThreshold(changeAll());
  page.selectMode("p99");
  const asking = submitThreshold();

  // Act
  closeThresholdPanel();
  openBaselineThreshold({
    ...baseline,
    unit: "degrees",
    default_threshold: null,
    threshold: null,
  });
  slow.answer();
  await asking;

  // Assert
  assert.equal(page.thresholdSave.disabled, true);
  assert.equal(page.thresholdSave.textContent, "Save");
});

test("A late reset preview does not ask to confirm on a panel opened since", async () => {
  // Arrange
  fakePanel();
  const slow = respondLater(201, { baselines: 10, replaced_rules: 2 });
  initThresholdPanel();
  openChangeAllThreshold(changeAll("event_type_id=1"));
  const asking = resetThreshold();
  assert.equal(page.thresholdSave.disabled, true);
  assert.equal(page.thresholdReset.disabled, true);

  // Act
  closeThresholdPanel();
  openChangeAllThreshold(changeAll("event_type_id=1&weekdays=6"));
  slow.answer();
  await asking;

  // Assert
  assert.equal(page.thresholdConfirm.hidden, true);
  assert.equal(page.thresholdReset.textContent, "Reset to default");
  assert.equal(page.thresholdReset.disabled, false);
});

test("A preview that answers after an edit does not ask to confirm", async () => {
  // Arrange
  fakePanel();
  const slow = respondLater(201, { baselines: 48, replaced_rules: 0 });
  initThresholdPanel();
  openChangeAllThreshold(changeAll());
  page.selectMode("value");
  page.thresholdValue.value = "20";
  const asking = submitThreshold();

  // Act: the value changes before the preview answers.
  page.thresholdValue.value = "30";
  page.thresholdValue.input();
  slow.answer();
  await asking;

  // Assert: the panel is usable and Save asks again for 30.
  assert.equal(page.thresholdConfirm.hidden, true);
  assert.equal(page.thresholdSave.textContent, "Save");
  assert.equal(page.thresholdSave.disabled, false);
});

test("A failed preview for a panel opened since shows nothing", async () => {
  // Arrange
  fakePanel();
  const slow = respondLater(500, { detail: "Database down" });
  initThresholdPanel();
  openChangeAllThreshold(changeAll());
  page.selectMode("p99");
  const asking = submitThreshold();

  // Act
  closeThresholdPanel();
  openBaselineThreshold(baseline);
  slow.answer();
  await asking;

  // Assert
  assert.equal(page.thresholdError.hidden, true);
  assert.equal(page.thresholdError.textContent, "");
});

// A focused button that is disabled loses its focus to the page body, as
// in a browser; focus() puts it back and counts the calls.
function focusOn(id) {
  globalThis.document.body = { body: true };
  const button = page[id];
  button.focused = 0;
  button.focus = () => {
    button.focused += 1;
    globalThis.document.activeElement = button;
  };
  globalThis.document.activeElement = button;
  return () => {
    globalThis.document.activeElement = globalThis.document.body;
  };
}

test("Save keeps the keyboard focus while the preview runs", async () => {
  // Arrange
  fakePanel();
  const slow = respondLater(201, { baselines: 48, replaced_rules: 0 });
  initThresholdPanel();
  openChangeAllThreshold(changeAll());
  page.selectMode("p99");
  const loseFocus = focusOn("thresholdSave");

  // Act: Enter on Save; disabling it drops the focus to the body.
  const asking = submitThreshold();
  loseFocus();
  slow.answer();
  await asking;

  // Assert: Enter again on the same button confirms.
  assert.equal(globalThis.document.activeElement, page.thresholdSave);
  assert.equal(page.thresholdSave.textContent, "Confirm");
});

test("Reset to default keeps the keyboard focus while the preview runs", async () => {
  // Arrange
  fakePanel();
  const slow = respondLater(201, { baselines: 10, replaced_rules: 0 });
  initThresholdPanel();
  openChangeAllThreshold(changeAll());
  const loseFocus = focusOn("thresholdReset");

  // Act
  const asking = resetThreshold();
  loseFocus();
  slow.answer();
  await asking;

  // Assert
  assert.equal(globalThis.document.activeElement, page.thresholdReset);
  assert.equal(page.thresholdReset.textContent, "Confirm reset");
});

test("Focus moved during the preview stays where the user put it", async () => {
  // Arrange
  fakePanel();
  const slow = respondLater(201, { baselines: 48, replaced_rules: 0 });
  initThresholdPanel();
  openChangeAllThreshold(changeAll());
  page.selectMode("p99");
  focusOn("thresholdSave");

  // Act: the user moves to the value field.
  const asking = submitThreshold();
  globalThis.document.activeElement = page.thresholdValue;
  slow.answer();
  await asking;

  // Assert
  assert.equal(globalThis.document.activeElement, page.thresholdValue);
  assert.equal(page.thresholdSave.focused, 0);
});

test("A failed save gives the focus back to Save", async () => {
  // Arrange
  fakePanel();
  respond(500, { detail: "Database down" });
  initThresholdPanel();
  openBaselineThreshold(baseline);
  page.selectMode("p95");
  const loseFocus = focusOn("thresholdSave");

  // Act
  const saving = submitThreshold();
  loseFocus();
  await saving;

  // Assert
  assert.equal(page.thresholdError.textContent, "Database down");
  assert.equal(globalThis.document.activeElement, page.thresholdSave);
});
