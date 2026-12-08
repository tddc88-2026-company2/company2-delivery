// "✦ Ask or change with AI" at the top of the Baselines view (T3-29). The
// user writes a threshold change or a question. Part 3 has the AI read it
// and answers with a proposal, an answer or a question back:
// - a proposal says the change in words and what it covers; it is saved
//   only on Confirm, as a rule made with AI (U3-29-01 to U3-29-03);
// - an answer comes from the stored baselines and rules (U3-29-05);
// - a question back has options the user can pick (U3-29-04).
// The card is hidden when Part 3 has no AI key (U3-29-07).
import { API_BASE, getJson, postJson } from "./api.js";
import { esc } from "./format.js";
import { ruleFilterValues } from "./baseline-rules.js";

const element = (id) => document.getElementById(id);

// What the user can write, behind "What can I ask?" next to the title so
// it is clear what can be asked without filling the card (T3-29). The
// list opens on hover, focus or a click; picking one puts it in the field.
export const EXAMPLES = [
  "Flag loitering above 3 minutes for people on weekdays 10–13",
  "Don't flag zone entries on weekends",
  "Which threshold applies to fast movement on Thursdays?",
  "Do we flag bag handovers on weekends?",
  "How long do people usually stay on Monday mornings?",
  "Has Camera 1 been learned yet?",
  "When are bags picked up most often?",
  "Which changes were made with AI?",
  "Remove the rules made with AI",
];

// The examples as a list of buttons.
export function examplesHtml(examples = EXAMPLES) {
  const buttons = examples
    .map(
      (text, index) =>
        `<button type="button" class="ai-assist-example" data-example="${index}">${esc(text)}</button>`,
    )
    .join("");
  return `<p class="ai-assist-examples-title">You can write, for example:</p>${buttons}`;
}

const state = {
  text: "",
  result: null,
  busy: false,
  error: "",
};
let onSaved = () => {};
let onShow = () => {};

// The body that saves a proposal (POST /threshold-overrides), marked as
// made with AI (U3-29-02). A Flag proposal saves the severity it names.
export function proposalBody(result) {
  const body = { selector: result.selector, mode: result.mode, source: "ai" };
  if (result.mode === "value") body.value = result.value;
  if (result.mode === "flag") body.severity = result.severity;
  return body;
}

// "Based on 48 baselines" under an answer; "" without a count.
export function basedOnText(count) {
  if (typeof count !== "number") return "";
  return count === 1 ? "Based on 1 baseline" : `Based on ${count} baselines`;
}

// The text sent again when the user picks an option of a question back:
// the first text with the choice added.
export function withOption(text, option) {
  return `${text.trim()} (${option})`;
}

// The card's body for a result.
export function resultHtml(result) {
  if (!result) return "";
  const [first = "", ...rest] = result.sentences ?? [];
  const lines = rest.map((s) => `<p>${esc(s)}</p>`).join("");
  const items = (result.items ?? []).length
    ? `<ul class="ai-assist-items">${result.items
        .map((item) => `<li>${esc(item)}</li>`)
        .join("")}</ul>`
    : "";
  if (result.kind === "proposal") {
    // A removal lists the rules; a change has the baselines to show.
    const showButton = (result.remove_ids ?? []).length
      ? ""
      : `<button type="button" class="linkish" data-assist="show">Show baselines</button>`;
    return `<p class="ai-assist-change">${esc(first)}</p>${lines}${items}
      <div class="ai-assist-actions">
        <button type="button" class="control threshold-primary" data-assist="confirm">Confirm</button>
        <button type="button" class="control" data-assist="reject">Reject</button>
        ${showButton}
      </div>`;
  }
  if (result.kind === "clarify") {
    const options = (result.options ?? []).length
      ? `<div class="ai-assist-options">${result.options
          .map(
            (option, index) =>
              `<button type="button" class="control" data-assist="option" data-option="${index}">${esc(option)}</button>`,
          )
          .join("")}</div>`
      : "";
    return `<p class="ai-assist-question">${esc(first)}</p>${lines}${items}${options}`;
  }
  const based = basedOnText(result.based_on);
  const show = result.selector
    ? `<button type="button" class="linkish" data-assist="show">Show</button>`
    : "";
  return `<p class="ai-assist-answer">${esc(first)}</p>${lines}${items}
    <p class="ai-assist-foot">${esc(based)}${based && show ? " · " : ""}${show}</p>`;
}

function render() {
  const card = element("assistCard");
  if (!card) return;
  const status = element("assistStatus");
  status.hidden = !state.busy && !state.error;
  status.textContent = state.busy ? "Reading…" : state.error;
  status.classList.toggle("error", Boolean(state.error) && !state.busy);
  element("assistResult").innerHTML = state.busy
    ? ""
    : resultHtml(state.result);
  element("assistSend").disabled = state.busy;
  card.setAttribute("aria-busy", String(state.busy));
}

// Sends text to Part 3 and shows what comes back.
export async function ask(text) {
  const trimmed = String(text ?? "").trim();
  if (!trimmed || state.busy) return;
  Object.assign(state, { text: trimmed, busy: true, error: "", result: null });
  render();
  try {
    state.result = await postJson("/baselines/assistant", { text: trimmed });
  } catch (err) {
    state.error = err.message || "Could not answer right now. Try again.";
  }
  state.busy = false;
  render();
}

// The error after a removal that stopped early. It says how many rules
// were removed, so the user knows that some are already gone.
export function removalErrorText(removed, total) {
  if (removed > 0)
    return `Removed ${removed} of ${total} rules. Could not remove the rest. Try again.`;
  return total === 1
    ? "Could not remove the rule. Try again."
    : "Could not remove the rules. Try again.";
}

// Removes the rules of a removal proposal, one at a time (T3-29). They
// are closed, so they stay in the history. A rule already closed (404)
// counts as removed, so Confirm after a failure removes the rest. Stops at
// the first rule that cannot be removed, also on a lost connection, and
// says how many were removed before it.
async function removeRules(ids) {
  let removed = 0;
  for (const id of ids) {
    try {
      const res = await fetch(
        `${API_BASE}/threshold-overrides/${encodeURIComponent(id)}`,
        { method: "DELETE" },
      );
      if (!res.ok && res.status !== 404) throw new Error(`${res.status}`);
    } catch (err) {
      console.warn("Failed to remove the rule", err);
      return { removed, failed: true };
    }
    removed += 1;
  }
  return { removed, failed: false };
}

// Saves a change proposal. Returns the error to show ("" when saved) and
// whether the rule may have been saved. An error without a status did not
// come from Part 3 (a lost connection), so its text is the browser's and
// not shown. The request may still have reached Part 3 then, so the rule
// may be saved. An error with a status means that nothing was saved.
async function saveChange(result) {
  try {
    await postJson("/threshold-overrides", proposalBody(result));
    return { error: "", maybeSaved: true };
  } catch (err) {
    if (err.status)
      return {
        error: err.message || "Could not save the change.",
        maybeSaved: false,
      };
    return { error: "Could not save the change.", maybeSaved: true };
  }
}

async function confirm() {
  const result = state.result;
  if (result?.kind !== "proposal" || state.busy) return;
  Object.assign(state, { busy: true, error: "" });
  render();
  const ids = result.remove_ids ?? [];
  let changed;
  if (ids.length) {
    const { removed, failed } = await removeRules(ids);
    changed = removed > 0;
    state.error = failed ? removalErrorText(removed, ids.length) : "";
  } else {
    const { error, maybeSaved } = await saveChange(result);
    state.error = error;
    changed = maybeSaved;
  }
  // After a failure the proposal stays, so Confirm can be clicked again.
  if (!state.error) {
    state.result = null;
    element("assistText").value = "";
  }
  // Rules removed before a failure are gone too, and a change sent before
  // a lost connection may be saved, so the lists are reloaded then as well.
  if (changed) onSaved();
  state.busy = false;
  render();
}

function onResultClick(event) {
  const button = event.target.closest?.("[data-assist]");
  if (!button) return undefined;
  switch (button.dataset.assist) {
    case "confirm":
      return confirm();
    case "reject":
      // U3-29-03: nothing is saved. An error from a failed Confirm went
      // with the proposal.
      state.result = null;
      state.error = "";
      render();
      return undefined;
    case "show":
      if (state.result?.selector)
        onShow(ruleFilterValues({ selector: state.result.selector }));
      return undefined;
    case "option": {
      const option = state.result?.options?.[Number(button.dataset.option)];
      if (!option) return undefined;
      const text = withOption(state.text, option);
      element("assistText").value = text;
      return ask(text);
    }
    default:
      return undefined;
  }
}

// Shows the card if Part 3 has an AI key. saved() reloads the lists after
// a confirmed change; show(values) sets the Baselines filters.
export async function initAssistant(saved = () => {}, show = () => {}) {
  onSaved = saved;
  onShow = show;
  const card = element("assistCard");
  if (!card) return;
  try {
    card.hidden = !(await getJson("/baselines/assistant"))?.available;
  } catch {
    card.hidden = true;
  }
  element("assistForm")?.addEventListener("submit", (event) => {
    event.preventDefault();
    void ask(element("assistText").value);
  });
  element("assistResult")?.addEventListener("click", onResultClick);
  initExamples();
}

// Opens or closes the examples. Closed, they stay closed under the mouse
// until it leaves, so a picked example does not keep the list open.
function setExamplesOpen(open) {
  const help = element("assistHelp");
  if (!help) return;
  help.classList.toggle("open", open);
  help.classList.toggle("closed", !open);
  element("assistHelpButton")?.setAttribute("aria-expanded", String(open));
}

function initExamples() {
  const help = element("assistHelp");
  const examples = element("assistExamples");
  if (!help || !examples) return;
  examples.innerHTML = examplesHtml();
  examples.addEventListener("click", (event) => {
    const button = event.target.closest?.("[data-example]");
    if (!button) return;
    const field = element("assistText");
    field.value = EXAMPLES[Number(button.dataset.example)];
    setExamplesOpen(false);
    field.focus?.();
  });
  const button = element("assistHelpButton");
  // A click (or a tap) keeps the list open until the next one.
  button?.addEventListener("click", () =>
    setExamplesOpen(!help.classList.contains("open")),
  );
  const reopen = () => help.classList.toggle("closed", false);
  button?.addEventListener("focus", reopen);
  help.addEventListener("mouseleave", reopen);
  help.addEventListener("keydown", (event) => {
    if (event.key !== "Escape") return;
    setExamplesOpen(false);
    button?.focus?.();
  });
  document.addEventListener?.("click", (event) => {
    if (help.classList.contains("open") && !help.contains?.(event.target))
      setExamplesOpen(false);
  });
}
