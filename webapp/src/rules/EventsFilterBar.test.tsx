import { fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { describe, expect, it } from "vitest";
import { EventsFilterBar } from "./EventsFilterBar";
import type { RuleViewState } from "./useRules";

const berlin = "Europe/Berlin";
const options = { rules: [], groups: [], incidents: [] };
const empty: RuleViewState = { rule: "", group: "", incident: "", since: "", limit: "100", selectedEvent: "" };

function mountBar(timeZone: string) {
  const current = { filters: empty };
  function Harness() {
    const [filters, setFilters] = useState(empty);
    current.filters = filters;
    return <EventsFilterBar filters={filters} options={options} timeZone={timeZone} onChange={patch => setFilters(previous => ({ ...previous, ...patch }))} onClear={() => setFilters(empty)} />;
  }
  render(<Harness />);
  return current;
}

const field = (name: string) => screen.getByLabelText(name) as HTMLInputElement;
const openRange = () => fireEvent.click(screen.getByRole("button", { name: "Time range filter" }));

describe("events time range in a named zone", () => {
  it.each([
    ["winter, UTC+1", "2026-10-27", "13:00", "2026-10-27T12:00:00.000Z", "13:30", "2026-10-27T12:30:00.000Z"],
    ["summer, UTC+2", "2026-07-15", "14:00", "2026-07-15T12:00:00.000Z", "14:30", "2026-07-15T12:30:00.000Z"],
  ])("applies a %s wall time as that instant and edits it back in the same wall time", (_season, date, wallTime, instant, editedWallTime, editedInstant) => {
    const current = mountBar(berlin);
    openRange();
    fireEvent.change(field("Time range from"), { target: { value: date } });
    fireEvent.change(field("Time range from time"), { target: { value: wallTime } });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    expect(current.filters.since).toBe(instant);
    expect(screen.getByRole("button", { name: "Time range filter" })).toHaveTextContent(`${date} ${wallTime}`);

    openRange();
    expect(field("Time range from").value).toBe(date);
    expect(field("Time range from time").value).toBe(wallTime);
    fireEvent.change(field("Time range from time"), { target: { value: editedWallTime } });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    expect(current.filters.since).toBe(editedInstant);
    expect(screen.getByRole("button", { name: "Time range filter" })).toHaveTextContent(`${date} ${editedWallTime}`);
  });

  it("applies a calendar date with no time as midnight in the selected zone without a warning", () => {
    const current = mountBar(berlin);
    openRange();
    fireEvent.change(field("Time range from"), { target: { value: "2026-10-27" } });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    expect(current.filters.since).toBe("2026-10-26T23:00:00.000Z");
    expect(screen.queryByText("Time range not applied")).not.toBeInTheDocument();
  });
});
