// Start page header: online cameras out of all cameras, e.g. "1/2".
// Green when every camera is online; red when at least one is not, when
// there are no cameras, or when the status could not be loaded.
import { getJson } from "./api.js";

const REFRESH_MS = 10000;

export function cameraCounts(cameras) {
  return {
    online: cameras.filter((c) => c.status === "online").length,
    total: cameras.length,
  };
}

// el is #liveStatus in index.html. counts is null when the status
// could not be loaded.
export function renderLiveStatus(el, counts) {
  const allOnline =
    counts !== null && counts.total > 0 && counts.online === counts.total;
  el.dataset.state = allOnline ? "online" : "offline";
  el.querySelector(".live-label").textContent = counts
    ? `${counts.online}/${counts.total}`
    : "–";
  el.title = counts
    ? `${counts.online} of ${counts.total} cameras online`
    : "Camera status unavailable";
  // el is a link to the Cameras page. Its name starts with the count
  // it shows, so voice control can click it by what is on screen.
  el.setAttribute(
    "aria-label",
    counts
      ? `${counts.online}/${counts.total} cameras online, go to Cameras`
      : "Camera status unavailable, go to Cameras",
  );
}

export async function updateLiveStatus(el) {
  let counts = null;
  try {
    const cameras = await getJson("/cameras");
    if (!Array.isArray(cameras)) throw new Error("Invalid camera response");
    counts = cameraCounts(cameras);
  } catch (err) {
    console.warn("Could not load camera status", err);
  }
  renderLiveStatus(el, counts);
}

export function initLiveStatus(el) {
  globalThis.setInterval(() => updateLiveStatus(el), REFRESH_MS);
  return updateLiveStatus(el);
}
