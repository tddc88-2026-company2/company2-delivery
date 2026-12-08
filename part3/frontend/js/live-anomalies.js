// Start page: new anomalies pushed by Part 3 over a WebSocket
// (/ws/anomalies in part3/backend/main.py). js/day-overview.js adds them
// to the day shown and highlights their cards.
import { API_BASE } from "./api.js";

export const HIGHLIGHT_MS = 3000;
const RECONNECT_MS = 5000;

export function feedUrl(loc = globalThis.location) {
  const scheme = loc.protocol === "https:" ? "wss:" : "ws:";
  return `${scheme}//${loc.host}${API_BASE}/ws/anomalies`;
}

// Marks a card as new (class "new") for HIGHLIGHT_MS.
export function highlight(card, setTimer = globalThis.setTimeout) {
  card.classList.add("new");
  setTimer(() => card.classList.remove("new"), HIGHLIGHT_MS);
}

// Calls onAnomaly(anomaly) for each pushed anomaly. After a dropped or
// failed connection it reconnects, then calls onReconnect(), because
// anomalies stored in between were not pushed.
export function connectAnomalyFeed(
  onAnomaly,
  onReconnect,
  { WebSocket = globalThis.WebSocket, setTimer = globalThis.setTimeout } = {},
) {
  let dropped = false;
  const connect = () => {
    const ws = new WebSocket(feedUrl());
    ws.addEventListener("open", () => {
      if (dropped) onReconnect();
      dropped = false;
    });
    ws.addEventListener("message", (e) => {
      let message;
      try {
        message = JSON.parse(e.data);
      } catch {
        console.warn("Ignoring malformed anomaly message", e.data);
        return;
      }
      if (message.type === "anomaly") onAnomaly(message.anomaly);
    });
    ws.addEventListener("close", () => {
      dropped = true;
      setTimer(connect, RECONNECT_MS);
    });
  };
  connect();
}
