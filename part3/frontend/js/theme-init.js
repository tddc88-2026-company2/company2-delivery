// Applies the theme before the page is drawn, so a reload
// does not flash the other theme: the stored Light or Dark choice, or else
// the theme the computer prefers. A classic script in <head>, since
// modules only run after the first paint; it follows the same rules as
// js/theme.js, and tests/theme.test.js checks that both agree.
(() => {
  let theme = null;
  try {
    theme = globalThis.localStorage.getItem("dashboard-theme");
  } catch {
    // No storage: the computer's theme.
  }
  if (theme !== "light" && theme !== "dark") {
    try {
      theme = globalThis.matchMedia("(prefers-color-scheme: dark)").matches
        ? "dark"
        : "light";
    } catch {
      theme = "light";
    }
  }
  document.documentElement.dataset.theme = theme;
})();
