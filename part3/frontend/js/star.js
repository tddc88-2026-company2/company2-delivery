// Star buttons on the cards and by the detail panel's title: a click
// saves or unsaves the anomaly, or a normal event without one.
import { setAnomalySaved, setEventSaved } from "./api.js";
import { starState } from "./render.js";

// How long a failed save or unsave stays on screen.
export const STAR_ERROR_MS = 5000;

const errorTimers = new Map();

// What a star, or a card, saves: { kind: "anomaly" | "event", id }.
export function starItem(element) {
  const { anomalyId, eventId } = element.dataset ?? {};
  return anomalyId
    ? { kind: "anomaly", id: anomalyId }
    : { kind: "event", id: eventId };
}

// The attribute that names the item in a selector, such as
// data-event-id="…", so that every star and card of it is found.
export function itemAttribute({ kind, id }) {
  return `data-${kind}-id="${id}"`;
}

export function setItemSaved({ kind, id }, saved) {
  return kind === "event"
    ? setEventSaved(id, saved)
    : setAnomalySaved(id, saved);
}

export function showStar(button, saved) {
  button.setAttribute("aria-pressed", String(saved));
  button.textContent = starState(saved);
  button.title = "";
}

// The live region that tells about a failed click on this star: the detail
// panel's own one for its star, as the panel is a modal dialog that covers
// the page and hides the rest from screen readers; else the page's one.
function starErrorFor(button) {
  const inPanel = button.closest?.("#detailPanel");
  return globalThis.document?.getElementById(
    inPanel ? "detailStarError" : "starError",
  );
}

function hideStarError(message) {
  globalThis.clearTimeout(errorTimers.get(message));
  errorTimers.delete(message);
  message.textContent = "";
}

// Shown for a few seconds in a live region, so it is seen and read out
// after a mouse click, a tap or Enter alike. The focus stays on the star.
function showStarError(message, saved, kind) {
  globalThis.clearTimeout(errorTimers.get(message));
  const noun = kind === "event" ? "event" : "anomaly";
  message.textContent = saved
    ? `Could not save the ${noun}. Try again.`
    : `Could not remove the ${noun} from Saved. Try again.`;
  errorTimers.set(
    message,
    globalThis.setTimeout(() => hideStarError(message), STAR_ERROR_MS),
  );
}

// The star changes only after the API confirms, so it never shows a save
// that failed. Returns whether the request succeeded.
export async function toggleStar(button) {
  const saved = button.getAttribute("aria-pressed") !== "true";
  const message = starErrorFor(button);
  const item = starItem(button);
  try {
    await setItemSaved(item, saved);
    showStar(button, saved);
    if (message) hideStarError(message);
    return true;
  } catch (err) {
    console.warn(`Failed to update saved ${item.kind}`, err);
    button.title = "Could not update. Try again";
    if (message) showStarError(message, saved, item.kind);
    return false;
  }
}

// onToggled(button) runs after each click whose request succeeded.
export function initStars(list, onToggled = () => {}) {
  list.addEventListener("click", async (e) => {
    const button = e.target.closest(".star");
    if (!button) return;
    if (await toggleStar(button)) onToggled(button);
  });
}
