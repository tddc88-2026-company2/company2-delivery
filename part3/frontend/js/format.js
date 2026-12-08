// Pure formatting helpers. No DOM access, so they can be unit tested in Node.

export function esc(s) {
  return String(s).replace(
    /[&<>"]/g,
    (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c],
  );
}

// A number as two digits, such as an hour or minute ("07").
export const twoDigits = (n) => String(n).padStart(2, "0");

// Times and dates are on Stockholm's clock in en-GB style, whatever the
// browser's locale and time zone, like the hour headings and filters in
// day-view.js. A missing or invalid time shows as "–".
const stockholm = (d, options) =>
  Number.isNaN(d.getTime())
    ? "–"
    : new Intl.DateTimeFormat("en-GB", {
        timeZone: "Europe/Stockholm",
        ...options,
      }).format(d);

// "14:05"
export function fmtTime(d) {
  return stockholm(d, { hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
}

// "1 Dec"
export function fmtDate(d) {
  return stockholm(d, { day: "numeric", month: "short" });
}

// "1 Dec 2026, 14:05:09"
export function fmtDateTime(d) {
  return stockholm(d, {
    day: "numeric",
    month: "short",
    year: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hourCycle: "h23",
  });
}

// Long IDs (e.g. Axis UUID track IDs) are cut to 8 characters with an
// ellipsis; short ones like "axis-1005" are shown whole so they stay distinct.
export function shortId(id) {
  if (!id) return "–";
  return id.length > 12 ? id.slice(0, 8) + "…" : id;
}

// The event type title when the API sends one, otherwise
// "rare_occurrence" -> "Rare occurrence".
export function anomalyTypeLabel(type, title) {
  if (title) return title;
  const words = String(type || "anomaly").replace(/_/g, " ");
  return words.charAt(0).toUpperCase() + words.slice(1);
}

const SEVERITY_LABELS = { low: "Low", medium: "Medium", high: "High" };

// The anomaly's severity as its pill says it: "Low", "Medium" or "High".
// The backend decides it (_severity in
// part3/backend/repositories/postgres_repo.py): the severity of the
// user's Flag rule, else its event type's default for a boolean event,
// else from the score. Without one from the backend, the same rule
// applies here, except that only the backend knows each boolean event
// type's default: a boolean event (score method rule_trigger) is low.
// Otherwise the score says how far above normal the anomaly's value is:
// 0.5 is just above its threshold and 1 one scale or more above it. See
// part2/internal/processor/score.go. Anomalies stored by earlier versions scored
// 1 at P99.
export function severityLabel(anomaly) {
  const given = SEVERITY_LABELS[anomaly?.severity];
  if (given) return given;
  if (anomaly?.score_method === "rule_trigger") return "Low";
  if (anomaly?.score >= 1) return "High";
  if (anomaly?.score >= 0.75) return "Medium";
  return "Low";
}

export function objectLabel(type) {
  if (type === "vehicleother") return "Other vehicle";
  return type && type !== "unknown"
    ? type.charAt(0).toUpperCase() + type.slice(1)
    : "Object";
}

// Half-hour slot 0-47 -> "10:00–10:30".
export function timeSlotLabel(slot) {
  const hhmm = (minutes) =>
    String(Math.floor(minutes / 60) % 24).padStart(2, "0") +
    ":" +
    String(minutes % 60).padStart(2, "0");
  return hhmm(slot * 30) + "–" + hhmm(slot * 30 + 30);
}

// "stationary_duration" -> "Stationary duration". A unit in the name, as in
// "stationary_duration_at_detection_s", is left out: the value shows it.
export function metricLabel(name) {
  const words = String(name || "metric")
    .replace(/_s$/, "")
    .replace(/_/g, " ");
  return words.charAt(0).toUpperCase() + words.slice(1);
}

// The name Part 2 stores for a camera it has seen before anyone named it:
// "Camera " and the camera's UUID. It counts as no name.
const PLACEHOLDER_NAME =
  /^Camera ([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$/i;

// The camera's name from the cameras table, e.g. "Entrance camera".
// Without a real name, the last four characters of the camera UUID keep
// cameras apart on screen: "Camera …00c1".
export function cameraName(name, cameraId) {
  const placeholder = PLACEHOLDER_NAME.exec(String(name ?? "").trim());
  if (name && !placeholder) return name;
  const id = cameraId || placeholder?.[1];
  return id ? "Camera …" + String(id).slice(-4) : "Camera ?";
}

// Camera name and its location, e.g. "Entrance camera (Main entrance)", or
// only the name when the camera has no location.
export function cameraWithLocation(name, cameraId, location) {
  const camera = cameraName(name, cameraId);
  return location ? `${camera} (${location})` : camera;
}

// A zone choice with its camera, e.g. "Checkout (Entrance camera)", since
// zone names are only unique per camera. Only the zone's name when the
// API gives no camera.
export function zoneWithCamera(zone) {
  return zone.camera_name || zone.camera_id
    ? `${zone.name} (${cameraName(zone.camera_name, zone.camera_id)})`
    : zone.name;
}

// 45 -> "45 s", 121 -> "2 min 1 s", 120 -> "2 min", 3725 -> "1 h 2 min".
export function fmtDuration(seconds) {
  const s = Math.round(seconds);
  if (s < 60) return `${s} s`;
  if (s < 3600) {
    const min = Math.floor(s / 60);
    const sec = s % 60;
    return sec ? `${min} min ${sec} s` : `${min} min`;
  }
  // Round to whole minutes before splitting, so 7170 s is "2 h", not
  // "1 h 60 min".
  const totalMin = Math.round(s / 60);
  const h = Math.floor(totalMin / 60);
  const min = totalMin % 60;
  return min ? `${h} h ${min} min` : `${h} h`;
}

// The unit Part 2 gives an occurrence-rate baseline of a boolean event
// (T2-18): avg is the expected number of events per half hour.
export const RATE_UNIT = "events_per_30min";

// The unit of a sudden crowd disappearance baseline: the largest drop in
// the number of objects in a zone within 20 seconds.
export const CROWD_DROP_UNIT = "objects_per_20s_window";

// 3 significant digits, without trailing zeros: 0.0123, 1.5, 245.
export function significant(value) {
  return String(Number(Number(value).toPrecision(3)));
}

// A measured value in its unit: "45 s", "4.5 s", "12.5°", "0.05 image
// units/s". Positions are normalised to the image, so speeds are image
// units (the width or height of the image) per second. Baselines and the
// anomaly texts share it, so a threshold reads the same in both.
export function measureText(value, unit) {
  if (typeof value !== "number" || !Number.isFinite(value)) return "–";
  switch (unit) {
    case "seconds":
      return value < 10 ? `${significant(value)} s` : fmtDuration(value);
    case "degrees":
      // 3 significant digits keep a small limit such as 0.03°; from 100°
      // they would read 179.3° above 179.1° as 179° and 179°, so angles
      // there keep one decimal.
      return value < 100
        ? `${significant(value)}°`
        : `${Number(value.toFixed(1))}°`;
    case "normalised_image_units_per_s":
      return `${significant(value)} image units/s`;
    case "normalised_image_units_per_s2":
      return `${significant(value)} image units/s²`;
    case "normalised_image_units_per_s3":
      return `${significant(value)} image units/s³`;
    case RATE_UNIT:
      return `${significant(value)} per half hour`;
    // Zone counts: how many objects are in a zone, and by how many the
    // count drops within 20 seconds (sudden crowd disappearance).
    case "objects":
      return `${significant(value)} objects`;
    case CROWD_DROP_UNIT:
      return `${significant(value)} objects within 20 s`;
    default:
      return unit ? `${significant(value)} ${unit}` : significant(value);
  }
}

// Weekday and half-hour slot (0-47) of a moment in the camera's time
// zone: the same context Part 2 uses for the baseline (TimeSlot in
// part2/internal/processor/processor.go). The API does not return the
// camera's time zone yet, so it defaults to Europe/Stockholm.
export function timeContext(date, timeZone = "Europe/Stockholm") {
  const parts = Object.fromEntries(
    new Intl.DateTimeFormat("en-GB", {
      timeZone,
      weekday: "long",
      hour: "2-digit",
      minute: "2-digit",
      hourCycle: "h23",
    })
      .formatToParts(date)
      .map((p) => [p.type, p.value]),
  );
  const slot = Number(parts.hour) * 2 + (Number(parts.minute) >= 30 ? 1 : 0);
  return { weekday: parts.weekday, slot };
}

// "Page 2 of 5", or "Page 2" while the total is not known.
export function pageLabel(page, total, pageSize) {
  if (typeof total !== "number") return `Page ${page + 1}`;
  return `Page ${page + 1} of ${Math.max(1, Math.ceil(total / pageSize))}`;
}

// How many anomalies or events were found: "21 anomalies match the
// filters", or "21 anomalies" without filters.
export function foundText(total, { events = false, filtered = false } = {}) {
  const noun = events
    ? total === 1
      ? "event"
      : "events"
    : total === 1
      ? "anomaly"
      : "anomalies";
  if (!filtered) return `${total} ${noun}`;
  return `${total} ${noun} ${total === 1 ? "matches" : "match"} the filters`;
}
