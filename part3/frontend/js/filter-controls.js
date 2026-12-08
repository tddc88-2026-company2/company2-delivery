// The Event log's and the Saved page's date and time pickers, in place of
// the browser's. Each writes to the hidden field that
// js/anomaly-filters.js reads, named by its .date-select's data-date-for
// or .time-select's data-time-for, and fires "change" on it. A time
// belongs to the date named by its data-date.
import { addDays, stockholmDate } from "./day-view.js";
import { twoDigits } from "./format.js";

// The time lists step in minutes.
export const TIME_STEP = 5;

// The hours "00" … "23".
export function hourOptions() {
  return Array.from({ length: 24 }, (_, h) => twoDigits(h));
}

// The minutes "00", "05", … "55"; the end time also offers "59", so a
// range can run to the end of an hour.
export function minuteOptions(step = TIME_STEP, { endOfHour = false } = {}) {
  const minutes = [];
  for (let m = 0; m < 60; m += step) minutes.push(twoDigits(m));
  if (endOfHour) minutes.push("59");
  return minutes;
}

// value ("HH:MM" or "") with its hour or minute changed. A part that is
// not set yet starts at 00.
export function withTimePart(value, { hour, minute }) {
  const [h = "00", m = "00"] = value ? value.split(":") : [];
  return `${hour ?? h}:${minute ?? m}`;
}

// "YYYY-MM" of the month "YYYY-MM-DD" is in.
export const monthOf = (date) => date.slice(0, 7);

// The month n months after "YYYY-MM" (n may be negative).
export function addMonths(month, n) {
  const [y, m] = month.split("-").map(Number);
  return new Date(Date.UTC(y, m - 1 + n, 1)).toISOString().slice(0, 7);
}

// The 42 days a calendar shows for month "YYYY-MM": six weeks from the
// Monday on or before the 1st, so the grid never changes size.
export function monthDays(month) {
  const first = `${month}-01`;
  const weekday = new Date(`${first}T00:00:00Z`).getUTCDay();
  const monday = addDays(first, -((weekday + 6) % 7));
  return Array.from({ length: 42 }, (_, i) => addDays(monday, i));
}

const formatUtc = (date, options) =>
  new Intl.DateTimeFormat("en-GB", { ...options, timeZone: "UTC" }).format(
    new Date(`${date}T12:00:00Z`),
  );

// "19 Nov 2026" for the button.
export const dateLabel = (date) =>
  formatUtc(date, { day: "numeric", month: "short", year: "numeric" });

// "November 2026" for the calendar's heading.
export const monthLabel = (month) =>
  formatUtc(`${month}-01`, { month: "long", year: "numeric" });

const element = (id) => document.getElementById(id);

// Marks a picker's panel while it is used with the keys, so the CSS shows
// where the focus is. Safari shows its own focus ring after an arrow key
// only if it showed one before, so not after the picker was opened with
// the mouse. A key in the panel sets it, a mouse or touch press in
// it and opening the picker clear it.
const usingKeys = (panel, on) => panel.classList.toggle("using-keys", on);

function fireChange(input) {
  input.dispatchEvent(new globalThis.Event("change"));
}

// ---------- Calendars ----------

// A button that opens a month of days, Monday first. Picking a day closes
// it. The other end (data-other) is outlined and the days between are
// shaded, and days after today cannot be picked, since nothing happened
// then. Without a date the button shows data-empty, such as "Any date".
function initDateSelect(box) {
  const input = element(box.dataset.dateFor);
  const button = box.querySelector(".date-button");
  const valueText = box.querySelector(".date-value");
  const panel = box.querySelector(".date-panel");
  if (!input || !button || !panel) return () => {};
  const other = element(box.dataset.other);
  const isEnd = box.dataset.end === "true";
  const empty = box.dataset.empty || "Any date";
  // Every button has a tabindex: Safari focuses a clicked button only then.
  // Without it, the click moves focus out of the calendar and the focusout
  // below closes it before the click is handled. The panel has one
  // too, so a click on the heading or between the days focuses the panel
  // and keeps it open, in every browser.
  panel.tabIndex = -1;
  panel.innerHTML = `<div class="date-head">
      <button type="button" class="date-nav" data-month="-1" aria-label="Previous month" tabindex="0">‹</button>
      <span class="date-month" aria-live="polite"></span>
      <button type="button" class="date-nav" data-month="1" aria-label="Next month" tabindex="0">›</button>
    </div>
    <div class="date-weekdays" aria-hidden="true">${[
      "Mo",
      "Tu",
      "We",
      "Th",
      "Fr",
      "Sa",
      "Su",
    ]
      .map((day) => `<span>${day}</span>`)
      .join("")}</div>
    <div class="date-days">${'<button type="button" tabindex="-1"></button>'.repeat(42)}</div>
    <div class="date-actions">
      <button type="button" class="time-clear" data-pick="today" tabindex="0">Today</button>
      <button type="button" class="time-clear" data-pick="" tabindex="0">${empty}</button>
    </div>`;
  const days = [...panel.querySelectorAll(".date-days button")];
  const heading = panel.querySelector(".date-month");
  const next = panel.querySelector('[data-month="1"]');
  let month = monthOf(input.value || stockholmDate());

  // Draws month, with focus as the day Tab reaches. When the month does not
  // show focus, such as after Previous month, Tab reaches today in today's
  // month and the 1st in others, so a keyboard can always get in.
  const draw = (focus) => {
    const today = stockholmDate();
    const [from, to] = isEnd
      ? [other?.value, input.value]
      : [input.value, other?.value];
    heading.textContent = monthLabel(month);
    const shown = monthDays(month);
    if (!shown.includes(focus))
      focus = month === monthOf(today) ? today : `${month}-01`;
    shown.forEach((date, i) => {
      const day = days[i];
      day.dataset.date = date;
      day.textContent = String(Number(date.slice(8)));
      day.setAttribute("aria-label", formatUtc(date, { dateStyle: "full" }));
      day.setAttribute("aria-pressed", String(date === input.value));
      day.disabled = date > today;
      day.tabIndex = date === focus ? 0 : -1;
      day.classList.toggle("is-outside", monthOf(date) !== month);
      day.classList.toggle("is-today", date === today);
      day.classList.toggle(
        "is-between",
        Boolean(from && to && from < date && date < to),
      );
      day.classList.toggle(
        "is-other",
        Boolean(other?.value) && date === other.value,
      );
      if (date === today) day.setAttribute("aria-current", "date");
      else day.removeAttribute("aria-current");
    });
    // Next month is off in today's month. Safari moves the focus out of a
    // button that turns off, which would close the calendar, so the focus
    // first goes to the day Tab reaches.
    const lastMonth = month >= monthOf(today);
    if (lastMonth && document.activeElement === next)
      days.find((day) => day.tabIndex === 0)?.focus();
    next.disabled = lastMonth;
  };
  const focusDate = (date) => {
    month = monthOf(date);
    draw(date);
    days.find((day) => day.dataset.date === date)?.focus();
  };

  const show = () => {
    valueText.textContent = input.value ? dateLabel(input.value) : empty;
    if (!panel.hidden) draw(input.value);
  };
  const close = (focusButton = false) => {
    panel.hidden = true;
    button.setAttribute("aria-expanded", "false");
    if (focusButton) button.focus();
  };
  const open = () => {
    panel.hidden = false;
    usingKeys(panel, false);
    button.setAttribute("aria-expanded", "true");
    focusDate(input.value || stockholmDate());
  };

  // "input" first, so the date's time empties before the filters read it.
  const set = (date) => {
    close(true);
    if (date === input.value) return;
    input.value = date;
    show();
    input.dispatchEvent(new globalThis.Event("input"));
    fireChange(input);
  };

  button.addEventListener("click", () => (panel.hidden ? open() : close(true)));
  panel.addEventListener("click", (event) => {
    const target = event.target.closest("button");
    if (!target || target.disabled) return;
    if (target.dataset.month) {
      month = addMonths(month, Number(target.dataset.month));
      draw(input.value);
    } else if (target.dataset.date) {
      set(target.dataset.date);
    } else if (target.dataset.pick !== undefined) {
      set(target.dataset.pick === "today" ? stockholmDate() : "");
    }
  });
  panel.addEventListener("pointerdown", () => usingKeys(panel, false));
  // Arrow keys move a day or a week, Page Up and Page Down a month.
  panel.addEventListener("keydown", (event) => {
    usingKeys(panel, true);
    if (event.key === "Escape") {
      // Escape closes only the calendar, not the rest of the page.
      event.preventDefault();
      event.stopPropagation();
      close(true);
      return;
    }
    const date = event.target.dataset?.date;
    if (!date) return;
    const step = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 }[
      event.key
    ];
    const months = { PageUp: -1, PageDown: 1 }[event.key];
    if (!step && !months) return;
    event.preventDefault();
    let target = step ? addDays(date, step) : null;
    if (months) {
      // The same day of the other month, or its last day.
      const [y, m] = addMonths(monthOf(date), months).split("-").map(Number);
      const last = new Date(Date.UTC(y, m, 0)).getUTCDate();
      target = `${addMonths(monthOf(date), months)}-${twoDigits(Math.min(Number(date.slice(8)), last))}`;
    }
    const today = stockholmDate();
    focusDate(target > today ? today : target);
  });
  // A click or focus elsewhere closes the calendar.
  document.addEventListener("click", (event) => {
    if (!panel.hidden && !box.contains(event.target)) close();
  });
  box.addEventListener("focusout", (event) => {
    if (!panel.hidden && !box.contains(event.relatedTarget)) close();
  });
  // The other end's date moves the shading.
  other?.addEventListener("change", show);
  show();
  return show;
}

// ---------- Time lists ----------

// A button that opens two scrolling columns, hours and minutes. Picking an
// hour keeps the picker open and moves on to the minutes; picking a minute
// closes it. Without a time
// it shows data-empty, such as "Start of day". The time needs its date, so
// the button is off without one, and emptying the date empties the time.
function initTimeSelect(box) {
  const input = element(box.dataset.timeFor);
  const date = element(box.dataset.date);
  const empty = box.dataset.empty || "Any time";
  const button = box.querySelector(".time-button");
  const valueText = box.querySelector(".time-value");
  const panel = box.querySelector(".time-panel");
  if (!input || !button || !panel) return () => {};
  const endOfHour = box.dataset.endOfDay === "true";
  // Every button has a tabindex, as in the calendar, so a click in Safari
  // keeps the focus, and the picker, open. Tab reaches one button
  // per column, as in the calendar's days; the arrow keys move within it.
  // The panel has one too, so a click on the empty space above 00 keeps it
  // open.
  panel.tabIndex = -1;
  const column = (label, key, values) =>
    `<div class="time-col" role="group" aria-label="${label}">${values
      .map(
        (v) =>
          `<button type="button" data-${key}="${v}" aria-pressed="false" tabindex="-1">${v}</button>`,
      )
      .join("")}</div>`;
  panel.innerHTML = `<div class="time-cols">${column("Hour", "hour", hourOptions())}<span class="time-colon" aria-hidden="true">:</span>${column("Minute", "minute", minuteOptions(TIME_STEP, { endOfHour }))}</div>
    <button type="button" class="time-clear" tabindex="0">${empty}</button>`;
  const hours = [...panel.querySelectorAll("[data-hour]")];
  const minutes = [...panel.querySelectorAll("[data-minute]")];
  // The one button in the column that Tab reaches.
  const tabTo = (items, item) => {
    for (const b of items) b.tabIndex = b === item ? 0 : -1;
  };

  const show = () => {
    const [h, m] = input.value ? input.value.split(":") : [];
    valueText.textContent = input.value || empty;
    if (date) {
      button.disabled = !date.value;
      if (button.disabled) close();
    }
    for (const b of hours)
      b.setAttribute("aria-pressed", String(b.dataset.hour === h));
    for (const b of minutes)
      b.setAttribute("aria-pressed", String(b.dataset.minute === m));
    // The chosen hour and minute, or office hours as when it opens.
    tabTo(
      hours,
      hours.find((b) => b.dataset.hour === h) ??
        hours.find((b) => b.dataset.hour === "08"),
    );
    tabTo(
      minutes,
      minutes.find((b) => b.dataset.minute === m) ??
        minutes.find((b) => b.dataset.minute === "00"),
    );
  };
  // Each column scrolls its chosen value, or office hours, to the middle.
  const centre = (items, value) => {
    const item =
      items.find((b) => b.getAttribute("aria-pressed") === "true") ??
      items.find((b) => Object.values(b.dataset)[0] === value);
    if (!item) return;
    const col = item.parentElement;
    col.scrollTop =
      item.offsetTop - col.clientHeight / 2 + item.offsetHeight / 2;
  };
  const close = (focusButton = false) => {
    panel.hidden = true;
    button.setAttribute("aria-expanded", "false");
    if (focusButton) button.focus();
  };
  const open = () => {
    panel.hidden = false;
    usingKeys(panel, false);
    button.setAttribute("aria-expanded", "true");
    centre(hours, "08");
    centre(minutes, "00");
    (
      hours.find((b) => b.getAttribute("aria-pressed") === "true") ??
      hours.find((b) => b.dataset.hour === "08")
    )?.focus({ preventScroll: true });
  };

  const set = (time) => {
    if (time === input.value) return;
    input.value = time;
    show();
    fireChange(input);
  };

  // "input" comes before the date's "change", so the filters read the
  // emptied time.
  date?.addEventListener("input", () => {
    if (!date.value) input.value = "";
    show();
  });

  button.addEventListener("click", () => (panel.hidden ? open() : close(true)));
  panel.addEventListener("click", (event) => {
    const target = event.target.closest("button");
    if (!target) return;
    if (target.classList.contains("time-clear")) {
      close(true);
      set("");
    } else if (target.dataset.hour) {
      set(withTimePart(input.value, { hour: target.dataset.hour }));
      // The minute comes next, so the focus goes to the chosen one.
      // With the mouse it does not scroll, so the column stays where the
      // user scrolled it; with the keys it does, so the focus can be seen.
      minutes
        .find((b) => b.tabIndex === 0)
        ?.focus({ preventScroll: !panel.classList.contains("using-keys") });
    } else if (target.dataset.minute) {
      close(true);
      set(withTimePart(input.value, { minute: target.dataset.minute }));
    }
  });
  panel.addEventListener("pointerdown", () => usingKeys(panel, false));
  // Arrow keys move within a column.
  panel.addEventListener("keydown", (event) => {
    usingKeys(panel, true);
    if (event.key === "Escape") {
      // Escape closes only the picker, not the rest of the page.
      event.preventDefault();
      event.stopPropagation();
      close(true);
      return;
    }
    const items = event.target.dataset.hour ? hours : minutes;
    const index = items.indexOf(event.target);
    const step = { ArrowDown: 1, ArrowUp: -1 }[event.key];
    if (index < 0 || !step) return;
    event.preventDefault();
    const next = items[Math.max(0, Math.min(items.length - 1, index + step))];
    tabTo(items, next);
    next.focus();
  });
  // A click or focus elsewhere closes the picker.
  document.addEventListener("click", (event) => {
    if (!panel.hidden && !box.contains(event.target)) close();
  });
  box.addEventListener("focusout", (event) => {
    if (!panel.hidden && !box.contains(event.relatedTarget)) close();
  });
  show();
  return show;
}

// Every calendar's and time list's sync, for syncFilterControls().
const controlSyncs = [];

// Sets up every calendar and time list.
export function initFilterControls() {
  controlSyncs.push(
    ...[...document.querySelectorAll(".date-select")].map(initDateSelect),
    ...[...document.querySelectorAll(".time-select")].map(initTimeSelect),
  );
}

// Puts every calendar and time list in step with its fields, after code
// set them, such as Clear all.
export function syncFilterControls() {
  for (const sync of controlSyncs) sync();
}
