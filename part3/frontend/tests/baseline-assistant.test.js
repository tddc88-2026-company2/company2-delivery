// T3-29: "✦ Ask or change with AI" in the Baselines view.
import { afterEach, beforeEach, test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  ask,
  basedOnText,
  EXAMPLES,
  examplesHtml,
  initAssistant,
  proposalBody,
  removalErrorText,
  resultHtml,
  withOption,
} from "../js/baseline-assistant.js";
import { ruleRowHtml } from "../js/baseline-rules.js";

const proposal = {
  kind: "proposal",
  sentences: [
    "Flag Loitering above 3 min for people in Parking on Camera 1 on weekdays between 10:00 and 13:00.",
    "It covers 12 baselines now, and every other time and zone in it.",
  ],
  selector: {
    camera_id: "c1",
    zone_id: "z1",
    event_type_id: 1,
    object_type: "human",
    weekdays: [1, 2, 3, 4, 5],
    slot_from: 20,
    slot_to: 25,
  },
  mode: "value",
  value: 180,
  baselines: 12,
};

const answer = {
  kind: "answer",
  sentences: [
    "Mostly the default for Fast movement for people on Thursdays.",
    "The rest follow your rules:",
  ],
  items: ["Flag Fast movement above 0.3 image units/s on Camera 1."],
  selector: { event_type_id: 7, weekdays: [4], object_type: "human" },
  based_on: 96,
};

const clarify = {
  kind: "clarify",
  sentences: ["There are several zones called “Parking”. Which one?"],
  options: ["Parking on Camera 1", "Parking on Camera 2"],
};

test("TestU3_29_01_AProposalSaysTheChangeAndHasConfirmAndReject", () => {
  const html = resultHtml(proposal);
  assert.match(html, /Flag Loitering above 3 min for people in Parking/);
  assert.match(html, /It covers 12 baselines now/);
  assert.match(html, /data-assist="confirm">Confirm</);
  assert.match(html, /data-assist="reject">Reject</);
  assert.match(html, /data-assist="show">Show baselines</);
});

test("TestU3_29_02_AConfirmedChangeIsSavedAsMadeWithAi", () => {
  assert.deepEqual(proposalBody(proposal), {
    selector: proposal.selector,
    mode: "value",
    value: 180,
    source: "ai",
  });
  assert.deepEqual(proposalBody({ ...proposal, mode: "ignore" }), {
    selector: proposal.selector,
    mode: "ignore",
    source: "ai",
  });
  // A Flag proposal saves the severity it names.
  assert.deepEqual(
    proposalBody({ ...proposal, mode: "flag", severity: "medium" }),
    { selector: proposal.selector, mode: "flag", severity: "medium", source: "ai" },
  );
});

test("TestU3_29_05_AnAnswerListsItsRulesAndWhatItIsBasedOn", () => {
  const html = resultHtml(answer);
  assert.match(html, /Mostly the default for Fast movement/);
  assert.match(html, /<li>Flag Fast movement above 0\.3 image units\/s/);
  assert.match(html, /Based on 96 baselines · <button[^>]*>Show</);
  assert.equal(basedOnText(1), "Based on 1 baseline");
  assert.equal(basedOnText(undefined), "");
});

test("TestU3_29_04_AQuestionBackOffersItsChoices", () => {
  const html = resultHtml(clarify);
  assert.match(html, /several zones called “Parking”/);
  assert.equal(html.match(/data-assist="option"/g).length, 2);
  assert.equal(
    withOption(" don't flag zone entries in Parking ", "Parking on Camera 1"),
    "don't flag zone entries in Parking (Parking on Camera 1)",
  );
  // The AI's text is escaped.
  assert.match(
    resultHtml({ kind: "clarify", sentences: ["<b>x</b>"] }),
    /&lt;b&gt;x&lt;\/b&gt;/,
  );
});

test("TestU3_29_06_YourRulesSaysEachRuleInWordsAndWhoMadeIt", () => {
  const rule = {
    override_id: "r1",
    selector: { event_type_id: 1 },
    mode: "value",
    value: 180,
    unit: "seconds",
    source: "ai",
    description: "Flag Loitering above 3 min everywhere.",
    baselines: 0,
  };
  const html = ruleRowHtml(rule);
  assert.match(html, /<td>Flag Loitering above 3 min everywhere\.<\/td>/);
  assert.match(html, /class="rule-by ai">AI</);
  assert.match(
    ruleRowHtml({ ...rule, source: "manual" }),
    /class="rule-by">User</,
  );
  const page = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  assert.match(page, /<th>Made by<\/th>/);
});

test("TestU3_29_07_TheCardIsAboveTheFiltersAndHiddenByDefault", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  const view = html.slice(html.indexOf('id="baselinesView"'));
  assert.ok(
    view.indexOf('id="assistCard"') < view.indexOf('id="baselineFilters"'),
  );
  assert.match(view, /<section[^>]*id="assistCard"[^>]*hidden/s);
});

// ------------------------------------------------------------------
// The card in a small fake DOM
// ------------------------------------------------------------------

const realFetch = globalThis.fetch;
let nodes;
let requests;
let answers;

function node() {
  const classes = new Set();
  return {
    hidden: false,
    disabled: false,
    value: "",
    textContent: "",
    innerHTML: "",
    attributes: {},
    listeners: {},
    classList: {
      toggle: (name, on) => (on ? classes.add(name) : classes.delete(name)),
      contains: (name) => classes.has(name),
    },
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
    "assistCard",
    "assistForm",
    "assistText",
    "assistSend",
    "assistStatus",
    "assistResult",
    "assistExamples",
    "assistHelp",
    "assistHelpButton",
  ])
    nodes[id] = node();
  nodes.assistCard.hidden = true;
  globalThis.document = { getElementById: (id) => nodes[id] ?? null };
  requests = [];
  answers = [];
  globalThis.fetch = async (url, options = {}) => {
    requests.push({
      call: `${options.method ?? "GET"} ${url}`,
      body: options.body ? JSON.parse(options.body) : undefined,
    });
    const { status = 200, body, offline = false } = answers.shift();
    if (offline) throw new TypeError("Failed to fetch");
    return { ok: status < 400, status, json: async () => body };
  };
});

afterEach(async () => {
  await new Promise((resolve) => setTimeout(resolve, 20));
  delete globalThis.document;
  globalThis.fetch = realFetch;
});

function click(action, extra = {}) {
  return nodes.assistResult.listeners.click({
    target: {
      closest: () => ({ dataset: { assist: action, ...extra } }),
    },
  });
}

test("TestU3_29_07_WithoutAiTheCardStaysHidden", async () => {
  answers.push({ body: { available: false } });
  await initAssistant();
  assert.equal(nodes.assistCard.hidden, true);
  answers.push({ body: { available: true } });
  await initAssistant();
  assert.equal(nodes.assistCard.hidden, false);
});

test("TestU3_29_02_ConfirmSavesTheProposalAndReloads", async () => {
  let saved = 0;
  answers.push({ body: { available: true } });
  await initAssistant(() => (saved += 1));

  answers.push({ body: proposal });
  const asking = ask("flag loitering above 3 minutes");
  assert.equal(nodes.assistStatus.textContent, "Reading…");
  await asking;
  assert.deepEqual(requests[1], {
    call: "POST /api/baselines/assistant",
    body: { text: "flag loitering above 3 minutes" },
  });
  assert.match(nodes.assistResult.innerHTML, /Confirm/);

  answers.push({ body: { override_id: "r1" } });
  await click("confirm");
  assert.deepEqual(requests[2], {
    call: "POST /api/threshold-overrides",
    body: proposalBody(proposal),
  });
  assert.equal(saved, 1);
  assert.equal(nodes.assistResult.innerHTML, "");
});

test("TestU3_29_03_RejectSavesNothing", async () => {
  answers.push({ body: { available: true } });
  await initAssistant();
  answers.push({ body: proposal });
  await ask("flag loitering above 3 minutes");

  await click("reject");

  assert.equal(requests.length, 2);
  assert.equal(nodes.assistResult.innerHTML, "");
});

test("TestU3_29_04_PickingAnOptionAsksAgainWithIt", async () => {
  answers.push({ body: { available: true } });
  await initAssistant();
  answers.push({ body: clarify });
  await ask("don't flag zone entries in Parking");

  answers.push({ body: proposal });
  await click("option", { option: "1" });

  assert.equal(
    requests[2].body.text,
    "don't flag zone entries in Parking (Parking on Camera 2)",
  );
});

test("Show sets the filters to what the result is about", async () => {
  const shown = [];
  answers.push({ body: { available: true } });
  await initAssistant(undefined, (values) => shown.push(values));
  answers.push({ body: answer });
  await ask("which threshold applies?");
  await click("show");
  assert.deepEqual(shown, [
    {
      camera: "",
      zone: "",
      eventType: "7",
      object: "human",
      days: "4",
      from: "",
      to: "",
    },
  ]);
});

test("An error from Part 3 is shown in the card", async () => {
  answers.push({ body: { available: true } });
  await initAssistant();
  answers.push({ status: 503, body: { detail: "The AI service is busy." } });
  await ask("flag loitering");
  assert.equal(nodes.assistStatus.textContent, "The AI service is busy.");
  assert.equal(nodes.assistStatus.classList.contains("error"), true);
});

test("TestU3_29_09_WhatCanIAskShowsExamplesWithoutFillingTheCard", async () => {
  const html = examplesHtml();
  assert.equal(html.match(/data-example=/g).length, EXAMPLES.length);
  assert.match(html, /You can write, for example:/);
  assert.match(html, /Remove the rules made with AI/);
  // The examples sit in a popover next to the title, not under the field.
  const page = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  const card = page.slice(page.indexOf('id="assistCard"'));
  assert.ok(
    card.indexOf('id="assistExamples"') < card.indexOf('id="assistForm"'),
  );
  assert.match(card, /What can I ask\?/);

  answers.push({ body: { available: true } });
  await initAssistant();
  assert.equal(nodes.assistExamples.innerHTML, html);

  // A click (or tap) opens the list; picking one puts it in the field
  // and closes the list; nothing is sent yet.
  nodes.assistHelpButton.listeners.click();
  assert.equal(nodes.assistHelp.classList.contains("open"), true);
  assert.equal(nodes.assistHelpButton.attributes["aria-expanded"], "true");
  nodes.assistExamples.listeners.click({
    target: { closest: () => ({ dataset: { example: "5" } }) },
  });
  assert.equal(nodes.assistText.value, EXAMPLES[5]);
  assert.equal(nodes.assistHelp.classList.contains("open"), false);
  assert.equal(nodes.assistHelp.classList.contains("closed"), true);
  assert.equal(nodes.assistHelpButton.attributes["aria-expanded"], "false");
  assert.equal(requests.length, 1);

  // Under the mouse it opens again once the mouse has left it.
  nodes.assistHelp.listeners.mouseleave();
  assert.equal(nodes.assistHelp.classList.contains("closed"), false);
});

test("TestU3_29_10_ConfirmingARemovalClosesEachRule", async () => {
  let saved = 0;
  answers.push({ body: { available: true } });
  await initAssistant(() => (saved += 1));
  const removal = {
    kind: "proposal",
    sentences: ["Remove 2 rules made with AI?"],
    items: ["Flag Loitering above 3 min everywhere.", "Don't flag Zone entry."],
    remove_ids: ["r1", "r2"],
  };
  answers.push({ body: removal });
  await ask("Remove the rules made with AI");
  assert.doesNotMatch(nodes.assistResult.innerHTML, /Show baselines/);
  assert.match(
    nodes.assistResult.innerHTML,
    /<li>Don't flag Zone entry\.<\/li>/,
  );

  answers.push({ status: 204 }, { status: 204 });
  await click("confirm");
  assert.deepEqual(
    requests.slice(2).map((r) => r.call),
    [
      "DELETE /api/threshold-overrides/r1",
      "DELETE /api/threshold-overrides/r2",
    ],
  );
  assert.equal(saved, 1);
  assert.equal(nodes.assistResult.innerHTML, "");
});

// A removal proposal for three rules, shown in the card. card.saved
// counts the reloads of the lists.
async function askForRemoval() {
  const card = { saved: 0 };
  answers.push({ body: { available: true } });
  await initAssistant(() => (card.saved += 1));
  answers.push({
    body: {
      kind: "proposal",
      sentences: ["Remove 3 rules made with AI?"],
      items: ["Rule one.", "Rule two.", "Rule three."],
      remove_ids: ["r1", "r2", "r3"],
    },
  });
  await ask("Remove the rules made with AI");
  return card;
}

function deletes() {
  return requests
    .map((r) => r.call)
    .filter((call) => call.startsWith("DELETE"));
}

test("TestU3_29_10_APartlyFailedRemovalReloadsTheListsAndSaysHowFarItGot", async () => {
  const card = await askForRemoval();
  answers.push({ status: 204 }, { status: 500 });

  await click("confirm");

  assert.deepEqual(deletes(), [
    "DELETE /api/threshold-overrides/r1",
    "DELETE /api/threshold-overrides/r2",
  ]);
  assert.equal(card.saved, 1);
  assert.equal(nodes.assistStatus.hidden, false);
  assert.equal(
    nodes.assistStatus.textContent,
    "Removed 1 of 3 rules. Could not remove the rest. Try again.",
  );
  assert.equal(nodes.assistStatus.classList.contains("error"), true);
  assert.match(nodes.assistResult.innerHTML, /data-assist="confirm">Confirm</);
});

test("TestU3_29_10_ARemovalWhoseFirstRuleFailsReloadsNothing", async () => {
  const card = await askForRemoval();
  answers.push({ status: 500 });

  await click("confirm");

  assert.deepEqual(deletes(), ["DELETE /api/threshold-overrides/r1"]);
  assert.equal(card.saved, 0);
  assert.equal(
    nodes.assistStatus.textContent,
    "Could not remove the rules. Try again.",
  );
  assert.match(nodes.assistResult.innerHTML, /data-assist="confirm">Confirm</);
});

test("TestU3_29_10_ALostConnectionDuringARemovalShowsAMessageForTheUser", async () => {
  const card = await askForRemoval();
  answers.push({ status: 204 }, { offline: true });

  await click("confirm");

  assert.equal(card.saved, 1);
  assert.equal(
    nodes.assistStatus.textContent,
    "Removed 1 of 3 rules. Could not remove the rest. Try again.",
  );
});

test("TestU3_29_10_ConfirmAgainAfterAPartlyFailedRemovalRemovesTheRest", async () => {
  const card = await askForRemoval();
  answers.push({ status: 204 }, { status: 500 });
  await click("confirm");
  // The rule removed the first time is already closed and answers 404.
  answers.push({ status: 404 }, { status: 204 }, { status: 204 });

  await click("confirm");

  assert.deepEqual(deletes().slice(2), [
    "DELETE /api/threshold-overrides/r1",
    "DELETE /api/threshold-overrides/r2",
    "DELETE /api/threshold-overrides/r3",
  ]);
  assert.equal(card.saved, 2);
  assert.equal(nodes.assistStatus.hidden, true);
  assert.equal(nodes.assistResult.innerHTML, "");
});

test("TestU3_29_03_RejectAfterAFailedConfirmClearsTheError", async () => {
  await askForRemoval();
  answers.push({ status: 204 }, { status: 500 });
  await click("confirm");
  assert.equal(nodes.assistStatus.hidden, false);

  await click("reject");

  assert.equal(nodes.assistStatus.hidden, true);
  assert.equal(nodes.assistStatus.textContent, "");
  assert.equal(nodes.assistResult.innerHTML, "");
});

test("TestU3_29_02_ALostConnectionWhenSavingShowsAMessageForTheUser", async () => {
  let saved = 0;
  answers.push({ body: { available: true } });
  await initAssistant(() => (saved += 1));
  answers.push({ body: proposal });
  await ask("flag loitering above 3 minutes");
  answers.push({ offline: true });

  await click("confirm");

  // The request may have reached Part 3, so the lists are reloaded.
  assert.equal(saved, 1);
  assert.equal(nodes.assistStatus.textContent, "Could not save the change.");
  assert.match(nodes.assistResult.innerHTML, /data-assist="confirm">Confirm</);
});

test("TestU3_29_02_AServerErrorWhenSavingShowsItsTextAndReloadsNothing", async () => {
  let saved = 0;
  answers.push({ body: { available: true } });
  await initAssistant(() => (saved += 1));
  answers.push({ body: proposal });
  await ask("flag loitering above 3 minutes");
  answers.push({
    status: 500,
    body: { detail: "The rule could not be saved." },
  });

  await click("confirm");

  assert.equal(saved, 0);
  assert.equal(nodes.assistStatus.textContent, "The rule could not be saved.");
  assert.match(nodes.assistResult.innerHTML, /data-assist="confirm">Confirm</);
});

test("A removal error says how many rules were removed", () => {
  assert.equal(
    removalErrorText(2, 5),
    "Removed 2 of 5 rules. Could not remove the rest. Try again.",
  );
  assert.equal(
    removalErrorText(0, 5),
    "Could not remove the rules. Try again.",
  );
  assert.equal(
    removalErrorText(0, 1),
    "Could not remove the rule. Try again.",
  );
});
