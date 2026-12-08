// The page field in the Event log's, Saved's and Baselines' pagers
// (T3-19, U3-19-04): "Page [ 3 ] of 28". Typing a page and pressing
// Enter, or leaving the field, goes straight to it; a page that does not
// exist puts the current one back.

function element(id) {
  return document.getElementById(id);
}

// The 1-based page typed in text, as a 0-based index, or null when it is
// not a whole page from 1 to totalPages. No page is accepted until the
// total is known, so a slow or failed count cannot load a page beyond the
// end.
export function parsePage(text, totalPages) {
  if (typeof totalPages !== "number") return null;
  const trimmed = String(text ?? "").trim();
  if (!/^\d+$/.test(trimmed)) return null;
  const page = Number(trimmed);
  if (page < 1 || page > totalPages) return null;
  return page - 1;
}

// The number of pages for total items, at least 1; null while unknown.
export function pageCount(total, pageSize) {
  return typeof total === "number"
    ? Math.max(1, Math.ceil(total / pageSize))
    : null;
}

const state = new Map();

// Shows page (0-based) of totalPages in the pager whose ids start with
// prefix: the field <prefix>PageInput and the text <prefix>PageTotal.
export function showPage(prefix, page, totalPages) {
  const input = element(`${prefix}PageInput`);
  if (!input) return;
  state.set(prefix, { page, totalPages });
  input.value = String(page + 1);
  // One page leaves nothing to choose.
  input.disabled = totalPages === 1;
  const total = element(`${prefix}PageTotal`);
  if (total) {
    total.textContent =
      typeof totalPages === "number" ? `of ${totalPages}` : "";
  }
}

// goTo(page) loads a 0-based page chosen in the field.
export function initPagePicker(prefix, goTo) {
  const input = element(`${prefix}PageInput`);
  if (!input) return;
  const go = () => {
    const shown = state.get(prefix) ?? { page: 0, totalPages: null };
    const page = parsePage(input.value, shown.totalPages);
    if (page === null || page === shown.page) {
      input.value = String(shown.page + 1);
      return;
    }
    goTo(page);
  };
  // A text field fires "change" both on Enter and when it is left.
  input.addEventListener("change", go);
}
