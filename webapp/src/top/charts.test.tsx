import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { CpuChart } from "./charts";
import { sampleFrame } from "./testFrames";

const hoverTitles = (container: HTMLElement) => Array.from(container.querySelectorAll("g[data-role=hover] title")).map(title => title.textContent);

describe("CpuChart", () => {
  it("draws the busiest groups' CPU over the ticks, named in a legend, busiest first", () => {
    render(<CpuChart frames={[sampleFrame(1), sampleFrame(2)]} count={2} />);
    expect(screen.getByRole("img", { name: "Trend of 2 series over 2 points" })).toBeInTheDocument();
    expect(screen.getByText("vitest")).toBeInTheDocument();
    expect(screen.getByText("claude 01234567")).toBeInTheDocument();
    expect(screen.queryByText("gavel")).not.toBeInTheDocument();
  });

  it("labels each tick and reads a group's value at a tick from its hover title", () => {
    const { container } = render(<CpuChart frames={[sampleFrame(3), sampleFrame(4)]} count={1} />);
    expect(hoverTitles(container)).toEqual(["tick 3 — vitest: 30%", "tick 4 — vitest: 30%"]);
  });

  it("leaves a gap, not a zero, for a group that was absent at a tick: no point there, and it reads no data", () => {
    const first = sampleFrame(1);
    first.groups = first.groups.filter(group => group.key !== "vitest:2");
    const { container } = render(<CpuChart frames={[first, sampleFrame(2), sampleFrame(3)]} count={1} />);
    expect(hoverTitles(container)).toEqual(["tick 1 — vitest: no data", "tick 2 — vitest: 30%", "tick 3 — vitest: 30%"]);
    // Two present ticks make one segment, which starts at the second tick, not at an invented zero on the first.
    const [line] = Array.from(container.querySelectorAll("[data-series=vitest] polyline"));
    expect(container.querySelectorAll("[data-series=vitest] polyline")).toHaveLength(1);
    const xs = line!.getAttribute("points")!.split(" ").map(point => Number(point.split(",")[0]));
    const hoverXs = Array.from(container.querySelectorAll("g[data-role=hover] rect")).map(rect => Number(rect.getAttribute("x")));
    expect(xs).toHaveLength(2);
    expect(xs[0]).toBeGreaterThan(hoverXs[0]!);
    expect(container.querySelectorAll("[data-series=vitest] circle")).toHaveLength(1);
  });

  it("leaves a gap in the middle of a line: two runs with no segment across the missing tick", () => {
    const middle = sampleFrame(2);
    middle.groups = middle.groups.filter(group => group.key !== "vitest:2");
    const { container } = render(<CpuChart frames={[sampleFrame(1), middle, sampleFrame(3), sampleFrame(4)]} count={1} />);
    expect(hoverTitles(container)).toEqual(["tick 1 — vitest: 30%", "tick 2 — vitest: no data", "tick 3 — vitest: 30%", "tick 4 — vitest: 30%"]);
    // The first tick is a run of one point, drawn as a dot with no segment; the last two make the line, ending in its own dot.
    expect(container.querySelectorAll("[data-series=vitest] polyline")).toHaveLength(1);
    expect(container.querySelectorAll("[data-series=vitest] circle")).toHaveLength(2);
  });

  it("leaves a gap, not a zero, where a group's CPU rate is not yet computable on the first tick", () => {
    const first = sampleFrame(1);
    const vitest = first.groups.find(group => group.key === "vitest:2")!;
    delete vitest.total.cpuPercent;
    const { container } = render(<CpuChart frames={[first, sampleFrame(2)]} count={1} />);
    expect(hoverTitles(container)).toEqual(["tick 1 — vitest: no data", "tick 2 — vitest: 30%"]);
  });

  it("asks for a second tick before drawing anything", () => {
    render(<CpuChart frames={[sampleFrame(1)]} />);
    expect(screen.getByText("A chart needs at least two ticks.")).toBeInTheDocument();
    expect(screen.queryByRole("img")).not.toBeInTheDocument();
  });
});
