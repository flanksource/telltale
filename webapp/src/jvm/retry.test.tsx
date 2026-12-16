import { describe, expect, it } from "vitest";
import { APP_QUERY_DEFAULTS } from "../queryClient";
import { failure, HttpError, retryTransient } from "../traces/api";
import { InstrumentationNotAttachedError } from "./api";

describe("failure", () => {
  it("carries the HTTP status as a typed field, not only in the message", async () => {
    const error = await failure(new Response("no such target", { status: 400 }), "jvm.status");
    expect(error).toBeInstanceOf(HttpError);
    expect([error.status, error.message]).toEqual([400, "jvm.status failed (400): no such target"]);
  });
});

describe("retryTransient: only a failure that may not repeat is retried", () => {
  const MAX_RETRIES = 3;
  const attempts = (error: Error) => [0, 1, 2, MAX_RETRIES].map(count => retryTransient(count, error));
  const retriedThenGivesUp = [true, true, true, false];
  const neverRetried = [false, false, false, false];

  it.each([500, 502, 503, 504])("retries HTTP %i, a server that may recover, up to three times", status => {
    expect(attempts(new HttpError("down", status))).toEqual(retriedThenGivesUp);
  });

  it.each([[408, "the server gave up waiting for the request"], [429, "the server asks the client to come back later"]])("retries HTTP %i: %s", status => {
    expect(attempts(new HttpError("later", status))).toEqual(retriedThenGivesUp);
  });

  it.each([400, 401, 403, 404, 409, 410, 422, 499])("never retries HTTP %i, which fails the same way again", status => {
    expect(attempts(new HttpError("refused", status))).toEqual(neverRetried);
  });

  it("retries a network failure, which fetch reports as a TypeError", () => {
    expect(attempts(new TypeError("Failed to fetch"))).toEqual(retriedThenGivesUp);
  });

  it("never retries the client's own refusal to attach instrumentation", () => {
    expect(attempts(new InstrumentationNotAttachedError("jvm.classes"))).toEqual(neverRetried);
  });

  it.each([
    ["a validation error", new Error("jvm.status: expected allowMutation to be a boolean")],
    ["a range error", new RangeError("bad window")],
    ["an aborted request", new DOMException("The operation was aborted.", "AbortError")],
  ])("never retries %s", (_, error) => {
    expect(attempts(error)).toEqual(neverRetried);
  });

  it("is the rule the application's QueryClient is created with", () => {
    expect(APP_QUERY_DEFAULTS.queries?.retry).toBe(retryTransient);
  });
});
