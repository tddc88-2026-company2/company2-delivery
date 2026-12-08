// Regression tests: the header has one image-problem button (the
// bell) and the page has an application favicon.
import { test } from "node:test";
import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";

const frontend = new URL("../", import.meta.url);
const html = readFileSync(new URL("index.html", frontend), "utf8");

test("the header has the bell and no warning triangle button", () => {
  assert.match(html, /id="healthBell"/);
  assert.doesNotMatch(html, /id="healthWarning"/);
  assert.doesNotMatch(html, /id="healthAffected"/);
  assert.equal((html.match(/class="health-menu"/g) ?? []).length, 1);
});

test("the page links an SVG favicon that exists", () => {
  const link = html.match(
    /<link rel="icon" type="image\/svg\+xml" href="\/([^"]+)"/,
  );
  assert.ok(link, "no favicon link in <head>");
  const head = html.slice(0, html.indexOf("</head>"));
  assert.ok(head.includes(link[0]), "favicon link is outside <head>");
  const icon = new URL(link[1], frontend);
  assert.ok(existsSync(icon), `${link[1]} is missing`);
  assert.match(readFileSync(icon, "utf8"), /^<svg /);
});

// The Anomalytics logo at the left of the header opens the start page,
// with a text alternative and one image for each theme.
const header = html.slice(
  html.indexOf('<header class="appbar">'),
  html.indexOf("</header>"),
);
const brand = header.match(/<a class="brand"[^>]*>([\s\S]*?)<\/a>/) ?? [
  "",
  "",
];

test("the header starts with the logo, before the view buttons", () => {
  assert.ok(brand[0], "no .brand link in the header");
  assert.ok(header.indexOf(brand[0]) < header.indexOf('<nav class="nav"'));
});

test("the logo links to the start page", () => {
  assert.match(brand[0], /href="\/startpage"/);
  assert.match(brand[0], /data-view="anomalies"/);
});

test("the logo has a light and a dark image that exist", () => {
  const images = [...brand[1].matchAll(/<img\s[^>]*>/g)].map((m) => m[0]);
  const classes = images.map((img) => img.match(/class="([^"]+)"/)[1]);
  assert.deepEqual(classes, [
    "brand-logo brand-logo-light",
    "brand-logo brand-logo-dark",
  ]);
  for (const img of images) {
    const src = img.match(/src="\/([^"]+)"/)[1];
    const file = new URL(src, frontend);
    assert.ok(existsSync(file), `${src} is missing`);
    const svg = readFileSync(file, "utf8");
    assert.match(svg, /^<svg /);
  }
});

test("each logo image has the text alternative Anomalytics", () => {
  const images = [...brand[1].matchAll(/<img\s[^>]*>/g)];
  assert.equal(images.length, 2);
  for (const [img] of images) assert.match(img, /alt="Anomalytics"/);
});

// The cameras count at the right of the header opens the Cameras page.
const live = header.match(/<a\s+class="live"[^>]*>([\s\S]*?)<\/a>/) ?? [
  "",
  "",
];

test("the cameras count is a link to the Cameras page", () => {
  assert.ok(live[0], "no a.live link in the header");
  assert.match(live[0], /id="liveStatus"/);
  assert.match(live[0], /href="\/cameras"/);
  assert.match(live[0], /data-view="cameras"/);
});

test("the count's label is the live region, not the link", () => {
  assert.doesNotMatch(live[0].match(/<a\s[^>]*>/)[0], /role=/);
  assert.match(live[1], /<span class="live-label" role="status">/);
});

test("the cameras link is not underlined and its hover keeps the count's color", () => {
  const css = readFileSync(new URL("css/base.css", frontend), "utf8");
  const rule = (selector) =>
    css.match(new RegExp(`\\n${selector} \\{([^}]*)\\}`))?.[1] ?? "";
  assert.match(rule("\\.live"), /text-decoration: none;/);
  // Only an edge on hover: the count's color and background stay.
  assert.equal(
    rule("\\.live:hover").trim(),
    "box-shadow: inset 0 0 0 1px var(--line-strong);",
  );
});

test("the CSS shows only one logo image per theme", () => {
  const css = readFileSync(new URL("css/base.css", frontend), "utf8");
  assert.match(css, /\.brand-logo-dark \{\s*display: none;/);
  assert.match(
    css,
    /:root\[data-theme="dark"\] \.brand-logo-light \{\s*display: none;/,
  );
  assert.match(
    css,
    /:root\[data-theme="dark"\] \.brand-logo-dark \{\s*display: block;/,
  );
});

// The nav must fill its full-width bar evenly and never hide a view
// behind a sideways scroll on narrow screens.
test("the nav shares its width evenly and wraps on narrow screens", () => {
  const css = readFileSync(new URL("css/base.css", frontend), "utf8");
  const block = (width) => {
    const start = css.indexOf(`@media (max-width: ${width}px) {`);
    assert.notEqual(start, -1, `no ${width}px block`);
    const next = css.indexOf("\n@media", start + 1);
    return css.slice(start, next === -1 ? undefined : next);
  };
  const tablet = block(1080);
  assert.match(tablet, /\.nav \{[^}]*flex-wrap: wrap;/);
  assert.match(tablet, /\.nav button \{\s*flex: 1 1 0;/);
  const phone = block(600);
  assert.match(
    phone,
    /\.nav \{[^}]*grid-template-columns: repeat\(3, minmax\(0, 1fr\)\);/,
  );
});
