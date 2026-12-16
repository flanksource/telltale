import { fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { CapturesTable } from "./CapturesTable";
import type { RunTraces, TraceKindInfo } from "./api";

const run: RunTraces = {
  runId: "run-2026-11-08", mount: "/api/traces/run-2026-11-08", dir: "/runs/run-2026-11-08", status: "succeeded",
  captures: [
    { kind: "http", ref: { kind: "http", stream: "proxy-1", toSeq: 12 }, summary: { count: 12, errors: 1, requests: [{}, {}] }, target: { seam: "proxy" } },
    { kind: "sql", ref: { kind: "sql", stream: "db-1", afterSeq: 4, toSeq: 9 }, target: { seam: "connection" } },
  ],
};
const kinds: TraceKindInfo[] = [
  { name: "http", title: "HTTP traffic", exportFormats: [{ name: "ndjson", ext: "ndjson", mime: "application/x-ndjson" }, { name: "har", ext: "har", mime: "application/json" }] },
  { name: "sql", title: "SQL queries", exportFormats: [{ name: "ndjson", ext: "ndjson", mime: "application/x-ndjson" }] },
];

function rowOf(title: string) {
  return screen.getByRole("row", { name: new RegExp(title) });
}

describe("captures of a run", () => {
  it("shows each capture's kind title, target seam and summary scalars", () => {
    render(<CapturesTable run={run} kinds={kinds} />);
    const http = within(rowOf("HTTP traffic"));
    expect(http.getByText("proxy")).toBeInTheDocument();
    expect(http.getByText("count")).toBeInTheDocument();
    expect(http.getByText("12")).toBeInTheDocument();
    expect(http.getByText("errors")).toBeInTheDocument();
    expect(http.getByText("2 items")).toBeInTheDocument();
    expect(within(rowOf("SQL queries")).getByText("connection")).toBeInTheDocument();
  });

  it("downloads a capture's window in each export format its kind offers", () => {
    render(<CapturesTable run={run} kinds={kinds} />);
    fireEvent.click(within(rowOf("HTTP traffic")).getByRole("button", { name: "Export" }));
    const items = screen.getAllByRole("menuitem").map(item => [item.textContent, item.getAttribute("href")]);
    expect(items).toEqual([
      ["ndjson.ndjson", "/api/traces/run-2026-11-08/api/v1/traces/http/export?stream=proxy-1&toSeq=12&format=ndjson"],
      ["har.har", "/api/traces/run-2026-11-08/api/v1/traces/http/export?stream=proxy-1&toSeq=12&format=har"],
    ]);
    expect(screen.getAllByRole("menuitem").every(item => item.hasAttribute("download"))).toBe(true);
  });

  it("opens each capture's records in the query page over the same window", () => {
    render(<CapturesTable run={run} kinds={kinds} />);
    expect(within(rowOf("HTTP traffic")).getByRole("link", { name: "Open in query" })).toHaveAttribute("href", "/records/run-2026-11-08/http/proxy-1?toSeq=12");
    expect(within(rowOf("SQL queries")).getByRole("link", { name: "Open in query" })).toHaveAttribute("href", "/records/run-2026-11-08/sql/db-1?afterSeq=4&toSeq=9");
  });

  it("keeps downloads but links no query page when read-only", () => {
    render(<CapturesTable run={run} kinds={kinds} readOnly />);
    expect(screen.queryByRole("link", { name: "Open in query" })).not.toBeInTheDocument();
    expect(within(rowOf("HTTP traffic")).getByRole("button", { name: "Export" })).toBeInTheDocument();
  });

  it("says exports are unavailable rather than hiding them when the kind catalog is missing", () => {
    render(<CapturesTable run={run} />);
    expect(within(rowOf("http")).queryByRole("button", { name: "Export" })).not.toBeInTheDocument();
    expect(within(rowOf("http")).getByText("Exports unavailable")).toBeInTheDocument();
    expect(within(rowOf("http")).getByRole("link", { name: "Open in query" })).toBeInTheDocument();
  });

  it("explains an empty run instead of rendering an empty table", () => {
    render(<CapturesTable run={{ ...run, captures: [] }} kinds={kinds} />);
    expect(screen.getByText("This run armed no captures.")).toBeInTheDocument();
  });
});
