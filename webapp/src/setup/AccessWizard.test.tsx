import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { choose, click, fakeSetup, refusal, renderSetup, setupState, step, type, type Fake } from "./testServer";

beforeAll(async () => {
  await import("./SetupPage");
}, 30000);
afterEach(() => vi.unstubAllGlobals());

const SECRET = "s3cret-value";

async function fillAddress(address = "https://access.example.com") {
  await step("Address of the broker");
  type(/^Address/, address);
  click("Next");
}

async function fillSignIn() {
  await step("How people sign in");
  type(/^Client ID/, "1234.apps.googleusercontent.com");
  type(/^Client secret/, SECRET);
  type(/Workspace domain/, "example.com");
  click("Next");
}

async function fillAdministrators() {
  await step("Administrators");
  type(/^Administrators/, "ada@example.com\n  grace@example.com \n");
  click("Next");
}

async function toReview() {
  await fillAddress();
  await fillSignIn();
  await fillAdministrators();
  await step("Route");
  click("Review");
  await step("Review and create");
}

const plans = (fake: Fake) => fake.posted.filter(post => post.path === "/api/v1/setup/access/plan").map(post => post.body);

describe("the access broker wizard", () => {
  it("shows only the chosen provider's fields, with the exact redirect address to copy", async () => {
    fakeSetup();
    renderSetup("/setup/access");
    await fillAddress("https://access.example.com/");
    await step("How people sign in");
    expect(screen.getByText("https://access.example.com/callback")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Copy the redirect address" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /Google Cloud console/ })).toHaveAttribute("href", "https://console.cloud.google.com/auth/clients");
    expect(screen.getByLabelText(/Workspace domain/)).toBeInTheDocument();
    expect(screen.getAllByRole("radio").map(radio => radio.textContent)).toEqual(["Google", "Other OpenID Connect"]);
    expect(screen.getByText(/GitHub can't be used/)).toBeInTheDocument();
    expect(screen.queryByLabelText(/^Issuer/)).not.toBeInTheDocument();
    expect(screen.getByLabelText(/^Client secret/)).toHaveAttribute("type", "password");
    expect(screen.getByLabelText(/^Client secret/)).toHaveAttribute("autocomplete", "off");

    choose(/OpenID Connect/);
    expect(screen.getByLabelText(/^Issuer/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Add a claim" })).toBeInTheDocument();
    expect(screen.queryByLabelText(/Workspace domain/)).not.toBeInTheDocument();
  });

  it("sends the claims that another provider's tokens must have, and shows a refusal of them there", async () => {
    let refuse = true;
    const fake = fakeSetup();
    fake.answer = (_, path) => {
      if (path !== "/api/v1/setup/access/plan" || !refuse) return undefined;
      refuse = false;
      return refusal(400, "Say whose people can sign in.", "signIn.domain");
    };
    renderSetup("/setup/access");
    await fillAddress();
    await step("How people sign in");
    choose(/OpenID Connect/);
    type(/^Issuer/, "https://login.example.com");
    type(/^Client ID/, "broker");
    type(/^Client secret/, SECRET);
    click("Next");
    expect(screen.getByText(/by a claim that their ID tokens have/)).toBeInTheDocument();
    click("Add a claim");
    const [claim, value] = screen.getAllByRole("textbox").slice(-2);
    fireEvent.change(claim!, { target: { value: "org_id" } });
    fireEvent.change(value!, { target: { value: "org_123" } });
    click("Next");
    await fillAdministrators();
    await step("Route");
    click("Review");
    await step("How people sign in");
    expect(screen.getByText("Say whose people can sign in.")).toBeInTheDocument();
    click("Next");
    await step("Administrators");
    click("Next");
    await step("Route");
    click("Review");
    await step("Review and create");
    expect((plans(fake).at(-1) as { signIn: unknown }).signIn).toEqual({
      provider: "oidc", issuer: "https://login.example.com", clientId: "broker", clientSecret: SECRET, domain: "", organization: "", require: { org_id: "org_123" },
    });
  });

  it("shows a refusal of one administrator, and one of no input, where the user can read them", async () => {
    let answer = refusal(400, "An administrator is one email address.", "administrators[1]");
    const fake = fakeSetup();
    fake.answer = (_, path) => (path === "/api/v1/setup/access/plan" ? answer : undefined);
    renderSetup("/setup/access");
    await fillAddress();
    await fillSignIn();
    await fillAdministrators();
    await step("Route");
    click("Review");
    await step("Administrators");
    expect(screen.getByText("Line 2: An administrator is one email address.")).toBeInTheDocument();
    expect(screen.getByLabelText(/^Administrators/)).toHaveFocus();

    answer = refusal(400, "spec.signIn: something of the whole.", "signIn");
    click("Next");
    await step("Route");
    click("Review");
    await step("How people sign in");
    expect(screen.getByRole("alert")).toHaveTextContent("spec.signIn: something of the whole.");
  });

  it("does not leave a step with something missing, and focuses it", async () => {
    fakeSetup();
    renderSetup("/setup/access");
    await step("Address of the broker");
    type(/^Address/, "http://access.example.com/broker");
    click("Next");
    expect(screen.getByText("Use an https address without a path, such as https://access.example.com.")).toBeInTheDocument();
    expect(screen.getByLabelText(/^Address/)).toHaveFocus();
    expect(screen.getByLabelText(/^Address/)).toHaveAttribute("aria-invalid", "true");
  });

  it("goes to the field of a server's error and focuses it", async () => {
    const fake = fakeSetup();
    fake.answer = (_, path) => (path === "/api/v1/setup/access/plan" ? refusal(400, "This client ID is not one of Google's.", "signIn.clientId") : undefined);
    renderSetup("/setup/access");
    await fillAddress();
    await fillSignIn();
    await fillAdministrators();
    await step("Route");
    click("Review");
    await step("How people sign in");
    expect(screen.getByText("This client ID is not one of Google's.")).toBeInTheDocument();
    await waitFor(() => expect(screen.getByLabelText(/^Client ID/)).toHaveFocus());
    expect(screen.getByLabelText(/^Client secret/)).toHaveValue(SECRET);
    type(/^Client ID/, "5678.apps.googleusercontent.com");
    expect(screen.queryByText("This client ID is not one of Google's.")).not.toBeInTheDocument();
  });

  it("shows a refusal that names no field where the user is", async () => {
    const fake = fakeSetup();
    fake.answer = (_, path) => (path === "/api/v1/setup/access/plan" ? refusal(409, "A Secret telltale-access exists already.") : undefined);
    renderSetup("/setup/access");
    await fillAddress();
    await fillSignIn();
    await fillAdministrators();
    await step("Route");
    click("Review");
    expect(await screen.findByText("A Secret telltale-access exists already.")).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 2, name: "Route" })).toBeInTheDocument();
  });

  it("keeps what was typed going back and forth, but not the secret once the plan is made", async () => {
    const fake = fakeSetup();
    renderSetup("/setup/access");
    await fillAddress();
    await fillSignIn();
    await fillAdministrators();
    await step("Route");
    fireEvent.click(screen.getByRole("checkbox", { name: /Gateway API/ }));
    type(/Gateway class/, "envoy");
    click("Back");
    expect(screen.getByLabelText(/^Administrators/)).toHaveValue("ada@example.com\n  grace@example.com \n");
    click("Next");
    expect(screen.getByLabelText(/Gateway class/)).toHaveValue("envoy");
    click("Review");
    await step("Review and create");

    click("Back");
    click("Back");
    click("Back");
    await step("How people sign in");
    expect(screen.getByLabelText(/^Client ID/)).toHaveValue("1234.apps.googleusercontent.com");
    expect(screen.getByLabelText(/^Client secret/)).toHaveValue("");
    expect(screen.getByText(/Cleared after the plan was made/)).toBeInTheDocument();
    click("Next");
    await step("Administrators");
    click("Next");
    await step("Route");
    click("Review");
    await step("Review and create");
    expect(plans(fake)).toHaveLength(1);
  });

  it("asks for the secret again after anything else changes", async () => {
    const fake = fakeSetup();
    renderSetup("/setup/access");
    await toReview();
    click("Back");
    click("Back");
    await step("Administrators");
    type(/^Administrators/, "linus@example.com");
    click("Next");
    await step("Route");
    click("Review");
    await step("How people sign in");
    expect(screen.getByText("Enter the client secret.")).toBeInTheDocument();
    type(/^Client secret/, "again");
    click("Next");
    await step("Administrators");
    click("Next");
    await step("Route");
    click("Review");
    await step("Review and create");
    expect(plans(fake)).toHaveLength(2);
  });

  it("sends the secret once and leaves it nowhere in the browser", async () => {
    const fake = fakeSetup();
    const logs = (["log", "info", "warn", "error", "debug"] as const).map(level => vi.spyOn(console, level));
    const { client, container } = renderSetup("/setup/access");
    await toReview();
    expect(plans(fake)).toEqual([{
      name: "telltale-access",
      address: "https://access.example.com",
      signIn: { provider: "google", issuer: "", clientId: "1234.apps.googleusercontent.com", clientSecret: SECRET, domain: "example.com", organization: "" },
      administrators: ["ada@example.com", "grace@example.com"],
    }]);
    const cached = JSON.stringify([client.getQueryCache().getAll().map(query => query.state.data), client.getMutationCache().getAll().map(mutation => mutation.state.variables)]);
    expect(cached).not.toContain(SECRET);
    expect(container.innerHTML).not.toContain(SECRET);
    expect(window.location.href).not.toContain(SECRET);
    expect(JSON.stringify([{ ...window.localStorage }, { ...window.sessionStorage }])).not.toContain(SECRET);
    expect(JSON.stringify(logs.map(log => log.mock.calls))).not.toContain(SECRET);
    logs.forEach(log => log.mockRestore());
  });

  it("shows the plan before anything is made", async () => {
    const fake = fakeSetup();
    renderSetup("/setup/access");
    await toReview();
    expect(screen.getByText("Make a signing key")).toBeInTheDocument();
    expect(screen.getByText(/decides who its administrators are/)).toBeInTheDocument();
    const manifest = screen.getByRole("button", { name: /Secret telltale-access/ });
    expect(screen.queryByText(/SIGNING_KEY/)).not.toBeInTheDocument();
    fireEvent.click(manifest);
    expect(document.body.textContent).toContain("SIGNING_KEY: <hidden>");
    expect(screen.getByRole("button", { name: "Create Secret and AccessBroker" })).toBeEnabled();
    expect(fake.posted.some(post => post.path.endsWith("/apply"))).toBe(false);
  });

  it("follows a run to its end, with each call, commands and files", async () => {
    const event = { at: "2026-12-28T10:00:00Z", call: "Kubernetes create Secret", options: [{ name: "name", value: "telltale-access" }], note: "" };
    const fake = fakeSetup({
      runs: [
        { state: "running", error: "", events: [event] },
        {
          state: "done", error: "",
          events: [event, { ...event, call: "Kubernetes create AccessBroker", note: "Ready" }],
          result: { ready: true, address: "https://access.example.com", next: [{ title: "Sign in", command: "telltale access login --broker https://access.example.com" }], files: [{ name: "broker.yaml", text: "kind: AccessBroker\n" }] },
        },
      ],
    });
    renderSetup("/setup/access");
    await toReview();
    click("Create Secret and AccessBroker");
    expect(await screen.findByRole("heading", { level: 2, name: "Creating the access broker" })).toHaveFocus();
    expect(screen.getByTestId("path")).toHaveTextContent("/setup/access/run-1");
    expect(await screen.findByText("Kubernetes create Secret")).toBeInTheDocument();
    expect(screen.getByRole("log", { name: "Progress" })).toHaveTextContent("name: telltale-access");

    expect(await screen.findByRole("heading", { level: 2, name: "The access broker is ready" })).toBeInTheDocument();
    expect(screen.getByRole("status", { name: "Run state" })).toHaveTextContent("Done");
    expect(screen.getByText("telltale access login --broker https://access.example.com")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Copy: Sign in" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Download/ })).toBeInTheDocument();
    const polls = fake.polls;
    await new Promise(resolve => setTimeout(resolve, 1200));
    expect(fake.polls).toBe(polls);
  }, 10000);

  it("says that a broker that isn't ready yet can't be signed in to, with what it waits for", async () => {
    const next = [{ title: "It waits for this: the pod is pending", command: "kubectl describe accessbroker telltale-access -n telltale" }];
    fakeSetup({ runs: [{ state: "done", error: "", events: [], result: { ready: false, address: "https://access.example.com", next, files: [] } }] });
    renderSetup("/setup/access/run-1");
    expect(await screen.findByRole("heading", { level: 2, name: "The access broker is created, and not ready yet" })).toBeInTheDocument();
    expect(screen.getByText(/Signing in works once it is ready/)).toBeInTheDocument();
    expect(screen.getByText("It waits for this: the pod is pending")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "See its state in setup" })).toBeInTheDocument();
  });

  it("finds a run again by its ID and says why it failed", async () => {
    fakeSetup({ runs: [{ state: "failed", error: "secrets \"telltale-access\" already exists", events: [] }] });
    renderSetup("/setup/access/run-1");
    expect(await screen.findByRole("heading", { level: 2, name: "The access broker was not created" })).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("already exists");
    expect(screen.getByRole("link", { name: "Back to setup" })).toBeInTheDocument();
  });

  it("says when the server no longer knows a run", async () => {
    fakeSetup({ answer: (_, path) => (path.startsWith("/api/v1/setup/runs/") ? refusal(404, "no such run") : undefined) });
    renderSetup("/setup/access/run-9");
    expect(await screen.findByRole("alert")).toHaveTextContent("no such run");
    expect(screen.getByText(/no longer has this run/)).toBeInTheDocument();
  });

  it("offers no button when the server can't apply, and says what to run", async () => {
    fakeSetup({ state: setupState({ cluster: false, canApply: false }) });
    renderSetup("/setup/access");
    await toReview();
    expect(screen.queryByRole("button", { name: /^Create/ })).not.toBeInTheDocument();
    expect(screen.getByText(/isn't running in a Kubernetes cluster/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /AccessBroker telltale-access/ })).toBeInTheDocument();
    const commands = within(screen.getByRole("list", { name: "Commands to use in place" }));
    expect(commands.getByText("telltale access signing-key create --secret-file secrets.enc.yaml --secret-name telltale-access --secret-namespace telltale")).toBeInTheDocument();
    expect(commands.getByText(/telltale access oauth-client create google --redirect https:\/\/access.example.com\/callback/)).toBeInTheDocument();
  });

  it("goes back for a new plan when the server no longer has this one", async () => {
    const fake = fakeSetup();
    fake.answer = (_, path) => (path.endsWith("/apply") ? refusal(404, "no such plan") : undefined);
    renderSetup("/setup/access");
    await toReview();
    click("Create Secret and AccessBroker");
    await step("How people sign in");
    expect(screen.getByText(/no longer has the plan/)).toBeInTheDocument();
    expect(screen.getByLabelText(/^Client ID/)).toHaveValue("1234.apps.googleusercontent.com");
  });

  it("asks for the code after a 401 from apply, and keeps all but the secret for a new plan", async () => {
    const fake = fakeSetup();
    let expired = true;
    fake.answer = (_, path) => {
      if (!path.endsWith("/apply") || !expired) return undefined;
      expired = false;
      fake.state = setupState({ signedIn: false });
      return refusal(401, "Sign in again.");
    };
    renderSetup("/setup/access");
    await toReview();
    click("Create Secret and AccessBroker");
    await screen.findByLabelText(/One-time code/);
    type(/One-time code/, "made-code");
    click("Continue");
    await step("How people sign in");
    await waitFor(() => expect(screen.queryByLabelText(/One-time code/)).not.toBeInTheDocument());
    expect(screen.getByText(/Your session ended, and the plan went with it/)).toBeInTheDocument();
    expect(screen.getByLabelText(/^Client ID/)).toHaveValue("1234.apps.googleusercontent.com");
    expect(screen.getByLabelText(/^Client secret/)).toHaveValue("");
  });

  it("asks for the code after a 401 while polling, and reads the same run after it", async () => {
    const running = { state: "running" as const, error: "", events: [] };
    const fake = fakeSetup({ runs: [running, { state: "done", error: "", events: [], result: { ready: true, address: "", next: [], files: [] } }] });
    let reads = 0;
    fake.answer = (_, path) => {
      if (path !== "/api/v1/setup/runs/run-1" || ++reads !== 2) return undefined;
      fake.state = setupState({ signedIn: false });
      return refusal(401, "Sign in again.");
    };
    renderSetup("/setup/access/run-1");
    expect(await screen.findByLabelText(/One-time code/)).toBeInTheDocument();
    const atExpiry = reads;
    await new Promise(resolve => setTimeout(resolve, 1200));
    expect(reads).toBe(atExpiry);
    type(/One-time code/, "made-code");
    click("Continue");
    expect(await screen.findByRole("heading", { level: 2, name: "The access broker is ready" })).toBeInTheDocument();
  }, 15000);

  it("stops polling when the page is left", async () => {
    const fake = fakeSetup({ runs: [{ state: "running", error: "", events: [] }] });
    renderSetup("/setup/access/run-1");
    await waitFor(() => expect(fake.polls).toBeGreaterThanOrEqual(2), { timeout: 4000 });
    fireEvent.click(screen.getByRole("link", { name: "Setup" }));
    expect(screen.getByTestId("path").textContent).toBe("/setup");
    const atLeaving = fake.polls;
    await new Promise(resolve => setTimeout(resolve, 2200));
    expect(fake.polls).toBe(atLeaving);
  }, 15000);

  it("says why an apply was refused", async () => {
    const fake = fakeSetup();
    fake.answer = (_, path) => (path.endsWith("/apply") ? refusal(409, "The server may not create secrets.") : undefined);
    renderSetup("/setup/access");
    await toReview();
    click("Create Secret and AccessBroker");
    expect(await screen.findByText("The server may not create secrets.")).toBeInTheDocument();
  });
});
