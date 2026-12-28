import { useQuery } from "@tanstack/react-query";
import { withBase } from "../base";
import { HttpError } from "../traces/api";

// The setup API of `telltale serve --setup`. A session is an HttpOnly cookie that
// the browser sends by itself; the pages never see it.

const setupAPI = "/api/v1/setup";

export type Part = "access" | "vault";

export interface PartStatus {
  installed: boolean;
  state: "missing" | "starting" | "ready" | "failed";
  /** Only with a session, as are address and message. */
  name?: string;
  address?: string;
  message?: string;
}

export type SetupState =
  | { enabled: false }
  | { enabled: true; signedIn: boolean; cluster: boolean; namespace: string; canApply: boolean; access: PartStatus; vault: PartStatus };

export type Provider = "google" | "oidc";

/** The platforms of a vault, as policy.Trust names them. */
export type VaultLevel = "aws-nitro" | "kubernetes";

export interface AccessPlanRequest {
  name: string;
  address: string;
  signIn: { provider: Provider; issuer: string; clientId: string; clientSecret: string; domain: string; organization: string; require?: Record<string, string> };
  administrators: string[];
  route?: { gatewayClassName: string; annotations: Record<string, string> };
}

export interface VaultPlanRequest {
  /** Decides the next steps of the run. The ledger is made the same way for both. */
  level: VaultLevel;
  organization: string;
  environment: "test" | "production";
  need: number;
  administrators: { name: string; key: string }[];
  ledgerUrl: string;
  /** Encrypts the ledger's seed, which production needs. */
  seedKey?: CloudKey;
}

/** The key service of a cloud. */
export type KeyPlace = "aws-kms" | "gcp-kms";

export interface CloudKey {
  in: KeyPlace;
  keyId: string;
  region?: string;
}

export interface KeyPlanRequest {
  in: KeyPlace;
  /** Whose key it is, as organization/name. */
  name: string;
  for: "signing" | "storage";
  allow: string[];
  region?: string;
  keyRing?: string;
}

export interface Manifest {
  kind: string;
  name: string;
  namespace: string;
  /** With every secret value replaced by the server. */
  yaml: string;
}

export interface Plan {
  id: string;
  steps: string[];
  warnings: string[];
  manifests: Manifest[];
}

export interface RunEvent {
  at: string;
  call: string;
  options: { name: string; value: string }[] | null;
  note: string;
}

export interface Run {
  state: "running" | "done" | "failed";
  error: string;
  events: RunEvent[] | null;
  result?: {
    /** Of an access run: whether the broker runs already. */
    ready?: boolean;
    address: string;
    next: { title: string; command: string }[] | null;
    files: { name: string; text: string }[] | null;
    /** One that was made in a cloud. */
    key?: CloudKey;
  };
}

/** A refusal of the setup API: its status, its words for a person, and the input field that it is about. */
export class SetupError extends HttpError {
  constructor(message: string, status: number, readonly field?: string) {
    super(message, status);
    this.name = "SetupError";
  }
}

export const isStatus = (error: unknown, status: number) => error instanceof SetupError && error.status === status;

async function refusalOf(response: Response, what: string): Promise<SetupError> {
  const text = (await response.text()).trim();
  if (response.headers.get("Content-Type")?.includes("json")) {
    const body = JSON.parse(text) as { error?: unknown; field?: unknown };
    if (typeof body.error === "string") return new SetupError(body.error, response.status, typeof body.field === "string" ? body.field : undefined);
  }
  return new SetupError(`${what} failed (${response.status})${text ? `: ${text}` : ""}`, response.status);
}

async function send(path: string, { method = "GET", body, signal }: { method?: "GET" | "POST"; body?: unknown; signal?: AbortSignal } = {}): Promise<Response> {
  const url = withBase(`${setupAPI}${path}`);
  const response = await fetch(url, {
    method,
    headers: { Accept: "application/json", ...(body === undefined ? {} : { "Content-Type": "application/json" }) },
    ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    ...(signal ? { signal } : {}),
  });
  if (!response.ok) throw await refusalOf(response, `${method} ${url}`);
  return response;
}

const get = async <T,>(path: string, signal?: AbortSignal) => (await (await send(path, { signal })).json()) as T;
const post = async <T,>(path: string, body: unknown) => (await (await send(path, { method: "POST", body })).json()) as T;

export async function fetchSetupState(signal?: AbortSignal): Promise<SetupState> {
  const state = await get<SetupState>("", signal);
  if (typeof state?.enabled !== "boolean") throw new Error(`GET ${withBase(setupAPI)}: the answer has no "enabled"`);
  return state;
}

export const createSession = (code: string) => post<unknown>("/session", { code });
/** Has the server print a new code to its log. It never answers with the code. */
export const printCode = async () => { await send("/code", { method: "POST" }); };
export const planAccess = (body: AccessPlanRequest) => post<Plan>("/access/plan", body);
export const planVault = (body: VaultPlanRequest) => post<Plan>("/vault/plan", body);
export const planKey = (body: KeyPlanRequest) => post<Plan>("/vault/key/plan", body);
export const applyPlan = (id: string) => post<{ run: string }>(`/plans/${encodeURIComponent(id)}/apply`, {});
export const fetchRun = (run: string, signal?: AbortSignal) => get<Run>(`/runs/${encodeURIComponent(run)}`, signal);

export const setupKeys = { state: ["setup", "state"] as const, run: (run: string) => ["setup", "run", run] as const };

/** Whether setup is on, signed in, and what is there. The sidebar and the pages share the answer. */
export function useSetupState(options: { enabled?: boolean } = {}) {
  return useQuery({
    queryKey: setupKeys.state,
    queryFn: ({ signal }) => fetchSetupState(signal),
    retry: false,
    ...options,
    refetchInterval: query => {
      const state = query.state.data;
      return state?.enabled && state.signedIn && (state.access.state === "starting" || state.vault.state === "starting") ? 5_000 : false;
    },
  });
}
