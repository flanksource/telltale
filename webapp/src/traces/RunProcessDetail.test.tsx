import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { ProcessNodeRow, ProcessSampleRow } from "@flanksource/clicky-ui/data";
import { RunProcessDetail } from "./RunProcessDetail";
import type { ProcessTraceState } from "./useProcessTrace";

const at = "2026-11-08T12:15:51Z";
const node = (key: string, pid: number): ProcessNodeRow => ({
  key, pid, ppid: 1, name: `proc-${pid}`, command: `proc-${pid} --run`, status: "running",
  startedAt: at, lastSeenAt: at, rssBytes: 1024, peakRssBytes: 1024,
});
const sample = (key: string, pid: number): ProcessSampleRow => ({ sampledAt: at, tick: 1, key, pid, memoryPercent: 1, rssBytes: 1024, openFiles: 3 });

const state = (overrides: Partial<ProcessTraceState> = {}): ProcessTraceState => ({
  nodes: [node("a", 10), node("b", 20)], samples: [sample("a", 10), sample("b", 20)], stacks: [], goprof: [],
  loading: false, canCollect: true, collecting: false, collectStack: vi.fn(), refreshing: false, refreshFacets: vi.fn(async () => {}),
  ...overrides,
});

describe("process detail facet refresh", () => {
  it("shows a refresh failure only for the process whose refresh failed", () => {
    const trace = state({ refreshError: "read facets of pid 10: permission denied" });
    const { rerender } = render(<RunProcessDetail trace={trace} selectedKey="a" />);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Refresh facets" }));
    expect(trace.refreshFacets).toHaveBeenCalledWith("a");
    expect(screen.getByRole("alert")).toHaveTextContent("read facets of pid 10: permission denied");
    rerender(<RunProcessDetail trace={trace} selectedKey="b" />);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
});
