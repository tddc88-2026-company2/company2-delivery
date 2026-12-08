// Our own dropdown for the select filters of the Event log, Saved and
// Baselines (T3-18), in the time picker's design. The browser's list can
// fill the whole screen; this one has a maximum height and scrolls
// (U3-18-01, U3-18-02).
//
// Each <select> stays, hidden, and holds the value: choosing an option
// sets it and fires "change", so the pages' filter code works as before
// (U3-18-03, U3-18-04). When a page fills a select with new options or
// clears it, the dropdown follows (a MutationObserver, and syncSelects()).

const syncs = new Map();
let nextId = 0;

// The index to move to for key, from index among labels, or null when
// the key does not move. A letter moves to the next option starting with
// it, so typing the same letter steps through them.
export function moveIndex(key, index, labels) {
  const last = labels.length - 1;
  if (last < 0) return null;
  switch (key) {
    case "ArrowDown":
      return Math.min(last, index + 1);
    case "ArrowUp":
      return Math.max(0, index - 1);
    case "Home":
    case "PageUp":
      return 0;
    case "End":
    case "PageDown":
      return last;
    default:
      break;
  }
  if (key.length !== 1 || !/\S/.test(key)) return null;
  const letter = key.toLowerCase();
  for (let step = 1; step <= labels.length; step++) {
    const candidate = (index + step) % labels.length;
    if (labels[candidate].trim().toLowerCase().startsWith(letter)) {
      return candidate;
    }
  }
  return null;
}

// The options of a select as { value, label }.
export function selectOptions(select) {
  return [...select.options].map((option) => ({
    value: option.value,
    label: option.textContent,
  }));
}

// Replaces select with a button and a scrolling list. The filter's label,
// such as "Camera", names both for screen readers.
export function enhanceSelect(select) {
  if (select.dataset.enhanced) return;
  select.dataset.enhanced = "true";
  const id = `filterSelect${nextId++}`;
  const label = select.closest("label")?.querySelector("span");
  if (label && !label.id) label.id = `${id}Label`;

  const box = document.createElement("div");
  box.className = "filter-select";
  const button = document.createElement("button");
  button.type = "button";
  button.className = "control filter-select-button";
  button.setAttribute("aria-haspopup", "listbox");
  button.setAttribute("aria-expanded", "false");
  button.setAttribute("aria-controls", `${id}List`);
  const value = document.createElement("span");
  value.className = "filter-select-value";
  value.id = `${id}Value`;
  button.append(value);
  if (label) {
    button.setAttribute("aria-labelledby", `${label.id} ${value.id}`);
  }
  const description = select.getAttribute("aria-describedby");
  if (description) {
    button.setAttribute("aria-describedby", description);
  }
  const list = document.createElement("ul");
  list.className = "filter-select-list";
  list.id = `${id}List`;
  list.setAttribute("role", "listbox");
  list.tabIndex = -1;
  list.hidden = true;
  if (label) list.setAttribute("aria-labelledby", label.id);
  box.append(button, list);
  select.after(box);
  // The select keeps the value but is no longer shown or focused.
  select.hidden = true;
  select.tabIndex = -1;

  let active = -1;
  const items = () => [...list.querySelectorAll('[role="option"]')];

  const render = () => {
    const options = selectOptions(select);
    list.replaceChildren(
      ...options.map((option, index) => {
        const item = document.createElement("li");
        item.id = `${id}Option${index}`;
        item.setAttribute("role", "option");
        item.dataset.value = option.value;
        item.textContent = option.label;
        return item;
      }),
    );
    sync();
  };

  // The button shows the chosen option and the list marks it.
  const sync = () => {
    button.disabled = Boolean(select.disabled);
    if (select.disabled) close();
    const chosen =
      [...select.options].find((option) => option.value === select.value) ??
      select.options[0];
    value.textContent = chosen?.textContent ?? "";
    for (const item of items()) {
      item.setAttribute(
        "aria-selected",
        String(item.dataset.value === select.value),
      );
    }
  };

  const highlight = (index) => {
    const all = items();
    if (!all.length) return;
    active = Math.max(0, Math.min(all.length - 1, index));
    all.forEach((item, i) => item.classList.toggle("active", i === active));
    list.setAttribute("aria-activedescendant", all[active].id);
    all[active].scrollIntoView?.({ block: "nearest" });
  };

  const open = () => {
    if (select.disabled || !list.hidden) return;
    list.hidden = false;
    button.setAttribute("aria-expanded", "true");
    const chosen = items().findIndex(
      (item) => item.dataset.value === select.value,
    );
    highlight(chosen < 0 ? 0 : chosen);
    list.focus();
  };

  const close = (focusButton = false) => {
    if (list.hidden) return;
    list.hidden = true;
    button.setAttribute("aria-expanded", "false");
    list.removeAttribute("aria-activedescendant");
    if (focusButton) button.focus();
  };

  const choose = (index) => {
    if (select.disabled) return;
    const item = items()[index];
    close(true);
    if (!item || item.dataset.value === select.value) return;
    select.value = item.dataset.value;
    sync();
    select.dispatchEvent(new globalThis.Event("change", { bubbles: true }));
  };

  // Safari and Firefox on macOS do not focus a clicked button, so the
  // mouse-down would move focus out of the open list, focusout would close
  // it and the click would open it again. Keeping focus where it is lets
  // the click close the list. Only while the list is open: when it
  // is closed the browser focuses the button as usual, so the script focus
  // that follows does not show a focus ring to mouse users.
  button.addEventListener("mousedown", (event) => {
    if (!list.hidden) event.preventDefault();
  });
  button.addEventListener("click", () => (list.hidden ? open() : close(true)));
  button.addEventListener("keydown", (event) => {
    if (["ArrowDown", "ArrowUp", "Enter", " "].includes(event.key)) {
      event.preventDefault();
      open();
    }
  });
  list.addEventListener("click", (event) => {
    const item = event.target.closest('[role="option"]');
    if (item) choose(items().indexOf(item));
  });
  list.addEventListener("mousemove", (event) => {
    const item = event.target.closest('[role="option"]');
    if (item) highlight(items().indexOf(item));
  });
  list.addEventListener("keydown", (event) => {
    if (event.key === "Escape") {
      // Escape closes only the dropdown, not a panel behind it.
      event.preventDefault();
      event.stopPropagation();
      close(true);
      return;
    }
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      choose(active);
      return;
    }
    if (event.key === "Tab") {
      close();
      return;
    }
    const labels = items().map((item) => item.textContent);
    const next = moveIndex(event.key, active, labels);
    if (next === null) return;
    event.preventDefault();
    highlight(next);
  });
  // A click or focus elsewhere closes it.
  document.addEventListener("click", (event) => {
    if (!box.contains(event.target)) close();
  });
  box.addEventListener("focusout", (event) => {
    if (!box.contains(event.relatedTarget)) close();
  });

  // The pages fill the selects with new options (narrowing) and empty
  // them (Clear all): follow both.
  new globalThis.MutationObserver(render).observe(select, {
    childList: true,
    subtree: true,
    attributes: true,
    attributeFilter: ["disabled"],
  });
  select.addEventListener("change", sync);
  syncs.set(select, sync);
  render();
}

// Shows each select's current value, after a page set it in code, such
// as Clear all.
export function syncSelects() {
  for (const sync of syncs.values()) sync();
}

// Uses the dropdown for every select filter on the page.
export function enhanceFilterSelects(
  root = document,
  selector = ".filter-group select:not([hidden])",
) {
  for (const select of root.querySelectorAll(selector)) enhanceSelect(select);
}
