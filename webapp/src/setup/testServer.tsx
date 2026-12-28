import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { RouterProvider, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import { vi } from "vitest";
import { AppRoutes } from "../routes";
import type { Plan, Run, SetupState } from "./api";

/** A fake of the setup API: the shapes and statuses of the contract, with what was posted kept for the test. */
export interface Fake {
  state: SetupState;
  code: string;
  /** Answers one request before the fake does, such as a refusal. */
  answer: (method: string, path: string) => Response | undefined;
  plan: Plan;
  /** What each poll of a run answers, the last one again after the list ends. */
  runs: Run[];
  posted: { path: string; body: unknown }[];
  polls: number;
}

export const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });
export const refusal = (status: number, error: string, field?: string) => json({ error, ...(field ? { field } : {}) }, status);

export const ACCESS_PLAN: Plan = {
  id: "plan-1",
  steps: ["Make a signing key", "Create the Secret telltale-access", "Create the AccessBroker telltale-access"],
  warnings: ["Whoever can change the AccessBroker decides who its administrators are."],
  manifests: [
    { kind: "Secret", name: "telltale-access", namespace: "telltale", yaml: "kind: Secret\nstringData:\n  SIGNING_KEY: <hidden>\n" },
    { kind: "AccessBroker", name: "telltale-access", namespace: "telltale", yaml: "kind: AccessBroker\nspec:\n  address: https://access.example.com\n" },
  ],
};

export const VAULT_PLAN: Plan = {
  id: "plan-2",
  steps: ["Make the ledger's seed", "Create the ConfigMap telltale-vault-setup"],
  warnings: [],
  manifests: [
    { kind: "ConfigMap", name: "telltale-vault-setup", namespace: "telltale", yaml: "kind: ConfigMap\n" },
    { kind: "Secret", name: "telltale-vault-seed", namespace: "telltale", yaml: "kind: Secret\nstringData:\n  ledger.seed: <hidden>\n" },
  ],
};

export function setupState(overrides: Partial<SetupState> = {}): SetupState {
  return {
    enabled: true,
    signedIn: true,
    cluster: true,
    namespace: "telltale",
    canApply: true,
    access: { installed: true, state: "missing" },
    vault: { installed: true, state: "missing" },
    ...overrides,
  };
}

export function fakeSetup(overrides: Partial<Fake> = {}): Fake {
  const fake: Fake = {
    state: setupState(),
    code: "made-code",
    answer: () => undefined,
    plan: ACCESS_PLAN,
    runs: [{ state: "done", error: "", events: [], result: { address: "", next: [], files: [] } }],
    posted: [],
    polls: 0,
    ...overrides,
  };
  vi.stubGlobal("fetch", vi.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const { pathname } = new URL(String(input), window.location.origin);
    const method = init?.method ?? "GET";
    const body = init?.body === undefined ? undefined : (JSON.parse(String(init.body)) as unknown);
    if (method === "POST") fake.posted.push({ path: pathname, body });
    const own = fake.answer(method, pathname);
    if (own) return own;
    if (pathname === "/api/v1/setup") return json(fake.state);
    if (pathname === "/api/v1/setup/code") return new Response(null, { status: 204 });
    if (pathname === "/api/v1/setup/session") {
      if ((body as { code: string }).code !== fake.code) return refusal(401, "That is not the code.", "code");
      fake.state = { ...(fake.state as Extract<SetupState, { enabled: true }>), signedIn: true };
      return json({});
    }
    if (pathname === "/api/v1/setup/access/plan" || pathname === "/api/v1/setup/vault/plan" || pathname === "/api/v1/setup/vault/key/plan") return json(fake.plan);
    if (pathname === `/api/v1/setup/plans/${fake.plan.id}/apply`) return json({ run: "run-1" }, 202);
    if (pathname === "/api/v1/setup/runs/run-1") return json(fake.runs[Math.min(fake.polls++, fake.runs.length - 1)]);
    return new Response(`unexpected ${method} ${pathname}`, { status: 404 });
  }));
  return fake;
}

export function renderSetup(path: string) {
  function Harness() {
    const router = useMemoryRouter(path);
    return <RouterProvider adapter={router}><output data-testid="path">{router.pathname}</output><AppRoutes /></RouterProvider>;
  }
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return { client, ...render(<QueryClientProvider client={client}><Harness /></QueryClientProvider>) };
}

export const type = (label: RegExp, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
export const click = (name: RegExp | string) => fireEvent.click(screen.getByRole("button", { name }));
export const choose = (name: RegExp) => fireEvent.click(screen.getByRole("radio", { name }));
/** The wizard's heading of a step, waited for. */
export const step = (name: string) => screen.findByRole("heading", { level: 2, name });
