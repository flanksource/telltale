import { describe, expect, it } from "vitest";
import { sinceInstant } from "./rangeSince";

const now = new Date("2026-10-27T12:00:00Z");

describe("sinceInstant", () => {
  it("returns no since for an empty start", () => {
    expect(sinceInstant("  ", now)).toBe("");
  });

  it.each([
    ["now", "2026-10-27T12:00:00.000Z"],
    ["Now", "2026-10-27T12:00:00.000Z"],
    ["now-30m", "2026-10-27T11:30:00.000Z"],
    ["now - 1h", "2026-10-27T11:00:00.000Z"],
    ["now-2d", "2026-10-25T12:00:00.000Z"],
    ["now-1w", "2026-10-20T12:00:00.000Z"],
    ["now-1M", "2026-09-27T12:00:00.000Z"],
    ["now-1q", "2026-07-27T12:00:00.000Z"],
    ["now-1y", "2025-10-27T12:00:00.000Z"],
    ["now/M", "2026-10-01T00:00:00.000Z"],
    ["now/w", "2026-10-26T00:00:00.000Z"],
    ["now/M-1M", "2026-09-01T00:00:00.000Z"],
    ["2026-10-27", "2026-10-27T00:00:00.000Z"],
    ["2026-10-27T12:00:00+02:00", "2026-10-27T10:00:00.000Z"],
    ["2026-10-27T09:15:00Z", "2026-10-27T09:15:00.000Z"],
  ])("resolves %s to the absolute instant %s", (start, instant) => {
    expect(sinceInstant(start, now)).toBe(instant);
  });

  it.each(["yesterday", "now-", "2026-13-45"])("rejects %s and names what is accepted", start => {
    expect(() => sinceInstant(start, now)).toThrow(/Could not read the start time .*now-1h/);
  });
});
