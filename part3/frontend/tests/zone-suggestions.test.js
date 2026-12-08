import { test } from "node:test";
import assert from "node:assert/strict";
import {
  addSuggestions,
  hasSuggestions,
  NO_SUGGESTIONS_MESSAGE,
  rejectSuggestions,
  removeSuggestion,
  requestZoneSuggestions,
  suggestionMessage,
} from "../js/zone-suggestions.js";

const lane = {
  name: "Traffic lane A",
  polygon: [
    { x: 0.5, y: 0.5 },
    { x: 0.7, y: 0.5 },
    { x: 0.7, y: 1 },
  ],
};
const parking = {
  name: "Parking",
  polygon: [
    { x: 0.1, y: 0.6 },
    { x: 0.4, y: 0.6 },
    { x: 0.4, y: 0.9 },
  ],
};
// Edges 1–2 and 3–4 cross.
const bowTie = {
  name: "Grass",
  polygon: [
    { x: 0.1, y: 0.1 },
    { x: 0.3, y: 0.3 },
    { x: 0.3, y: 0.1 },
    { x: 0.1, y: 0.3 },
  ],
};

const editor = (drafts = []) => ({ drafts: structuredClone(drafts) });

test("TestU3_12_01_RequestAsksTheCamerasSuggestionEndpoint", async () => {
  const calls = [];

  const result = await requestZoneSuggestions("camera uuid", async (path) => {
    calls.push(path);
    return { zones: [lane], discarded: 2, model: "claude-opus-5-5" };
  });

  assert.deepEqual(calls, ["/cameras/camera%20uuid/zones/suggestions"]);
  assert.deepEqual(result, { zones: [lane], discarded: 2 });
});

test("An answer without a zone list is an error", async () => {
  await assert.rejects(
    requestZoneSuggestions("uuid", async () => ({ detail: "oops" })),
    /Invalid zone suggestion response/,
  );
});

test("A missing discarded count counts as none", async () => {
  const result = await requestZoneSuggestions("uuid", async () => ({
    zones: [],
  }));

  assert.equal(result.discarded, 0);
});

test("TestU3_12_04_SuggestionsJoinTheUnsavedZonesMarkedAsSuggestions", () => {
  const drawn = { name: "Drawn", polygon: parking.polygon };
  const e = editor([drawn]);

  const result = addSuggestions(e, [lane, parking]);

  assert.deepEqual(result, { added: 2, discarded: 0 });
  assert.deepEqual(e.drafts, [
    drawn,
    { ...lane, suggested: true },
    { ...parking, suggested: true },
  ]);
  assert.equal(hasSuggestions(e), true);
});

test("TestU3_12_01_SuggestionsThatFailTheZoneChecksAreLeftOut", () => {
  const e = editor();

  const result = addSuggestions(e, [
    bowTie,
    { name: "", polygon: lane.polygon },
    { name: "Path", polygon: [{ x: 0.1, y: 0.1 }] },
    { name: "Off image", polygon: [...lane.polygon, { x: 2, y: 0.5 }] },
    null,
    lane,
  ]);

  assert.deepEqual(result, { added: 1, discarded: 5 });
  assert.deepEqual(
    e.drafts.map((zone) => zone.name),
    ["Traffic lane A"],
  );
});

test("Only the name and corners of a suggestion are kept", () => {
  const e = editor();

  addSuggestions(e, [
    {
      ...lane,
      zone_id: "not-a-saved-zone",
      polygon: lane.polygon.map((p) => ({ ...p, z: 1 })),
    },
  ]);

  assert.deepEqual(e.drafts, [{ ...lane, suggested: true }]);
});

test("TestU3_12_06_RejectRemovesTheSuggestionsAndKeepsDrawnZones", () => {
  const drawn = { name: "Drawn", polygon: parking.polygon };
  const e = editor([
    { ...lane, suggested: true },
    drawn,
    { ...parking, suggested: true },
  ]);

  const removed = rejectSuggestions(e);

  assert.equal(removed, 2);
  assert.deepEqual(e.drafts, [drawn]);
  assert.equal(hasSuggestions(e), false);
});

test("Rejecting without suggestions removes nothing", () => {
  const e = editor([{ name: "Drawn", polygon: parking.polygon }]);

  assert.equal(rejectSuggestions(e), 0);
  assert.equal(e.drafts.length, 1);
});

test("One suggestion can be removed, but not a drawn zone", () => {
  const e = editor([
    { name: "Drawn", polygon: parking.polygon },
    { ...lane, suggested: true },
  ]);

  assert.equal(removeSuggestion(e, 0), false);
  assert.equal(removeSuggestion(e, 5), false);
  assert.equal(removeSuggestion(e, 1), true);
  assert.deepEqual(
    e.drafts.map((zone) => zone.name),
    ["Drawn"],
  );
});

test("TestU3_12_07_NoSuggestionsSaysSoAndOffersRetryOrDrawing", () => {
  const message = suggestionMessage({ added: 0, discarded: 0 });

  assert.equal(message, NO_SUGGESTIONS_MESSAGE);
  assert.match(message, /No zones could be suggested/);
  assert.match(message, /Try again, or draw the zones manually/);
});

test("The message counts the suggestions and those left out", () => {
  assert.equal(
    suggestionMessage({ added: 1, discarded: 0 }),
    "1 suggested zone added as unsaved. Review it, remove what you do not want, then Save changes, or Reject suggestions.",
  );
  assert.match(
    suggestionMessage({ added: 3, discarded: 2 }),
    /^3 suggested zones added as unsaved\. Review them.* 2 suggestions did not pass the zone checks and were left out\.$/,
  );
  assert.match(
    suggestionMessage({ added: 0, discarded: 1 }),
    /^No zones could be suggested.* 1 suggestion did not pass the zone checks and was left out\.$/,
  );
});
