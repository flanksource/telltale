import type { KeyPlace, KeyPlanRequest, VaultLevel, VaultPlanRequest } from "./api";
import { httpsURL, type FieldError } from "./model";

export type VaultStepId = "level" | "organization" | "administrators" | "ledger" | "review";

export const LEVELS: Record<VaultLevel, { title: string; choose: string; proven: string; reach: string }> = {
  "aws-nitro": {
    title: "AWS machine",
    choose: "Use an AWS machine",
    proven: "The machine and the release, signed by AWS hardware, and all of its logs.",
    reach: "Nobody without a change that observers see.",
  },
  kubernetes: {
    title: "Pod in a cluster",
    choose: "Use a pod",
    proven: "The pod's service account, signed by its cluster. Its image, as the cluster reports it.",
    reach: "Whoever administers the cluster, its nodes or its volumes.",
  },
};

export interface Administrator {
  /** Keeps a row's inputs in place when one above it is removed. */
  row: number;
  name: string;
  key: string;
}

export interface VaultDraft {
  level: VaultLevel | "";
  organization: string;
  environment: VaultPlanRequest["environment"] | "";
  administrators: Administrator[];
  need: string;
  ledgerUrl: string;
  keyIn: KeyPlace | "";
  keyId: string;
  keyRegion: string;
}

/** A key to make for the ledger's seed. */
export interface KeyDraft {
  place: KeyPlace;
  organization: string;
  allow: string;
  region: string;
  ring: string;
}

export function keyRequest({ place, organization, allow, region, ring }: KeyDraft): KeyPlanRequest {
  return {
    in: place,
    name: `${organization}/ledger`,
    for: "storage",
    allow: allow.split(",").map(one => one.trim()).filter(Boolean),
    ...(place === "aws-kms" && region.trim() ? { region: region.trim() } : {}),
    ...(place === "gcp-kms" ? { keyRing: ring.trim() } : {}),
  };
}

const quoted = (text: string) => (/^[A-Za-z0-9_@%+=:,./-]+$/.test(text) ? text : `'${text.replaceAll("'", "'\\''")}'`);

/** The same on somebody's own computer, which shows it before it makes anything. */
export function keyCommand(draft: KeyDraft): string {
  const { in: place, name, for: use, allow, region, keyRing } = keyRequest(draft);
  const options = [["in", place], ["name", name], ["for", use], ...allow.map(one => ["allow", one]), ["region", region], ["key-ring", keyRing]];
  return ["telltale vault keys", ...options.flatMap(([option, value]) => (value ? [`--${option} ${quoted(value)}`] : []))].join(" ");
}

export const EMPTY_VAULT: VaultDraft = { level: "", organization: "", environment: "", administrators: [{ row: 0, name: "", key: "" }], need: "1", ledgerUrl: "", keyIn: "", keyId: "", keyRegion: "" };

export function vaultRequest(draft: VaultDraft): VaultPlanRequest {
  if (!draft.environment || !draft.level) throw new Error("a vault plan needs a level and an environment");
  return {
    level: draft.level,
    organization: draft.organization.trim(),
    environment: draft.environment,
    need: Number(draft.need),
    administrators: draft.administrators.map(({ name, key }) => ({ name: name.trim(), key: key.trim() })),
    ledgerUrl: draft.ledgerUrl.trim().replace(/\/$/, ""),
    ...(draft.keyIn ? { seedKey: { in: draft.keyIn, keyId: draft.keyId.trim(), ...(draft.keyIn === "aws-kms" && draft.keyRegion.trim() ? { region: draft.keyRegion.trim() } : {}) } } : {}),
  };
}

export function vaultStepOf(field: string): VaultStepId | undefined {
  const root = field.split(".")[0];
  if (root === "level") return "level";
  if (root === "organization" || root === "environment") return "organization";
  if (root === "administrators" || root === "need") return "administrators";
  if (root === "ledgerUrl" || root === "seedKey") return "ledger";
  return undefined;
}

/** The input that shows the server's refusal of a field; without one it is shown above the step. */
export function vaultInputOf(field: string, message: string, draft: VaultDraft): { field: string; message: string } | undefined {
  const row = /^administrators\.(\d+)\.(name|key)$/.exec(field);
  const shown = row ? Number(row[1]) < draft.administrators.length : ["level", "organization", "environment", "need", "ledgerUrl", "seedKey.in"].includes(field) || (field === "seedKey.keyId" && draft.keyIn !== "");
  return shown ? { field, message } : undefined;
}

export function vaultErrors(draft: VaultDraft): FieldError[] {
  const errors: FieldError[] = [];
  const need = (field: string, value: string, message: string) => { if (!value.trim()) errors.push({ field, message }); };
  need("level", draft.level, "Choose where the vault runs.");
  need("organization", draft.organization, "Name the organization.");
  need("environment", draft.environment, "Choose test or production.");
  draft.administrators.forEach((administrator, index) => {
    need(`administrators.${index}.name`, administrator.name, "Enter their name.");
    need(`administrators.${index}.key`, administrator.key, "Paste their signKey.");
  });
  const signers = Number(draft.need);
  const count = draft.administrators.length;
  if (!Number.isInteger(signers) || signers < 1 || signers > count) {
    errors.push({ field: "need", message: `Enter a number from 1 to ${count}, the number of administrators.` });
  }
  const ledger = draft.ledgerUrl.trim();
  if (ledger && !httpsURL(ledger) && !(draft.environment === "test" && /^http:\/\/[^\s/]+/.test(ledger))) {
    errors.push({ field: "ledgerUrl", message: draft.environment === "test" ? "Enter the ledger's http or https address." : "Enter the ledger's https address." });
  }
  if (draft.keyIn) need("seedKey.keyId", draft.keyId, "Name the key, or make one below.");
  else if (draft.environment === "production") errors.push({ field: "seedKey.in", message: "Choose where the key is that encrypts the seed." });
  return errors;
}
