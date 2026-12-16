import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { DeployAgentDialog } from "./DeployAgentDialog";

const CURRENT = "dev-cluster";
const PICKED = "staging-cluster";

afterEach(() => vi.unstubAllGlobals());

function serve() {
  const fetchMock = vi.fn((url: string) => {
    const json = (body: unknown) => Promise.resolve(new Response(JSON.stringify(body), { headers: { "Content-Type": "application/json" } }));
    if (url.startsWith("/api/v1/connections/contexts")) return json({ currentContext: CURRENT, contexts: [CURRENT, PICKED] });
    if (url.startsWith("/api/v1/connections/namespaces")) return json(["shop"]);
    return json([]);
  });
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

const urls = (fetchMock: ReturnType<typeof serve>, prefix: string) => fetchMock.mock.calls.map(call => call[0]).filter(url => url.startsWith(prefix));

function renderKubernetes() {
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <DeployAgentDialog open onClose={() => undefined} onDeployed={() => undefined} />
    </QueryClientProvider>,
  );
  fireEvent.click(screen.getByRole("radio", { name: "Kubernetes pods" }));
}

describe("deploying into Kubernetes pods", () => {
  it("starts on the kubeconfig's current context and lists namespaces from the context picked at the top", async () => {
    const fetchMock = serve();
    renderKubernetes();
    const cluster = await screen.findByRole("button", { name: new RegExp(CURRENT) });
    await waitFor(() => expect(urls(fetchMock, "/api/v1/connections/namespaces")).toEqual(["/api/v1/connections/namespaces"]));

    fireEvent.click(cluster);
    const contextPicker = await screen.findByRole("combobox", { name: "Kubecontext" });
    fireEvent.focus(contextPicker);
    fireEvent.change(contextPicker, { target: { value: PICKED } });
    fireEvent.mouseDown(await within(document.getElementById(contextPicker.getAttribute("aria-controls")!)!).findByRole("option", { name: PICKED }));

    await waitFor(() => expect(urls(fetchMock, "/api/v1/connections/namespaces").at(-1)).toBe(`/api/v1/connections/namespaces?kubecontext=${PICKED}`));
  });
});
