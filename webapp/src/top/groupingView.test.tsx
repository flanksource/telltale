import { describe, expect, it } from "vitest";
import fixture from "../../../testdata/top-grouping.json";
import type { Frame } from "./api";
import { DEFAULT_VIEW, groupTree } from "./groups";
import { flattenTree } from "./testFrames";

describe("grouped view", () => {
  const groups = fixture.frame.groups as Frame["groups"];
  it("sorts repository buckets by aggregate CPU", () => {
    const rows = flattenTree(groupTree(groups, { ...DEFAULT_VIEW, groupBy: "repo" }));
    expect(rows.filter(group => group.kind === "bucket").map(group => group.total.cpuPercent)).toEqual([70, 30, 5]);
  });

  it("keeps bucket ancestry and recomputes totals from the matching tool groups", () => {
    const rows = flattenTree(groupTree(groups, { ...DEFAULT_VIEW, groupBy: "repo", kind: "test" }));
    expect(rows.map(group => group.key)).toEqual(["bucket:repo:/work/acme/.git", "agent-a", "tests"]);
    expect(rows[0]!.total.cpuPercent).toBe(30);
  });

  it("finds named sessions and the tools they pass their session on to, each under its session's bucket", () => {
    const rows = flattenTree(groupTree(groups, { ...DEFAULT_VIEW, groupBy: "claude-session", q: "Fix login" }));
    expect(rows.filter(group => group.kind !== "bucket").map(group => group.key)).toEqual(["agent-b", "build", "agent-a", "tests"]);
  });
});
