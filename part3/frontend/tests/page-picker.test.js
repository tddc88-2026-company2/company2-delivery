// T3-19, U3-19-04: go straight to a page in the Event log, Saved and
// Baselines.
import { afterEach, test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  initPagePicker,
  pageCount,
  parsePage,
  showPage,
} from "../js/page-picker.js";

let page;

function fakePager(prefix) {
  page = {
    [`${prefix}PageInput`]: {
      value: "",
      disabled: false,
      listeners: {},
      addEventListener(type, listener) {
        this.listeners[type] = listener;
      },
    },
    [`${prefix}PageTotal`]: { textContent: "" },
  };
  globalThis.document = { getElementById: (id) => page[id] };
  return page[`${prefix}PageInput`];
}

afterEach(() => {
  delete globalThis.document;
});

test("TestU3_19_04_APageIsReadAsANumberWithinTheTotal", () => {
  assert.equal(parsePage("3", 28), 2);
  assert.equal(parsePage(" 28 ", 28), 27);
  for (const text of ["", "0", "29", "-1", "2.5", "abc", "1e2"]) {
    assert.equal(parsePage(text, 28), null, text);
  }
  // Before the total is known, no page can be asked for.
  assert.equal(parsePage("1", null), null);
  assert.equal(parsePage("40", null), null);
});

test("TestU3_19_02_PagesFollowTheTotal", () => {
  assert.equal(pageCount(0, 50), 1);
  assert.equal(pageCount(50, 50), 1);
  assert.equal(pageCount(51, 50), 2);
  assert.equal(pageCount(undefined, 50), null);
});

test("TestU3_19_04_ThePagerShowsTheCurrentPageAndTheTotal", () => {
  const input = fakePager("eventLog");

  showPage("eventLog", 2, 28);

  assert.equal(input.value, "3");
  assert.equal(page.eventLogPageTotal.textContent, "of 28");
  assert.equal(input.disabled, false);
});

test("One page leaves nothing to choose", () => {
  const input = fakePager("saved");

  showPage("saved", 0, 1);

  assert.equal(input.disabled, true);
});

test("TestU3_19_04_ChoosingAPageGoesStraightToIt", () => {
  const input = fakePager("baseline");
  const asked = [];
  initPagePicker("baseline", (requested) => asked.push(requested));
  showPage("baseline", 0, 28);

  input.value = "17";
  input.listeners.change();

  assert.deepEqual(asked, [16]);
});

test("A page that does not exist puts the current one back", () => {
  const input = fakePager("eventLog");
  const asked = [];
  initPagePicker("eventLog", (requested) => asked.push(requested));
  showPage("eventLog", 4, 28);

  for (const text of ["99", "0", "x"]) {
    input.value = text;
    input.listeners.change();
    assert.equal(input.value, "5", text);
  }
  // Choosing the page already shown loads nothing.
  input.value = "5";
  input.listeners.change();
  assert.deepEqual(asked, []);
});

test("TestU3_19_04_NoPageIsLoadedWhileTheTotalIsUnknown", () => {
  const input = fakePager("saved");
  const asked = [];
  initPagePicker("saved", (requested) => asked.push(requested));
  // Each load shows the page before its count answers, or if it fails.
  showPage("saved", 1, null);

  input.value = "999";
  input.listeners.change();

  assert.deepEqual(asked, []);
  assert.equal(input.value, "2");

  // Once the total is known, a page within it loads.
  showPage("saved", 1, 5);
  input.value = "5";
  input.listeners.change();
  assert.deepEqual(asked, [4]);
});

test("Every list has the page field, and Baselines no introduction", () => {
  const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
  for (const prefix of ["eventLog", "saved", "baseline"]) {
    assert.match(
      html,
      new RegExp(`<label for="${prefix}PageInput">Page</label>`),
    );
    assert.match(html, new RegExp(`id="${prefix}PageTotal"`));
    // "Page 2 of 5" is still read out for screen readers.
    assert.match(
      html,
      new RegExp(`class="visually-hidden"\\s+id="${prefix}PageLabel"`),
    );
  }
  assert.doesNotMatch(html, /What is usual for each camera/);
});
