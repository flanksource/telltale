import { afterEach, describe, expect, it, vi } from "vitest";
import { attachesInstrumentation, attachInstrumentation, call, captureParameters, forgetInstrumentation, InstrumentationNotAttachedError, persistParameters, selectedParameters } from "./api";
import { executionNodes } from "./results";

afterEach(() => { forgetInstrumentation(); vi.unstubAllGlobals(); window.history.replaceState(null, "", "/"); });

const sent: string[] = [];
function stubAgent(instrumentation: boolean) {
  sent.length = 0;
  vi.stubGlobal("fetch", vi.fn(async (_url: string, options: RequestInit) => {
    const body = JSON.parse(options.body as string) as { operation: string; allowMutation: boolean };
    sent.push(`${body.operation}${body.allowMutation ? "!" : ""}`);
    return new Response(JSON.stringify(body.operation === "jvm.status" ? { allowMutation: true, instrumentation } : []));
  }));
}

describe("instrumentation guard", () => {
  it.each([
    ["jvm.loaders", {}, true], ["jvm.classes", {}, true], ["jvm.classes.source", {}, true], ["jvm.classes.compile", {}, true], ["jvm.classes.patches", {}, true], ["jvm.telemetry", {}, true],
    ["jvm.groovy.eval", {}, false], ["jvm.groovy.eval", { loader: "app" }, true], ["jvm.ognl.eval", {}, false], ["jvm.ognl.eval", { loader: "app" }, true],
    ["jvm.status", {}, false], ["jvm.threads", {}, false], ["jvm.logging.list", {}, false], ["jvm.probes.list", {}, false],
  ])("%s %j attaches: %s", (operation, params, expected) => {
    expect(attachesInstrumentation(operation, params)).toBe(expected);
  });

  it("refuses an attaching operation once jvm.status said not attached, and sends the other operations", async () => {
    stubAgent(false);
    await call("a", "jvm.status", {});
    await expect(call("a", "jvm.classes", {})).rejects.toBeInstanceOf(InstrumentationNotAttachedError);
    await expect(call("a", "jvm.ognl.eval", { loader: "app" }, { allowMutation: true })).rejects.toThrow("instrumentation is not attached");
    await call("a", "jvm.ognl.eval", { expression: "1" }, { allowMutation: true });
    await call("a", "jvm.threads", {});
    expect(sent).toEqual(["jvm.status", "jvm.ognl.eval!", "jvm.threads"]);
  });

  it("applies per agent, and does not guess before a status read", async () => {
    stubAgent(false);
    await call("a", "jvm.status", {});
    await call("b", "jvm.classes", {});
    expect(sent).toEqual(["jvm.status", "jvm.classes"]);
  });

  it("sends attaching operations once the status reports instrumentation attached", async () => {
    stubAgent(true);
    await call("a", "jvm.status", {});
    await call("a", "jvm.classes", {});
    expect(sent).toEqual(["jvm.status", "jvm.classes"]);
  });

  it("attachInstrumentation is the one way past the guard, as a mutation, and unlocks the agent", async () => {
    stubAgent(false);
    await call("a", "jvm.status", {});
    await attachInstrumentation("a");
    await call("a", "jvm.classes", {});
    expect(sent).toEqual(["jvm.status", "jvm.loaders!", "jvm.classes"]);
  });
});

describe("JVM diagnostics", () => {
  it("keeps the selected parameters in the URL beside unrelated ones", () => {
    window.history.replaceState(null, "", "/jvm/a/operations?op=jvm.ognl.eval");
    persistParameters({ class: "example.Target", method: "" });
    expect(window.location.search).toBe("?op=jvm.ognl.eval&class=example.Target");
  });
  it("keeps class and loader selection without persisting executable source", () => {
    expect(selectedParameters("?class=example.Target&loader=4ac&method=compute&source=secret")).toEqual({ class: "example.Target", loader: "4ac", method: "compute" });
  });
  it("carries the selected method and loader into a capture without unrelated filters", () => {
    const selection = { class: "example.Target", loader: "4ac", method: "compute(I)I", query: "Target" };
    expect(captureParameters("jvm_trace", selection)).toEqual({ targets: [{ class: "example.Target", loader: "4ac", method: "compute(I)I" }] });
    expect(captureParameters("jvm_jfr", selection)).toEqual({});
    expect(captureParameters("jvm_notifications", { objectName: "java.lang:type=Memory" })).toEqual({ mbean: "java.lang:type=Memory" });
  });
  it("keeps frames from different threads separate and attaches costs to the correct call", () => {
    expect(executionNodes([
      { kind: "enter", threadId: 1, frame: 1, probeSeq: 1, method: "first" },
      { kind: "enter", threadId: 2, frame: 1, probeSeq: 2, method: "second" },
      { kind: "return", threadId: 1, frame: 1, probeSeq: 3, durationNs: 2000000 },
    ])).toMatchObject([{ label: "first", status: "ok", cost: 2 }, { label: "second", status: "warning", detail: { completeness: "Closing event missing from this snapshot" } }]);
  });
  it("retains an exception when the following exit supplies its duration", () => {
    expect(executionNodes([
      { kind: "enter", threadId: 1, frame: 1, probeSeq: 1, method: "compute" },
      { kind: "throw", threadId: 1, frame: 1, probeSeq: 2, error: "exception" },
      { kind: "exit", threadId: 1, frame: 1, probeSeq: 3, durationNs: 2000000 },
    ])).toMatchObject([{ label: "compute", status: "error", cost: 2 }]);
  });
});
