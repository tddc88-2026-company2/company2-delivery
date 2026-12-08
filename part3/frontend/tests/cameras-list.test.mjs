// The Cameras view's camera list while it loads, when it fails and when
// it is empty.
import assert from "node:assert/strict";
import test, { after } from "node:test";

const realWarn = console.warn;
after(() => {
  console.warn = realWarn;
});

let copies = 0;

// A Cameras view of its own for each test: a fresh copy of cameras.js,
// so no camera list is left from another test, and a grid that keeps
// what is put in it. answers are what GET /cameras gives, one per
// request: an array of cameras, an Error for a failed request, or a
// promise for an answer that has not come yet.
async function camerasView(answers) {
  const cameras = await import(`../js/cameras.js?copy=${++copies}`);
  const listeners = {};
  const grid = {
    innerHTML: "",
    classList: { toggle() {} },
    addEventListener(type, listener) {
      (listeners[type] ??= []).push(listener);
    },
    querySelector: () => null,
    querySelectorAll: () => [],
    replaceChildren() {
      this.innerHTML = "";
    },
  };
  const view = { hidden: false };
  const elements = {
    camGrid: grid,
    camBack: {
      hidden: true,
      querySelector: () => ({ addEventListener() {} }),
    },
    camerasView: view,
  };
  globalThis.document = {
    hidden: false,
    getElementById: (id) => elements[id] ?? null,
    addEventListener() {},
    removeEventListener() {},
  };
  globalThis.localStorage = { getItem: () => "{}", setItem() {} };
  globalThis.location = { protocol: "http:", host: "localhost:8080" };
  // The view's poll, the last interval initCameras sets.
  const intervals = [];
  globalThis.setInterval = (callback) => intervals.push(callback);
  // A failed load is logged; keep the test output to the results.
  console.warn = () => {};
  const requests = [];
  globalThis.fetch = async (url) => {
    requests.push(url);
    const answer = await answers.shift();
    if (answer instanceof Error) throw answer;
    return { ok: true, json: async () => answer };
  };
  cameras.initCameras();
  return {
    cameras,
    grid,
    view,
    requests,
    poll: () => intervals.at(-1)(),
    // A click on the element that matches selector in the grid.
    click(selector, element = {}) {
      const target = {
        ...element,
        closest: (wanted) => (wanted === selector ? target : null),
      };
      for (const listener of listeners.click ?? []) listener({ target });
      return target;
    },
  };
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

const camera1 = { id: 1, name: "Camera 1", status: "online" };
const camera2 = { id: 2, name: "Camera 2", status: "offline" };

test("while the first camera list loads the view says Loading cameras", async () => {
  // Arrange: an answer that has not come yet.
  let answer;
  const page = await camerasView([
    new Promise((resolve) => {
      answer = resolve;
    }),
  ]);

  // Act
  page.cameras.resetCameraView();

  // Assert: not a blank grid, and not "No cameras registered."
  assert.equal(page.grid.innerHTML, "<p>Loading cameras...</p>");

  answer([camera1]);
  await settle();
  assert.match(page.grid.innerHTML, /data-cam="1"/);
  assert.doesNotMatch(page.grid.innerHTML, /Loading cameras/);
});

test("a camera list that cannot be loaded says so, with Retry", async () => {
  // Arrange
  const page = await camerasView([new Error("Part 3 is down")]);

  // Act
  page.cameras.resetCameraView();
  await settle();

  // Assert
  assert.match(
    page.grid.innerHTML,
    /<p role="alert">Could not load cameras\.<\/p>/,
  );
  assert.match(
    page.grid.innerHTML,
    /<button type="button" class="control" data-cameras-retry>Retry<\/button>/,
  );
  assert.doesNotMatch(page.grid.innerHTML, /No cameras registered/);
});

test("an answer that is not a list also says Could not load cameras", async () => {
  const page = await camerasView([{ detail: "oops" }]);

  page.cameras.resetCameraView();
  await settle();

  assert.match(page.grid.innerHTML, /Could not load cameras\./);
  assert.doesNotMatch(page.grid.innerHTML, /No cameras registered/);
});

test("Retry loads the list at once and shows the cards", async () => {
  // Arrange: the first request fails, the next succeeds.
  const page = await camerasView([
    new Error("Part 3 is down"),
    [camera1, camera2],
  ]);
  page.cameras.resetCameraView();
  await settle();

  // Act
  const retry = page.click("button[data-cameras-retry]", { disabled: false });

  // Assert: disabled while it loads, then the cards replace the error.
  assert.equal(retry.disabled, true);
  assert.equal(page.requests.length, 2);
  await settle();
  assert.match(page.grid.innerHTML, /data-cam="1"/);
  assert.match(page.grid.innerHTML, /data-cam="2"/);
  assert.doesNotMatch(page.grid.innerHTML, /Could not load cameras/);
});

test("Retry that fails again shows the error with a new Retry", async () => {
  const page = await camerasView([new Error("down"), new Error("still down")]);
  page.cameras.resetCameraView();
  await settle();

  page.click("button[data-cameras-retry]", { disabled: false });
  await settle();

  assert.equal(page.requests.length, 2);
  assert.match(page.grid.innerHTML, /Could not load cameras\./);
  assert.match(page.grid.innerHTML, /data-cameras-retry>Retry/);
});

test("the poll keeps trying after a failed load and shows the cards", async () => {
  const page = await camerasView([new Error("Part 3 is down"), [camera1]]);
  page.cameras.resetCameraView();
  await settle();

  await page.poll();

  assert.match(page.grid.innerHTML, /data-cam="1"/);
  assert.doesNotMatch(page.grid.innerHTML, /Could not load cameras/);
});

test("a camera named in the URL opens after a Retry that succeeds", async () => {
  // Arrange: /cameras?camera=2, and the first request fails.
  const page = await camerasView([
    new Error("Part 3 is down"),
    [camera1, camera2],
  ]);
  page.cameras.openCamera("2");
  page.cameras.resetCameraView();
  await settle();
  assert.match(page.grid.innerHTML, /Could not load cameras\./);

  // Act
  page.click("button[data-cameras-retry]", { disabled: false });
  await settle();

  // Assert: camera 2 is the open one.
  assert.match(page.grid.innerHTML, /class="camcard expanded" data-cam="2"/);
  assert.match(page.grid.innerHTML, /class="camcard " data-cam="1"/);
});

test("No cameras registered is shown only for a list that loaded empty", async () => {
  const page = await camerasView([[]]);

  page.cameras.resetCameraView();
  await settle();

  assert.equal(page.grid.innerHTML, "<p>No cameras registered.</p>");
});

test("a failure after a successful load keeps the cards, status unknown", async () => {
  // Arrange: the cards are shown; then the view is left and opened again
  // with a camera open, which builds the grid anew, and Part 3 is down.
  const page = await camerasView([[camera1], new Error("Part 3 is down")]);
  page.cameras.resetCameraView();
  await settle();
  page.cameras.openCamera("1");
  page.view.hidden = true;
  page.cameras.resetCameraView();
  assert.equal(page.grid.innerHTML, "");
  page.view.hidden = false;

  // Act
  page.cameras.resetCameraView();
  assert.equal(page.grid.innerHTML, "<p>Loading cameras...</p>");
  await settle();

  // Assert: the known camera, not an error and not "Loading".
  assert.match(page.grid.innerHTML, /data-cam="1"/);
  assert.match(page.grid.innerHTML, />Unknown</);
  assert.doesNotMatch(page.grid.innerHTML, />Online</);
  assert.doesNotMatch(page.grid.innerHTML, /Could not load cameras/);
  assert.doesNotMatch(page.grid.innerHTML, /Loading cameras/);
});
