// Pure builders that turn API records into HTML strings. No DOM access.
import { anomalyHeadline, normalEventHeadline } from "./anomaly-content.js";
import { cameraName, esc, fmtDate, fmtTime, severityLabel } from "./format.js";

// A saved anomaly or event has a filled star, an unsaved one just the
// outline.
export function starState(saved) {
  return saved ? "★" : "☆";
}

// The star of an anomaly, or of a normal event without one.
export function starButton(item) {
  const [attribute, id, label] = item.anomaly_id
    ? ["data-anomaly-id", item.anomaly_id, "Save anomaly"]
    : ["data-event-id", item.event_id, "Save event"];
  return `<button class="star" ${attribute}="${esc(id)}" aria-label="${label}" aria-pressed="${Boolean(item.saved)}">${starState(item.saved)}</button>`;
}

// The line under a card's headline: the camera, its location and any
// details, such as the Event log's event type (U3-01-02).
function cardFacts(a, details) {
  return [cameraName(a.camera_name, a.camera_id), a.location || "–", ...details]
    .map(esc)
    .join(" · ");
}

// details: extra facts for the line under the headline; at: the time the
// card shows, when it was detected unless given. An options object, so
// that .map(anomalyCard) can pass its index without effect.
export function anomalyCard(a, { details = [], at = a.detected_at } = {}) {
  const d = new Date(at);
  // Same headline as the detail panel title (anomalyHeadline in
  // anomaly-content.js).
  const title = esc(anomalyHeadline(a));
  const severity = severityLabel(a);
  return `<article class="card" data-anomaly-id="${esc(a.anomaly_id)}" tabindex="0">
            <div class="when"><b>${fmtTime(d)}</b><small>${fmtDate(d)}</small></div>
            <div class="what">
                <h3>${title}</h3>
                <p>${cardFacts(a, details)}</p>
            </div>
            <div class="severity"><span class="pill ${severity.toLowerCase()}">${severity}</span></div>
            ${starButton(a)}
        </article>`;
}

// A normal event (U3-26-01) in the same card as an anomaly: its object and
// event type as the headline and "Normal" instead of a severity. Its star
// saves the event itself. at is when it happened.
export function normalEventCard(e, at) {
  const d = new Date(at);
  return `<article class="card normal-event" data-event-id="${esc(e.event_id)}" tabindex="0">
            <div class="when"><b>${fmtTime(d)}</b><small>${fmtDate(d)}</small></div>
            <div class="what">
                <h3>${esc(normalEventHeadline(e))}</h3>
                <p>${cardFacts(e, [])}</p>
            </div>
            <div class="severity"><span class="pill normal">Normal</span></div>
            ${starButton(e)}
        </article>`;
}
