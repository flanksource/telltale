import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { DensityProvider, ThemeProvider } from "@flanksource/clicky-ui/hooks";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import App from "../App";
import { click, fakeSetup, refusal, renderSetup, setupState, step, type } from "./testServer";

beforeAll(async () => {
  await import("./SetupPage");
}, 30000);
afterEach(() => vi.unstubAllGlobals());

describe("setup that is off", () => {
  it("says how to turn it on", async () => {
    fakeSetup({ state: { enabled: false } });
    renderSetup("/setup");
    expect(await screen.findByText("telltale serve --setup")).toBeInTheDocument();
    expect(screen.getByText(/setup\.enabled/)).toBeInTheDocument();
    expect(screen.queryByLabelText(/One-time code/)).not.toBeInTheDocument();
  });

  it("shows the failure, with a retry, when the server can't be asked", async () => {
    fakeSetup({ answer: () => refusal(500, "the cluster did not answer") });
    renderSetup("/setup");
    expect(await screen.findByRole("alert")).toHaveTextContent("the cluster did not answer");
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
  });
});

describe("signing in to setup", () => {
  it("asks for the one-time code, says where it is, and opens once it is right", async () => {
    const fake = fakeSetup({ state: setupState({ signedIn: false }) });
    renderSetup("/setup");
    const code = await screen.findByLabelText(/One-time code/);
    expect(code).toHaveFocus();
    expect(screen.getByText("kubectl logs -n telltale deploy/<release>-server -c setup")).toBeInTheDocument();

    type(/One-time code/, "wrong");
    click("Continue");
    expect(await screen.findByText("That is not the code.")).toBeInTheDocument();

    type(/One-time code/, " made-code ");
    click("Continue");
    expect(await screen.findByRole("link", { name: "Set up the access broker" })).toBeInTheDocument();
    expect(screen.queryByLabelText(/One-time code/)).not.toBeInTheDocument();
    expect(fake.posted.at(-1)).toEqual({ path: "/api/v1/setup/session", body: { code: "made-code" } });
    expect(window.location.href).not.toContain("made-code");
  });

  it("has a new code printed to the server's log, and never shows one", async () => {
    let asked = 0;
    const fake = fakeSetup({ state: setupState({ signedIn: false }) });
    fake.answer = (_, path) => (path === "/api/v1/setup/code" && ++asked === 2 ? refusal(429, "A code was printed less than a minute ago.") : undefined);
    renderSetup("/setup");
    await screen.findByLabelText(/One-time code/);
    click("Print a new code");
    expect(await screen.findByText(/A new code is in the server's log/)).toBeInTheDocument();
    expect(fake.posted).toEqual([{ path: "/api/v1/setup/code", body: undefined }]);
    click("Print a new code");
    expect(await screen.findByText("A code was printed less than a minute ago.")).toBeInTheDocument();
    expect(screen.queryByText(/A new code is in the server's log/)).not.toBeInTheDocument();
  });

  it("says when the browser did not keep the session", async () => {
    const signedOut = setupState({ signedIn: false });
    fakeSetup({ state: signedOut, answer: (method, path) => (method === "GET" && path === "/api/v1/setup" ? Response.json(signedOut) : undefined) });
    renderSetup("/setup");
    fireEvent.change(await screen.findByLabelText(/One-time code/), { target: { value: "made-code" } });
    click("Continue");
    expect(await screen.findByText(/did not keep the session cookie/)).toBeInTheDocument();
  });

  it("returns to the code after a 401 and keeps the form, secret included, since no plan was made", async () => {
    let expired = true;
    const fake = fakeSetup();
    fake.answer = (_, path) => {
      if (path !== "/api/v1/setup/access/plan" || !expired) return undefined;
      expired = false;
      fake.state = setupState({ signedIn: false });
      return refusal(401, "Sign in to setup again.");
    };
    renderSetup("/setup/access");
    await step("Address of the broker");
    type(/^Address/, "https://access.example.com");
    click("Next");
    await step("How people sign in");
    type(/^Client ID/, "1234.apps.googleusercontent.com");
    type(/^Client secret/, "s3cret");
    type(/Workspace domain/, "example.com");
    click("Next");
    await step("Administrators");
    type(/^Administrators/, "ada@example.com");
    click("Next");
    await step("Route");
    click("Review");

    expect(await screen.findByLabelText(/One-time code/)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Review" })).not.toBeInTheDocument();
    type(/One-time code/, "made-code");
    click("Continue");

    await waitFor(() => expect(screen.queryByLabelText(/One-time code/)).not.toBeInTheDocument());
    click("Review");
    await step("Review and create");
    expect(fake.posted.filter(post => post.path === "/api/v1/setup/access/plan").map(post => (post.body as { signIn: { clientSecret: string } }).signIn.clientSecret)).toEqual(["s3cret", "s3cret"]);
  });
});

describe("the overview", () => {
  it("gives each part its state and one next action", async () => {
    fakeSetup({
      state: setupState({
        access: { installed: true, state: "ready", name: "telltale-access", address: "https://access.example.com" },
        vault: { installed: false, state: "missing" },
      }),
    });
    renderSetup("/setup");
    const access = within(await screen.findByRole("region", { name: "Access broker" }));
    expect(access.getByText("Ready")).toBeInTheDocument();
    expect(access.getByText("telltale access login --broker https://access.example.com")).toBeInTheDocument();
    expect(access.queryByRole("link", { name: /Set up/ })).not.toBeInTheDocument();
    const vault = within(screen.getByRole("region", { name: "Vault" }));
    expect(vault.getByText("Not installed")).toBeInTheDocument();
    expect(vault.getByText(/vault\.enabled/)).toBeInTheDocument();
    expect(vault.queryByRole("link", { name: /Set up/ })).not.toBeInTheDocument();
  });

  it("says what failed, and how to look", async () => {
    fakeSetup({
      state: setupState({
        access: { installed: true, state: "failed", name: "telltale-access", message: "the Secret has no SIGNING_KEY" },
        vault: { installed: true, state: "starting", message: "waiting for the ledger" },
      }),
    });
    renderSetup("/setup");
    const access = within(await screen.findByRole("region", { name: "Access broker" }));
    expect(access.getByText("the Secret has no SIGNING_KEY")).toBeInTheDocument();
    expect(access.getByText("kubectl describe accessbroker -n telltale telltale-access")).toBeInTheDocument();
    const vault = within(screen.getByRole("region", { name: "Vault" }));
    expect(vault.getByText("waiting for the ledger")).toBeInTheDocument();
    expect(vault.getByRole("button", { name: "Check again" })).toBeInTheDocument();
  });

  it("links to each wizard when nothing is set up yet", async () => {
    fakeSetup();
    renderSetup("/setup");
    fireEvent.click(await screen.findByRole("link", { name: "Set up the vault" }));
    expect(screen.getByTestId("path")).toHaveTextContent("/setup/vault");
    expect(await step("Where the vault runs")).toBeInTheDocument();
  });
});

describe("the sidebar entry", () => {
  const renderApp = () => {
    window.history.replaceState(null, "", "/no-such-page");
    return render(<ThemeProvider><DensityProvider><QueryClientProvider client={new QueryClient()}><App /></QueryClientProvider></DensityProvider></ThemeProvider>);
  };
  const sidebar = () => within(document.querySelector<HTMLElement>('[data-slot="app-shell-sidebar"]')!);

  it("shows when the server says that setup is enabled", async () => {
    fakeSetup({ state: setupState({ signedIn: false }) });
    renderApp();
    expect(await sidebar().findByRole("link", { name: "Setup" })).toHaveAttribute("href", "/setup");
  });

  it("is absent when setup is off", async () => {
    fakeSetup({ state: { enabled: false } });
    renderApp();
    await waitFor(() => expect(vi.mocked(fetch)).toHaveBeenCalled());
    expect(sidebar().queryByRole("link", { name: "Setup" })).not.toBeInTheDocument();
  });
});

describe("outside a cluster", () => {
  it("still links to each wizard, which shows what to run", async () => {
    fakeSetup({ state: setupState({ cluster: false, canApply: false, namespace: "", access: { installed: false, state: "missing" }, vault: { installed: false, state: "missing" } }) });
    renderSetup("/setup");
    expect(await screen.findByRole("link", { name: "Set up the access broker" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Set up the vault" })).toBeInTheDocument();
  });
});
