import { render, screen } from "@testing-library/react";
import { RouterProvider, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import { describe, expect, it, vi } from "vitest";
import { inBody, inSlot, SlotHost } from "../top/testSlots";
import RecordsPage from "./RecordsPage";

vi.mock("../traces/TraceRecords", () => ({
  TraceRecords: ({ run, kind, stream, runOnMount }: { run: string; kind: string; stream: string; runOnMount?: boolean }) => <output data-testid="records" data-run-on-mount={String(runOnMount ?? false)}>{`${run}/${kind}/${stream}`}</output>,
}));

function renderRecords() {
  function Harness() {
    const router = useMemoryRouter("/records/run-1/http/proxy-1");
    return <RouterProvider adapter={router}><SlotHost><RecordsPage run="run-1" kind="http" stream="proxy-1" /></SlotHost></RouterProvider>;
  }
  render(<Harness />);
}

describe("the records page", () => {
  it("publishes its title, the run and a way back through the shell slots", () => {
    renderRecords();
    expect(inSlot("nav").getByRole("heading", { name: "Query http records", level: 1 })).toBeInTheDocument();
    expect(inSlot("nav").getByRole("link", { name: "Back to trace run" })).toHaveAttribute("href", "/?run=run-1");
    expect(inSlot("actions").getByText("run-1 · proxy-1")).toBeInTheDocument();
    expect(inBody().queryByRole("heading")).not.toBeInTheDocument();
  });

  it("leaves the records query waiting for Search instead of running it on arrival", () => {
    renderRecords();
    expect(screen.getByTestId("records")).toHaveAttribute("data-run-on-mount", "false");
  });

  it("wraps the records in the flex layout classes that take the height the shell leaves, not a fixed-height box", () => {
    renderRecords();
    const records = screen.getByTestId("records");
    expect(records).toHaveTextContent("run-1/http/proxy-1");
    expect(records.parentElement).toHaveClass("min-h-0", "flex-1");
    expect(records.closest("[class*='h-[70vh]']")).toBeNull();
  });
});
