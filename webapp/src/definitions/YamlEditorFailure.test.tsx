import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { RouterProvider, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import { afterEach, expect, it, vi } from "vitest";
import { AppRoutes } from "../routes";
import { errorCardOf } from "../test/errorCard";
import { SlotHost } from "../top/testSlots";
import { checkoutStored } from "./fixtures";
import { serveDefinitions } from "./testServer";

// The editor chunk fails to load on the first attempt, as a stale chunk hash does after a redeploy, and loads on the second.
const chunk = vi.hoisted(() => ({ loads: 0 }));
vi.mock("monaco-editor/esm/vs/editor/editor.worker.js?worker", () => ({ default: class EditorWorker {} }));
vi.mock("./YamlEditorInput", () => {
  if (chunk.loads++ === 0) throw new Error("Failed to fetch dynamically imported module: /assets/YamlEditorInput-abc123.js");
  return { default: ({ value }: { value: string }) => <textarea aria-label="Definition YAML" readOnly value={value} /> };
});

afterEach(() => vi.unstubAllGlobals());

it("keeps the unsaved draft and the Form tab when the YAML editor chunk cannot load", async () => {
  serveDefinitions({ stored: { checkout: checkoutStored } });
  function Harness() {
    const router = useMemoryRouter("/definitions/checkout");
    return <RouterProvider adapter={router}><SlotHost><AppRoutes /></SlotHost></RouterProvider>;
  }
  render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><Harness /></QueryClientProvider>);
  fireEvent.change(await screen.findByRole("textbox", { name: "Description" }), { target: { value: "Edited before the editor failed" } });

  fireEvent.click(screen.getByRole("tab", { name: "YAML" }));
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("The YAML editor could not be loaded");
  expect(screen.queryByText("This page could not be shown")).not.toBeInTheDocument();

  expect(within(errorCardOf(alert)).getByRole("button", { name: "Retry" })).toBeInTheDocument();
  expect(screen.getByRole("tab", { name: "YAML" })).toBeInTheDocument();

  fireEvent.click(screen.getByRole("tab", { name: "Form" }));
  expect(screen.getByRole("textbox", { name: "Description" })).toHaveValue("Edited before the editor failed");
  expect(screen.getByText("unsaved")).toBeInTheDocument();
});
