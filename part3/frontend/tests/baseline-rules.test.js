// T3-31 (U3-31-06, U3-31-07): "Your rules" in the Baselines view.
import { afterEach, beforeEach, test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  RULE_PAGE_SIZE,
  ruleFilterParams,
  initRules,
  loadRules,
  ruleAction,
  ruleBaselines,
  ruleFilterValues,
  ruleRowHtml,
  ruleWhen,
  ruleWhere,
  rulesTitle,
} from "../js/baseline-rules.js";
import { confirmText } from "../js/baseline-threshold.js";

const CAMERA = "00000000-0000-0000-0000-0000000000d1";
const ZONE = "00000000-0000-0000-0000-0000000000a1";

const limit = {
  override_id: "rule-1",
  selector: {
    camera_id: CAMERA,
    zone_id: ZONE,
    event_type_id: 7,
    object_type: "car",
    weekdays: [6, 7],
    slot_from: 20,
    slot_to: 25,
  },
  mode: "value",
  value: 0.3,
  unit: "normalised_image_units_per_s",
  created_at: "2026-11-22T14:00:00Z",
  event_type: "Fast movement",
  camera_name: "North Entrance",
  location: "Gate",
  zone_name: "Car lane",
  baselines: 0,
};

const ignoreEntries = {
  override_id: "rule-2",
  selector: { event_type_id: 18, outside_zones: true },
  mode: "ignore",
  created_at: "2026-11-21T09:00:00Z",
  event_type: "Zone entry",
  baselines: 12,
};

test("TestU3_31_06_ARuleSaysWhereWhenAndWhatItDoes", () => {
  assert.equal(ruleWhere(limit), "North Entrance (Gate) · Car lane");
  assert.equal(ruleWhen(limit), "Weekend, 10:00–13:00");
  assert.equal(ruleAction(limit), "Own limit 0.3 image units/s");
  assert.equal(ruleBaselines(limit), "None yet");

  assert.equal(ruleWhere(ignoreEntries), "All cameras · Outside zones");
  assert.equal(ruleWhen(ignoreEntries), "Every day");
  assert.equal(ruleAction(ignoreEntries), "Don't flag");
  assert.equal(ruleBaselines(ignoreEntries), "12 baselines");

  assert.equal(
    ruleWhen({ selector: { weekdays: [1, 3], slot_from: 0, slot_to: 47 } }),
    "Mon, Wed, 00:00–24:00",
  );
  assert.equal(ruleAction({ mode: "p99" }), "P99");
  assert.equal(ruleAction({ mode: "default" }), "Default");
  assert.equal(rulesTitle(3), "Your rules (3)");
  assert.equal(rulesTitle(4, 120), "Your rules (4 of 120)");
  assert.equal(rulesTitle(5, 5), "Your rules (5)");
  assert.equal(rulesTitle(null), "Your rules");
});

test("TestU3_31_06_ARowShowsTheRuleAndItsActions", () => {
  const html = ruleRowHtml(limit);
  for (const text of [
    "Fast movement",
    "North Entrance (Gate) · Car lane",
    "Car",
    "Weekend, 10:00–13:00",
    "Own limit 0.3 image units/s",
    "None yet",
  ]) {
    assert.ok(html.includes(text), text);
  }
  assert.match(html, /data-rule-action="show">Show</);
  assert.match(html, /data-rule-action="remove">Remove</);
  assert.match(ruleRowHtml(limit, "rule-1"), />Confirm remove</);
  // Names are escaped.
  assert.match(
    ruleRowHtml({ ...limit, zone_name: "<b>" }),
    /Car lane|&lt;b&gt;/,
  );
});

test("TestU3_31_06_ShowSetsTheFiltersToTheRule", () => {
  assert.deepEqual(ruleFilterValues(limit), {
    camera: CAMERA,
    zone: ZONE,
    eventType: "7",
    object: "car",
    days: "weekend",
    from: "10:00",
    to: "13:00",
  });
  assert.deepEqual(ruleFilterValues(ignoreEntries), {
    camera: "",
    zone: "outside",
    eventType: "18",
    object: "",
    days: "",
    from: "",
    to: "",
  });
  // A single day has its own choice; other sets show every day.
  assert.equal(ruleFilterValues({ selector: { weekdays: [3] } }).days, "3");
  assert.equal(ruleFilterValues({ selector: { weekdays: [1, 3] } }).days, "");
});

test("TestU3_31_06_TheListIsAboveTheBaselines", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  const view = html.slice(html.indexOf('id="baselinesView"'));
  assert.ok(
    view.indexOf('id="ruleToggle"') < view.indexOf('id="baselineTable"'),
  );
  assert.match(view, /id="ruleList" hidden/);
});

test("A change for the filters says it covers more than the rows shown", () => {
  assert.match(
    confirmText({ baselines: 5, replaced_rules: 0 }),
    /every other time and zone in the filters, also before a baseline is learned there/,
  );
});

// ------------------------------------------------------------------
// The list in a small fake DOM
// ------------------------------------------------------------------

const realFetch = globalThis.fetch;
let nodes;
let requests;
let rules;
// How the next DELETE answers: a status, or "offline" for a lost connection.
let deleteAnswer;

function node() {
  return {
    hidden: false,
    textContent: "",
    innerHTML: "",
    attributes: {},
    listeners: {},
    setAttribute(name, value) {
      this.attributes[name] = String(value);
    },
    addEventListener(type, listener) {
      this.listeners[type] = listener;
    },
  };
}

beforeEach(() => {
  nodes = {};
  for (const id of [
    "ruleToggle",
    "ruleToggleText",
    "ruleList",
    "ruleTable",
    "ruleEmpty",
    "ruleError",
    "ruleRemoveError",
    "ruleRows",
  ])
    nodes[id] = node();
  // As in index.html: the removal error starts hidden.
  nodes.ruleRemoveError.hidden = true;
  globalThis.document = { getElementById: (id) => nodes[id] ?? null };
  requests = [];
  rules = [limit, ignoreEntries];
  deleteAnswer = 204;
  globalThis.fetch = async (url, options = {}) => {
    requests.push(`${options.method ?? "GET"} ${url}`);
    if (options.method === "DELETE") {
      if (deleteAnswer === "offline") throw new TypeError("Failed to fetch");
      if (deleteAnswer < 300)
        rules = rules.filter((r) => !url.endsWith(`/${r.override_id}`));
      return {
        ok: deleteAnswer < 300,
        status: deleteAnswer,
        json: async () => null,
      };
    }
    const query = new URLSearchParams(url.split("?")[1] ?? "");
    const offset = Number(query.get("offset") ?? 0);
    const body = url.includes("/count")
      ? { total: rules.length, all: rules.length + 3 }
      : rules.slice(offset, offset + Number(query.get("limit") ?? 1000));
    return { ok: true, status: 200, json: async () => body };
  };
});

afterEach(async () => {
  await new Promise((resolve) => setTimeout(resolve, 20));
  delete globalThis.document;
  globalThis.fetch = realFetch;
});

// A click on a row's button, as the list's click listener gets it.
function clickRule(id, action) {
  return nodes.ruleRows.listeners.click({
    target: {
      closest: (selector) =>
        selector === "[data-rule-action]"
          ? {
              dataset: { ruleAction: action },
              closest: () => ({ dataset: { ruleId: id } }),
            }
          : null,
    },
  });
}

test("TestU3_31_06_TheListShowsEveryActiveRule", async () => {
  const shown = [];
  initRules((values) => shown.push(values));
  await loadRules();

  // A page of 20, and one more to know if there is a next page.
  assert.deepEqual(requests, [
    "GET /api/threshold-overrides?limit=21&offset=0",
    "GET /api/threshold-overrides/count",
  ]);
  assert.equal(nodes.ruleToggleText.textContent, "Your rules (2 of 5)");
  assert.equal(nodes.ruleList.hidden, true);
  nodes.ruleToggle.listeners.click();
  assert.equal(nodes.ruleList.hidden, false);
  assert.equal(nodes.ruleToggle.attributes["aria-expanded"], "true");
  assert.match(nodes.ruleRows.innerHTML, /Own limit 0\.3 image units\/s/);
  assert.match(nodes.ruleRows.innerHTML, /Don't flag/);

  clickRule("rule-1", "show");
  assert.deepEqual(shown, [ruleFilterValues(limit)]);
});

test("TestU3_31_07_RemoveAsksFirstThenStopsTheRule", async () => {
  initRules();
  await loadRules();

  await clickRule("rule-2", "remove");
  assert.equal(requests.length, 2);
  assert.match(nodes.ruleRows.innerHTML, /Confirm remove/);

  await clickRule("rule-2", "remove");
  assert.ok(requests.includes("DELETE /api/threshold-overrides/rule-2"));
  assert.equal(nodes.ruleToggleText.textContent, "Your rules (1 of 4)");
  assert.doesNotMatch(nodes.ruleRows.innerHTML, /Don't flag/);
});

test("With no rules the list says what applies", async () => {
  rules = [];
  initRules();
  await loadRules();
  assert.equal(nodes.ruleTable.hidden, true);
  assert.equal(nodes.ruleEmpty.hidden, false);
  assert.equal(nodes.ruleToggleText.textContent, "Your rules (0 of 3)");
  assert.match(nodes.ruleEmpty.textContent, /^No rules yet/);
});

test("TestU3_31_06_TheListFollowsTheBaselineFilters", () => {
  const params = ruleFilterParams(
    new URLSearchParams("camera_id=c1&event_type_id=7&changed=true"),
  );
  // "Show only changed" is about baselines, not rules.
  assert.equal(params.toString(), "camera_id=c1&event_type_id=7");
  assert.equal(RULE_PAGE_SIZE, 20);
  const main = readFileSync(new URL("../js/main.js", import.meta.url), "utf8");
  assert.match(main, /setFiltersListener\(\(\) => void loadRules\(0\)\)/);
});

test("TestU3_31_06_ARuleListLongerThanAPageHasPages", async () => {
  rules = Array.from({ length: RULE_PAGE_SIZE + 1 }, (_, i) => ({
    ...limit,
    override_id: `rule-${i}`,
  }));
  nodes.rulePager = node();
  nodes.ruleNext = node();
  nodes.rulePrev = node();
  initRules();
  await loadRules();
  assert.equal(nodes.ruleRows.innerHTML.match(/<tr /g).length, RULE_PAGE_SIZE);
  assert.equal(nodes.rulePager.hidden, false);
  assert.equal(nodes.ruleNext.disabled, false);
  assert.equal(nodes.rulePrev.disabled, true);
  await nodes.ruleNext.listeners.click();
  assert.ok(
    requests.includes("GET /api/threshold-overrides?limit=21&offset=20"),
  );
});

// The Show/Remove buttons sit in a box inside the cell, so the cell
// keeps the row's height and its border lines up with the rest of the row.
test("the rule actions are wrapped inside their cell", () => {
  const html = ruleRowHtml(limit);
  assert.match(
    html,
    /<td class="rule-actions"><div><button[^>]*data-rule-action="show"/,
  );
});

test("TestU3_31_07_RemovingARuleReloadsTheBaselinesToo", async () => {
  // Arrange
  let changes = 0;
  initRules(undefined, () => changes++);
  await loadRules(0);

  // Act
  await clickRule("rule-1", "remove");
  assert.equal(changes, 0, "asking to confirm changes nothing");
  await clickRule("rule-1", "remove");

  // Assert
  assert.equal(changes, 1);
  assert.doesNotMatch(nodes.ruleRows.innerHTML, /rule-1/);
  assert.equal(nodes.ruleRemoveError.hidden, true);
  const main = readFileSync(new URL("../js/main.js", import.meta.url), "utf8");
  assert.match(
    main,
    /initRules\(\s*\(values\) => void applyBaselineFilters\(values\),\s*\(\) => void refreshBaselines\(\),\s*\)/,
  );
});

test("TestU3_31_07_ARuleRemovedElsewhereCountsAsRemoved", async () => {
  // Arrange: another tab removed the rule after this list was loaded.
  let changes = 0;
  initRules(undefined, () => changes++);
  await loadRules(0);
  rules = [limit];
  deleteAnswer = 404;

  // Act
  await clickRule("rule-2", "remove");
  await clickRule("rule-2", "remove");

  // Assert
  assert.equal(changes, 1);
  assert.equal(nodes.ruleRemoveError.hidden, true);
  assert.doesNotMatch(nodes.ruleRows.innerHTML, /rule-2/);
});

for (const [name, answer] of [
  ["a server error", 500],
  ["a lost connection", "offline"],
]) {
  test(`TestU3_31_07_AFailedRemovalSaysSoAndKeepsTheRule (${name})`, async () => {
    // Arrange
    let changes = 0;
    initRules(undefined, () => changes++);
    await loadRules(0);
    deleteAnswer = answer;

    // Act
    await clickRule("rule-2", "remove");
    await clickRule("rule-2", "remove");

    // Assert: the removal's own message, not the load error.
    assert.equal(nodes.ruleRemoveError.hidden, false);
    assert.equal(nodes.ruleError.hidden, true);
    assert.equal(changes, 0);
    assert.match(nodes.ruleRows.innerHTML, /data-rule-id="rule-2"/);
    assert.doesNotMatch(nodes.ruleRows.innerHTML, /Confirm remove/);
  });
}

test("TestU3_31_07_AFailedRemovalMessageGoesAtTheNextConfirm", async () => {
  // Arrange: a removal failed.
  initRules();
  await loadRules(0);
  deleteAnswer = 503;
  await clickRule("rule-2", "remove");
  await clickRule("rule-2", "remove");
  assert.equal(nodes.ruleRemoveError.hidden, false);

  // Act: asking again keeps the message, confirming tries again.
  deleteAnswer = 204;
  await clickRule("rule-2", "remove");
  assert.equal(nodes.ruleRemoveError.hidden, false);
  await clickRule("rule-2", "remove");

  // Assert
  assert.equal(nodes.ruleRemoveError.hidden, true);
  assert.doesNotMatch(nodes.ruleRows.innerHTML, /rule-2/);
});

test("TestU3_31_07_RemovingTheOnlyRuleOnTheLastPageShowsThePreviousPage", async () => {
  // Arrange: 41 rules, so page 3 holds only rule-40.
  rules = Array.from({ length: 2 * RULE_PAGE_SIZE + 1 }, (_, i) => ({
    ...limit,
    override_id: `rule-${i}`,
  }));
  nodes.rulePager = node();
  nodes.ruleNext = node();
  nodes.rulePrev = node();
  initRules();
  await loadRules(2);
  assert.equal(nodes.ruleRows.innerHTML.match(/<tr /g).length, 1);

  // Act
  await clickRule("rule-40", "remove");
  await clickRule("rule-40", "remove");

  // Assert: page 2 with its rules and pager, not "No rules yet".
  assert.ok(
    requests.includes("GET /api/threshold-overrides?limit=21&offset=20"),
  );
  assert.equal(nodes.ruleRows.innerHTML.match(/<tr /g).length, RULE_PAGE_SIZE);
  assert.match(nodes.ruleRows.innerHTML, /data-rule-id="rule-20"/);
  assert.equal(nodes.ruleTable.hidden, false);
  assert.equal(nodes.ruleEmpty.hidden, true);
  assert.equal(nodes.rulePager.hidden, false);
  assert.equal(nodes.rulePrev.disabled, false);
  assert.equal(nodes.ruleNext.disabled, true);
  await loadRules(0);
});

test("TestU3_31_07_RemovingTheLastRuleOfAllSaysThereAreNone", async () => {
  // Arrange: one rule, on the first page.
  rules = [limit];
  initRules();
  await loadRules(0);

  // Act
  await clickRule("rule-1", "remove");
  await clickRule("rule-1", "remove");

  // Assert: page 1 is not left for a page before it.
  assert.equal(nodes.ruleTable.hidden, true);
  assert.equal(nodes.ruleEmpty.hidden, false);
  assert.match(nodes.ruleEmpty.textContent, /^No rules yet/);
  assert.equal(
    requests.filter((r) => r.startsWith("GET /api/threshold-overrides?"))
      .length,
    2,
  );
});
