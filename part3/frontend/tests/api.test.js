import { afterEach, test } from "node:test";
import assert from "node:assert/strict";
import {
  getJson,
  postJson,
  setAnomalySaved,
  setEventSaved,
  addAnomalyComment,
  addEventComment,
} from "../js/api.js";

const realFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = realFetch;
});

test("getJson requests the path under /api and returns the JSON", async () => {
  let requested;
  globalThis.fetch = async (url) => {
    requested = url;
    return new Response(JSON.stringify([{ id: 1 }]));
  };

  assert.deepEqual(await getJson("/anomalies"), [{ id: 1 }]);
  assert.equal(requested, "/api/anomalies");
});

test("getJson throws when the API responds with an error", async () => {
  globalThis.fetch = async () => new Response("", { status: 500 });

  await assert.rejects(getJson("/anomalies"), /\/anomalies returned 500/);
});

test("getJson puts the response status on the error", async () => {
  globalThis.fetch = async () => new Response("", { status: 404 });

  await assert.rejects(getJson("/anomalies/x"), { status: 404 });
});

for (const [saved, method] of [
  [true, "PUT"],
  [false, "DELETE"],
]) {
  test(`setAnomalySaved(${saved}) sends ${method}`, async () => {
    let call;
    globalThis.fetch = async (url, options) => {
      call = { url, method: options.method };
      return new Response(null, { status: 204 });
    };

    await setAnomalySaved("a1", saved);

    assert.deepEqual(call, { url: "/api/anomalies/a1/saved", method });
  });
}

test("setAnomalySaved throws when the API responds with an error", async () => {
  globalThis.fetch = async () => new Response("", { status: 404 });

  await assert.rejects(setAnomalySaved("a1", true), /saved returned 404/);
});

test("TestU3_07_01_AddAnomalyCommentSendsPostWithJsonText", async () => {
  let request;

  globalThis.fetch = async (url, options) => {
    request = { url, options };

    return new Response(
      JSON.stringify({
        comment_id: "550e8400-e29b-41d4-a716-446655440000",
        text: "Checked",
        created_at: "2026-11-11T18:30:00Z",
      }),
      { status: 201 },
    );
  };

  const note = await addAnomalyComment("abc", "Checked");

  assert.equal(request.url, "/api/anomalies/abc/comments");
  assert.equal(request.options.method, "POST");
  assert.equal(request.options.headers["Content-Type"], "application/json");
  assert.deepEqual(JSON.parse(request.options.body), {
    text: "Checked",
  });
  assert.equal(note.comment_id, "550e8400-e29b-41d4-a716-446655440000");
});

test("TestU3_07_03_AddAnomalyCommentRejectsFailedRequests", async () => {
  globalThis.fetch = async () =>
    new Response(JSON.stringify({ detail: "Error" }), { status: 500 });

  await assert.rejects(addAnomalyComment("abc", "Checked"), /returned 500/);
});

test("TestU3_12_01_PostJsonSendsAPostAndReturnsTheJson", async () => {
  let request;
  globalThis.fetch = async (url, options) => {
    request = { url, options };
    return new Response(JSON.stringify({ zones: [] }));
  };

  const reply = await postJson("/cameras/c1/zones/suggestions");

  assert.deepEqual(reply, { zones: [] });
  assert.equal(request.url, "/api/cameras/c1/zones/suggestions");
  assert.equal(request.options.method, "POST");
  assert.equal(request.options.body, undefined);
});

test("postJson sends a body as JSON", async () => {
  let options;
  globalThis.fetch = async (_url, sent) => {
    options = sent;
    return new Response("{}");
  };

  await postJson("/things", { a: 1 });

  assert.equal(options.headers["Content-Type"], "application/json");
  assert.equal(options.body, '{"a":1}');
});

test("postJson keeps the API's explanation and status", async () => {
  globalThis.fetch = async () =>
    new Response(
      JSON.stringify({ detail: "The AI service is busy. Try again." }),
      { status: 503 },
    );

  await assert.rejects(postJson("/cameras/c1/zones/suggestions"), {
    message: "The AI service is busy. Try again.",
    status: 503,
  });
});

for (const [saved, method] of [
  [true, "PUT"],
  [false, "DELETE"],
]) {
  test(`setEventSaved(${saved}) sends ${method}`, async () => {
    let call;
    globalThis.fetch = async (url, options) => {
      call = { url, method: options.method };
      return new Response(null, { status: 204 });
    };

    await setEventSaved("e1", saved);

    assert.deepEqual(call, { url: "/api/events/e1/saved", method });
  });
}

test("setEventSaved throws when the API responds with an error", async () => {
  globalThis.fetch = async () => new Response("", { status: 409 });

  await assert.rejects(setEventSaved("e1", true), /saved returned 409/);
});

test("addEventComment posts the note to the event", async () => {
  let request;
  globalThis.fetch = async (url, options) => {
    request = { url, method: options.method, body: JSON.parse(options.body) };
    return new Response(JSON.stringify({ comment_id: "c1", text: "Checked" }), {
      status: 201,
    });
  };

  const note = await addEventComment("e 1", "Checked");

  assert.deepEqual(request, {
    url: "/api/events/e%201/comments",
    method: "POST",
    body: { text: "Checked" },
  });
  assert.equal(note.text, "Checked");
});

test("addEventComment throws with the status on an error", async () => {
  globalThis.fetch = async () => new Response("", { status: 409 });

  await assert.rejects(addEventComment("e1", "Checked"), { status: 409 });
});
