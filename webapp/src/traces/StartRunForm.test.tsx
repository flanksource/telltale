import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { DefinitionSummary } from "../definitions/api";
import type { RunTraces, StartForm } from "./api";
import { StartRunForm } from "./StartRunForm";

afterEach(() => vi.unstubAllGlobals());

const startForm: StartForm = {
  schema: {
    type: "object", required: ["command"],
    properties: { command: { type: "string", title: "Command" }, pid: { type: "integer", title: "PID" }, duration: { type: "string", title: "Duration" }, every: { type: "string", title: "Every" } },
  },
  defaults: { command: "" },
};
const definitions: DefinitionSummary[] = [
  { name: "checkout", layer: "cwd", path: "/work/.telltale/traces/checkout.yaml", resourceVersion: "v1", description: "Scrape the checkout service", counts: { proxy: 0, instrument: 0, collect: 1 } },
];
const started = { runId: "started-run", mount: "/api/traces/started-run", dir: "/started-run", status: "running", captures: [] } satisfies RunTraces;

function json(value: unknown, status = 200): Response {
  return new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });
}

function serve({ post = json(started, 201), listed = () => json(definitions), form = () => json(startForm) }: { post?: Response; listed?: () => Response; form?: () => Response } = {}) {
  const fetchMock = vi.fn((url: string, init?: RequestInit) => {
    if (url === "/api/traces" && init?.method === "POST") return Promise.resolve(post);
    if (url === "/api/traces/start") return Promise.resolve(form());
    if (url === "/api/traces/definitions") return Promise.resolve(listed());
    return Promise.resolve(new Response("", { status: 404 }));
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function renderForm(onStarted = vi.fn()) {
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><StartRunForm onStarted={onStarted} /></QueryClientProvider>);
  return onStarted;
}

it("loads saved connections through the shared lookup client and submits the chosen reference", async () => {
  const fetcher = vi.fn(async (input: string | URL | Request, options?: RequestInit) => {
    const url = new URL(String(input), window.location.origin);
    if (url.pathname === "/api/traces/definitions") return Response.json([]);
    if (url.pathname === "/api/traces/start") return Response.json({
      schema: { type: "object", properties: { connection: { type: "string", title: "Connection", "x-clicky-lookup": { url: "/api/v1/connection?types=postgres,sql_server", filter: "connection" } } } }, defaults: {},
    });
    if (url.pathname === "/api/v1/connection") return Response.json({ filters: { connection: { options: { "connection://tenant/warehouse": { kind: "text", plain: "warehouse (postgres)" } } } } });
    if (url.pathname === "/api/traces" && options?.method === "POST") return Response.json({ runId: "chosen-run", mount: "/api/traces/chosen-run", captures: [] });
    return new Response("Unexpected request", { status: 404 });
  });
  vi.stubGlobal("fetch", fetcher);
  const onStarted = vi.fn();
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
    <StartRunForm onStarted={onStarted} />
  </QueryClientProvider>);
  fireEvent.focus(await screen.findByRole("combobox", { name: "Connection" }));
  fireEvent.mouseDown(await screen.findByRole("option", { name: "warehouse (postgres)" }));
  fireEvent.click(screen.getByRole("button", { name: "Start run" }));
  await waitFor(() => expect(onStarted).toHaveBeenCalled());
  const lookup = fetcher.mock.calls.find(([url]) => String(url).includes("__lookup=filters"));
  expect(new URL(String(lookup?.[0]), window.location.origin).searchParams.get("types")).toBe("postgres,sql_server");
  const submitted = fetcher.mock.calls.find(([, options]) => options?.method === "POST");
  expect(JSON.parse(String(submitted?.[1]?.body))).toEqual({ connection: "connection://tenant/warehouse" });
});

describe("starting a run", () => {
  it("posts the form's value and reports the run the server started", async () => {
    const fetchMock = serve();
    const onStarted = renderForm();
    fireEvent.change(await screen.findByRole("textbox", { name: /Command/ }), { target: { value: "sleep 60" } });
    fireEvent.click(screen.getByRole("button", { name: "Start run" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith("/api/traces", expect.objectContaining({ method: "POST", body: JSON.stringify({ command: "sleep 60" }) })));
    await waitFor(() => expect(onStarted).toHaveBeenCalledWith(started));
  });

  it("starts a saved definition with only the run's execution fields", async () => {
    const fetchMock = serve();
    const onStarted = renderForm();
    expect(await screen.findByRole("option", { name: "checkout (cwd)" })).toBeInTheDocument();
    fireEvent.change(screen.getByRole("combobox", { name: "Definition" }), { target: { value: "checkout" } });
    expect(await screen.findByRole("textbox", { name: /PID/ })).toBeInTheDocument();
    fireEvent.change(screen.getByRole("textbox", { name: /Command/ }), { target: { value: "./bin/checkout" } });
    fireEvent.change(screen.getByRole("textbox", { name: /Duration/ }), { target: { value: "20s" } });
    fireEvent.click(screen.getByRole("button", { name: "Start run" }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledWith("/api/traces", expect.objectContaining({
      method: "POST", body: JSON.stringify({ definition: "checkout", command: "./bin/checkout", duration: "20s" }),
    })));
    await waitFor(() => expect(onStarted).toHaveBeenCalledWith(started));
  });

  it("shows a failed definition listing and keeps the inline start", async () => {
    serve({ listed: () => new Response("config dir unreadable", { status: 500 }) });
    renderForm();
    expect(await screen.findByRole("alert")).toHaveTextContent("list trace definitions failed (500): config dir unreadable");
    expect(screen.getByRole("textbox", { name: /Command/ })).toBeInTheDocument();
  });

  it("shows the errors of a refused start", async () => {
    serve({ post: json({ errors: [{ instancePath: "", message: "start sql trace: connection refused" }] }, 400) });
    renderForm();
    fireEvent.change(await screen.findByRole("textbox", { name: /Command/ }), { target: { value: "psql" } });
    fireEvent.click(screen.getByRole("button", { name: "Start run" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("start sql trace: connection refused");
  });
});

describe("the start form's own states", () => {
  it("shows the shared loading indicator until the form arrives", async () => {
    serve();
    renderForm();
    expect(screen.getByRole("status", { name: "Loading" })).toHaveTextContent("Loading the start form…");
    await screen.findByRole("textbox", { name: /Command/ });
  });

  it("reports a form that failed to load and loads it again on retry", async () => {
    let attempts = 0;
    serve({ form: () => ++attempts === 1 ? new Response("config unreadable", { status: 500 }) : json(startForm) });
    renderForm();
    expect(await screen.findByRole("alert")).toHaveTextContent("load the start form failed (500): config unreadable");
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("textbox", { name: /Command/ })).toBeInTheDocument();
  });
});
