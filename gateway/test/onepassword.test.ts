import { randomBytes } from "node:crypto";
import { readFileSync } from "node:fs";
import { Miniflare, Response, type Request } from "miniflare";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

// The built Worker that reads 1Password, in Cloudflare's own runtime. 1Password itself is a stand-in that lets nobody in.

const at = (path: string) => new URL(path, import.meta.url);
const vault = readFileSync(at("../dist/onepassword.js"), "utf8");
const secretKey = "op://gateway/docs/api-key";

/** Shaped like a service account's token, with an account that does not exist. */
const token = `ops_${Buffer.from(JSON.stringify({
  signInAddress: "acme.1password.com",
  userAuth: { method: "SRPg-4096", alg: "PBES2g-HS256", iterations: 650000, salt: randomBytes(16).toString("base64url") },
  email: "gateway@1passwordserviceaccounts.com", srpX: randomBytes(32).toString("hex"),
  muk: { alg: "A256GCM", ext: true, k: randomBytes(32).toString("base64url"), key_ops: ["encrypt", "decrypt"], kty: "oct", kid: "mp" },
  secretKey: "A3-ABCDEF-ABCDEF-ABCDE-ABCDE-ABCDE-ABCDE", throttleSecret: { seed: randomBytes(32).toString("hex"), uuid: "ABCDEFGHIJKLMNOPQRSTUVWXYZ" },
  deviceUuid: "abcdefghijklmnopqrstuvwxyz",
})).toString("base64url")}`;

let miniflare: Miniflare;
let asked: string[];
let answer: () => Response | Promise<Response>;
let logged: string;

beforeEach(() => {
  asked = [];
  logged = "";
});
afterEach(() => miniflare.dispose());

/** `caller` has the binding that a gateway has. */
function start(bindings: Record<string, string>) {
  miniflare = new Miniflare({
    handleRuntimeStdio: (...streams: NodeJS.ReadableStream[]) => streams.forEach((stream) => stream.on("data", (data: Buffer) => (logged += data))),
    workers: [
      {
        name: "caller", modules: true, compatibilityDate: "2026-07-01",
        script: `export default { async fetch(request, env) {
          try { return new Response(await env.ONEPASSWORD.read(await request.text())); } catch (error) { return new Response(error.message, { status: 502 }); }
        } };`,
        serviceBindings: { ONEPASSWORD: { name: "onepassword", entrypoint: "OnePassword" } },
      },
      {
        name: "onepassword", compatibilityDate: "2026-07-01", bindings,
        modules: [
          { type: "ESModule", path: "onepassword.js", contents: vault },
          { type: "CompiledWasm", path: "onepassword.wasm", contents: readFileSync(at("../dist/onepassword.wasm")) },
        ],
        durableObjects: { VAULT: { className: "Vault", useSQLite: true } },
        outboundService: async (request: Request) => {
          asked.push(`${request.method} ${request.url}`);
          return answer();
        },
      },
    ],
  });
}

const read = async (reference: string) => {
  const response = await miniflare.dispatchFetch("https://caller/", { method: "POST", body: reference });
  return [response.status, await response.text()];
};

describe("1Password's own library", () => {
  it("signs in from a Worker with the service account's token", async () => {
    answer = () => Response.json({ errorCode: 102, errorMessage: "no" }, { status: 401 });
    start({ OP_SERVICE_ACCOUNT_TOKEN: token });
    expect(await read(secretKey)).toEqual([502, "1Password did not give it; see the log of the Worker that reads it"]);
    expect(asked).toEqual(["POST https://acme.1password.com/api/v3/auth/start"]);
    // A token that is refused, or an outage, does not use up the account's limits.
    expect((await read("op://gateway/docs/other"))[0]).toBe(502);
    expect(asked).toHaveLength(1);
    expect(logged).toContain("authentication error");
    expect(logged).not.toContain(token);
  });

  it("says what is wrong with a token before it asks anybody", async () => {
    start({ OP_SERVICE_ACCOUNT_TOKEN: "x" });
    expect((await read(secretKey))[0]).toBe(502);
    expect([asked, logged]).toEqual([[], expect.stringContaining("service account token had invalid format")]);
  });

  it("is not for the internet", async () => {
    start({ OP_SERVICE_ACCOUNT_TOKEN: token });
    const worker = (await miniflare.getWorker("onepassword")) as unknown as { fetch(url: string): Promise<Response> };
    expect((await worker.fetch("https://onepassword/")).status).toBe(404);
  });
});
