import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RefreshControl, refreshAt, useRefreshInterval } from "./RefreshControl";

beforeEach(() => { localStorage.clear(); vi.useFakeTimers(); });
afterEach(() => { vi.useRealTimers(); localStorage.clear(); });

const choose = (name: string) => fireEvent.click(screen.getByRole("radio", { name }));

describe("monitoring refresh", () => {
  it("reschedules polling, pauses it, supports manual refresh and restores the saved interval", async () => {
    const read = vi.fn(() => Promise.resolve("ready"));
    function Harness() {
      const interval = useRefreshInterval();
      useQuery({ queryKey: ["top-live"], queryFn: read, refetchInterval: interval });
      return <RefreshControl />;
    }
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const mount = () => render(<QueryClientProvider client={client}><Harness /></QueryClientProvider>);
    const page = mount();
    await act(async () => { await vi.advanceTimersByTimeAsync(10); });
    expect(read).toHaveBeenCalledTimes(1);
    choose("5s");
    expect(localStorage.getItem("telltale.refreshIntervalMs")).toBe("5000");
    await act(async () => { await vi.advanceTimersByTimeAsync(4999); });
    expect(read).toHaveBeenCalledTimes(1);
    await act(async () => { await vi.advanceTimersByTimeAsync(10); });
    expect(read).toHaveBeenCalledTimes(2);
    choose("Paused");
    await act(async () => { await vi.advanceTimersByTimeAsync(30000); });
    expect(read).toHaveBeenCalledTimes(2);
    fireEvent.click(screen.getByRole("button", { name: "Refresh now" }));
    await act(async () => { await vi.advanceTimersByTimeAsync(10); });
    expect(read).toHaveBeenCalledTimes(3);
    page.unmount();
    mount();
    expect(screen.getByRole("radio", { name: "Paused" })).toBeChecked();
  });

  it("offers every interval, defaulting to one second", () => {
    render(<QueryClientProvider client={new QueryClient()}><RefreshControl /></QueryClientProvider>);
    const group = screen.getByRole("radiogroup", { name: "Refresh interval" });
    expect(Array.from(group.querySelectorAll("[role=radio]")).map(radio => radio.textContent)).toEqual(["Paused", "1s", "2s", "5s", "10s", "30s", "60s"]);
    expect(screen.getByRole("radio", { name: "1s" })).toBeChecked();
  });

  it("says when the server updates less often than the interval chosen, and not when it keeps up", () => {
    const { rerender } = render(<QueryClientProvider client={new QueryClient()}><RefreshControl minimumIntervalMs={8000} /></QueryClientProvider>);
    expect(screen.getByText("Updates every 8s to limit CPU overhead")).toBeInTheDocument();
    choose("30s");
    expect(screen.queryByText(/limit CPU overhead/)).not.toBeInTheDocument();
    rerender(<QueryClientProvider client={new QueryClient()}><RefreshControl minimumIntervalMs={8000} /></QueryClientProvider>);
    choose("Paused");
    expect(screen.queryByText(/limit CPU overhead/)).not.toBeInTheDocument();
  });

  it("refuses a saved interval it does not offer", () => {
    localStorage.setItem("telltale.refreshIntervalMs", "1234");
    const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
    expect(() => render(<QueryClientProvider client={new QueryClient()}><RefreshControl /></QueryClientProvider>)).toThrow("Invalid saved refresh interval: 1234");
    consoleError.mockRestore();
  });

  it("never polls faster than the server allows, and not at all while paused", () => {
    expect([refreshAt(1000, 8000), refreshAt(30000, 8000), refreshAt(false, 8000), refreshAt(2000)]).toEqual([8000, 30000, false, 2000]);
  });
});
