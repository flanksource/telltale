import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { RouterProvider, useMemoryRouter, useRouter } from "@flanksource/clicky-ui/rpc";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { reloadPage } from "./reload";
import { AppRoutes, PageBoundary } from "./routes";

vi.mock("./reload", () => ({ reloadPage: vi.fn() }));

beforeEach(() => { vi.spyOn(console, "error").mockImplementation(() => {}); });
afterEach(() => { vi.restoreAllMocks(); vi.unstubAllGlobals(); window.history.replaceState(null, "", "/"); });

/** Throws on the paths it is told are broken, as a page whose chunk or data is bad does. */
function Flaky({ broken }: { broken: string[] }) {
  const { pathname } = useRouter();
  if (broken.includes(pathname)) throw new Error(`cannot render ${pathname}`);
  return <p>fine at {pathname}</p>;
}

function Navigate({ to }: { to: string }) {
  const { navigate } = useRouter();
  return <button type="button" onClick={() => navigate(to)}>go {to}</button>;
}

function renderBoundary(path: string, children: ReactNode) {
  function Harness() {
    const router = useMemoryRouter(path);
    return <RouterProvider adapter={router}><PageBoundary>{children}</PageBoundary><Navigate to="/fine" /></RouterProvider>;
  }
  return render(<Harness />);
}

describe("the failure view", () => {
  it("has a real heading that holds focus when it appears", async () => {
    renderBoundary("/broken", <Flaky broken={["/broken"]} />);
    const heading = await screen.findByRole("heading", { level: 1, name: "This page could not be shown" });
    await waitFor(() => expect(document.activeElement).toBe(heading));
    expect(screen.getByRole("alert")).toHaveTextContent("cannot render /broken");
  });

  it("always offers Reload page, which reloads the document, because a rejected page chunk rethrows on every reset", async () => {
    renderBoundary("/broken", <Flaky broken={["/broken"]} />);
    fireEvent.click(await screen.findByRole("button", { name: "Reload page" }));
    expect(reloadPage).toHaveBeenCalledTimes(1);
  });

  it("does not offer a link back to the overview when it is the overview that failed, which would do nothing", async () => {
    renderBoundary("/", <Flaky broken={["/"]} />);
    await screen.findByRole("button", { name: "Reload page" });
    expect(screen.queryByRole("link", { name: "Back to the overview" })).toBeNull();
  });

  it("offers the way back to the overview from any other page", async () => {
    renderBoundary("/broken", <Flaky broken={["/broken"]} />);
    expect(await screen.findByRole("link", { name: "Back to the overview" })).toHaveAttribute("href", "/");
  });

  it("clears when the route moves to another path the page can show", async () => {
    renderBoundary("/broken", <Flaky broken={["/broken"]} />);
    await screen.findByRole("alert");
    fireEvent.click(screen.getByRole("button", { name: "go /fine" }));
    expect(await screen.findByText("fine at /fine")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).toBeNull();
  });
});

describe("the not-found view", () => {
  function renderApp(path: string) {
    function Harness() {
      const router = useMemoryRouter(path);
      return <RouterProvider adapter={router}><AppRoutes /></RouterProvider>;
    }
    return render(<QueryClientProvider client={new QueryClient()}><Harness /></QueryClientProvider>);
  }

  it("has a real heading that holds focus when it appears", async () => {
    renderApp("/no-such-page");
    const heading = await screen.findByRole("heading", { level: 1, name: "Page not found" });
    await waitFor(() => expect(document.activeElement).toBe(heading));
    expect(screen.getByText("No page at /no-such-page.")).toBeInTheDocument();
  });
});
