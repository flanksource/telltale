import { describe, expect, it } from "vitest";
import type { SortState } from "@flanksource/clicky-ui/hooks";
import { applyHeaderSort, type HeaderSort } from "./headerSort";

const KEYS = ["name", "cpu", "rss"] as const;
const firstDir = (key: (typeof KEYS)[number]) => (key === "name" ? "asc" : "desc");
const apply = (current: HeaderSort<(typeof KEYS)[number]>, next: SortState | null) => applyHeaderSort({ current, next, keys: KEYS, firstDir });

describe("applyHeaderSort", () => {
  it.each([
    ["a new numeric column starts highest first, whatever direction the table cycles to", { key: "cpu", dir: "desc" }, { key: "rss", dir: "asc" }, { key: "rss", dir: "desc" }],
    ["a new name column starts A to Z", { key: "cpu", dir: "desc" }, { key: "name", dir: "asc" }, { key: "name", dir: "asc" }],
    ["the sorted column goes from ascending to the table's descending", { key: "rss", dir: "asc" }, { key: "rss", dir: "desc" }, { key: "rss", dir: "desc" }],
    ["the table's third click (off) flips a descending column to ascending", { key: "cpu", dir: "desc" }, null, { key: "cpu", dir: "asc" }],
    ["the table's third click (off) flips an ascending column to descending", { key: "name", dir: "asc" }, null, { key: "name", dir: "desc" }],
  ] as const)("%s", (_name, current, next, expected) => {
    expect(apply({ ...current }, next && { ...next })).toEqual(expected);
  });

  it("refuses a column it does not sort by", () => {
    expect(() => apply({ key: "cpu", dir: "desc" }, { key: "command", dir: "asc" })).toThrow('Unknown sort column "command"');
  });
});
