import { afterEach, test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  addMonths,
  dateLabel,
  hourOptions,
  minuteOptions,
  monthDays,
  monthLabel,
  monthOf,
  withTimePart,
  initFilterControls,
} from "../js/filter-controls.js";
import {
  applyFilters,
  clearFilters,
  listenToFilters,
  loadFilterOptions,
} from "../js/anomaly-filters.js";
import { addDays, stockholmDate } from "../js/day-view.js";

test("A calendar shows six weeks from the Monday on or before the 1st", () => {
  // 1 November 2026 is a Sunday.
  const days = monthDays("2026-11");
  assert.equal(days.length, 42);
  assert.equal(days[0], "2026-10-26");
  assert.equal(days[6], "2026-11-01");
  assert.equal(days.at(-1), "2026-12-06");
  // June 2026 starts on a Monday, so the grid does too.
  assert.equal(monthDays("2026-06")[0], "2026-06-01");
});

test("Months move across years", () => {
  assert.equal(monthOf("2026-11-19"), "2026-11");
  assert.equal(addMonths("2026-12", 1), "2027-01");
  assert.equal(addMonths("2026-01", -1), "2025-12");
});

test("The calendar's button and heading name the date and month", () => {
  assert.equal(dateLabel("2026-11-19"), "19 Nov 2026");
  assert.equal(monthLabel("2026-11"), "November 2026");
});

test("The time picker offers every hour and every 5 minutes", () => {
  const hours = hourOptions();
  assert.equal(hours.length, 24);
  assert.deepEqual([hours[0], hours[9], hours[23]], ["00", "09", "23"]);
  const minutes = minuteOptions();
  assert.equal(minutes.length, 12);
  assert.deepEqual(minutes.slice(0, 3), ["00", "05", "10"]);
  assert.equal(minutes.at(-1), "55");
});

test("The end time can also end an hour at :59", () => {
  const minutes = minuteOptions(5, { endOfHour: true });
  assert.equal(minutes.length, 13);
  assert.equal(minutes.at(-1), "59");
});

test("Picking an hour or a minute keeps the other part", () => {
  assert.equal(withTimePart("", { hour: "09" }), "09:00");
  assert.equal(withTimePart("", { minute: "30" }), "00:30");
  assert.equal(withTimePart("09:15", { hour: "17" }), "17:15");
  assert.equal(withTimePart("09:15", { minute: "45" }), "09:45");
});

// ------------------------------------------------------------------
// A time and its date, in a small fake DOM
// ------------------------------------------------------------------

function fakeField(value = "") {
  return {
    value,
    listeners: {},
    addEventListener(type, listener) {
      this.listeners[type] = listener;
    },
    dispatchEvent(event) {
      this.listeners[event.type]?.(event);
    },
  };
}

// A page's start or end, as in index.html: a date picker and a time list
// for its hidden time field.
function fakeBoundary(prefix, which) {
  const cap = which === "start" ? "Start" : "End";
  const ids = { date: `${prefix}${cap}Date`, time: `${prefix}${cap}Time` };
  const classes = new Set();
  const panel = {
    hidden: true,
    innerHTML: "",
    listeners: {},
    classList: {
      toggle: (name, on) => (on ? classes.add(name) : classes.delete(name)),
      contains: (name) => classes.has(name),
    },
    querySelectorAll: () => [],
    addEventListener(type, listener) {
      this.listeners[type] = listener;
    },
  };
  const parts = {
    ".time-button": {
      disabled: false,
      listeners: {},
      setAttribute() {},
      addEventListener(type, listener) {
        this.listeners[type] = listener;
      },
      focus() {},
    },
    ".time-value": { textContent: "" },
    ".time-panel": panel,
  };
  const box = {
    dataset: {
      timeFor: ids.time,
      date: ids.date,
      empty: which === "start" ? "Start of day" : "End of day",
    },
    listeners: {},
    querySelector: (selector) => parts[selector],
    addEventListener(type, listener) {
      this.listeners[type] = listener;
    },
    contains: () => false,
  };
  const fields = { [ids.date]: fakeField(), [ids.time]: fakeField() };
  return { box, parts, panel, fields, ids };
}

// A fake element with the parts of the DOM the calendar uses.
function fakeElement(extra = {}) {
  const classes = new Set();
  return {
    dataset: {},
    attributes: {},
    textContent: "",
    disabled: false,
    listeners: {},
    classList: {
      toggle: (name, on) => (on ? classes.add(name) : classes.delete(name)),
      contains: (name) => classes.has(name),
    },
    setAttribute(name, value) {
      this.attributes[name] = value;
    },
    getAttribute(name) {
      return this.attributes[name] ?? null;
    },
    removeAttribute(name) {
      delete this.attributes[name];
    },
    addEventListener(type, listener) {
      this.listeners[type] = listener;
    },
    focus() {},
    ...extra,
  };
}

// A page's start or end calendar, as in index.html.
function fakeCalendar(prefix, which) {
  const cap = which === "start" ? "Start" : "End";
  const ids = {
    date: `${prefix}${cap}Date`,
    other: `${prefix}${cap === "Start" ? "End" : "Start"}Date`,
  };
  const days = Array.from({ length: 42 }, () => fakeElement());
  const heading = fakeElement();
  const next = fakeElement();
  const panel = fakeElement({
    hidden: true,
    innerHTML: "",
    querySelectorAll: () => days,
    querySelector: (selector) => (selector === ".date-month" ? heading : next),
  });
  const parts = {
    ".date-button": fakeElement(),
    ".date-value": fakeElement(),
    ".date-panel": panel,
  };
  const box = fakeElement({
    dataset: {
      dateFor: ids.date,
      other: ids.other,
      end: String(which === "end"),
      empty: "Any date",
    },
    querySelector: (selector) => parts[selector],
    contains: () => false,
  });
  const fields = { [ids.date]: fakeField(), [ids.other]: fakeField() };
  return { box, parts, panel, days, heading, next, fields, ids };
}

function fakePage(boxes, calendars = []) {
  const fields = Object.assign(
    {},
    ...[...calendars, ...boxes].map((b) => b.fields),
  );
  globalThis.document = {
    getElementById: (id) => fields[id],
    querySelectorAll: (selector) =>
      ({
        ".time-select": boxes.map((b) => b.box),
        ".date-select": calendars.map((c) => c.box),
      })[selector] ?? [],
    addEventListener() {},
  };
  initFilterControls();
  return fields;
}

afterEach(() => {
  delete globalThis.document;
});

test("TestU3_04_01_ATimeNeedsItsDate", () => {
  // Each end is a date with an optional time.
  const start = fakeBoundary("eventLog", "start");
  const fields = fakePage([start]);
  const button = start.parts[".time-button"];
  const text = start.parts[".time-value"];
  assert.equal(button.disabled, true);
  assert.equal(text.textContent, "Start of day");

  fields.eventLogStartDate.value = "2026-11-21";
  fields.eventLogStartDate.dispatchEvent({ type: "input" });
  assert.equal(button.disabled, false);

  fields.eventLogStartTime.value = "19:00";
  fields.eventLogStartDate.value = "";
  fields.eventLogStartDate.dispatchEvent({ type: "input" });
  assert.equal(fields.eventLogStartTime.value, "");
  assert.equal(button.disabled, true);
  assert.equal(text.textContent, "Start of day");
});

test("Picking a start time leaves the end time alone", () => {
  // The daily times filled each other in; the ends are separate
  // now.
  const start = fakeBoundary("eventLog", "start");
  const end = fakeBoundary("eventLog", "end");
  const fields = fakePage([start, end]);
  fields.eventLogStartDate.value = "2026-11-21";
  fields.eventLogStartDate.dispatchEvent({ type: "input" });
  let changes = 0;
  fields.eventLogStartTime.listeners.change = () => changes++;

  start.panel.listeners.click({
    target: {
      closest: () => ({
        classList: { contains: () => false },
        dataset: { hour: "19" },
      }),
    },
  });

  assert.equal(fields.eventLogStartTime.value, "19:00");
  assert.equal(start.parts[".time-value"].textContent, "19:00");
  assert.equal(changes, 1);
  assert.equal(fields.eventLogEndTime.value, "");
  assert.equal(end.parts[".time-value"].textContent, "End of day");
});

test("TestU3_20_08_ClearAllEmptiesTheDatesAndTimes", () => {
  for (const prefix of ["eventLog", "saved"]) {
    const start = fakeBoundary(prefix, "start");
    const end = fakeBoundary(prefix, "end");
    const fields = fakePage([start, end]);
    fields[start.ids.date].value = "2026-11-21";
    fields[start.ids.time].value = "19:00";
    fields[end.ids.date].value = "2026-11-22";
    fields[end.ids.time].value = "01:00";

    clearFilters({
      startDate: start.ids.date,
      endDate: end.ids.date,
      startTime: start.ids.time,
      endTime: end.ids.time,
    });

    for (const id of Object.keys(fields))
      assert.equal(fields[id].value, "", id);
    for (const [box, empty] of [
      [start, "Start of day"],
      [end, "End of day"],
    ]) {
      assert.equal(box.parts[".time-value"].textContent, empty, prefix);
      assert.equal(box.parts[".time-button"].disabled, true, prefix);
    }
  }
});

test("TestU3_04_01_PickingADayInTheCalendarSetsTheDate", () => {
  // The site's own calendar, in place of the browser's.
  const calendar = fakeCalendar("eventLog", "start");
  const fields = fakePage([], [calendar]);
  const date = fields.eventLogStartDate;
  const events = [];
  date.listeners.input = () => events.push("input");
  date.listeners.change = () => events.push(`change ${date.value}`);
  fields.eventLogEndDate.value = "2026-11-24";
  assert.equal(calendar.parts[".date-value"].textContent, "Any date");

  calendar.parts[".date-button"].listeners.click();
  assert.equal(calendar.panel.hidden, false);
  // Opens on today's month, and nothing after today can be picked.
  const today = stockholmDate();
  assert.equal(calendar.heading.textContent, monthLabel(monthOf(today)));
  assert.equal(calendar.next.disabled, true);
  const tomorrow = calendar.days.find(
    (day) => day.dataset.date === addDays(today, 1),
  );
  if (tomorrow) assert.equal(tomorrow.disabled, true);

  // Back to November 2026, where the end is outlined.
  // (The test runs on or after that month.)
  for (let i = 0; calendar.heading.textContent !== "November 2026"; i++) {
    assert.ok(i < 600, "November 2026 is in the past");
    calendar.panel.listeners.click({
      target: { closest: () => ({ dataset: { month: "-1" } }) },
    });
  }
  const day = (value) => calendar.days.find((d) => d.dataset.date === value);
  assert.equal(day("2026-11-24").classList.contains("is-other"), true);

  calendar.panel.listeners.click({
    target: { closest: () => day("2026-11-19") },
  });
  assert.equal(date.value, "2026-11-19");
  assert.deepEqual(events, ["input", "change 2026-11-19"]);
  assert.equal(calendar.panel.hidden, true);
  assert.equal(calendar.parts[".date-value"].textContent, "19 Nov 2026");

  // Reopened, the days up to the end are shaded.
  calendar.parts[".date-button"].listeners.click();
  assert.equal(day("2026-11-19").attributes["aria-pressed"], "true");
  assert.equal(day("2026-11-21").classList.contains("is-between"), true);
  assert.equal(day("2026-11-18").classList.contains("is-between"), false);

  // "Any date" empties it.
  calendar.panel.listeners.click({
    target: { closest: () => ({ dataset: { pick: "" } }) },
  });
  assert.equal(date.value, "");
  assert.equal(calendar.parts[".date-value"].textContent, "Any date");
});

test("TestU3_04_01_TabReachesADayAfterChangingMonth", () => {
  // After Previous month, a month without the chosen date
  // must still have one day that Tab reaches.
  const calendar = fakeCalendar("eventLog", "start");
  const fields = fakePage([], [calendar]);
  const tabbable = () =>
    calendar.days
      .filter((day) => day.tabIndex === 0)
      .map((d) => d.dataset.date);
  const previous = () =>
    calendar.panel.listeners.click({
      target: { closest: () => ({ dataset: { month: "-1" } }) },
    });
  const today = stockholmDate();

  // No date chosen: today, then the 1st of each earlier month.
  calendar.parts[".date-button"].listeners.click();
  assert.deepEqual(tabbable(), [today]);
  previous();
  const shown = addMonths(monthOf(today), -1);
  assert.deepEqual(tabbable(), [`${shown}-01`]);

  // A chosen date stays the one Tab reaches in the months that show it.
  fields.eventLogStartDate.value = `${shown}-15`;
  calendar.parts[".date-button"].listeners.click();
  calendar.parts[".date-button"].listeners.click();
  assert.deepEqual(tabbable(), [`${shown}-15`]);
  previous();
  previous();
  assert.deepEqual(tabbable(), [`${addMonths(shown, -2)}-01`]);
});

// Safari focuses a clicked button only when it has a tabindex. A
// button without one moves focus out of its picker on mouse-down, so the
// picker closes before the click is handled.
test("Every button in the calendar and the time list has a tabindex", () => {
  const calendar = fakeCalendar("eventLog", "start");
  const start = fakeBoundary("eventLog", "start");
  fakePage([start], [calendar]);

  for (const [name, html] of [
    ["calendar", calendar.panel.innerHTML],
    ["time list", start.panel.innerHTML],
  ]) {
    const buttons = html.match(/<button\b[^>]*>/g) ?? [];
    assert.ok(buttons.length > 0, `${name} has no buttons`);
    for (const button of buttons)
      assert.match(button, /\btabindex="(0|-1)"/, `${name}: ${button}`);
  }
});

// A time list whose panel holds a fake button for each hour and minute in
// its HTML, as the browser would, on a page with the given calendars.
function fakeTimeList(calendars = []) {
  const start = fakeBoundary("eventLog", "start");
  const buttons = {};
  let focused = null;
  let focusOptions;
  start.panel.querySelectorAll = (selector) => {
    const key = selector.match(/^\[data-(hour|minute)\]$/)?.[1];
    if (!key) return [];
    buttons[key] ??= [
      ...start.panel.innerHTML.matchAll(
        new RegExp(`data-${key}="(\\d+)"`, "g"),
      ),
    ].map(([, value]) =>
      fakeElement({
        dataset: { [key]: value },
        parentElement: {},
        focus(options) {
          focused = this;
          focusOptions = options;
        },
      }),
    );
    return buttons[key];
  };
  const fields = fakePage([start], calendars);
  const button = (key, value) =>
    buttons[key].find((b) => b.dataset[key] === value);
  const tabStops = (key) =>
    buttons[key].filter((b) => b.tabIndex === 0).map((b) => b.dataset[key]);
  const arrow = (key, value, direction) =>
    start.panel.listeners.keydown({
      key: direction,
      target: button(key, value),
      preventDefault() {},
    });
  // A click, or Enter on the focused button.
  const pick = (key, value) =>
    start.panel.listeners.click({
      target: { closest: () => button(key, value) },
    });
  const focusedValue = () =>
    focused && Object.entries(focused.dataset)[0].join(" ");
  const scrolledToFocus = () => !focusOptions?.preventScroll;
  return {
    start,
    fields,
    tabStops,
    arrow,
    pick,
    focusedValue,
    scrolledToFocus,
  };
}

test("Picking an hour moves the focus on to the chosen minute", () => {
  const { fields, pick, focusedValue, scrolledToFocus } = fakeTimeList();
  fields.eventLogStartDate.value = "2026-11-21";
  fields.eventLogStartDate.dispatchEvent({ type: "input" });

  pick("hour", "09");
  assert.equal(fields.eventLogStartTime.value, "09:00");
  assert.equal(focusedValue(), "minute 00");
  // The minutes stay where the user scrolled them, such as
  // at 45, rather than jumping back to 00.
  assert.equal(scrolledToFocus(), false);

  // With a minute chosen, the focus goes to it.
  fields.eventLogStartTime.value = "09:35";
  fields.eventLogStartDate.dispatchEvent({ type: "input" });
  pick("hour", "14");
  assert.equal(fields.eventLogStartTime.value, "14:35");
  assert.equal(focusedValue(), "minute 35");
});

test("With the keys, picking an hour scrolls to the minute it focuses", () => {
  // After the arrow keys scrolled the minutes away from the
  // chosen one, Enter on an hour must bring the focused minute into view.
  const { start, fields, arrow, pick, focusedValue, scrolledToFocus } =
    fakeTimeList();
  fields.eventLogStartDate.value = "2026-11-21";
  fields.eventLogStartTime.value = "09:15";
  fields.eventLogStartDate.dispatchEvent({ type: "input" });

  arrow("hour", "09", "ArrowDown");
  pick("hour", "10");
  assert.equal(focusedValue(), "minute 15");
  assert.equal(scrolledToFocus(), true);

  // With the mouse again, it does not scroll.
  start.panel.listeners.pointerdown();
  pick("hour", "11");
  assert.equal(scrolledToFocus(), false);
});

test("A click on a picker's empty space keeps it open", () => {
  // A click where there is no button, such as the time
  // column's space above 00 or the month heading, focuses the panel, which
  // is inside the picker, rather than nothing.
  const calendar = fakeCalendar("eventLog", "start");
  const start = fakeBoundary("eventLog", "start");
  fakePage([start], [calendar]);

  assert.equal(calendar.panel.tabIndex, -1, "calendar");
  assert.equal(start.panel.tabIndex, -1, "time list");
});

test("Next month into today's month keeps the calendar open in Safari", () => {
  // › turns off in today's month. Safari then moves the
  // focus out of it, to nothing, which closed the calendar; the focus must
  // move to a day first.
  const calendar = fakeCalendar("eventLog", "start");
  fakePage([], [calendar]);
  const page = globalThis.document;
  for (const el of [...calendar.days, calendar.next])
    el.focus = () => (page.activeElement = el);
  // Safari's rule: a button that turns off while it has the focus loses it.
  let off = false;
  Object.defineProperty(calendar.next, "disabled", {
    get: () => off,
    set(value) {
      off = value;
      if (value && page.activeElement === calendar.next) {
        page.activeElement = null;
        calendar.box.listeners.focusout({ relatedTarget: null });
      }
    },
  });
  calendar.box.contains = (el) =>
    el === calendar.next || calendar.days.includes(el);
  const month = (step) =>
    calendar.panel.listeners.click({
      target: { closest: () => ({ dataset: { month: String(step) } }) },
    });

  calendar.parts[".date-button"].listeners.click();
  month(-1);
  calendar.next.focus();
  month(1);

  assert.equal(calendar.panel.hidden, false, "the calendar stays open");
  assert.equal(calendar.next.disabled, true);
  assert.equal(page.activeElement?.dataset.date, stockholmDate());
});

test("Tab reaches one hour and one minute, not every one", () => {
  const { start, fields, tabStops, arrow } = fakeTimeList();

  // Without a time: office hours, where the list opens.
  assert.deepEqual(tabStops("hour"), ["08"]);
  assert.deepEqual(tabStops("minute"), ["00"]);

  // The arrow keys move the column's Tab stop with the focus.
  arrow("hour", "08", "ArrowDown");
  assert.deepEqual(tabStops("hour"), ["09"]);
  arrow("minute", "00", "ArrowUp");
  assert.deepEqual(tabStops("minute"), ["00"]);

  // A chosen time is where Tab goes.
  fields.eventLogStartDate.value = "2026-11-21";
  fields.eventLogStartTime.value = "19:35";
  fields.eventLogStartDate.dispatchEvent({ type: "input" });
  assert.deepEqual(tabStops("hour"), ["19"]);
  assert.deepEqual(tabStops("minute"), ["35"]);
  assert.match(start.panel.innerHTML, /class="time-clear" tabindex="0"/);
});

// Safari shows its own focus ring after an arrow key only if it showed one
// before, so not after a picker was opened with the mouse. The panel marks
// keyboard use itself, and the CSS shows the focus then.
test("A picker marks when it is used with the keys", () => {
  const calendar = fakeCalendar("eventLog", "start");
  const { start, fields } = fakeTimeList([calendar]);
  fields.eventLogStartDate.value = "2026-11-21";
  fields.eventLogStartDate.dispatchEvent({ type: "input" });

  for (const [name, toggle, panel, target] of [
    [
      "calendar",
      calendar.parts[".date-button"],
      calendar.panel,
      calendar.days[10],
    ],
    [
      "time list",
      start.parts[".time-button"],
      start.panel,
      { dataset: { hour: "08" } },
    ],
  ]) {
    const marked = () => panel.classList.contains("using-keys");
    toggle.listeners.click();
    assert.equal(marked(), false, `${name}: opened with the mouse`);

    panel.listeners.keydown({ key: "ArrowDown", target, preventDefault() {} });
    assert.equal(marked(), true, `${name}: after an arrow key`);

    panel.listeners.pointerdown();
    assert.equal(marked(), false, `${name}: after a mouse press`);

    panel.listeners.keydown({ key: "Tab", target, preventDefault() {} });
    toggle.listeners.click();
    toggle.listeners.click();
    assert.equal(marked(), false, `${name}: opened again`);
  }
});

test("The CSS shows the focus while a picker is used with the keys", () => {
  const css = readFileSync(
    new URL("../css/event-log.css", import.meta.url),
    "utf8",
  );
  const rule = (selector) =>
    css.match(new RegExp(`\\n${selector}[^{]*\\{([^}]*)\\}`))?.[1] ?? "";
  // Both pickers show it, outside the button.
  for (const panel of ["date-panel", "time-panel"])
    assert.match(
      css,
      new RegExp(
        `\\.${panel}\\.using-keys button:focus[^{]*\\{[^}]*outline: 2px solid var\\(--accent\\);[^}]*outline-offset: 2px;`,
      ),
      panel,
    );
  // A focused day must not look like the other end, which
  // is outlined inside the button.
  assert.match(rule("\\.date-days \\.is-other"), /box-shadow: inset/);
  // In the time columns, which cut off what is outside, it is inside.
  assert.match(
    rule("\\.time-panel\\.using-keys \\.time-col button:focus"),
    /outline-offset: -2px;/,
  );
});

test("The first and last time can scroll out of the column's faded edges", () => {
  const css = readFileSync(
    new URL("../css/event-log.css", import.meta.url),
    "utf8",
  );
  const rule = css.match(/\n\.time-col \{([^}]*)\}/)?.[1] ?? "";
  // A value that is not found must fail the test, not give
  // NaN, which assert.equal takes as equal to NaN.
  const px = (re, name) => {
    const value = Number(rule.match(re)?.[1]);
    assert.ok(Number.isFinite(value) && value > 0, `no ${name} in .time-col`);
    return value;
  };
  const padding = px(/padding: (\d+)px \d+px;/, "top and bottom padding");
  const fadeIn = px(/#000 (\d+)px,/, "fade at the top");
  const fadeOut = px(/#000 calc\(100% - (\d+)px\)/, "fade at the bottom");
  const scrollPadding = px(/scroll-padding-block: (\d+)px;/, "scroll-padding");

  assert.equal(padding, fadeIn, "top padding covers the top fade");
  assert.equal(padding, fadeOut, "bottom padding covers the bottom fade");
  assert.equal(scrollPadding, padding);
});

test("A picker closes when focus leaves it, not when it moves inside it", () => {
  const calendar = fakeCalendar("eventLog", "start");
  const start = fakeBoundary("eventLog", "start");
  fakePage([start], [calendar]);
  const inside = fakeElement();
  const outside = fakeElement();

  for (const [name, box, panel] of [
    ["calendar", calendar.box, calendar.panel],
    ["time list", start.box, start.panel],
  ]) {
    box.contains = (el) => el === inside;
    const leaveTo = (relatedTarget) => {
      panel.hidden = false;
      box.listeners.focusout({ relatedTarget });
      return panel.hidden;
    };
    assert.equal(leaveTo(inside), false, `${name}: focus to its own button`);
    assert.equal(leaveTo(outside), true, `${name}: Tab out of it`);
    assert.equal(leaveTo(null), true, `${name}: focus to nothing`);
  }
});

for (const changed of ["anomalyType", "eventType"]) {
  test(`Changing ${changed} while a zone link loads keeps its zone and visible dates`, async () => {
    const calendar = fakeCalendar("eventLog", "start");
    const fields = fakePage([], [calendar]);
    const ids = {
      camera: "camera",
      zone: "zone",
      eventType: "eventType",
      anomalyType: "anomalyType",
      startDate: "eventLogStartDate",
      endDate: "eventLogEndDate",
      startTime: "startTime",
      endTime: "endTime",
    };
    for (const id of Object.values(ids)) fields[id] ??= fakeField();
    let release;
    let first = true;
    const reload = async () => {
      if (first) {
        first = false;
        await new Promise((resolve) => {
          release = resolve;
        });
      }
      return {};
    };
    listenToFilters(ids, reload, () => {});
    const applying = applyFilters(
      ids,
      { camera_id: "cam-1", zone_id: "zone-1", date: "2026-11-21" },
      reload,
    );
    fields[ids[changed]].value = "chosen";
    await fields[ids[changed]].listeners.change();
    release();
    assert.equal(await applying, true);
    assert.equal(fields.zone.value, "zone-1");
    assert.equal(fields[ids[changed]].value, "chosen");
    assert.equal(calendar.parts[".date-value"].textContent, "21 Nov 2026");
  });
}

test("An explicit camera change cancels a pending link but synchronises its visible dates", async () => {
  const calendar = fakeCalendar("eventLog", "start");
  const fields = fakePage([], [calendar]);
  const ids = {
    camera: "camera",
    zone: "zone",
    eventType: "eventType",
    anomalyType: "anomalyType",
    startDate: "eventLogStartDate",
    endDate: "eventLogEndDate",
    startTime: "startTime",
    endTime: "endTime",
  };
  for (const id of Object.values(ids)) fields[id] ??= fakeField();
  fields.zone.options = [{ value: "", textContent: "All zones" }];
  let release;
  let first = true;
  const reload = async () => {
    if (first) {
      first = false;
      await new Promise((resolve) => {
        release = resolve;
      });
    }
    return {};
  };
  listenToFilters(ids, reload, () => {});
  const applying = applyFilters(
    ids,
    { camera_id: "cam-1", zone_id: "zone-1", date: "2026-11-21" },
    reload,
  );
  fields.camera.value = "cam-2";
  await fields.camera.listeners.change();
  release();
  assert.equal(await applying, false);
  assert.equal(fields.camera.value, "cam-2");
  assert.equal(fields.zone.value, "");
  assert.equal(calendar.parts[".date-value"].textContent, "21 Nov 2026");
});

test("A manual date change is preserved while a zone-only link resolves its camera", async () => {
  const calendar = fakeCalendar("eventLog", "start");
  const fields = fakePage([], [calendar]);
  const ids = {
    camera: "camera",
    zone: "zone",
    eventType: "eventType",
    anomalyType: "anomalyType",
    startDate: "eventLogStartDate",
    endDate: "eventLogEndDate",
    startTime: "startTime",
    endTime: "endTime",
  };
  for (const id of Object.values(ids)) fields[id] ??= fakeField();
  let release;
  let first = true;
  const reload = async () => {
    if (first) {
      first = false;
      await new Promise((resolve) => {
        release = resolve;
      });
    }
    return { zones: [{ id: "zone-1", camera_id: "cam-1" }] };
  };
  listenToFilters(ids, reload, () => {});
  const applying = applyFilters(
    ids,
    { zone_id: "zone-1", date: "2026-11-21" },
    reload,
  );
  fields.eventLogStartDate.value = "2026-11-22";
  await fields.eventLogStartDate.listeners.change();
  release();
  assert.equal(await applying, true);
  assert.equal(fields.zone.value, "zone-1");
  assert.equal(fields.eventLogStartDate.value, "2026-11-22");
  assert.equal(calendar.parts[".date-value"].textContent, "22 Nov 2026");
});

// A link's camera or event type that the anomaly filter options do
// not offer is not dropped without a word. The selects are filled from
// GET /anomalies/filter-options, as on the Event log. Each options request
// gets the next of responses, and the last one is repeated; UNAVAILABLE is
// a request that fails.
const UNAVAILABLE = Symbol("unavailable");
async function applyToOptions(values, ...responses) {
  const select = () => ({
    value: "",
    disabled: false,
    options: [{ value: "", textContent: "All" }],
    appendChild(option) {
      this.options.push(option);
    },
    remove(index) {
      this.options.splice(index, 1);
    },
  });
  const ids = {
    camera: "camera",
    zone: "zone",
    eventType: "eventType",
    anomalyType: "anomalyType",
  };
  const fields = Object.fromEntries(
    Object.values(ids).map((id) => [id, select()]),
  );
  globalThis.document = {
    getElementById: (key) => fields[key],
    createElement: () => ({}),
    querySelectorAll: () => [],
  };
  const realFetch = globalThis.fetch;
  globalThis.fetch = async () => {
    const options = responses.length > 1 ? responses.shift() : responses[0];
    if (options === UNAVAILABLE) throw new TypeError("Failed to fetch");
    return new Response(JSON.stringify(options));
  };
  try {
    const applied = await applyFilters(ids, values, () =>
      loadFilterOptions(ids, "/anomalies/filter-options", {}, () => true),
    );
    return { applied, fields };
  } finally {
    globalThis.fetch = realFetch;
  }
}

const CAMERA_A = "00000000-0000-0000-0000-00000000000a";
const OFFERED = {
  cameras: [{ id: CAMERA_A, name: "Entrance", location: "Office" }],
  zones: [],
  event_types: [{ id: 1, name: "Loitering" }],
  anomaly_types: [],
};

test("TestU3_35_17_ALinkRejectsAnEventTypeWithoutAnomalies", async () => {
  await assert.rejects(
    applyToOptions({ event_type_id: 99 }, OFFERED),
    { message: "There are no anomalies for the chosen event type." },
  );
  // Narrowed by the camera, the event type of another camera's anomalies.
  await assert.rejects(
    applyToOptions({ camera_id: CAMERA_A, event_type_id: 99 }, OFFERED),
    { message: "There are no anomalies for the chosen event type." },
  );
});

test("TestU3_35_17_ALinkRejectsACameraWithoutAnomalies", async () => {
  await assert.rejects(
    applyToOptions(
      { camera_id: "00000000-0000-0000-0000-00000000000b" },
      OFFERED,
    ),
    { message: "There are no anomalies for the chosen camera." },
  );
});

test("TestU3_35_17_ALinkKeepsTheCameraAndEventTypeOffered", async () => {
  const { applied, fields } = await applyToOptions(
    { camera_id: CAMERA_A, event_type_id: 1 },
    OFFERED,
  );

  assert.equal(applied, true);
  assert.equal(fields.camera.value, CAMERA_A);
  assert.equal(fields.eventType.value, "1");
});

// A failed options load is not a camera or event type without anomalies.
const LOAD_FAILED = {
  message: "Could not load filter options. Please try again.",
};

test("TestU3_35_17_ALinkReportsFailedOptionsForACamera", async () => {
  await assert.rejects(
    applyToOptions({ camera_id: CAMERA_A }, UNAVAILABLE),
    LOAD_FAILED,
  );
});

test("TestU3_35_17_ALinkReportsFailedOptionsForAnEventType", async () => {
  await assert.rejects(
    applyToOptions({ event_type_id: 1 }, UNAVAILABLE),
    LOAD_FAILED,
  );
});

test("TestU3_35_17_ALinkReportsFailedOptionsEvenWhenOlderOptionsOfferIt", async () => {
  // The first load offers the camera; the load narrowed by it fails, so
  // the event type select still holds options not narrowed by the camera.
  await assert.rejects(
    applyToOptions(
      { camera_id: CAMERA_A, event_type_id: 1 },
      OFFERED,
      UNAVAILABLE,
    ),
    LOAD_FAILED,
  );
});

test("A link with only dates applies when the options fail to load", async () => {
  const { applied } = await applyToOptions({ date: "2026-11-21" }, UNAVAILABLE);

  assert.equal(applied, true);
});

test("TestU3_04_01_AZoneChoiceNamesItsCameraAsTheCameraFilterDoes", async () => {
  const id = "00000000-0000-0000-0000-0000000000c1";
  const select = (value = "") => ({
    value,
    disabled: false,
    options: [{ value: "", textContent: "All" }],
    appendChild(option) {
      this.options.push(option);
    },
    remove(index) {
      this.options.splice(index, 1);
    },
  });
  const fields = {
    camera: select(id),
    zone: select(),
    eventType: select(),
    anomalyType: select(),
  };
  globalThis.document = {
    getElementById: (key) => fields[key],
    createElement: () => ({}),
  };
  const options = {
    cameras: [{ id, name: `Camera ${id}`, location: "Staging" }],
    zones: [
      { id: "zone-1", name: "Gate", camera_id: id, camera_name: "Lab" },
      // Part 2's placeholder name, and no name.
      {
        id: "zone-2",
        name: "Checkout",
        camera_id: id,
        camera_name: `Camera ${id}`,
      },
      { id: "zone-3", name: "Dock", camera_id: id, camera_name: null },
    ],
  };
  const realFetch = globalThis.fetch;
  globalThis.fetch = async () => new Response(JSON.stringify(options));

  try {
    await loadFilterOptions(
      {
        camera: "camera",
        zone: "zone",
        eventType: "eventType",
        anomalyType: "anomalyType",
      },
      "/anomalies/filter-options",
      {},
      () => true,
    );
  } finally {
    globalThis.fetch = realFetch;
  }

  const labels = (control) =>
    control.options.slice(1).map((option) => option.textContent);
  assert.deepEqual(labels(fields.camera), ["Camera …00c1 (Staging)"]);
  assert.deepEqual(labels(fields.zone), [
    "Gate (Lab)",
    "Checkout (Camera …00c1)",
    "Dock (Camera …00c1)",
  ]);
});
