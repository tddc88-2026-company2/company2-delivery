// Header symbols for camera image health (story T1-19), left of the online
// cameras count. The bell is the header's one image-problem button:
// it lists the stored problem periods of every camera, newest first, with
// the number of unseen ones. Opening a period marks it seen for everyone
// and opens its camera; "Mark all as seen" marks every unseen period seen,
// also those older than the list.
import { markAllHealthPeriodsSeen, markHealthPeriodSeen } from "./api.js";
import { affectedCameras, notificationItem } from "./camera-health.js";
import {
  healthNotifications,
  healthOverview,
  onHealthChange,
  refreshHealth,
} from "./health-store.js";

let menus = [];

function closeMenus(except = null) {
  for (const menu of menus) {
    if (menu === except) continue;
    menu.popover.hidden = true;
    menu.button.setAttribute("aria-expanded", "false");
  }
}

function menu(buttonId, popoverId) {
  const button = document.getElementById(buttonId);
  const popover = document.getElementById(popoverId);
  const entry = { button, popover };
  button.addEventListener("click", (event) => {
    event.stopPropagation();
    const open = popover.hidden;
    closeMenus(entry);
    popover.hidden = !open;
    button.setAttribute("aria-expanded", String(open));
  });
  // Clicks inside the list must not close it before they are handled.
  popover.addEventListener("click", (event) => event.stopPropagation());
  return entry;
}

// Replaces the content only when it changed, so a list that is open is not
// rebuilt on every poll. When it does change, a button that had the focus
// gets it back from its new copy (same period or camera).
const shownHtml = new WeakMap();

export function replaceIfChanged(element, html) {
  if (shownHtml.get(element) === html) return;
  const focused = globalThis.document?.activeElement;
  const had =
    focused && element.contains(focused)
      ? { period: focused.dataset?.period, camera: focused.dataset?.camera }
      : null;
  element.innerHTML = html;
  shownHtml.set(element, html);
  if (!had) return;
  const again = [...element.querySelectorAll("button")].find(
    (button) =>
      button.dataset.period === had.period &&
      button.dataset.camera === had.camera,
  );
  again?.focus();
}

// Escape closes an open health list and nothing else: it is caught before
// the handlers that close the open camera or the anomaly details.
export function closeOnEscape(event) {
  if (event.key !== "Escape") return;
  const open = menus.find((entry) => !entry.popover.hidden);
  if (!open) return;
  event.stopImmediatePropagation();
  event.preventDefault();
  closeMenus();
  open.button.focus();
}

export function unseenLabel(count) {
  return count > 99 ? "99+" : String(count);
}

const MARK_ALL_FAILED = "Could not mark the periods seen.";

function renderBell(bell, count, list, markAll) {
  const active = affectedCameras(healthOverview()).length > 0;
  bell.classList.toggle("has-image-problem", active);
  const notifications = healthNotifications();
  const unseen = notifications?.unseen_count ?? 0;
  count.hidden = unseen === 0;
  count.textContent = unseenLabel(unseen);
  markAll.button.hidden = unseen === 0;
  if (unseen === 0) markAll.error.hidden = true;
  const parts = ["Image health notifications"];
  if (unseen) parts.push(`${unseen} unseen`);
  if (active) parts.push("active camera image problem");
  const label = parts.join(", ");
  bell.setAttribute("aria-label", label);
  bell.setAttribute("title", label);
  let html;
  if (notifications === null) {
    html = `<li class="health-note">Could not load notifications.</li>`;
  } else if (!notifications.periods.length) {
    html = `<li class="health-note">No image problems in the last 30 days.</li>`;
  } else {
    html = notifications.periods.map(notificationItem).join("");
  }
  replaceIfChanged(list, html);
}

// Marks seen every period up to the newest one in the list shown (the list
// is newest first), so a period that started after it stays unseen. The
// badge changes only with the next answer from the API.
async function markAllSeen({ button, error }) {
  const newest = healthNotifications()?.periods[0]?.started_at;
  button.disabled = true;
  error.hidden = true;
  try {
    await markAllHealthPeriodsSeen(newest);
  } catch (err) {
    console.warn("Could not mark the periods seen", err);
    error.textContent = MARK_ALL_FAILED;
    error.hidden = false;
    button.disabled = false;
    return;
  }
  try {
    await refreshHealth();
  } finally {
    button.disabled = false;
  }
}

// openCamera(cameraId) shows the camera with that UUID in the Cameras view.
export function initHealthHeader(openCamera) {
  const bellMenu = menu("healthBell", "healthNotifications");
  menus = [bellMenu];
  const bellCount = document.getElementById("healthBellCount");
  const notificationList = document.getElementById("healthNotificationList");
  const markAll = {
    button: document.getElementById("healthMarkAll"),
    error: document.getElementById("healthMarkAllError"),
  };

  document.addEventListener("click", () => closeMenus());
  // Capture phase: runs before the page's other Escape handlers.
  document.addEventListener("keydown", closeOnEscape, true);

  notificationList.addEventListener("click", async (event) => {
    const item = event.target.closest("button[data-period]");
    if (!item) return;
    closeMenus();
    if (item.dataset.seen === "false") {
      try {
        await markHealthPeriodSeen(item.dataset.period);
      } catch (err) {
        console.warn("Could not mark the period seen", err);
      }
      refreshHealth();
    }
    openCamera(item.dataset.camera);
  });

  markAll.button.addEventListener("click", () => markAllSeen(markAll));

  onHealthChange(() => {
    renderBell(bellMenu.button, bellCount, notificationList, markAll);
  });
}
