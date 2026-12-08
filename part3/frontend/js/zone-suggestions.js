import { postJson } from "./api.js";
import { MAX_ZONE_NAME_LENGTH, zoneProblems } from "./zone-checks.js";

// Zones suggested by AI from the camera image (T3-12). The backend asks
// the Claude API and checks the suggestions; here they join the editor's
// unsaved zones, marked as suggestions, so the operator can rename or
// remove them and save them with Save changes, or reject them all.
// Saved zones are never changed.

// Generating can take a while, so the status says so.
export const SUGGESTING_MESSAGE =
  "Generating zone suggestions from the camera image… This can take up to a minute.";

export const NO_SUGGESTIONS_MESSAGE =
  "No zones could be suggested for this image. Try again, or draw the zones manually.";

// The suggested zones for the camera with this database UUID. Throws an
// error with the API's explanation when there are none to give.
export async function requestZoneSuggestions(cameraId, post = postJson) {
  const reply = await post(
    `/cameras/${encodeURIComponent(cameraId)}/zones/suggestions`,
  );
  if (!Array.isArray(reply?.zones))
    throw new Error("Invalid zone suggestion response");
  return {
    zones: reply.zones,
    discarded: Number.isInteger(reply.discarded) ? reply.discarded : 0,
  };
}

// Adds the suggestions that a drawn zone could be to the unsaved zones.
// Returns how many were added and how many failed the checks here.
export function addSuggestions(editor, zones) {
  let added = 0;
  let discarded = 0;
  for (const zone of zones) {
    const item = {
      name: String(zone?.name ?? "")
        .trim()
        .slice(0, MAX_ZONE_NAME_LENGTH),
      polygon: Array.isArray(zone?.polygon)
        ? zone.polygon.map(({ x, y } = {}) => ({ x, y }))
        : [],
    };
    if (zoneProblems(item).length) {
      discarded++;
      continue;
    }
    editor.drafts.push({ ...item, suggested: true });
    added++;
  }
  return { added, discarded };
}

export const hasSuggestions = (editor) =>
  Boolean(editor?.drafts.some((zone) => zone.suggested));

// Removes every suggestion; zones drawn by hand stay. Returns how many
// were removed.
export function rejectSuggestions(editor) {
  const before = editor.drafts.length;
  editor.drafts = editor.drafts.filter((zone) => !zone.suggested);
  return before - editor.drafts.length;
}

// Removes one suggestion, by its place among the unsaved zones.
export function removeSuggestion(editor, index) {
  if (!editor.drafts[index]?.suggested) return false;
  editor.drafts.splice(index, 1);
  return true;
}

const plural = (count, word) => `${count} ${word}${count === 1 ? "" : "s"}`;

// What the operator is told when the suggestions arrive.
export function suggestionMessage({ added, discarded }) {
  const left =
    discarded > 0
      ? ` ${plural(discarded, "suggestion")} did not pass the zone checks and ${discarded === 1 ? "was" : "were"} left out.`
      : "";
  if (added === 0) return `${NO_SUGGESTIONS_MESSAGE}${left}`;
  return `${plural(added, "suggested zone")} added as unsaved. Review ${added === 1 ? "it" : "them"}, remove what you do not want, then Save changes, or Reject suggestions.${left}`;
}
