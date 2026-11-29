import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { RouterProvider, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import { afterEach, expect, it, vi } from "vitest";
import { InvocationView } from "./InvocationView";

afterEach(() => vi.unstubAllGlobals());

const rows = [
  { key: "probe", threadId: 7, frame: 1, kind: "enter", probeSeq: 1, class: "example.Worker", method: "run" },
  { key: "probe", threadId: 7, frame: 2, parent: 1, kind: "call", probeSeq: 2, class: "example.Worker", method: "step" },
];

function Harness() {
  return <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><RouterProvider adapter={useMemoryRouter("/")}><InvocationView mount="/api/traces/run" stream="events" rows={rows} /></RouterProvider></QueryClientProvider>;
}

const choose = async (name: string) => {
  fireEvent.focus(screen.getByRole("combobox", { name: "Call to load" }));
  fireEvent.mouseDown(await screen.findByRole("option", { name }));
};

it("loads nothing until a call is chosen, then loads its invocation tree", async () => {
  const request = vi.fn(async (input: string) => {
    const url = new URL(input, window.location.origin);
    if (url.pathname.endsWith("/seq")) return new Response(JSON.stringify({ seq: 9 }));
    return new Response(JSON.stringify({ rows: [{ ...rows[0], kind: "enter" }, { ...rows[0], kind: "return", probeSeq: 3, value: "ok" }], nextCursor: "" }));
  });
  vi.stubGlobal("fetch", request);
  render(<Harness />);
  expect(request).not.toHaveBeenCalled();
  expect(screen.queryByRole("button", { name: "Refresh invocation" })).toBeNull();
  await choose("example.Worker.run · thread 7 · frame 1");
  expect(await screen.findByRole("button", { name: "Refresh invocation" })).toBeInTheDocument();
  expect(await screen.findByText("run")).toBeInTheDocument();
  expect(request).toHaveBeenCalledTimes(2);
});

it("names an invocation that cannot be loaded and retries it", async () => {
  let failing = true;
  vi.stubGlobal("fetch", vi.fn(async (input: string) => {
    const url = new URL(input, window.location.origin);
    if (failing) return new Response("capture store unreadable", { status: 500 });
    if (url.pathname.endsWith("/seq")) return new Response(JSON.stringify({ seq: 9 }));
    return new Response(JSON.stringify({ rows: [{ ...rows[0], kind: "enter" }], nextCursor: "" }));
  }));
  render(<Harness />);
  await choose("example.Worker.run · thread 7 · frame 1");
  expect(await screen.findByText("Invocation unavailable")).toBeInTheDocument();
  failing = false;
  fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  await waitFor(() => expect(screen.queryByText("Invocation unavailable")).toBeNull());
  expect(await screen.findByText("run")).toBeInTheDocument();
});
