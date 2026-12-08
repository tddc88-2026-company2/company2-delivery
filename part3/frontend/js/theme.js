// Light or dark theme, chosen in the header. There are two
// choices, Light and Dark. Until one is chosen, the page uses the
// theme the computer prefers (prefers-color-scheme) and follows it when the
// computer changes theme while the page is open. The theme is always set
// as data-theme on <html>, and a choice is kept in localStorage.
// js/theme-init.js applies it before the page is drawn, with the same
// rules, so a reload does not flash.

export const THEME_KEY = "dashboard-theme";
export const THEMES = ["light", "dark"];

// The browser's localStorage, or null where reading it throws (blocked
// site data in some browsers).
export function browserStorage() {
  try {
    return globalThis.localStorage ?? null;
  } catch {
    return null;
  }
}

// The computer's dark setting as a MediaQueryList, or null where the
// browser has none or throws.
export function darkQuery(view = globalThis) {
  try {
    return view.matchMedia?.("(prefers-color-scheme: dark)") ?? null;
  } catch {
    return null;
  }
}

// The theme the computer prefers: dark when it asks for dark, otherwise
// light, also where the browser cannot tell.
export function preferredTheme(view = globalThis) {
  return darkQuery(view)?.matches ? "dark" : "light";
}

// The stored Light or Dark choice, or null when nothing valid is stored
// or the storage cannot be read.
export function storedTheme(storage) {
  try {
    const value = storage?.getItem(THEME_KEY);
    return THEMES.includes(value) ? value : null;
  } catch {
    return null;
  }
}

// The stored choice, or the preferred theme when nothing valid is stored
// or the storage cannot be read.
export function readTheme(storage, preferred = preferredTheme()) {
  return storedTheme(storage) ?? preferred;
}

// Stores a choice. A storage that cannot be written only means the choice
// is not remembered.
export function saveTheme(storage, theme) {
  if (!THEMES.includes(theme)) return;
  try {
    storage?.setItem(THEME_KEY, theme);
  } catch {
    // Not remembered; the page still uses the choice until it is reloaded.
  }
}

export function applyTheme(root, theme) {
  if (THEMES.includes(theme)) root.dataset.theme = theme;
}

// Marks the button of the theme in use as pressed, so one of the two
// always is.
export function showTheme(group, theme) {
  for (const button of group.querySelectorAll("button[data-theme-choice]"))
    button.setAttribute(
      "aria-pressed",
      String(button.dataset.themeChoice === theme),
    );
}

// The two buttons in the header: each applies, stores and shows its
// choice. Until one is clicked, and while nothing is stored (also from
// another tab), the page follows the computer when it changes theme.
export function initThemeControl(
  group = document.getElementById("themeControl"),
  root = document.documentElement,
  storage = browserStorage(),
  view = globalThis,
) {
  if (!group) return;
  const query = darkQuery(view);
  const current = readTheme(storage, preferredTheme(view));
  applyTheme(root, current);
  showTheme(group, current);
  const follow = (event) => {
    if (storedTheme(storage)) return;
    const theme = event.matches ? "dark" : "light";
    applyTheme(root, theme);
    showTheme(group, theme);
  };
  query?.addEventListener?.("change", follow);
  group.addEventListener("click", (event) => {
    const button = event.target.closest("button[data-theme-choice]");
    const theme = button?.dataset.themeChoice;
    if (!THEMES.includes(theme)) return;
    // A choice ends the following, also where the storage cannot keep it.
    query?.removeEventListener?.("change", follow);
    applyTheme(root, theme);
    saveTheme(storage, theme);
    showTheme(group, theme);
  });
}
