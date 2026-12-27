// Reads secrets from 1Password for telltale's other Workers, with 1Password's own library and a service account.
// It is a Worker of its own, so that no program on the internet holds the service account's token.

import { DurableObject, WorkerEntrypoint } from "cloudflare:workers";
import { createClient } from "@1password/sdk";
import { Keeper } from "./keep";

/** What the other Workers bind as ONEPASSWORD. Nothing on the internet reaches an entrypoint with a name. */
export class OnePassword extends WorkerEntrypoint {
  read(reference) {
    return this.env.VAULT.get(this.env.VAULT.idFromName("vault")).read(reference);
  }
}

/**
 * There is one of these, so that everybody shares one sign-in to 1Password and one memory of values: its limits are
 * for the whole account. Nothing is written to storage, so the values go when Cloudflare stops it.
 */
export class Vault extends DurableObject {
  #client;
  #keeper = new Keeper(
    (reference) => this.#resolve(reference),
    (entry) => console.error(JSON.stringify({ event: "1password", ...entry })),
  );

  async read(reference) {
    try {
      return await this.#keeper.read(reference);
    } catch {
      throw new Error("1Password did not give it; see the log of the Worker that reads it");
    }
  }

  async #resolve(reference) {
    this.#client ??= signIn(this.env.OP_SERVICE_ACCOUNT_TOKEN);
    try {
      return await (await this.#client).secrets.resolve(reference);
    } catch (error) {
      const missing = nothingThere.test(error.message);
      if (!missing) this.#client = undefined;
      throw Object.assign(new Error(error.message), { missing });
    }
  }
}

/** How the library says that a reference is wrong, or its item, section or field gone. */
const nothingThere = /matched the secret reference|secret reference (is not|has invalid|could not be parsed)|invalid character in secret reference|not in an active state|cannot be found within the item/;

/** The token is one of this Worker's own secrets, or in Secrets Store. */
async function signIn(binding) {
  if (!binding) throw new Error("OP_SERVICE_ACCOUNT_TOKEN is not bound");
  const token = typeof binding === "string" ? binding : await binding.get();
  return createClient({ auth: token.trim(), integrationName: "telltale", integrationVersion: "v1" });
}

export default {
  fetch: () => new Response("this Worker is for telltale's other Workers alone", { status: 404 }),
};
