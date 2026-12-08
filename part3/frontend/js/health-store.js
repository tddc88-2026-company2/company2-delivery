// Polls the camera image health (story T1-19) and tells the header and the
// camera view when it has been fetched. Both answers are null when they
// could not be loaded.
import { getJson } from "./api.js";

export const POLL_MS = 3000;
// An answer that takes longer counts as failed, so a hanging request shows
// the health as unknown well within 30 seconds (U1-19-03).
export const REQUEST_TIMEOUT_MS = 10000;

let overview = null;
let notifications = null;
const listeners = new Set();

// The two answers are fetched and shown independently, so a slow one does
// not hold back the other. For each, the newest request started wins; an
// older one that answers later is dropped.
const sources = [
  {
    kind: "overview",
    path: "/camera-health",
    set: (value) => (overview = value),
  },
  {
    kind: "notifications",
    path: "/camera-health/notifications",
    set: (value) => (notifications = value),
  },
].map((source) => ({ ...source, latest: 0, running: 0 }));

export function healthOverview() {
  return overview;
}

export function healthNotifications() {
  return notifications;
}

// listener(kind) is called with "overview" or "notifications" each time
// that answer has been fetched.
export function onHealthChange(listener) {
  listeners.add(listener);
}

function withTimeout(promise, path) {
  let timer;
  const timeout = new Promise((resolve) => {
    timer = globalThis.setTimeout(() => {
      console.warn(`${path} took more than ${REQUEST_TIMEOUT_MS} ms`);
      resolve(null);
    }, REQUEST_TIMEOUT_MS);
  });
  return Promise.race([promise, timeout]).finally(() =>
    globalThis.clearTimeout(timer),
  );
}

async function fetchOrNull(path) {
  try {
    return await getJson(path);
  } catch (err) {
    console.warn(`Could not load ${path}`, err);
    return null;
  }
}

async function load(source) {
  const request = ++source.latest;
  source.running += 1;
  let value;
  try {
    value = await withTimeout(fetchOrNull(source.path), source.path);
  } finally {
    source.running -= 1;
  }
  if (request !== source.latest) return;
  source.set(value);
  listeners.forEach((listener) => listener(source.kind));
}

// Fetches the health now, for example right after a period was marked seen.
export async function refreshHealth() {
  await Promise.all(sources.map(load));
}

// One poll. The header shows in every view, so it only pauses while the
// browser tab is hidden. An answer whose request still runs is not asked
// for again.
export function pollHealth() {
  if (globalThis.document?.hidden) return undefined;
  const idle = sources.filter((source) => source.running === 0);
  if (!idle.length) return undefined;
  return Promise.all(idle.map(load));
}

export function startHealthPolling() {
  globalThis.setInterval(pollHealth, POLL_MS);
  globalThis.document?.addEventListener("visibilitychange", pollHealth);
  return refreshHealth();
}

// Loads the image health periods of the open camera. Opening another camera
// drops the answer for the previous one; asking again for the same camera
// while it loads fetches once more afterwards, so the newest state is shown.
// apply(key, periods) gets null when the periods could not be loaded.
export function periodsLoader(fetchPeriods, apply) {
  let running = null;
  return async function load(key, cameraId) {
    if (running?.key === key) {
      running.again = true;
      return;
    }
    const request = { key, again: false };
    running = request;
    let periods;
    try {
      periods = await fetchPeriods(cameraId);
    } catch (err) {
      console.warn("Could not load image health periods", err);
      periods = null;
    }
    if (running !== request) return;
    running = null;
    apply(key, periods);
    if (request.again) load(key, cameraId);
  };
}
