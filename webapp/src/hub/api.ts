import type { Person } from "./door";

export type Environment = "test" | "production";

export interface PageSettings {
  publishableKey: string;
  production: boolean;
  app?: App;
}

/** Where an iPhone gets the app: a file that only registered iPhones take, TestFlight or both. */
export interface App {
  url?: string;
  version?: string;
  testFlight?: string;
}

export interface Vault {
  organization: string;
  environment: Environment;
  /** Reserved is a name with a code, claimed is once a phone has the code, and begun once the vault runs. */
  state: "reserved" | "claimed" | "begun" | "confirmed";
  genesis?: string;
  /** Two words and a number, which the phone shows too. */
  mark?: string;
  at: string;
}

export interface Code {
  link: string;
  /** How long it works from now on. */
  seconds: number;
}

/** What the hub refused, for whoever uses the page to read. The status is 0 if it can't be reached. */
export class HubError extends Error {
  constructor(readonly status: number, message: string) {
    super(message);
  }
}

const sentence = (text: string) => `${text.charAt(0).toUpperCase()}${text.slice(1)}${/[.!?]$/.test(text) ? "" : "."}`;

async function ask<T>(path: string, { token, body }: { token?: string; body?: unknown } = {}): Promise<T> {
  let response: Response;
  try {
    response = await fetch(`/v1/account${path}`, {
      method: body === undefined ? "GET" : "POST",
      // The token is all that counts, and a cookie of Clerk's has no business here.
      credentials: "omit",
      headers: { ...(token ? { Authorization: `Bearer ${token}` } : {}), ...(body === undefined ? {} : { "Content-Type": "application/json" }) },
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    });
  } catch {
    throw new HubError(0, "The hub can't be reached. Check your connection.");
  }
  const answer: unknown = await response.json().catch(() => undefined);
  if (response.ok && answer !== undefined) return answer as T;
  const error = (answer as { error?: unknown } | undefined)?.error;
  throw new HubError(response.status, typeof error === "string" ? sentence(error) : `The hub doesn't answer as it should (${response.status}).`);
}

export const pageSettings = () => ask<PageSettings>("");

/** What somebody who is signed in can ask of the hub. */
export function accountOf(person: Person) {
  const signed = async <T>(path: string, body?: unknown) => {
    const token = await person.token().catch(() => {
      throw new HubError(0, "Clerk, which signs you in, can't be reached. Check your connection.");
    });
    return ask<T>(path, { token, body });
  };
  return {
    vaults: () => signed<Vault[]>("/vaults"),
    code: (name: { organization: string; environment: Environment }) => signed<Code>("/codes", name),
    confirm: (genesis: string) => signed<unknown>("/confirm", { genesis }),
    discard: (genesis: string) => signed<unknown>("/discard", { genesis }),
  };
}

export type Account = ReturnType<typeof accountOf>;
