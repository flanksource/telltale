import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within } from "@testing-library/react";
import { DensityProvider, ThemeProvider } from "@flanksource/clicky-ui/hooks";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import App from "./App";

vi.mock("./traces/TracesPage", () => ({ default: () => { throw new Error("the viewer broke"); } }));
vi.mock("./search/CommandSearch", () => ({ CommandSearch: () => { throw new Error("the search broke"); } }));

beforeEach(() => { vi.spyOn(console, "error").mockImplementation(() => {}); });
afterEach(() => { vi.restoreAllMocks(); window.history.replaceState(null, "", "/"); });

const renderApp = (path: string) => {
  window.history.replaceState(null, "", path);
  return render(<ThemeProvider><DensityProvider><QueryClientProvider client={new QueryClient()}><App /></QueryClientProvider></DensityProvider></ThemeProvider>);
};

it("shows the viewer's failure inside the shell, with a heading and the ways out, instead of a blank document", async () => {
  renderApp("/?viewer=1");
  expect(await screen.findByRole("heading", { level: 1, name: "This page could not be shown" })).toBeInTheDocument();
  expect(screen.getByRole("alert")).toHaveTextContent("the viewer broke");
  expect(screen.getByRole("button", { name: "Reload page" })).toBeInTheDocument();
});

it("keeps the page usable when the search throws, naming it with a Retry", async () => {
  renderApp("/no-such-page");
  expect(await screen.findByRole("heading", { level: 1, name: "Page not found" })).toBeInTheDocument();
  const banner = screen.getByRole("banner");
  expect(await within(banner).findByText("Search is unavailable")).toBeInTheDocument();
  expect(within(banner).getByRole("button", { name: "Retry" })).toBeInTheDocument();
});
