// The light or dark theme chosen in the header.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { runInNewContext } from "node:vm";
import {
  applyTheme,
  initThemeControl,
  preferredTheme,
  readTheme,
  saveTheme,
  showTheme,
  THEME_KEY,
  THEMES,
} from "../js/theme.js";

function memoryStorage(values = {}) {
  const store = new Map(Object.entries(values));
  return {
    getItem: (key) => (store.has(key) ? store.get(key) : null),
    setItem: (key, value) => store.set(key, String(value)),
    removeItem: (key) => store.delete(key),
    store,
  };
}

const throwingStorage = {
  getItem() {
    throw new Error("blocked");
  },
  setItem() {
    throw new Error("blocked");
  },
  removeItem() {
    throw new Error("blocked");
  },
};

const fakeRoot = () => ({ dataset: {} });

// A window whose computer prefers dark, or light. setDark changes the
// computer's theme while the page is open, as the browser reports it.
function prefers(dark) {
  const listeners = new Set();
  const darkList = {
    matches: dark,
    addEventListener: (type, listener) => {
      if (type === "change") listeners.add(listener);
    },
    removeEventListener: (type, listener) => {
      if (type === "change") listeners.delete(listener);
    },
  };
  return {
    matchMedia: (query) =>
      query === "(prefers-color-scheme: dark)" ? darkList : { matches: false },
    setDark: (value) => {
      darkList.matches = value;
      for (const listener of [...listeners]) listener({ matches: value });
    },
  };
}

// Browsers that cannot tell the computer's theme.
const noMatchMedia = {};
const throwingMatchMedia = {
  matchMedia() {
    throw new Error("no");
  },
};

function fakeButton(choice) {
  const attributes = {};
  return {
    dataset: { themeChoice: choice },
    setAttribute: (name, value) => (attributes[name] = value),
    getAttribute: (name) => attributes[name],
    closest: function () {
      return this;
    },
  };
}

function fakeGroup() {
  const buttons = ["light", "dark"].map(fakeButton);
  let onClick = null;
  return {
    buttons,
    querySelectorAll: () => buttons,
    addEventListener: (type, listener) => {
      if (type === "click") onClick = listener;
    },
    click: (choice) =>
      onClick({
        target: buttons.find((b) => b.dataset.themeChoice === choice),
      }),
    pressed: () =>
      buttons
        .filter((b) => b.getAttribute("aria-pressed") === "true")
        .map((b) => b.dataset.themeChoice),
  };
}

test("there are two themes, Light and Dark, and no System", () => {
  assert.deepEqual(THEMES, ["light", "dark"]);
  const header = readFileSync(
    new URL("../index.html", import.meta.url),
    "utf8",
  );
  assert.deepEqual(
    [...header.matchAll(/data-theme-choice="(\w+)"/g)].map((m) => m[1]),
    ["light", "dark"],
  );
});

test("the computer's theme is dark only when it asks for dark", () => {
  assert.equal(preferredTheme(prefers(true)), "dark");
  assert.equal(preferredTheme(prefers(false)), "light");
  // A browser that cannot tell, or throws.
  assert.equal(preferredTheme(noMatchMedia), "light");
  assert.equal(preferredTheme(throwingMatchMedia), "light");
});

test("readTheme returns a stored light or dark choice", () => {
  for (const preferred of ["light", "dark"]) {
    assert.equal(
      readTheme(memoryStorage({ [THEME_KEY]: "light" }), preferred),
      "light",
    );
    assert.equal(
      readTheme(memoryStorage({ [THEME_KEY]: "dark" }), preferred),
      "dark",
    );
  }
});

test("readTheme falls back to the computer's theme", () => {
  for (const preferred of ["light", "dark"]) {
    // Nothing stored, an old "system" choice, or an unknown value.
    assert.equal(readTheme(memoryStorage(), preferred), preferred);
    assert.equal(
      readTheme(memoryStorage({ [THEME_KEY]: "system" }), preferred),
      preferred,
    );
    assert.equal(
      readTheme(memoryStorage({ [THEME_KEY]: "purple" }), preferred),
      preferred,
    );
    assert.equal(readTheme(null, preferred), preferred);
    assert.equal(readTheme(throwingStorage, preferred), preferred);
  }
});

test("saveTheme stores Light and Dark", () => {
  const storage = memoryStorage();
  saveTheme(storage, "dark");
  assert.equal(storage.getItem(THEME_KEY), "dark");
  saveTheme(storage, "light");
  assert.equal(storage.getItem(THEME_KEY), "light");
  // Not a theme: nothing changes.
  saveTheme(storage, "system");
  assert.equal(storage.getItem(THEME_KEY), "light");
  assert.doesNotThrow(() => saveTheme(throwingStorage, "light"));
  assert.doesNotThrow(() => saveTheme(null, "light"));
});

test("applyTheme always sets data-theme to Light or Dark", () => {
  const root = fakeRoot();
  applyTheme(root, "dark");
  assert.equal(root.dataset.theme, "dark");
  applyTheme(root, "light");
  assert.equal(root.dataset.theme, "light");
  applyTheme(root, "system");
  assert.equal(root.dataset.theme, "light");
});

test("showTheme presses only the chosen button", () => {
  const group = fakeGroup();
  showTheme(group, "light");
  assert.deepEqual(
    group.buttons.map((b) => b.getAttribute("aria-pressed")),
    ["true", "false"],
  );
});

test("the control starts from the stored choice and stores a new one", () => {
  const group = fakeGroup();
  const root = fakeRoot();
  const storage = memoryStorage({ [THEME_KEY]: "dark" });
  initThemeControl(group, root, storage, prefers(false));
  assert.deepEqual(group.pressed(), ["dark"]);
  assert.equal(root.dataset.theme, "dark");

  group.click("light");
  assert.deepEqual(group.pressed(), ["light"]);
  assert.equal(root.dataset.theme, "light");
  assert.equal(storage.getItem(THEME_KEY), "light");
});

test("a first visit follows the computer and presses its button", () => {
  for (const dark of [false, true]) {
    const preferred = dark ? "dark" : "light";
    const group = fakeGroup();
    const root = fakeRoot();
    const storage = memoryStorage();
    initThemeControl(group, root, storage, prefers(dark));
    assert.deepEqual(group.pressed(), [preferred]);
    assert.equal(root.dataset.theme, preferred);
    // Only a click stores a choice; until then the page follows the
    // computer (the next test).
    assert.equal(storage.getItem(THEME_KEY), null);
  }
});

test("with nothing chosen, the page follows the computer while it is open", () => {
  const computer = prefers(false);
  const group = fakeGroup();
  const root = fakeRoot();
  const storage = memoryStorage();
  initThemeControl(group, root, storage, computer);

  computer.setDark(true);
  assert.equal(root.dataset.theme, "dark");
  assert.deepEqual(group.pressed(), ["dark"]);

  computer.setDark(false);
  assert.equal(root.dataset.theme, "light");
  assert.deepEqual(group.pressed(), ["light"]);
  assert.equal(storage.getItem(THEME_KEY), null);
});

test("after a click, the page no longer follows the computer", () => {
  for (const choice of ["light", "dark"]) {
    const computer = prefers(choice === "light");
    const group = fakeGroup();
    const root = fakeRoot();
    initThemeControl(group, root, memoryStorage(), computer);
    group.click(choice);

    computer.setDark(choice === "light");

    assert.equal(root.dataset.theme, choice);
    assert.deepEqual(group.pressed(), [choice]);
  }
});

test("a stored choice is kept when the computer changes theme", () => {
  const computer = prefers(false);
  const group = fakeGroup();
  const root = fakeRoot();
  initThemeControl(
    group,
    root,
    memoryStorage({ [THEME_KEY]: "light" }),
    computer,
  );

  computer.setDark(true);

  assert.equal(root.dataset.theme, "light");
  assert.deepEqual(group.pressed(), ["light"]);
});

test("a choice stored in another tab ends the following", () => {
  const computer = prefers(false);
  const group = fakeGroup();
  const root = fakeRoot();
  const storage = memoryStorage();
  initThemeControl(group, root, storage, computer);
  storage.setItem(THEME_KEY, "light");

  computer.setDark(true);

  assert.equal(root.dataset.theme, "light");
  assert.deepEqual(group.pressed(), ["light"]);
});

test("a click ends the following also when the storage cannot keep it", () => {
  const computer = prefers(true);
  const group = fakeGroup();
  const root = fakeRoot();
  initThemeControl(group, root, throwingStorage, computer);
  group.click("dark");

  computer.setDark(false);

  assert.equal(root.dataset.theme, "dark");
  assert.deepEqual(group.pressed(), ["dark"]);
});

test("the control works without storage", () => {
  const group = fakeGroup();
  const root = fakeRoot();
  initThemeControl(group, root, throwingStorage, prefers(true));
  assert.deepEqual(group.pressed(), ["dark"]);
  group.click("light");
  assert.equal(root.dataset.theme, "light");
  assert.deepEqual(group.pressed(), ["light"]);
});

test("the control works where the computer's theme cannot be read or followed", () => {
  // No matchMedia or a throwing one (light), or a list that cannot report
  // changes (an older browser).
  const oldBrowser = { matchMedia: () => ({ matches: true }) };
  for (const [view, expected] of [
    [noMatchMedia, "light"],
    [throwingMatchMedia, "light"],
    [oldBrowser, "dark"],
  ]) {
    const group = fakeGroup();
    const root = fakeRoot();
    initThemeControl(group, root, memoryStorage(), view);
    assert.equal(root.dataset.theme, expected);
    assert.deepEqual(group.pressed(), [expected]);
    group.click("light");
    assert.equal(root.dataset.theme, "light");
  }
});

// js/theme-init.js runs before the modules, in <head>; it must give the
// same data-theme as js/theme.js for every stored value.
const initScript = readFileSync(
  new URL("../js/theme-init.js", import.meta.url),
  "utf8",
);

function runInit(localStorage, view) {
  const documentElement = fakeRoot();
  const context = { document: { documentElement }, ...view };
  context.globalThis = context;
  Object.defineProperty(context, "localStorage", {
    get() {
      if (localStorage === "throws") throw new Error("blocked");
      return localStorage;
    },
  });
  runInNewContext(initScript, context);
  return documentElement.dataset.theme ?? null;
}

test("theme-init.js applies the stored choice like theme.js", () => {
  for (const dark of [false, true]) {
    for (const value of ["light", "dark", "system", "purple", null]) {
      const storage = memoryStorage(
        value === null ? {} : { [THEME_KEY]: value },
      );
      assert.equal(
        runInit(storage, prefers(dark)),
        readTheme(storage, dark ? "dark" : "light"),
        `stored ${value}, computer ${dark ? "dark" : "light"}`,
      );
    }
  }
});

test("theme-init.js uses the computer's theme when storage is unavailable", () => {
  for (const dark of [false, true]) {
    const expected = dark ? "dark" : "light";
    assert.equal(runInit("throws", prefers(dark)), expected);
    assert.equal(runInit(throwingStorage, prefers(dark)), expected);
    assert.equal(runInit(undefined, prefers(dark)), expected);
  }
});

test("theme-init.js falls back to light where the computer's theme cannot be read", () => {
  for (const view of [noMatchMedia, throwingMatchMedia]) {
    assert.equal(runInit(memoryStorage(), view), "light");
    assert.equal(runInit("throws", view), "light");
    // A stored choice needs no computer's theme.
    assert.equal(
      runInit(memoryStorage({ [THEME_KEY]: "dark" }), view),
      "dark",
    );
  }
});
