import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useSnapshotQuery } from "./useSnapshotQuery";

afterEach(() => vi.unstubAllGlobals());

interface Reading { tick: number }

/** An EventSource the test pushes messages through, keyed by the url it was opened on. */
function stubStream() {
  const sources: Array<{ url: string; send: (data: Reading) => void }> = [];
  vi.stubGlobal("EventSource", class extends EventTarget {
    constructor(readonly url: string) {
      super();
      sources.push({ url, send: data => act(() => { this.dispatchEvent(new MessageEvent("message", { data: JSON.stringify(data) })); }) });
    }
    close() {}
  });
  return sources;
}

function Probe({ read }: { read: () => Promise<Reading> }) {
  const query = useSnapshotQuery<Reading>({ key: ["probe"], read, stream: "/api/probe?follow=1" });
  return (
    <>
      <p data-testid="tick">{query.data ? `tick ${query.data.tick}` : "no data"}</p>
      <p data-testid="error">{query.error ? `${query.error.name}: ${query.error.message}` : "no error"}</p>
      <p data-testid="fetching">{query.isFetching ? "fetching" : "idle"}</p>
    </>
  );
}

function mount(read: () => Promise<Reading>) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={client}><Probe read={read} /></QueryClientProvider>);
}

describe("useSnapshotQuery", () => {
  it("shows no error when a streamed reading overtakes the read still in flight, and keeps the streamed reading when the read answers late", async () => {
    const sources = stubStream();
    let answer!: (reading: Reading) => void;
    mount(() => new Promise<Reading>(resolve => { answer = resolve; }));
    await waitFor(() => expect(sources).toHaveLength(1));

    sources[0]!.send({ tick: 2 });
    await waitFor(() => expect(screen.getByTestId("tick")).toHaveTextContent("tick 2"));
    // The cancelled read's rejection arrives after the streamed reading was set.
    await act(async () => { await Promise.resolve(); });
    expect(screen.getByTestId("error")).toHaveTextContent("no error");
    expect(screen.getByTestId("fetching")).toHaveTextContent("idle");

    await act(async () => { answer({ tick: 1 }); await Promise.resolve(); });
    expect(screen.getByTestId("tick")).toHaveTextContent("tick 2");
    expect(screen.getByTestId("error")).toHaveTextContent("no error");
  });

  it("still reports a read that really failed", async () => {
    stubStream();
    mount(() => Promise.reject(new Error("facets unreadable")));
    await waitFor(() => expect(screen.getByTestId("error")).toHaveTextContent("Error: facets unreadable"));
  });
});
