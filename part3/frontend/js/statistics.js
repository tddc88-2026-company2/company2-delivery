// Statistics view (T3-35): what happened across time, cameras, zones,
// object types and event types. One request, GET /statistics, gives every
// part; a click in one part sets a filter that the other parts obey, and
// the clicked part keeps showing its alternatives. The period, the
// filters and the measure are in the URL, so Back undoes a change and a
// reload shows the same thing. The helpers in js/statistics-view.js do
// the work that needs no DOM.
import { populateSelect } from "./anomaly-filters.js";
import { getJson } from "./api.js";
import { UNIT_NAMES } from "./baseline-threshold.js";
import { snapshotMarkup } from "./cameras.js";
import { enhanceFilterSelects, syncSelects } from "./filter-select.js";
import { esc, fmtTime } from "./format.js";
import { setStatisticsQueryInUrl, statisticsQueryFromUrl } from "./router.js";
import {
  DEFAULT_SORT,
  apiQuery,
  barListHtml,
  chips,
  chipsHtml,
  chosenPeriodDays,
  defaultState,
  emptyText,
  eventLogLink,
  eventLogValues,
  eventTypesHtml,
  filterName,
  filterOptions,
  hasFilters,
  heatmapHtml,
  histogramHtml,
  leftOutText,
  nextSort,
  parseThreshold,
  periodFor,
  periodText,
  queryFromState,
  sliderStep,
  stateFromQuery,
  thresholdNumber,
  tilesHtml,
  toggledFilter,
  trendHint,
  trendHtml,
  trendLegendHtml,
  whatIfCase,
  whatIfMessage,
  whatIfQuery,
  whatIfResult,
  whatIfStart,
  withoutFilter,
  withoutFilters,
  zoneMapHtml,
} from "./statistics-view.js";

const element = (id) => document.getElementById(id);

// The select of each filter that has one.
const SELECTS = {
  camera: "statsCamera",
  zone: "statsZone",
  object: "statsObject",
  type: "statsType",
};

let state = defaultState();
// The latest answer of GET /statistics; null before the first.
let data = null;
let sort = DEFAULT_SORT;
// Only the latest request may fill the view, so a slow answer for
// filters the user has left never replaces the current one.
let latestRequest = 0;
let latestWhatIf = 0;
// The chosen camera's zones and image, loaded once per camera. zones is
// null while they load and false when they could not be loaded.
let zoneMap = { camera: null, zones: null, image: "" };
let openEventLog = () => {};

function showOnly(shown) {
  for (const id of ["statsBody", "statsEmpty", "statsError"])
    element(id).hidden = id !== shown;
}

function setPressed(container, attribute, value) {
  for (const button of container.querySelectorAll("button"))
    button.setAttribute(
      "aria-pressed",
      String(button.dataset[attribute] === String(value)),
    );
}

// The period buttons, the measure switch and, once there is an answer,
// the dropdowns, the chips and the period's text.
function renderFilterBar() {
  setPressed(element("statsPeriod"), "days", chosenPeriodDays(state));
  setPressed(element("statsMeasure"), "measure", state.measure);
  if (!data) return;
  element("statsPeriodText").textContent = periodText(data.period);
  const options = filterOptions(data, state);
  for (const [kind, id] of Object.entries(SELECTS)) {
    populateSelect(id, options[kind]);
    element(id).value = state[kind] === null ? "" : String(state[kind]);
  }
  syncSelects();
  element("statsChips").innerHTML = chipsHtml(chips(state, data));
  element("statsClear").hidden = !hasFilters(state);
}

// The parts that draw the chosen measure.
function renderCharts() {
  const kind = data.period.bucket;
  element("statsTrendHint").textContent = trendHint(kind);
  element("statsTrend").innerHTML = trendHtml(data.trend, kind, state.measure);
  element("statsTrendLegend").innerHTML = trendLegendHtml(state.measure);
  element("statsHeatmap").innerHTML = heatmapHtml(data.heatmap, state.measure, {
    weekday: state.weekday,
    hour: state.hour,
  });
  const lists = {
    camera: ["statsCameras", data.cameras],
    zone: ["statsZones", data.zones],
    object: ["statsObjects", data.object_types],
  };
  for (const [kind, [id, entries]] of Object.entries(lists))
    element(id).innerHTML = barListHtml(kind, entries, state.measure, state);
  renderZoneMap();
}

function renderTable() {
  element("statsEventTypes").innerHTML = eventTypesHtml(
    data.event_types,
    sort,
    state.type,
  );
  const link = eventLogLink(state, data);
  element("statsEventLog").disabled = link.disabled;
  element("statsEventLogNote").textContent = link.note;
}

// The chosen camera's zones on its image. Without a camera the card
// asks for one.
function renderZoneMap() {
  const title = element("statsZoneMapTitle");
  const map = element("statsZoneMap");
  if (state.camera === null) {
    title.textContent = "Zones";
    map.innerHTML =
      '<p class="stats-none">Choose a camera to see its zones.</p>';
    return;
  }
  title.textContent = `Zones of ${filterName("camera", state.camera, data)}`;
  if (zoneMap.camera !== state.camera) {
    map.innerHTML = "";
    loadZoneMap(state.camera);
    return;
  }
  // Refresh keeps the map it shows until the camera's zones are back.
  if (zoneMap.reload) {
    loadZoneMap(state.camera, zoneMap.image);
    return;
  }
  if (zoneMap.zones === null) return;
  map.innerHTML =
    zoneMap.zones === false
      ? '<p class="stats-none">Could not load the zones.</p>'
      : zoneMapHtml(
          zoneMap.zones,
          data.zones,
          state.measure,
          state.zone,
          zoneMap.image,
        );
}

// The camera's current zones, and its snapshot as the Cameras view shows
// it; a camera without a snapshot gets a plain surface. The zones are
// drawn as soon as they arrive, and the image is added when it does.
// A reload starts from the image it already shows.
function loadZoneMap(cameraId, image = "") {
  const loading = { camera: cameraId, zones: null, image };
  zoneMap = loading;
  const show = () => {
    if (zoneMap === loading && data && state.camera === cameraId)
      renderZoneMap();
  };
  getJson(`/cameras/${encodeURIComponent(cameraId)}/zones`)
    .then((zones) => {
      loading.zones = zones;
    })
    .catch((err) => {
      console.warn("Failed to load the camera's zones", err);
      loading.zones = false;
    })
    .finally(show);
  getJson("/cameras")
    .then((cameras) => {
      const camera = cameras.find((item) => item.camera_id === cameraId);
      const markup = camera?.snapshot_url ? snapshotMarkup(camera) : "";
      if (markup === loading.image) return;
      loading.image = markup;
      show();
    })
    .catch((err) => console.warn("Failed to load the camera's image", err));
}

// ---------- What if the threshold were different? ----------

// Shows a threshold in the slider, the field and the histogram, without
// asking for its result.
function showThreshold(threshold, { keepField = false } = {}) {
  const whatIf = data.what_if;
  element("statsThresholdSlider").value = String(threshold);
  if (!keepField)
    element("statsThresholdValue").value = String(thresholdNumber(threshold));
  element("statsThresholdError").hidden = true;
  element("statsHistogram").innerHTML = histogramHtml(whatIf, threshold);
}

async function askWhatIf(threshold) {
  const request = ++latestWhatIf;
  const answer = element("statsWhatIfAnswer");
  const text = element("statsWhatIfResult");
  answer.setAttribute("aria-busy", "true");
  let result;
  try {
    result = await getJson(
      `/statistics/what-if?${whatIfQuery(state, threshold)}`,
    );
  } catch (err) {
    if (request !== latestWhatIf) return;
    console.warn("Failed to try the threshold", err);
    answer.setAttribute("aria-busy", "false");
    text.textContent = "Could not calculate.";
    return;
  }
  if (request !== latestWhatIf) return;
  answer.setAttribute("aria-busy", "false");
  const shown = whatIfResult(result);
  text.innerHTML = `${esc(shown.text)} <b class="${shown.tone}">${esc(shown.difference)}</b>`;
}

function renderWhatIf() {
  const kind = whatIfCase(state, data);
  const typeName =
    state.type === null ? "" : filterName("type", state.type, data);
  element("statsWhatIfType").textContent = typeName;
  const message = element("statsWhatIfMessage");
  message.hidden = kind === "controls";
  message.textContent = whatIfMessage(kind, typeName) ?? "";
  element("statsWhatIf").hidden = kind !== "controls";
  // An answer on its way belongs to the filters that were left.
  latestWhatIf += 1;
  if (kind !== "controls") return;
  const whatIf = data.what_if;
  const slider = element("statsThresholdSlider");
  slider.min = String(whatIf.min);
  slider.max = String(whatIf.max);
  slider.step = String(sliderStep(whatIf) || "any");
  slider.disabled = !(whatIf.max > whatIf.min);
  element("statsThresholdUnit").textContent =
    UNIT_NAMES[whatIf.unit] ?? whatIf.unit;
  const leftOut = element("statsWhatIfLeftOut");
  leftOut.textContent = leftOutText(whatIf.unmeasured);
  leftOut.hidden = !whatIf.unmeasured;
  const mixed = element("statsWhatIfMixed");
  mixed.textContent = whatIf.note ?? "";
  mixed.hidden = !whatIf.note;
  const start = whatIfStart(state, whatIf);
  showThreshold(start);
  if (start > 0) {
    void askWhatIf(start);
  } else {
    element("statsWhatIfResult").textContent = "";
    element("statsThresholdError").hidden = false;
  }
}

// A threshold the user chose: kept in the address and asked for. It
// changes only this card, so the statistics are not loaded again.
function tryThreshold(value, options) {
  const threshold = thresholdNumber(value);
  state = { ...state, threshold };
  setStatisticsQueryInUrl(queryFromState(state));
  showThreshold(threshold, options);
  void askWhatIf(threshold);
}

// ---------- Loading ----------

function render() {
  renderFilterBar();
  element("statsUpdated").textContent = `Updated ${fmtTime(new Date())}`;
  element("statsBody").setAttribute("aria-busy", "false");
  const empty = emptyText(state, data);
  if (empty) {
    element("statsEmptyText").textContent = empty;
    showOnly("statsEmpty");
    return;
  }
  showOnly("statsBody");
  element("statsTiles").innerHTML = tilesHtml(
    data.totals,
    data.previous_totals,
  );
  renderCharts();
  renderTable();
  renderWhatIf();
}

// While an answer is awaited the parts keep what they showed, marked
// busy. A failed request keeps the filters and offers Retry.
async function load() {
  const request = ++latestRequest;
  renderFilterBar();
  element("statsBody").setAttribute("aria-busy", "true");
  let answer;
  try {
    answer = await getJson(`/statistics?${apiQuery(state)}`);
  } catch (err) {
    if (request !== latestRequest) return;
    console.warn("Failed to load statistics", err);
    element("statsBody").setAttribute("aria-busy", "false");
    showOnly("statsError");
    return;
  }
  if (request !== latestRequest) return;
  data = answer;
  // Zones that could not be loaded are tried again with new statistics.
  if (zoneMap.zones === false)
    zoneMap = { camera: null, zones: null, image: "" };
  render();
}

// A new period or filter: one history entry, and the statistics again.
function update(next) {
  state = next;
  setStatisticsQueryInUrl(queryFromState(state));
  void load();
}

// Shows the state the URL holds. Called each time the view is shown,
// also after Back and Forward.
export function loadStatistics() {
  state = stateFromQuery(statisticsQueryFromUrl());
  void load();
}

// The same period, filters and measure again, and the chosen camera's
// zones too, so zones drawn since are shown.
function refresh() {
  zoneMap = { ...zoneMap, reload: true };
  void load();
}

// Another measure redraws from the answer it has, without a request.
function showMeasure(measure) {
  state = { ...state, measure };
  setStatisticsQueryInUrl(queryFromState(state));
  renderFilterBar();
  if (data && !element("statsBody").hidden) renderCharts();
}

// What a click does, by the first of these the clicked element is in.
const CLICKS = [
  [
    "#statsPeriod button",
    (button) => update({ ...state, ...periodFor(Number(button.dataset.days)) }),
  ],
  ["#statsMeasure button", (button) => showMeasure(button.dataset.measure)],
  ["#statsRetry", () => void load()],
  ["#statsRefresh", refresh],
  ["#statsClear", () => update(withoutFilters(state))],
  ["[data-clear]", (chip) => update(withoutFilter(state, chip.dataset.clear))],
  [
    "[data-day]",
    (bar) => update({ ...state, from: bar.dataset.day, to: bar.dataset.day }),
  ],
  [
    "[data-sort]",
    (heading) => {
      sort = nextSort(sort, heading.dataset.sort);
      renderTable();
    },
  ],
  ["#statsEventLog", () => openEventLog(eventLogValues(state).values)],
  [
    "[data-filter][data-value]",
    (mark) =>
      update(toggledFilter(state, mark.dataset.filter, mark.dataset.value)),
  ],
];

function onClick(event) {
  for (const [selector, act] of CLICKS) {
    const clicked = event.target.closest(selector);
    if (clicked) {
      act(clicked);
      return;
    }
  }
}

function onSelect(event) {
  const kind = event.target.dataset?.filter;
  if (!(kind in SELECTS)) return;
  const value = event.target.value;
  const current = state[kind] === null ? "" : String(state[kind]);
  if (value === current) return;
  update(
    value === ""
      ? withoutFilter(state, kind)
      : toggledFilter(state, kind, value),
  );
}

// onOpenEventLog(values) opens the Event log with the view's period and
// filters (eventLogValues in js/statistics-view.js).
export function initStatistics(onOpenEventLog = () => {}) {
  openEventLog = onOpenEventLog;
  const view = element("statisticsView");
  enhanceFilterSelects(view, ".stats-filters select");
  view.addEventListener("click", onClick);
  view.addEventListener("change", onSelect);

  const slider = element("statsThresholdSlider");
  const field = element("statsThresholdValue");
  // Dragging moves the line; the result is asked for when the user lets
  // go, not for every step.
  slider.addEventListener("input", () => {
    if (data?.what_if) showThreshold(Number(slider.value));
  });
  slider.addEventListener("change", (event) => {
    event.stopPropagation();
    if (data?.what_if) tryThreshold(Number(slider.value));
  });
  field.addEventListener("change", (event) => {
    event.stopPropagation();
    if (!data?.what_if) return;
    const threshold = parseThreshold(field.value);
    element("statsThresholdError").hidden = threshold !== null;
    if (threshold !== null) tryThreshold(threshold, { keepField: true });
  });
  field.addEventListener("input", () => {
    element("statsThresholdError").hidden = true;
  });
  field.addEventListener("keydown", (event) => {
    if (event.key === "Enter") field.blur();
  });
}
