// "Your rules" in the Baselines view (T3-31, U3-31-06, U3-31-07): the
// threshold rules that apply now to the Baselines filters, also those that
// cover no baseline yet, a page at a time, with what each applies to and
// what it does. "Show" sets the filters to the
// rule, and "Remove" stops it after a confirmation; it stays in the
// history. The pure helpers come first, so they can be tested in Node.
import { getJson, API_BASE } from "./api.js";
import { cameraWithLocation, esc, objectLabel, pageLabel } from "./format.js";
import {
  OUTSIDE_ZONES,
  currentBaselineFilters,
  formatMeasure,
  slotTime,
  weekdayName,
} from "./baselines.js";
import { initPagePicker, pageCount, showPage } from "./page-picker.js";

export const RULE_PAGE_SIZE = 20;

const element = (id) => document.getElementById(id);

// Day filter values for the day sets a rule can name.
const DAY_FILTERS = { "1,2,3,4,5": "weekdays", "6,7": "weekend" };

// Where a rule applies: "North Entrance (Gate) · Car lane".
export function ruleWhere(rule) {
  const s = rule.selector ?? {};
  const camera = s.camera_id
    ? cameraWithLocation(rule.camera_name, s.camera_id, rule.location)
    : "All cameras";
  const zone = s.zone_id
    ? (rule.zone_name ?? "A zone")
    : s.outside_zones
      ? "Outside zones"
      : "All zones";
  return `${camera} · ${zone}`;
}

// When a rule applies: "Weekend, 10:00–13:00", or "Every day".
export function ruleWhen(rule) {
  const s = rule.selector ?? {};
  const days = s.weekdays?.length ? s.weekdays.join(",") : "";
  const dayText = !days
    ? "Every day"
    : days === "1,2,3,4,5"
      ? "Weekdays"
      : days === "6,7"
        ? "Weekend"
        : s.weekdays.map((day) => weekdayName(day).slice(0, 3)).join(", ");
  if (s.slot_from === null || s.slot_from === undefined) return dayText;
  return `${dayText}, ${slotTime(s.slot_from)}–${slotTime(s.slot_to + 1)}`;
}

// What a rule does: "Don't flag", "P99", "Own limit 0.3 image units/s".
export function ruleAction(rule) {
  switch (rule.mode) {
    case "flag":
      return "Flag";
    case "ignore":
      return "Don't flag";
    case "p95":
    case "p99":
      return rule.mode.toUpperCase();
    case "value":
      return `Own limit ${formatMeasure(rule.value, rule.unit)}`;
    default:
      return "Default";
  }
}

// How many baselines a rule covers now; a rule can come before any.
export function ruleBaselines(rule) {
  if (!rule.baselines) return "None yet";
  return `${rule.baselines} ${rule.baselines === 1 ? "baseline" : "baselines"}`;
}

// One row of the list. confirming is the rule whose Remove asks to confirm.
export function ruleRowHtml(rule, confirming = null) {
  const s = rule.selector ?? {};
  const object = s.object_type ? objectLabel(s.object_type) : "All objects";
  const added = rule.created_at
    ? new Date(rule.created_at).toLocaleDateString()
    : "";
  const id = esc(rule.override_id);
  const asks = confirming === rule.override_id;
  // U3-29-06: the rule in words, and whether it was made with AI.
  const words =
    rule.description ||
    `${ruleAction(rule)} · ${rule.event_type ?? `Type ${s.event_type_id}`} · ${ruleWhere(rule)} · ${object} · ${ruleWhen(rule)}`;
  const ai = rule.source === "ai";
  return `<tr data-rule-id="${id}">
          <td>${esc(words)}</td>
          <td><span class="rule-by${ai ? " ai" : ""}">${ai ? "AI" : "User"}</span></td>
          <td>${esc(ruleBaselines(rule))}</td>
          <td>${esc(added)}</td>
          <td class="rule-actions"><div><button type="button" class="linkish" data-rule-action="show">Show</button><button type="button" class="linkish${asks ? " danger" : ""}" data-rule-action="remove">${asks ? "Confirm remove" : "Remove"}</button></div></td>
        </tr>`;
}

// The Baselines filter values that show a rule's baselines. A set of days
// the Day filter has no choice for shows every day.
export function ruleFilterValues(rule) {
  const s = rule.selector ?? {};
  const days = s.weekdays?.length ? s.weekdays.join(",") : "";
  return {
    camera: s.camera_id ?? "",
    zone: s.zone_id ?? (s.outside_zones ? OUTSIDE_ZONES : ""),
    eventType: s.event_type_id ? String(s.event_type_id) : "",
    object: s.object_type ?? "",
    days: DAY_FILTERS[days] ?? (s.weekdays?.length === 1 ? days : ""),
    from:
      s.slot_from === null || s.slot_from === undefined || s.slot_from === 0
        ? ""
        : slotTime(s.slot_from),
    to:
      s.slot_to === null || s.slot_to === undefined || s.slot_to === 47
        ? ""
        : slotTime(s.slot_to + 1),
  };
}

// "Your rules (3)", or "Your rules (4 of 120)" when the filters leave out
// some of them.
export function rulesTitle(total, all = total) {
  if (typeof total !== "number") return "Your rules";
  return typeof all === "number" && all !== total
    ? `Your rules (${total} of ${all})`
    : `Your rules (${total})`;
}

// The Baselines filters as the rule list's parameters: "Show only
// changed" is about baselines, not rules.
export function ruleFilterParams(filters) {
  const params = new globalThis.URLSearchParams(filters);
  params.delete("changed");
  return params;
}

// ------------------------------------------------------------------
// The list in the page
// ------------------------------------------------------------------

const state = {
  rules: [],
  confirming: null,
  open: false,
  page: 0,
  count: null,
  filtered: false,
};
let latestRequest = 0;
let showRule = () => {};
let onRulesChange = () => {};

function render() {
  element("ruleToggleText").textContent = rulesTitle(
    state.count?.total,
    state.count?.all,
  );
  element("ruleToggle").setAttribute("aria-expanded", String(state.open));
  element("ruleList").hidden = !state.open;
  const has = state.rules.length > 0;
  element("ruleTable").hidden = !has;
  const empty = element("ruleEmpty");
  empty.hidden = has || !state.loaded || state.error;
  empty.textContent = state.filtered
    ? "No rules apply to these filters."
    : "No rules yet. Every baseline uses its default threshold, and every boolean event is flagged.";
  element("ruleError").hidden = !state.error;
  // A failed removal has its own message; the rule stays in the list.
  const removeError = element("ruleRemoveError");
  if (removeError) removeError.hidden = !state.removeError;
  element("ruleRows").innerHTML = state.rules
    .slice(0, RULE_PAGE_SIZE)
    .map((rule) => ruleRowHtml(rule, state.confirming))
    .join("");
  const pages = pageCount(state.count?.total, RULE_PAGE_SIZE);
  const pager = element("rulePager");
  if (pager) pager.hidden = !has || pages === 1;
  element("rulePrev") && (element("rulePrev").disabled = state.page === 0);
  element("ruleNext") &&
    (element("ruleNext").disabled = state.rules.length <= RULE_PAGE_SIZE);
  const label = element("rulePageLabel");
  if (label)
    label.textContent = pageLabel(
      state.page,
      state.count?.total ?? null,
      RULE_PAGE_SIZE,
    );
  showPage("rule", state.page, pages);
}

function filterParams() {
  try {
    return ruleFilterParams(currentBaselineFilters());
  } catch {
    // An unfinished time range filters nothing yet.
    return new globalThis.URLSearchParams();
  }
}

// Loads a page of the rules that apply now to the Baselines filters, and
// how many there are; called when the view opens, when the filters change
// (page 0) and after a change is saved.
export async function loadRules(page = state.page) {
  const request = ++latestRequest;
  const filters = filterParams();
  const params = new globalThis.URLSearchParams(filters);
  params.set("limit", String(RULE_PAGE_SIZE + 1));
  params.set("offset", String(page * RULE_PAGE_SIZE));
  try {
    const [rules, count] = await Promise.all([
      getJson(`/threshold-overrides?${params}`),
      getJson(`/threshold-overrides/count${filters.size ? `?${filters}` : ""}`),
    ]);
    if (request !== latestRequest) return;
    // Removing the only rule on the last page leaves that page empty.
    if (rules.length === 0 && page > 0) return loadRules(page - 1);
    Object.assign(state, {
      rules,
      count,
      page,
      filtered: filters.size > 0,
      loaded: true,
      error: false,
      removeError: false,
    });
  } catch (err) {
    if (request !== latestRequest) return;
    console.warn("Failed to load the rules", err);
    Object.assign(state, { rules: [], loaded: true, error: true });
  }
  state.confirming = null;
  render();
}

// A rule already removed elsewhere (404) counts as removed. A removal
// that fails keeps the rule listed and says so.
async function removeRule(id) {
  state.removeError = false;
  try {
    const res = await fetch(
      `${API_BASE}/threshold-overrides/${encodeURIComponent(id)}`,
      { method: "DELETE" },
    );
    if (!res.ok && res.status !== 404) throw new Error(`${res.status}`);
  } catch (err) {
    console.warn("Failed to remove the rule", err);
    Object.assign(state, { removeError: true, confirming: null });
    render();
    return false;
  }
  onRulesChange();
  await loadRules();
  return true;
}

function onListClick(event) {
  const button = event.target.closest?.("[data-rule-action]");
  if (!button) return;
  const id = button.closest("tr")?.dataset.ruleId;
  const rule = state.rules.find((r) => r.override_id === id);
  if (!rule) return;
  if (button.dataset.ruleAction === "show") {
    state.confirming = null;
    render();
    showRule(ruleFilterValues(rule));
    return;
  }
  // The first click asks, the second removes (U3-31-07).
  if (state.confirming !== id) {
    state.confirming = id;
    render();
    return;
  }
  return removeRule(id);
}

// show(values) sets the Baselines filters to a rule's values; onChange()
// is called after a rule is removed, so the Baselines table reloads too.
export function initRules(show = () => {}, onChange = () => {}) {
  showRule = show;
  onRulesChange = onChange;
  element("ruleToggle")?.addEventListener("click", () => {
    state.open = !state.open;
    render();
  });
  element("ruleRows")?.addEventListener("click", onListClick);
  element("rulePrev")?.addEventListener("click", () =>
    loadRules(state.page - 1),
  );
  element("ruleNext")?.addEventListener("click", () =>
    loadRules(state.page + 1),
  );
  initPagePicker("rule", (page) => loadRules(page));
}
