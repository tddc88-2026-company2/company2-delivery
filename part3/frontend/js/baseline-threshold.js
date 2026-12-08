// The threshold panel of the Baselines view (T3-24). It changes the
// anomaly threshold of one baseline, or of every baseline the filters
// match ("Change all filtered"). A change is saved as one rule through
// POST /threshold-overrides; Part 2 applies it to new events and keeps
// the learned baseline.
import { postJson } from "./api.js";
import {
  cameraWithLocation,
  esc,
  metricLabel,
  objectLabel,
  timeSlotLabel,
} from "./format.js";
import {
  defaultPercentile,
  flagSeverity,
  formatMeasure,
  isAdjustable,
  isRateBaseline,
  thresholdNow,
  usualValues,
  weekdayName,
  zoneLabel,
} from "./baselines.js";

// Why some baselines cannot get a threshold.
export const NOT_ADJUSTABLE =
  "The system does not use an adjustable threshold for this baseline: it checks it with its own logic, or the history has too little data yet. A change would not apply.";

// Under the choices: when a change applies.
export const APPLIES_NOTE =
  "Applies to new events from now. The learned baseline is kept.";

// T3-31: when a change applies where no baseline matches yet.
export function noBaselinesNote({ isBoolean, limitWithoutBaseline }) {
  if (isBoolean) {
    return "No baselines match yet. Your choice applies to new events that match the filters from now.";
  }
  return limitWithoutBaseline === false
    ? "No baselines match yet. Your own limit applies once the system has learned what is normal here."
    : "No baselines match yet. Your own limit applies to new events at once, also before the system has learned what is normal here.";
}

// The largest deviation a direction can have.
const MAX_DEGREES = 180;

// The unit a value is entered in, for the label.
export const UNIT_NAMES = {
  seconds: "seconds",
  degrees: "degrees",
  normalised_image_units_per_s: "image units per second",
  normalised_image_units_per_s2: "image units per second²",
  normalised_image_units_per_s3: "image units per second³",
  objects: "objects in the zone",
  objects_per_20s_window: "objects leaving within 20 seconds",
};

let state = null;
let onSaved = () => {};
let previousFocus = null;

function element(id) {
  return document.getElementById(id);
}

// The selector for exactly one baseline: its camera, channel, zone or
// outside zones, event type, metric, object, weekday and half hour.
export function rowSelector(baseline) {
  return {
    camera_id: baseline.camera_id,
    channel_id: baseline.channel_id,
    ...(baseline.zone_id
      ? { zone_id: baseline.zone_id }
      : { outside_zones: true }),
    event_type_id: baseline.event_type_id,
    metric_name: baseline.metric_name,
    object_type: baseline.object_type,
    weekdays: [baseline.weekday],
    slot_from: baseline.time_slot,
    slot_to: baseline.time_slot,
  };
}

// The selector for the filters (URLSearchParams from the Baselines view).
export function filterSelector(params) {
  const selector = {};
  if (params.get("camera_id")) selector.camera_id = params.get("camera_id");
  if (params.get("zone_id")) selector.zone_id = params.get("zone_id");
  if (params.get("outside_zones") === "true") selector.outside_zones = true;
  if (params.get("event_type_id"))
    selector.event_type_id = Number(params.get("event_type_id"));
  if (params.get("object_type"))
    selector.object_type = params.get("object_type");
  if (params.get("weekdays"))
    selector.weekdays = params.get("weekdays").split(",").map(Number);
  if (params.get("slot_from")) {
    selector.slot_from = Number(params.get("slot_from"));
    selector.slot_to = Number(params.get("slot_to"));
  }
  return selector;
}

// U3-24-04: The entered value as a number, or an Error that explains
// what is wrong with it.
export function parseThresholdValue(text, unit) {
  const trimmed = String(text ?? "")
    .trim()
    .replace(",", ".");
  if (!trimmed) throw new Error("Enter a threshold value.");
  const value = Number(trimmed);
  if (!Number.isFinite(value)) throw new Error("Enter a number, such as 45.");
  if (value < 0) throw new Error("The threshold must be 0 or more.");
  if (unit === "degrees" && value > MAX_DEGREES) {
    throw new Error("A direction deviates at most 180°. Enter 180 or less.");
  }
  return value;
}

// The choices: Flag / Don't flag for a boolean event, otherwise the
// default, P95, P99 or the user's own value. For one baseline each
// shows its value. With no baselines to learn from, a measured event
// type takes only the user's own value (U3-31-02).
export function thresholdChoices({ isBoolean, baseline, noBaselines }) {
  if (isBoolean) {
    return [
      { mode: "flag", label: "Flag", hint: "Every event is an anomaly" },
      {
        mode: "ignore",
        label: "Don't flag",
        hint: "Events are kept, not flagged",
      },
    ];
  }
  if (noBaselines) {
    return [
      {
        mode: "value",
        label: "Your own limit",
        hint: "Flag events above it",
      },
    ];
  }
  const stats = baseline?.statistics ?? {};
  const unit = baseline?.unit;
  const value = (v) => (baseline ? formatMeasure(v, unit) : "");
  const percentile = baseline && defaultPercentile(baseline);
  return [
    {
      mode: "default",
      label: "Default",
      hint: baseline
        ? baseline.default_threshold != null
          ? `${value(baseline.default_threshold)}${percentile ? ` (${percentile})` : ""}`
          : "The event type's own threshold"
        : "Each baseline's own threshold",
    },
    {
      mode: "p95",
      label: "P95",
      hint: baseline ? value(stats.p95) : "Each baseline's P95",
    },
    {
      mode: "p99",
      label: "P99",
      hint: baseline ? value(stats.p99) : "Each baseline's P99",
    },
    { mode: "value", label: "Your own value", hint: "" },
  ];
}

// The choice that applies now: the rule's mode, or the default.
export function currentChoice({ isBoolean, baseline, noBaselines }) {
  const mode = baseline?.rule?.mode;
  if (isBoolean) return mode === "ignore" ? "ignore" : "flag";
  if (noBaselines) return "value";
  return ["p95", "p99", "value"].includes(mode) ? mode : "default";
}

// The request body for a change (POST /threshold-overrides). A value goes
// only with mode value, and a severity only with mode flag.
export function changeBody(selector, mode, value, severity) {
  if (mode === "value") return { selector, mode, value };
  if (mode === "flag") return { selector, mode, severity };
  return { selector, mode };
}

// The confirmation of a change for the filters. The rule covers all
// that the filters match, not only the baselines learned so far: other
// times and zones in the filters, and later baselines, follow it too.
export function confirmText(preview) {
  const replaced = preview.replaced_rules
    ? ` It replaces ${preview.replaced_rules} earlier ${
        preview.replaced_rules === 1 ? "change" : "changes"
      }.`
    : "";
  if (preview.baselines === 0) {
    return (
      "No baselines match the filters yet. The change applies to new events that match them." +
      `${replaced} Select Confirm to save.`
    );
  }
  const noun = preview.baselines === 1 ? "baseline" : "baselines";
  return (
    `This covers everything the filters match: the ${preview.baselines} ${noun} shown, ` +
    "and every other time and zone in the filters, also before a baseline is learned there." +
    `${replaced} Select Confirm to save.`
  );
}

function fact(label, value) {
  return `<tr><th>${esc(label)}</th><td>${esc(value)}</td></tr>`;
}

// U3-24-01: The baseline's context.
export function baselineFacts(baseline) {
  return [
    fact(
      "Camera",
      cameraWithLocation(
        baseline.camera_name,
        baseline.camera_id,
        baseline.location,
      ),
    ),
    fact("Zone", zoneLabel(baseline)),
    fact("Day", weekdayName(baseline.weekday)),
    fact("Time", timeSlotLabel(baseline.time_slot)),
    fact("Event type", baseline.event_type ?? `Type ${baseline.event_type_id}`),
    fact("Metric", metricLabel(baseline.metric_name)),
    fact("Object", objectLabel(baseline.object_type)),
  ].join("");
}

// U3-24-01: P95 and P99, or how often a boolean event usually happens.
export function statsHtml(baseline) {
  const stats = baseline.statistics ?? {};
  if (isRateBaseline(baseline)) {
    return `<div><span>Usually</span><b>${esc(usualValues(baseline).replace(/^About /, "about "))}</b></div>`;
  }
  return ["p95", "p99"]
    .map(
      (key) =>
        `<div><span>${key.toUpperCase()}</span><b>${esc(formatMeasure(stats[key], baseline.unit))}</b></div>`,
    )
    .join("");
}

// One card per choice. The severity field moves into the Flag card, so it
// is seen right under Flag and only while Flag is chosen; it is taken out
// first, as writing the cards again would remove it.
function renderChoices(choices, selected) {
  const severity = element("thresholdSeverityField");
  const list = element("thresholdChoices");
  list.parentNode?.insertBefore?.(severity, list);
  list.innerHTML = choices
    .map(
      (
        choice,
      ) => `<div class="threshold-choice" data-mode="${esc(choice.mode)}">
          <label class="threshold-choice-head">
            <input type="radio" name="thresholdMode" value="${esc(choice.mode)}"${
              choice.mode === selected ? " checked" : ""
            } />
            <span>${esc(choice.label)}</span>
            <small>${esc(choice.hint)}</small>
          </label>
        </div>`,
    )
    .join("");
  list
    .querySelector?.('.threshold-choice[data-mode="flag"]')
    ?.append?.(severity);
}

// The chosen severity, low, medium or high.
export function selectedSeverity(field = element("thresholdSeverity")) {
  return (
    field.querySelector?.('input[name="thresholdSeverity"]:checked')?.value ??
    "low"
  );
}

function setSeverity(value, field = element("thresholdSeverity")) {
  field
    .querySelectorAll?.('input[name="thresholdSeverity"]')
    .forEach((input) => {
      input.checked = input.value === value;
    });
}

function selectedMode() {
  return (
    element("thresholdChoices").querySelector?.(
      'input[name="thresholdMode"]:checked',
    )?.value ?? null
  );
}

function showError(message) {
  element("thresholdError").textContent = message ?? "";
  element("thresholdError").hidden = !message;
}

// While confirming, Save becomes Confirm; reset says that Reset to
// default is what is being confirmed.
function setConfirming(text, reset = false) {
  state.confirming = text ? (reset ? "reset" : "save") : false;
  element("thresholdConfirm").textContent = text ?? "";
  element("thresholdConfirm").hidden = !text;
  element("thresholdSave").textContent = text && !reset ? "Confirm" : "Save";
  element("thresholdReset").textContent =
    text && reset ? "Confirm reset" : "Reset to default";
}

function syncValueField() {
  const isValue = selectedMode() === "value";
  element("thresholdValueField").hidden = !isValue;
  element("thresholdSeverityField").hidden = selectedMode() !== "flag";
  if (isValue && state.unit) {
    element("thresholdValueLabel").textContent =
      `Your value, in ${UNIT_NAMES[state.unit] ?? state.unit}`;
  }
}

function open(next) {
  state = { ...next, confirming: false, busy: false, edits: 0 };
  previousFocus = document.activeElement;
  element("thresholdTitle").textContent = next.title;
  element("thresholdMeta").textContent = next.meta;
  element("thresholdContext").hidden = !next.baseline;
  element("thresholdUsual").hidden = !next.baseline;
  if (next.baseline) {
    element("thresholdFacts").innerHTML = baselineFacts(next.baseline);
    element("thresholdStats").innerHTML = statsHtml(next.baseline);
    element("thresholdNow").textContent =
      `Threshold now: ${thresholdNow(next.baseline)}` +
      (next.baseline.changed ? ", set by a user" : "");
  }
  element("thresholdChoiceTitle").textContent = next.isBoolean
    ? "Flag these events"
    : "Flag anomalies above";
  renderChoices(thresholdChoices(next), currentChoice(next));
  element("thresholdNote").textContent = next.noBaselines
    ? noBaselinesNote(next)
    : APPLIES_NOTE;
  const value = element("thresholdValue");
  value.value =
    next.baseline?.rule?.mode === "value"
      ? String(next.baseline.rule.value)
      : "";
  // Flag starts at the rule's severity, else the event type's
  // default (from the baseline, or the filter options without one).
  setSeverity(flagSeverity(next.baseline, next.defaultSeverity));
  // Reset only makes sense where a change applies.
  element("thresholdReset").hidden = Boolean(
    next.baseline && !next.baseline.changed,
  );
  showError(null);
  setConfirming(null);
  syncValueField();
  // A baseline Part 2 does not evaluate cannot get a threshold.
  const locked =
    Boolean(next.baseline) && !next.isBoolean && !isAdjustable(next.baseline);
  element("thresholdSave").disabled = locked;
  // Save is set above; a preview for a panel closed before it answered
  // may have left Reset disabled.
  element("thresholdReset").disabled = false;
  if (locked) showError(NOT_ADJUSTABLE);
  element("thresholdScrim").hidden = false;
  element("thresholdPanel").hidden = false;
  element("thresholdPanel").focus?.();
}

// U3-24-01: Open the panel for one baseline.
export function openBaselineThreshold(baseline) {
  open({
    baseline,
    isBoolean: Boolean(baseline.is_boolean) || isRateBaseline(baseline),
    unit: baseline.unit,
    selector: rowSelector(baseline),
    title: baseline.event_type ?? "Threshold",
    meta: `${zoneLabel(baseline)} · ${weekdayName(baseline.weekday)} ${timeSlotLabel(baseline.time_slot)}`,
  });
}

// Open the panel for every baseline the filters match. context comes
// from changeAllContext in js/baselines.js.
export function openChangeAllThreshold(context) {
  const total =
    typeof context.total === "number"
      ? `${context.total} baselines`
      : "All filtered baselines";
  open({
    baseline: null,
    isBoolean: context.isBoolean,
    defaultSeverity: context.defaultSeverity,
    unit: context.unit,
    // T3-31: a rule before any baseline matches the filters.
    noBaselines: Boolean(context.noBaselines),
    limitWithoutBaseline: context.limitWithoutBaseline,
    selector: filterSelector(context.params),
    title: context.noBaselines
      ? "Set a rule for these filters"
      : `Change ${total}`,
    meta: `${context.eventType || "One event type"} · the current filters`,
  });
}

// Closes without saving, as Cancel does. restoreFocus false leaves focus
// alone, for when the Baselines view is hidden.
export function closeThresholdPanel({ restoreFocus = true } = {}) {
  if (!state) return;
  state = null;
  element("thresholdPanel").hidden = true;
  element("thresholdScrim").hidden = true;
  if (restoreFocus) previousFocus?.focus?.();
  previousFocus = null;
}

// Called by the router on every view change: any other view than
// Baselines closes the panel and its scrim, which sit outside the views,
// so Back, Forward or a link leave nothing behind.
export function onThresholdViewChange(view) {
  if (view !== "baselines") closeThresholdPanel({ restoreFocus: false });
}

// The body to save from the panel, or an Error to show (U3-24-04).
function bodyFromPanel(mode) {
  if (!mode) throw new Error("Choose a threshold.");
  const value =
    mode === "value"
      ? parseThresholdValue(element("thresholdValue").value, state.unit)
      : undefined;
  return changeBody(state.selector, mode, value, selectedSeverity());
}

// A focused button that is disabled loses its focus to the page body,
// behind the panel. The returned function gives the focus back once the
// button is enabled again, unless the user has moved it meanwhile.
function keepFocus() {
  const focused = document.activeElement;
  return () => {
    if (document.activeElement === document.body) focused?.focus?.();
  };
}

async function save(body) {
  // The panel may be closed, or opened again for another baseline, by
  // leaving Baselines while the save is under way.
  const saving = state;
  const restoreFocus = keepFocus();
  saving.busy = true;
  element("thresholdSave").disabled = true;
  try {
    await postJson("/threshold-overrides", body);
  } catch (err) {
    if (state === saving)
      showError(err.message || "Could not save the threshold.");
    return false;
  } finally {
    if (state === saving) {
      state.busy = false;
      element("thresholdSave").disabled = false;
      restoreFocus();
    }
  }
  if (state === saving) closeThresholdPanel();
  onSaved();
  return true;
}

// Asks how many baselines a change for the filters covers, and hands the
// answer to confirm. Save and Reset are disabled meanwhile, so one click
// asks once. The answer, or its error, is dropped if the panel was closed
// or opened again, or the change was edited, before it came.
async function preview(body, confirm) {
  const asking = state;
  const edits = asking.edits;
  const saveDisabled = element("thresholdSave").disabled;
  const resetDisabled = element("thresholdReset").disabled;
  const current = () => state === asking && asking.edits === edits;
  const restoreFocus = keepFocus();
  asking.busy = true;
  element("thresholdSave").disabled = true;
  element("thresholdReset").disabled = true;
  try {
    const answer = await postJson("/threshold-overrides/preview", body);
    if (current()) confirm(answer);
  } catch (err) {
    if (current()) showError(err.message || "Could not check the change.");
  } finally {
    if (state === asking) {
      asking.busy = false;
      element("thresholdSave").disabled = saveDisabled;
      element("thresholdReset").disabled = resetDisabled;
      restoreFocus();
    }
  }
}

// U3-24-02, U3-24-03, U3-24-05: Save the chosen threshold. Changing all
// filtered baselines asks for confirmation with their number first.
export async function submitThreshold() {
  if (!state || state.busy) return;
  let body;
  try {
    body = bodyFromPanel(selectedMode());
  } catch (err) {
    showError(err.message);
    return;
  }
  showError(null);
  if (!state.baseline && state.confirming !== "save") {
    await preview(body, (answer) => setConfirming(confirmText(answer)));
    return;
  }
  await save(body);
}

// Back to the default threshold, or to flagging a boolean event with
// its event type's default severity. For
// all filtered baselines it is confirmed first, like a change.
export async function resetThreshold() {
  if (!state || state.busy) return;
  const body = changeBody(state.selector, "default");
  if (!state.baseline && state.confirming !== "reset") {
    showError(null);
    await preview(body, (answer) =>
      setConfirming(
        confirmText(answer).replace("This covers", "This resets"),
        true,
      ),
    );
    return;
  }
  await save(body);
}

// An edit makes a confirmation, or a preview still under way, out of
// date: Save asks again for what is entered now.
function edited() {
  if (!state) return;
  state.edits += 1;
  if (state.confirming) setConfirming(null);
}

// onChange() is called after a save, to reload the lists.
export function initThresholdPanel(onChange = () => {}) {
  onSaved = onChange;
  element("thresholdForm").addEventListener("submit", (event) => {
    event.preventDefault();
    void submitThreshold();
  });
  element("thresholdChoices").addEventListener("change", () => {
    syncValueField();
    showError(null);
    edited();
  });
  element("thresholdValue").addEventListener("input", () => {
    showError(null);
    edited();
  });
  element("thresholdSeverity").addEventListener("change", edited);
  element("thresholdReset").addEventListener("click", () => {
    void resetThreshold();
  });
  for (const id of ["thresholdClose", "thresholdCancel", "thresholdScrim"]) {
    element(id).addEventListener("click", closeThresholdPanel);
  }
  document.addEventListener("keydown", (event) => {
    if (event.key === "Escape" && state) closeThresholdPanel();
  });
}
