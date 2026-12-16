import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { SQLTopServerMetrics, type SQLTopSample } from "./SQLTopServerMetrics";

const base = { source: "database", startedAt: "2026-11-11T10:00:00Z", completedAt: "2026-11-11T10:00:01Z", observed: 0, retained: 0, limit: 200 };
const sample = (id: string, serverMetrics: NonNullable<SQLTopSample["summary"]>["serverMetrics"], engine = "postgres"): SQLTopSample => ({ ...base, id, summary: { engine, serverMetrics } });

describe("database server metrics", () => {
  it("shows one tile per metric with its unit and a trend ending at the selected sample", () => {
    const frames = [15, 32, 78].map((cpuPercent, index) => sample(`poll-${index}`, { cpuPercent, readIOPS: 3, writeIOPS: 8, bufferUsagePercent: 72 }));
    render(<SQLTopServerMetrics frame={frames[1]!} frames={frames} />);
    const region = within(screen.getByRole("region", { name: "Database server metrics" }));
    expect(region.getAllByTestId("stat-strip")).toHaveLength(1);
    expect(["Host CPU", "Read IOPS", "Write IOPS", "Shared buffers used"].map(label => region.getByText(label))).toHaveLength(4);
    expect(region.getByText("32%")).toBeInTheDocument();
    expect(region.getByText("3 ops/s")).toBeInTheDocument();
    expect(region.queryByText("78%")).not.toBeInTheDocument();
    expect(region.getByRole("group", { name: "Host CPU over time" }).querySelector("polyline")?.getAttribute("points")?.split(" ")).toHaveLength(2);
  });

  it("says why a metric is missing, or that it is unavailable when the server gave no reason", () => {
    const frame = sample("poll-1", { cpuPercent: 4, unavailable: { readIOPS: "Waiting for next sample" } });
    render(<SQLTopServerMetrics frame={frame} frames={[frame]} />);
    const region = within(screen.getByRole("region", { name: "Database server metrics" }));
    expect(region.getByText("Waiting for next sample")).toBeInTheDocument();
    expect(region.getAllByText("Unavailable")).toHaveLength(2);
    expect(region.queryByRole("group", { name: "Read IOPS over time" })).not.toBeInTheDocument();
  });

  it("renders nothing for a frame without server metrics", () => {
    const { container } = render(<SQLTopServerMetrics frame={{ ...base, id: "plain" }} frames={[]} />);
    expect(container).toBeEmptyDOMElement();
  });
});
