import { renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { useSeenValues } from "./useSeenValues";

const incidentGroups = ["host", "browser"];
const rowGroups = ["browser", "ci-runner"];

describe("useSeenValues", () => {
  it("collects the values of every source once, sorted, ignoring empty values", () => {
    const { result } = renderHook(() => useSeenValues([...incidentGroups, ...rowGroups, ""]));
    expect(result.current).toEqual(["browser", "ci-runner", "host"]);
  });

  it("keeps a value after it leaves the loaded rows so a narrowed filter does not lose its own option", () => {
    const { result, rerender } = renderHook(({ values }) => useSeenValues(values), { initialProps: { values: [...incidentGroups, ...rowGroups] } });
    rerender({ values: ["host"] });
    expect(result.current).toEqual(["browser", "ci-runner", "host"]);
  });

  it("adds a value that arrives later without repeating the known ones", () => {
    const { result, rerender } = renderHook(({ values }) => useSeenValues(values), { initialProps: { values: incidentGroups } });
    rerender({ values: [...incidentGroups, "build-agent", "host"] });
    expect(result.current).toEqual(["browser", "build-agent", "host"]);
  });
});
