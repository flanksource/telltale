import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { RouterProvider, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { AppRoutes, matchRoute } from "../routes";
import { checkoutStored, fixtureSummaries, psStored } from "./fixtures";
import { bodiesOf, json, serveDefinitions, startedRun } from "./testServer";
import { errorCardOf } from "../test/errorCard";
import { inBody, inSlot, SlotHost } from "../top/testSlots";

// Monaco does not run in jsdom: a textarea stands in for it, carrying what the page asks of the editor.
vi.mock("./YamlEditor", () => ({
  YamlEditor: ({ value, onChange, readOnly, path }: { value: string; onChange?: (value: string) => void; readOnly?: boolean; path: string }) => (
    <textarea aria-label="Definition YAML" data-path={path} readOnly={readOnly} value={value} onChange={event => onChange?.(event.target.value)} />
  ),
}));

afterEach(() => vi.unstubAllGlobals());

// The page loads lazily; load it once up front so no test waits on the first import.
beforeAll(async () => { await import("./DefinitionsPage"); }, 30000);

function renderAt(path: string) {
  function Harness() {
    const router = useMemoryRouter(path);
    return <RouterProvider adapter={router}><output data-testid="path">{router.pathname}{router.search}</output><SlotHost><AppRoutes /></SlotHost></RouterProvider>;
  }
  return render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><Harness /></QueryClientProvider>);
}

const scrapePointer = "/spec/collect/prometheus/scrape/0";

describe("definition routes", () => {
  it.each([
    ["/definitions", { page: "definitions" }],
    ["/definitions/checkout", { page: "definitions", name: "checkout" }],
    ["/definitions/a%2Fb", { page: "definitions", name: "a/b" }],
    ["/definitions/%E0%A4%A", { page: "notFound", pathname: "/definitions/%E0%A4%A" }],
  ])("reads %s", (pathname, route) => {
    expect(matchRoute(pathname)).toEqual(route);
  });
});

describe("the definitions list", () => {
  it("lists each definition's layer, description, capture counts and problem", async () => {
    serveDefinitions({ definitions: fixtureSummaries });
    renderAt("/definitions");
    const checkout = await screen.findByRole("row", { name: /checkout/ });
    expect(within(checkout).getByRole("link", { name: "checkout" })).toHaveAttribute("href", "/definitions/checkout");
    expect(checkout).toHaveTextContent("cwd");
    expect(checkout).toHaveTextContent("Scrape the checkout service");
    expect(within(checkout).getByLabelText("collect captures")).toHaveTextContent("1");
    expect(screen.getByRole("row", { name: /broken/ })).toHaveTextContent("yaml: line 3: mapping values are not allowed in this context");
    expect(screen.getByRole("row", { name: /ps/ })).toHaveTextContent("builtin");
  });

  it("keeps the New action when there is no definition yet", async () => {
    serveDefinitions({ definitions: [] });
    renderAt("/definitions");
    expect(await screen.findByText(/No trace definitions yet/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "New definition" })).toBeEnabled();
  });

  it("shows a failed listing verbatim with a Retry that lists again, and keeps the New action", async () => {
    let refuse = true;
    const fetchMock = vi.fn(() => Promise.resolve(refuse ? new Response("config dir unreadable", { status: 500 }) : json(fixtureSummaries)));
    vi.stubGlobal("fetch", fetchMock);
    renderAt("/definitions");
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("list trace definitions failed (500): config dir unreadable");
    expect(screen.getByRole("button", { name: "New definition" })).toBeInTheDocument();
    refuse = false;
    fireEvent.click(within(errorCardOf(alert)).getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("row", { name: /checkout/ })).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("puts its title and the New action in the shell slots and fills the height the shell leaves", async () => {
    serveDefinitions({ definitions: fixtureSummaries });
    renderAt("/definitions");
    await screen.findByRole("row", { name: /checkout/ });
    expect(inSlot("nav").getByRole("heading", { name: "Trace definitions", level: 1 })).toBeInTheDocument();
    expect(inSlot("actions").getByRole("button", { name: "New definition" })).toBeInTheDocument();
    expect(inBody().queryByRole("heading", { level: 1 })).not.toBeInTheDocument();
    expect(inBody().getByRole("table").closest(".min-h-0.flex-1")).not.toBeNull();
  });

  it("shows the shared Loading indicator while a definition is read", async () => {
    vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>(() => undefined)));
    renderAt("/definitions/checkout");
    expect(await screen.findByRole("status", { name: "Loading" })).toHaveTextContent("Loading trace definition checkout…");
  });

  it("shows a failed read of a definition with a Retry and a way back", async () => {
    serveDefinitions({ stored: {} });
    renderAt("/definitions/checkout");
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("no trace definition checkout");
    expect(within(errorCardOf(alert)).getByRole("button", { name: "Retry" })).toBeInTheDocument();
    expect(inSlot("nav").getByRole("link", { name: "All definitions" })).toHaveAttribute("href", "/definitions");
  });

  it("leaves a new definition that was not saved from the nav's All definitions, back to the list", async () => {
    const fetchMock = serveDefinitions({ definitions: fixtureSummaries });
    renderAt("/definitions");
    fireEvent.click(await screen.findByRole("button", { name: "New definition" }));
    fireEvent.change(await screen.findByRole("textbox", { name: "Name" }), { target: { value: "orders" } });
    fireEvent.click(screen.getByRole("button", { name: "Create" }));
    expect(await screen.findByRole("button", { name: "Save" })).toBeInTheDocument();
    expect(inSlot("nav").getByRole("heading", { name: "orders", level: 1 })).toBeInTheDocument();

    fireEvent.click(inSlot("nav").getByRole("button", { name: "All definitions" }));
    expect(await screen.findByRole("row", { name: /checkout/ })).toBeInTheDocument();
    expect(inSlot("nav").getByRole("heading", { name: "Trace definitions", level: 1 })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Save" })).not.toBeInTheDocument();
    expect(fetchMock.mock.calls.some(([, init]) => init?.method === "PUT")).toBe(false);
  });

  it("creates a new definition in the chosen layer and opens it", async () => {
    const fetchMock = serveDefinitions({ definitions: [] });
    renderAt("/definitions");
    fireEvent.click(await screen.findByRole("button", { name: "New definition" }));
    fireEvent.change(await screen.findByRole("textbox", { name: "Name" }), { target: { value: "orders" } });
    fireEvent.change(screen.getByRole("combobox", { name: "Save to" }), { target: { value: "global" } });
    fireEvent.click(screen.getByRole("button", { name: "Create" }));
    fireEvent.click(await screen.findByRole("button", { name: "Save" }));
    await waitFor(() => expect(bodiesOf(fetchMock, "/api/traces/definitions/orders", "PUT")).toEqual([{
      layer: "global", resourceVersion: "",
      definition: { apiVersion: "telltale.flanksource.com/v1alpha1", kind: "TraceDefinition", metadata: { name: "orders" }, spec: {} },
    }]));
    await waitFor(() => expect(screen.getByTestId("path")).toHaveTextContent("/definitions/orders"));
  });
});

describe("the definition editor", () => {
  it("adds a Prometheus scrape and shows the name it will take", async () => {
    const fetchMock = serveDefinitions({ stored: { checkout: { ...checkoutStored, definition: { ...checkoutStored.definition, spec: { description: "empty" } }, entries: [] } } });
    renderAt("/definitions/checkout");
    fireEvent.click(await screen.findByRole("button", { name: "Prometheus" }));
    fireEvent.click(screen.getByRole("button", { name: "Add Scrape" }));
    await waitFor(() => expect(bodiesOf(fetchMock, "/api/traces/definitions/validate", "POST")).toContainEqual({
      definition: { ...checkoutStored.definition, spec: { description: "empty", collect: { prometheus: { scrape: [{}] } } } },
    }));
    expect(await screen.findByPlaceholderText("checkout-collect-prometheus-scrape")).toBeInTheDocument();
  });

  it("shows a refused save's field error inside the entry it names", async () => {
    const message = "interval \"0s\" must be at least 1s";
    serveDefinitions({
      stored: { checkout: checkoutStored },
      save: () => json({ name: "checkout", errors: [{ instancePath: `${scrapePointer}/interval`, message }] }, 400),
    });
    renderAt("/definitions/checkout");
    fireEvent.change(await screen.findByRole("textbox", { name: "Description" }), { target: { value: "Scrape it again" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    const error = await screen.findByText(message);
    const entryForm = error.closest("[data-json-schema-form]");
    expect(entryForm).toContainElement(screen.getByPlaceholderText("checkout-collect-prometheus-scrape"));
    expect(screen.getByRole("textbox", { name: "Description" })).toHaveValue("Scrape it again");
  });

  it("offers to reload or overwrite when the file changed on disk", async () => {
    let attempt = 0;
    const fetchMock = serveDefinitions({
      stored: { checkout: checkoutStored },
      save: (_name, body) => (++attempt === 1
        ? json({ error: "checkout.yaml changed on disk: version v2, not v1", resourceVersion: "v2" }, 409)
        : json({ ...checkoutStored, resourceVersion: "v3", definition: body.definition })),
    });
    renderAt("/definitions/checkout");
    fireEvent.change(await screen.findByRole("textbox", { name: "Description" }), { target: { value: "Mine" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText("checkout.yaml changed on disk: version v2, not v1")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Reload from disk" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Overwrite with my version" }));
    await waitFor(() => expect(bodiesOf(fetchMock, "/api/traces/definitions/checkout", "PUT").map(body => (body as { resourceVersion: string }).resourceVersion)).toEqual(["v1", "v2"]));
    await waitFor(() => expect(screen.queryByText(/changed on disk/)).not.toBeInTheDocument());
    expect(screen.getByRole("textbox", { name: "Description" })).toHaveValue("Mine");
  });

  it("opens a built-in definition read-only, offering to duplicate it", async () => {
    const fetchMock = serveDefinitions({ stored: { ps: psStored } });
    renderAt("/definitions/ps");
    expect(await screen.findByText(/Built-in definitions are read-only/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Save" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Add / })).not.toBeInTheDocument();
    expect(screen.getByRole("textbox", { name: "Description" })).toBeDisabled();
    fireEvent.click(screen.getByRole("tab", { name: "YAML" }));
    expect(await screen.findByRole("textbox", { name: "Definition YAML" })).toHaveAttribute("readonly");
    fireEvent.click(screen.getByRole("tab", { name: "Form" }));
    fireEvent.click(screen.getByRole("button", { name: "Duplicate to cwd" }));
    await waitFor(() => expect(bodiesOf(fetchMock, "/api/traces/definitions/ps", "PUT")).toEqual([{ layer: "cwd", resourceVersion: "", definition: psStored.definition }]));
    expect(await screen.findByRole("button", { name: "Save" })).toBeInTheDocument();
  });

  it("puts the definition's name, layer, path and actions in the shell slots", async () => {
    serveDefinitions({ stored: { checkout: checkoutStored } });
    renderAt("/definitions/checkout");
    await screen.findByRole("textbox", { name: "Description" });
    expect(inSlot("nav").getByRole("link", { name: "All definitions" })).toHaveAttribute("href", "/definitions");
    expect(inSlot("nav").getByRole("heading", { name: "checkout", level: 1 })).toBeInTheDocument();
    expect(inSlot("actions").getByText("cwd")).toBeInTheDocument();
    expect(inSlot("actions").getByText(checkoutStored.path)).toBeInTheDocument();
    for (const action of ["Start run", "Delete", "Save"]) expect(inSlot("actions").getByRole("button", { name: action })).toBeInTheDocument();
    expect(inBody().queryByRole("heading", { level: 1 })).not.toBeInTheDocument();
  });

  it("deletes the definition only once the confirmation is accepted", async () => {
    const fetchMock = serveDefinitions({ stored: { checkout: checkoutStored } });
    renderAt("/definitions/checkout");
    fireEvent.click(await screen.findByRole("button", { name: "Delete" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent(`This removes ${checkoutStored.path}.`);
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(fetchMock.mock.calls.some(([, init]) => init?.method === "DELETE")).toBe(false);

    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    fireEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(fetchMock.mock.calls.some(([input, init]) => init?.method === "DELETE" && input.startsWith("/api/traces/definitions/checkout?"))).toBe(true));
    await waitFor(() => expect(screen.getByTestId("path")).toHaveTextContent("/definitions"));
  });

  it("picks a stored connection from the store, and still accepts a reference the store does not list", async () => {
    const fetchMock = serveDefinitions({ stored: { checkout: checkoutStored } });
    renderAt("/definitions/checkout");
    const picker = await screen.findByRole("combobox", { name: "Connection 1" });
    expect(picker).toHaveValue("connection://telltale-prometheus");
    fireEvent.change(picker, { target: { value: "connection://new-metrics" } });
    fireEvent.keyDown(picker, { key: "Enter" });
    await waitFor(() => expect(bodiesOf(fetchMock, "/api/traces/definitions/validate", "POST")).toContainEqual({
      definition: { ...checkoutStored.definition, spec: { ...checkoutStored.definition.spec, connections: ["connection://new-metrics"] } },
    }));
  });

  it("round-trips an edit made in the YAML tab", async () => {
    serveDefinitions({ stored: { checkout: checkoutStored } });
    renderAt("/definitions/checkout");
    fireEvent.click(await screen.findByRole("tab", { name: "YAML" }));
    const yaml = (await screen.findByRole("textbox", { name: "Definition YAML" })) as HTMLTextAreaElement;
    expect(yaml).toHaveAttribute("data-path", "checkout.yaml");
    expect(yaml.value).toContain("description: Scrape the checkout service");
    fireEvent.change(yaml, { target: { value: yaml.value.replace("Scrape the checkout service", "Edited as YAML") } });
    fireEvent.click(screen.getByRole("tab", { name: "Form" }));
    expect(screen.getByRole("textbox", { name: "Description" })).toHaveValue("Edited as YAML");
  });

  it("holds invalid YAML without losing the form, until fixed or discarded", async () => {
    serveDefinitions({ stored: { checkout: checkoutStored } });
    renderAt("/definitions/checkout");
    fireEvent.click(await screen.findByRole("tab", { name: "YAML" }));
    fireEvent.change(screen.getByRole("textbox", { name: "Definition YAML" }), { target: { value: "spec: [unclosed" } });
    expect(await screen.findByText("This YAML is not a definition yet")).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent(/must be sufficiently indented/);
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    fireEvent.click(screen.getByRole("tab", { name: "Form" }));
    expect(screen.getByRole("textbox", { name: "Definition YAML" })).toHaveValue("spec: [unclosed");
    fireEvent.click(screen.getByRole("button", { name: "Discard YAML edits" }));
    expect((screen.getByRole("textbox", { name: "Definition YAML" }) as HTMLTextAreaElement).value).toContain("Scrape the checkout service");
    fireEvent.click(screen.getByRole("tab", { name: "Form" }));
    expect(screen.getByRole("textbox", { name: "Description" })).toHaveValue("Scrape the checkout service");
  });

  it("starts the saved definition with execution fields only and opens the run", async () => {
    const fetchMock = serveDefinitions({ stored: { checkout: checkoutStored } });
    renderAt("/definitions/checkout");
    fireEvent.click(await screen.findByRole("button", { name: "Start run" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(await within(dialog).findByRole("textbox", { name: /Command/ }), { target: { value: "./bin/checkout" } });
    fireEvent.change(within(dialog).getByRole("textbox", { name: /Duration/ }), { target: { value: "20s" } });
    expect(within(dialog).queryByRole("textbox", { name: /Traces/ })).not.toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("button", { name: "Start run" }));
    await waitFor(() => expect(bodiesOf(fetchMock, "/api/traces", "POST")).toEqual([{ definition: "checkout", command: "./bin/checkout", duration: "20s" }]));
    await waitFor(() => expect(screen.getByTestId("path")).toHaveTextContent(`/?run=${startedRun.runId}`));
  });

  it("shows a refused start's errors in the dialog", async () => {
    serveDefinitions({ stored: { checkout: checkoutStored }, start: json({ errors: [{ instancePath: "", message: "start prometheus: no endpoint answered" }] }, 400) });
    renderAt("/definitions/checkout");
    fireEvent.click(await screen.findByRole("button", { name: "Start run" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: "Start run" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("start prometheus: no endpoint answered");
  });
});
