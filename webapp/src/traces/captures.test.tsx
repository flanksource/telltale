import { describe, expect, it } from "vitest";
import { recordsHref, summaryEntries } from "./captures";

describe("capture summary entries", () => {
  it("lists scalars as they are, arrays by length and nested objects by dotted key", () => {
    expect(summaryEntries({
      count: 2, label: "proxy", done: true, ratio: 0.5, requests: [{}, {}, {}], none: [],
      status: { ok: 1, failed: 0, deeper: { a: 1 } },
    })).toEqual([
      ["count", "2"], ["label", "proxy"], ["done", "true"], ["ratio", "0.5"], ["requests", "3 items"], ["none", "0 items"],
      ["status.ok", "1"], ["status.failed", "0"], ["status.deeper.a", "1"],
    ]);
  });

  it("formats large numbers with grouping and skips null values", () => {
    expect(summaryEntries({ bytes: 1234567, missing: null })).toEqual([["bytes", (1234567).toLocaleString()]]);
  });

  it("keeps keys unique when a dotted key collides with a nested path", () => {
    const entries = summaryEntries({ "a.b": 1, a: { b: 2 } });
    expect(entries).toEqual([["a.b", "1"], ["a.b (2)", "2"]]);
    expect(new Set(entries.map(([key]) => key)).size).toBe(entries.length);
  });

  it("shows an empty nested object as such instead of dropping it", () => {
    expect(summaryEntries({ labels: {}, nested: { inner: {} } })).toEqual([["labels", "{}"], ["nested.inner", "{}"]]);
  });

  it("does not round fractional numbers", () => {
    expect(summaryEntries({ p99: 0.123456789, tiny: 1e-7, small: 1234.5678 })).toEqual([["p99", "0.123456789"], ["tiny", "1e-7"], ["small", "1234.5678"]]);
  });

  it("has no entries for a capture without a summary", () => {
    expect(summaryEntries(undefined)).toEqual([]);
  });
});

describe("records link of a capture", () => {
  it("encodes each path segment and carries the capture's sequence window", () => {
    expect(recordsHref("run/1", { kind: "http", stream: "proxy 1", afterSeq: 3, toSeq: 9 })).toBe("/records/run%2F1/http/proxy%201?afterSeq=3&toSeq=9");
  });

  it("leaves out an unbounded window", () => {
    expect(recordsHref("run-1", { kind: "sql_top", stream: "sql" })).toBe("/records/run-1/sql_top/sql");
    expect(recordsHref("run-1", { kind: "sql_top", stream: "sql", toSeq: 2 })).toBe("/records/run-1/sql_top/sql?toSeq=2");
  });
});
