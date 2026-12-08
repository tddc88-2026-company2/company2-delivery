// Selecting an anomaly or event row by click, Enter or Space.
function selectedDataId(e, selector, datasetKey) {
  if (e.type === "keydown" && e.key !== "Enter" && e.key !== " ") return null;
  // Buttons inside a card (e.g. the star) do their own thing.
  if (e.target.closest("button")) return null;
  const item = e.target.closest(selector);
  return item ? item.dataset[datasetKey] : null;
}

// The anomaly ID the event selects, or null.
export function selectedAnomalyId(e) {
  return selectedDataId(e, "[data-anomaly-id]", "anomalyId");
}

// The normal event ID the click/key selects, or null.
export function selectedEventId(e) {
  return selectedDataId(e, "[data-event-id]", "eventId");
}

function addSelectListener(container, selectorFn, onSelect) {
  const select = (e) => {
    const id = selectorFn(e);
    if (!id) return;
    // Space would otherwise scroll the page.
    if (e.type === "keydown") e.preventDefault();
    onSelect(id);
  };
  container.addEventListener("click", select);
  container.addEventListener("keydown", select);
}

// Calls onSelect(anomalyId) when an anomaly inside container is selected.
// One listener on the container covers items rendered later.
export function onAnomalySelect(container, onSelect) {
  addSelectListener(container, selectedAnomalyId, onSelect);
}

// Calls onSelect(anomalyId) for anomalies and onEvent(eventId) for normal events
// using a single listener pair on container.
export function onEventLogSelect(container, onAnomaly, onEvent = () => {}) {
  const select = (e) => {
    const anomalyId = selectedAnomalyId(e);
    if (anomalyId) {
      if (e.type === "keydown") e.preventDefault();
      onAnomaly(anomalyId);
      return;
    }
    const eventId = selectedEventId(e);
    if (!eventId) return;
    if (e.type === "keydown") e.preventDefault();
    onEvent(eventId);
  };
  container.addEventListener("click", select);
  container.addEventListener("keydown", select);
}
