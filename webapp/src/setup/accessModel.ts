import type { AccessPlanRequest, Provider } from "./api";
import { httpsURL, type FieldError } from "./model";

export type AccessStepId = "address" | "signIn" | "administrators" | "route" | "review";

export interface AccessDraft {
  address: string;
  name: string;
  provider: Provider;
  issuer: string;
  clientId: string;
  clientSecret: string;
  domain: string;
  /** Claims that a token of another provider must have. */
  claims: Record<string, string>;
  /** As typed: one email on each line. */
  administrators: string;
  withRoute: boolean;
  gatewayClassName: string;
  annotations: Record<string, string>;
}

export const EMPTY_ACCESS: AccessDraft = {
  address: "", name: "telltale-access", provider: "google", issuer: "", clientId: "", clientSecret: "",
  domain: "", claims: {}, administrators: "", withRoute: false, gatewayClassName: "", annotations: {},
};

export const PROVIDERS: Record<Provider, string> = { google: "Google", oidc: "Other OpenID Connect" };

export const administratorsOf = (draft: AccessDraft) => draft.administrators.split(/[\n,]/).map(line => line.trim()).filter(Boolean);

/** The broker's address as it is known by, without the slash that a URL bar adds. */
export const addressOf = (draft: AccessDraft) => draft.address.trim().replace(/\/$/, "");

export const redirectOf = (draft: AccessDraft) => `${addressOf(draft)}/callback`;

export function accessRequest(draft: AccessDraft): AccessPlanRequest {
  const oidc = draft.provider === "oidc";
  return {
    name: draft.name.trim(),
    address: addressOf(draft),
    signIn: {
      provider: draft.provider,
      issuer: oidc ? draft.issuer.trim() : "",
      clientId: draft.clientId.trim(),
      clientSecret: draft.clientSecret,
      domain: oidc ? "" : draft.domain.trim(),
      organization: "",
      ...(oidc ? { require: draft.claims } : {}),
    },
    administrators: administratorsOf(draft),
    ...(draft.withRoute ? { route: { gatewayClassName: draft.gatewayClassName.trim(), annotations: draft.annotations } } : {}),
  };
}

export function accessStepOf(field: string): AccessStepId | undefined {
  const root = field.split(".")[0];
  if (root === "address" || root === "name") return "address";
  if (root === "signIn") return "signIn";
  if (root === "administrators") return "administrators";
  if (root === "route") return "route";
  return undefined;
}

/**
 * The input that shows the server's refusal of a field, and what it says there.
 * Without an input, the refusal is shown above the step.
 */
export function accessInputOf(field: string, message: string, draft: AccessDraft): { field: string; message: string } | undefined {
  const line = /^administrators\.(\d+)$/.exec(field);
  if (line) return { field: "administrators", message: `Line ${Number(line[1]) + 1}: ${message}` };
  const oidc = draft.provider === "oidc";
  const inputs = ["address", "name", "signIn.provider", "signIn.clientId", "signIn.clientSecret", "administrators", ...(oidc ? ["signIn.issuer", "signIn.require"] : ["signIn.domain"]), ...(draft.withRoute ? ["route.gatewayClassName", "route.annotations"] : [])];
  const at = oidc && field === "signIn.domain" ? "signIn.require" : field;
  return inputs.includes(at) ? { field: at, message } : undefined;
}

/** planned: the plan of this draft is held, so its secret, cleared since, is not missing. */
export function accessErrors(draft: AccessDraft, planned: boolean): FieldError[] {
  const errors: FieldError[] = [];
  const need = (field: string, value: string, message: string) => { if (!value.trim()) errors.push({ field, message }); };
  const address = httpsURL(addressOf(draft));
  if (!address || address.pathname !== "/" || address.search || address.hash) {
    errors.push({ field: "address", message: "Use an https address without a path, such as https://access.example.com." });
  }
  need("name", draft.name, "Name the broker's resource, such as telltale-access.");
  if (draft.provider === "oidc" && !httpsURL(draft.issuer.trim())) errors.push({ field: "signIn.issuer", message: "Enter the provider's https issuer address." });
  need("signIn.clientId", draft.clientId, "Enter the client ID.");
  if (!planned) need("signIn.clientSecret", draft.clientSecret, "Enter the client secret.");
  if (draft.provider === "google") need("signIn.domain", draft.domain, "Enter your domain, so that not every Google account can sign in.");
  if (draft.provider === "oidc" && Object.keys(draft.claims).length === 0) errors.push({ field: "signIn.require", message: "Say whose people can sign in, by a claim that their ID tokens have." });
  return [...errors, ...administratorErrors(draft)];
}

/** What is wrong after the sign-in step. */
function administratorErrors(draft: AccessDraft): FieldError[] {
  const errors: FieldError[] = [];
  const administrators = administratorsOf(draft);
  const wrong = administrators.find(email => !/^[^\s@]+@[^\s@]+$/.test(email));
  if (administrators.length === 0) errors.push({ field: "administrators", message: "Enter at least one email." });
  else if (wrong) errors.push({ field: "administrators", message: `${wrong} is not an email address.` });
  if (draft.withRoute && !draft.gatewayClassName.trim()) errors.push({ field: "route.gatewayClassName", message: "Enter the Gateway class." });
  return errors;
}
