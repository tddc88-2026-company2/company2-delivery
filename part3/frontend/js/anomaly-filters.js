// The anomaly filters shared by the Event log (T3-04) and the Saved page
// (T3-20): camera or location, zone, event type, anomaly type, and a
// start and end, each a date with an optional time. Each page
// passes the ids of its own controls.
import { getJson } from "./api.js";
import { addDays, minuteBounds } from "./day-view.js";
import { syncFilterControls } from "./filter-controls.js";
import { syncSelects } from "./filter-select.js";
import {
  anomalyTypeLabel,
  cameraWithLocation,
  zoneWithCamera,
} from "./format.js";

// "All cameras in <location>" is a camera filter option with this prefix;
// it filters by location instead of by one camera.
export const LOCATION_PREFIX = "location:";

// The API parameter each select fills.
const SELECT_PARAMETERS = {
  camera: "camera_id",
  zone: "zone_id",
  eventType: "event_type_id",
  anomalyType: "anomaly_type",
};

// The selections that narrow the options after them (U3-04-01): the
// camera, or all cameras in a location, narrows zones, event and anomaly
// types, the zone narrows event and anomaly types, and the event type
// narrows anomaly types.
const NARROWING = ["camera", "zone", "eventType"];

// Why applyFilters could not set a select to a link's value: its options
// do not offer that value, so the link would show broader results.
// Exported so a page can reword them, as Saved does, without copying them.
export const NOT_APPLIED = Object.freeze({
  camera: "There are no anomalies for the chosen camera.",
  zone: "Could not apply the selected zone. Please try again.",
  eventType: "There are no anomalies for the chosen event type.",
  anomalyType:
    "Could not apply the summary's anomaly filter. Please try again.",
});
// A zone-only link whose zone the options do not offer.
export const ZONE_NOT_FOUND = "Could not find the zone's camera.";
const applications = new WeakMap();
class SupersededFilters extends Error {}

function element(id) {
  return document.getElementById(id);
}

function syncAnomalyContext(ids) {
  const context = element(ids.anomalyContext);
  if (!context) return;

  const select = element(ids.anomalyType);
  const type = select?.value;
  // The dropdown's label, the event type title when there is one.
  const label =
    Array.from(select?.options ?? []).find((option) => option.value === type)
      ?.textContent ?? anomalyTypeLabel(type);

  context.hidden = !type;
  context.textContent = type
    ? `Summary filter: ${label}. Clear all to remove.`
    : "";
}

// Sets parameter to the control's value, or location for a location
// option of the camera filter.
function setFilterParam(params, parameter, value) {
  if (!value) return;
  if (parameter === "camera_id" && value.startsWith(LOCATION_PREFIX)) {
    params.set("location", value.slice(LOCATION_PREFIX.length));
  } else {
    params.set(parameter, value);
  }
}

// The camera filter's options, grouped by location: "Camera 2 (Office)",
// and "All cameras in Office" before a location's cameras when it has
// more than one.
export function cameraOptions(cameras) {
  const byLocation = new Map();
  for (const camera of cameras) {
    const location = camera.location || "";
    if (!byLocation.has(location)) byLocation.set(location, []);
    byLocation.get(location).push({
      value: camera.id,
      label: cameraWithLocation(camera.name, camera.id, camera.location),
    });
  }
  // Cameras without a location come last.
  const locations = [...byLocation.keys()].sort((a, b) =>
    !a || !b ? Number(!a) - Number(!b) : a.localeCompare(b),
  );
  return locations.flatMap((location) => {
    const group = byLocation
      .get(location)
      .sort((a, b) => a.label.localeCompare(b.label));
    return location && group.length > 1
      ? [
          {
            value: LOCATION_PREFIX + location,
            label: `All cameras in ${location}`,
          },
          ...group,
        ]
      : group;
  });
}

// U3-04-01: Populate selectable values from the Part 3 API. A selected
// value that is no longer offered goes back to "All ...".
export function populateSelect(id, options) {
  const select = element(id);
  if (!select) return;
  const selected = select.value;

  // Keep the existing "All ..." option.
  while (select.options.length > 1) {
    select.remove(1);
  }

  for (const item of options) {
    const option = document.createElement("option");
    option.value = String(item.value);
    option.textContent = item.label;
    select.appendChild(option);
  }

  const offered = options.some((item) => String(item.value) === selected);
  select.value = offered ? selected : "";
}

// The ids of the selects that narrow the options after them.
export function narrowingIds(ids) {
  return NARROWING.map((key) => ids[key]);
}

// The ids of every filter control, for Clear all and change listeners.
export function controlIds(ids) {
  return [
    ...Object.keys(SELECT_PARAMETERS).map((key) => ids[key]),
    ids.startDate,
    ids.endDate,
    ids.startTime,
    ids.endTime,
  ];
}

// A zone belongs to one camera; location-wide selections are not cameras.
function syncZoneFilter(ids) {
  const zone = element(ids.zone);
  if (!zone) return;
  const camera = element(ids.camera)?.value;
  zone.disabled = !camera || camera.startsWith(LOCATION_PREFIX);
  if (zone.disabled) zone.value = "";
  if (zone.options?.[0])
    zone.options[0].textContent = zone.disabled
      ? "Select a camera first"
      : "All zones";
  syncSelects();
}

// Loads the options for the selects in ids from endpoint, narrowed by the
// current selections. extra adds parameters, such as saved=true. isLatest
// tells whether this is still the newest request, so an older answer does
// not replace the options of a newer selection. Returns options on success,
// null when superseded, and undefined on failure.
export async function loadFilterOptions(ids, endpoint, extra, isLatest) {
  if (!element(ids.camera)) return;
  syncZoneFilter(ids);
  const params = new globalThis.URLSearchParams(extra);
  for (const key of NARROWING) {
    setFilterParam(params, SELECT_PARAMETERS[key], element(ids[key])?.value);
  }
  const query = params.size ? `?${params}` : "";
  try {
    const options = await getJson(`${endpoint}${query}`);
    if (!isLatest()) return null;

    // A camera has one location, so one filter covers both.
    populateSelect(ids.camera, cameraOptions(options.cameras ?? []));

    syncZoneFilter(ids);

    // Zone names are only unique per camera, so the camera is shown too.
    populateSelect(
      ids.zone,
      (element(ids.zone)?.disabled ? [] : (options.zones ?? [])).map(
        (zone) => ({ value: zone.id, label: zoneWithCamera(zone) }),
      ),
    );

    populateSelect(
      ids.eventType,
      (options.event_types ?? []).map((type) => ({
        value: type.id,
        label: type.name ?? String(type.id),
      })),
    );

    // The API sorts by code; the list is read by its titles.
    populateSelect(
      ids.anomalyType,
      (options.anomaly_types ?? [])
        .map((type) => ({
          value: type,
          label: anomalyTypeLabel(type, options.anomaly_type_names?.[type]),
        }))
        .sort((a, b) => a.label.localeCompare(b.label)),
    );
    syncAnomalyContext(ids);
    syncSelects();
    return options;
  } catch (err) {
    if (!isLatest()) return null;
    console.warn("Failed to load anomaly filter options", err);
  }
}

const DATE_PATTERN = /^\d{4}-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])$/;
const TIME_PATTERN = /^([01]\d|2[0-3]):[0-5]\d$/;

// One end of the range in local time, which is Stockholm's like the rest
// of the dashboard: the start is the first millisecond of its minute and
// the end the last, so an end at 01:00 includes 01:00:59. Without a time
// the start is the start of its day and the end the end of it. The
// argument which is "start" or "end". Returns null without a date.
function boundary(date, time, which) {
  if (!date) {
    if (time) throw new Error(`Choose a ${which} date for the ${which} time.`);
    return null;
  }
  // addDays rolls a day the month lacks, such as 2026-02-31, into the next.
  if (!DATE_PATTERN.test(date) || addDays(date, 0) !== date)
    throw new Error("Invalid date or time.");
  if (time && !TIME_PATTERN.test(time)) {
    throw new Error("Enter times in HH:MM format (00:00–23:59).");
  }
  const clock = time || (which === "start" ? "00:00" : "23:59");
  return minuteBounds(date, clock)[which];
}

// U3-04-04: Combine all active controls in ids into API query
// parameters. The start and end make one continuous range, such as
// 21 Nov 19:00 to 22 Nov 01:00. Throws an Error with a message for
// the user when they do not form a range.
export function anomalyFilterParams(ids) {
  const params = new globalThis.URLSearchParams();

  for (const [key, parameter] of Object.entries(SELECT_PARAMETERS)) {
    setFilterParam(params, parameter, element(ids[key])?.value);
  }

  const startDate = element(ids.startDate)?.value ?? "";
  const endDate = element(ids.endDate)?.value ?? "";
  const startTime = element(ids.startTime)?.value ?? "";
  const endTime = element(ids.endTime)?.value ?? "";

  const start = boundary(startDate, startTime, "start");
  const end = boundary(endDate, endTime, "end");

  // A start after the end is a later start date, or, on the same date, a
  // later start time; each gets its own message. Otherwise both
  // times fall in the hour the clocks skip in spring, such as 02:10 to
  // 02:30 on 29 Mar, which holds no moments: the general message.
  if (start && end && new Date(start) > new Date(end)) {
    if (startDate > endDate)
      throw new Error("The start date can't be after the end date.");
    if (startTime > endTime)
      throw new Error("The start time can't be after the end time.");
    throw new Error("The start can't be after the end.");
  }

  if (start) params.set("start_time", start);
  if (end) params.set("end_time", end);

  return params;
}

// Empties every filter control in ids.
export function clearFilters(ids) {
  applications.delete(element(ids.camera));
  for (const id of controlIds(ids)) {
    const control = element(id);
    if (control) control.value = "";
  }
  syncZoneFilter(ids);
  syncAnomalyContext(ids);
  // The date slider, the time lists and the dropdowns (T3-18) show the
  // emptied fields.
  syncFilterControls();
  syncSelects();
}

// Sets the filter controls in ids to values, as a link to filtered
// anomalies gives them (T3-30): date ("YYYY-MM-DD", start and end), the
// start_time and end_time on that date, and the API parameters of the
// selects.
// reloadOptions loads the options narrowed by the selections so far, so
// each select offers the value it is set to; it is called only when a
// selection changed them. The other filters are emptied.
// The backend reuses the Event log's options for up to a minute,
// but a link can come from a list that already shows a newer camera or
// type. So until a load succeeds, a link with select values passes
// reloadOptions true to have them read again; later loads reuse those.
export async function applyFilters(ids, values, reloadOptions) {
  values = { ...values };
  const camera = element(ids.camera);
  const token = { running: true };
  applications.set(camera, token);
  let refresh = Object.values(SELECT_PARAMETERS).some(
    (parameter) => values[parameter],
  );
  const reload = async () => {
    let options;
    do {
      options = await reloadOptions(refresh);
      if (applications.get(camera) !== token) throw new SupersededFilters();
      // Another options refresh is not another link. Retry against the
      // current selections instead of dropping the link's zone.
    } while (options === null);
    if (options) refresh = false;
    // Every select value of the link is checked against these options, so
    // a failed load is reported as one, not as a value the options lack,
    // even when older options still offer the value.
    if (
      options === undefined &&
      Object.values(SELECT_PARAMETERS).some((parameter) => values[parameter])
    ) {
      throw new Error("Could not load filter options. Please try again.");
    }
    return options;
  };
  try {
    for (const id of controlIds(ids)) {
      const control = element(id);
      if (control) control.value = "";
    }
    const fields = {
      startDate: values.start_date ?? values.date,
      endDate: values.end_date ?? values.date,
      startTime: values.start_time,
      endTime: values.end_time,
    };
    for (const [key, value] of Object.entries(fields)) {
      const control = element(ids[key]);
      if (control) control.value = value ?? "";
    }
    let stale = true;
    // Resolve a zone-only link without repeating the same options load.
    if (values.zone_id && !values.camera_id) {
      const options = await reload();
      values.camera_id = options?.zones?.find(
        (zone) => String(zone.id) === String(values.zone_id),
      )?.camera_id;
      if (!values.camera_id) throw new Error(ZONE_NOT_FOUND);
      stale = false;
    }
    for (const [key, parameter] of Object.entries(SELECT_PARAMETERS)) {
      const control = element(ids[key]);
      if (!control || !values[parameter]) continue;
      if (stale) await reload();

      const value = String(values[parameter]);

      if (
        key === "anomalyType" &&
        ![...control.options].some((option) => option.value === value)
      ) {
        throw new Error(NOT_APPLIED.anomalyType);
      }

      control.value = value;
      stale = NARROWING.includes(key);
    }
    if (stale) await reload();
    // A select whose options lack the link's value is left at "All", so
    // every select the link gave is checked, not only the zone.
    for (const [key, message] of Object.entries(NOT_APPLIED)) {
      const value = values[SELECT_PARAMETERS[key]];
      if (value && element(ids[key])?.value !== String(value)) {
        throw new Error(message);
      }
    }
    return true;
  } catch (err) {
    if (err instanceof SupersededFilters) return false;
    throw err;
  } finally {
    token.running = false;
    if (!applications.has(camera) || applications.get(camera) === token) {
      syncAnomalyContext(ids);
      syncFilterControls();
      syncSelects();
    }
  }
}

// Calls onChange when a filter changes. A narrowing selection first
// reloads the options, since they can reset a later selection.
export function listenToFilters(
  ids,
  reloadOptions,
  onChange,
  onError = () => {},
) {
  syncZoneFilter(ids);
  let latestChange = 0;
  for (const id of controlIds(ids)) {
    const control = element(id);
    if (!control) continue;
    control.addEventListener("change", async () => {
      const change = ++latestChange;
      if (id === ids.eventType) {
        const anomalyType = element(ids.anomalyType);
        if (anomalyType) anomalyType.value = "";
        syncAnomalyContext(ids);
      }
      const camera = element(ids.camera);
      if (id === ids.camera || id === ids.zone) applications.delete(camera);
      const application = applications.get(camera);
      if (id === ids.camera) populateSelect(ids.zone, []);
      syncZoneFilter(ids);
      // The in-flight link will narrow options itself. Other filter
      // changes must not discard its camera, zone or date controls.
      let options;
      const reloadNeeded =
        narrowingIds(ids).includes(id) && !application?.running;
      if (reloadNeeded) {
        options = await reloadOptions();
        if (options === null) return;
      }
      await onChange();
      if (
        options === undefined &&
        reloadNeeded &&
        change === latestChange &&
        applications.get(camera) === application
      ) {
        onError("Could not load filter options. Please try again.");
      }
    });
  }
}
