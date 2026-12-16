import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { useSearchState } from "./state";

const KEYS = ["thread", "q"] as const;
const SELECTION = ["thread"] as const;

function Probe() {
  const [state, change] = useSearchState(KEYS, SELECTION);
  return <div>
    <output aria-label="state">{JSON.stringify(state)}</output>
    <button onClick={() => change({ ...state, thread: "7" })}>select 7</button>
    <button onClick={() => change({ ...state, thread: "9" })}>select 9</button>
    <button onClick={() => change({ thread: state.thread ?? "", q: "pool" })}>filter</button>
    <button onClick={() => change({ q: "x" }, { replace: false })}>forced push</button>
  </div>;
}

const shown = () => JSON.parse(screen.getByLabelText("state").textContent!) as Record<string, string>;

afterEach(() => { vi.restoreAllMocks(); window.history.replaceState(null, "", "/"); });

it("reads only its own keys from the URL and keeps unrelated params when writing", () => {
  window.history.replaceState(null, "", "/jvm/a/threads?thread=3&foo=bar");
  render(<Probe />);
  expect(shown()).toEqual({ thread: "3" });
  fireEvent.click(screen.getByText("filter"));
  expect(window.location.search).toBe("?thread=3&foo=bar&q=pool");
});

it("removes a key the surface omitted", () => {
  window.history.replaceState(null, "", "/jvm/a/threads?thread=3&q=a");
  render(<Probe />);
  fireEvent.click(screen.getByText("forced push"));
  expect(window.location.search).toBe("?q=x");
});

it("pushes a history entry for a selection change so Back restores it, and replaces for a filter", async () => {
  window.history.replaceState(null, "", "/jvm/a/threads");
  render(<Probe />);
  const push = vi.spyOn(window.history, "pushState");
  fireEvent.click(screen.getByText("select 7"));
  fireEvent.click(screen.getByText("select 9"));
  expect(push).toHaveBeenCalledTimes(2);
  fireEvent.click(screen.getByText("filter"));
  expect(push).toHaveBeenCalledTimes(2);
  expect(window.location.search).toBe("?thread=9&q=pool");
  act(() => { window.history.back(); });
  await waitFor(() => expect(shown()).toEqual({ thread: "7" }));
  expect(window.location.search).toBe("?thread=7");
});
