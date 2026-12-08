// Base URL of the Part 3 API. nginx proxies /api to the backend (see nginx.conf).
export const API_BASE = "/api";

export async function getJson(path) {
  const res = await fetch(API_BASE + path);
  if (!res.ok) {
    // status lets callers tell "not found" (404) apart from other failures.
    const err = new Error(`${path} returned ${res.status}`);
    err.status = res.status;
    throw err;
  }
  return res.json();
}

// An error that keeps the API's explanation (FastAPI's detail) and status.
async function apiError(res, path) {
  const body = await res.json().catch(() => null);
  const detail = body?.detail;
  const message = Array.isArray(detail)
    ? detail
        .map((item) => {
          const message = String(item.msg ?? "Invalid value").replace(
            /^Value error, /,
            "",
          );
          const index = item.loc?.find((part) => Number.isInteger(part));
          return index === undefined
            ? message
            : `Item ${index + 1}: ${message}`;
        })
        .join("; ")
    : typeof detail === "string"
      ? detail
      : `${path} returned ${res.status}`;
  const error = new Error(message);
  error.status = res.status;
  return error;
}

// Save a complete resource list and keep the API's validation explanation.
export async function putJson(path, items) {
  const res = await fetch(API_BASE + path, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(items),
  });
  if (!res.ok) throw await apiError(res, path);
  return res.json();
}

// Ask the API to do something, such as suggest zones, and keep its
// explanation when it cannot.
export async function postJson(path, body) {
  const res = await fetch(API_BASE + path, {
    method: "POST",
    ...(body === undefined
      ? {}
      : {
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(body),
        }),
  });
  if (!res.ok) throw await apiError(res, path);
  return res.json();
}

export async function setAnomalySaved(anomalyId, saved) {
  const path = `/anomalies/${anomalyId}/saved`;
  const res = await fetch(API_BASE + path, {
    method: saved ? "PUT" : "DELETE",
  });
  if (!res.ok) throw new Error(`${path} returned ${res.status}`);
}

// A normal event, one without an anomaly, is saved like an anomaly.
export async function setEventSaved(eventId, saved) {
  const path = `/events/${eventId}/saved`;
  const res = await fetch(API_BASE + path, {
    method: saved ? "PUT" : "DELETE",
  });
  if (!res.ok) throw new Error(`${path} returned ${res.status}`);
}

// Marks an anomalous event as normal, or as an anomaly again: its anomalies
// are then shown as a normal event. Detection is not affected.
export async function setEventNormal(eventId, normal) {
  const path = `/events/${eventId}/normal`;
  const res = await fetch(API_BASE + path, {
    method: normal ? "PUT" : "DELETE",
  });
  if (!res.ok) throw new Error(`${path} returned ${res.status}`);
}

// Marks a camera image health period seen for every user (story T1-19).
export async function markHealthPeriodSeen(periodId) {
  const path = `/camera-health/periods/${encodeURIComponent(periodId)}/seen`;
  const res = await fetch(API_BASE + path, { method: "PUT" });
  if (!res.ok) throw new Error(`${path} returned ${res.status}`);
}

// Marks every unseen image health period seen for every user, also those
// beyond the bell's list. With upTo (a period's started_at), only the
// periods that started at or before it, so a newer one stays unseen.
export async function markAllHealthPeriodsSeen(upTo) {
  const query = upTo ? `?up_to=${encodeURIComponent(upTo)}` : "";
  const path = `/camera-health/periods/seen${query}`;
  const res = await fetch(API_BASE + path, { method: "PUT" });
  if (!res.ok) throw new Error(`${path} returned ${res.status}`);
}

export function addAnomalyComment(anomalyId, text) {
  return postComment(
    `/anomalies/${encodeURIComponent(anomalyId)}/comments`,
    text,
  );
}

// A normal event, one without an anomaly, has notes like an anomaly.
export function addEventComment(eventId, text) {
  return postComment(`/events/${encodeURIComponent(eventId)}/comments`, text);
}

async function postComment(path, text) {
  const res = await fetch(API_BASE + path, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
    },
    body: JSON.stringify({ text }),
  });

  if (!res.ok) {
    const err = new Error(`${path} returned ${res.status}`);
    err.status = res.status;
    throw err;
  }

  return res.json();
}
