import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { beforeAll, describe, expect, it } from "vitest";
import { type CheckInput, check } from "../src/check";

const policy = `
@id("app-files")
permit (principal, action == Action::"r2:put", resource == Bucket::"files")
when { context.repository_id == "10" && context.ref == "refs/heads/main" && context has key && context.key like "releases/*" };
`;
const account = "0123456789abcdef0123456789abcdef";
const upload = { method: "PUT", target: `/client/v4/accounts/${account}/r2/buckets/files/objects/releases/a`, job: "app", name: "upload" };
let modules: Pick<CheckInput, "core" | "cedar" | "schema">;

beforeAll(() => {
  const compile = (path: string | URL) => new WebAssembly.Module(readFileSync(path));
  modules = {
    core: compile(new URL("../dist/core.wasm", import.meta.url)),
    cedar: compile(createRequire(import.meta.url).resolve("@cedar-policy/cedar-wasm/web/cedar_wasm_bg.wasm")),
    schema: readFileSync(new URL("../src/gateway.cedarschema", import.meta.url), "utf8"),
  };
});

const run = (text: string, cases: CheckInput["table"]["cases"], databases?: Record<string, string>) =>
  check({ ...modules, policy: text, table: { account, databases, jobs: { app: { sub: "s", repository_id: "10", ref: "refs/heads/main" } }, cases } });

describe("check", () => {
  it("accepts a valid policy that decides every case as expected", () => {
    expect(
      run(policy, [
        { ...upload, allow: true },
        { ...upload, name: "another folder", target: upload.target.replace("releases", "private"), allow: false },
        { ...upload, name: "unknown", target: "/client/v4/user", method: "GET", allow: false, unknown: true },
      ]),
    ).toEqual([]);
  });

  it("does not take a mistyped request for a refused one", () => {
    expect(run(policy, [{ ...upload, name: "typo", target: upload.target.replace("objects", "object"), allow: false }])[0]).toContain(
      "typo: is not a request the gateway knows, so it tests no rule",
    );
    expect(run(policy, [{ ...upload, target: upload.target.replace("releases", "private"), allow: false, unknown: true }])).toEqual([
      "upload: the gateway knows this request",
    ]);
  });

  it("decides on Cloudflare's permissions, names of databases and what a request says, as Cedar does", () => {
    const text = `
@id("database")
permit (principal, action in Action::"d1:write", resource in D1DatabaseName::"shop");
@id("app")
permit (principal, action in [Action::"worker:upload", Action::"workers:scripts:secrets:put"], resource == Worker::"app")
when {
  ["d1:shop"].containsAll(context.attachments_by_name) &&
  (["bindings"].containsAll(context.fields) || (context.body.hasTag("name") && context.body.getTag("name") == "KEY"))
};`;
    const api = `/client/v4/accounts/${account}`;
    const [shop, billing] = ["8dd73741-d5a8-491d-b9ab-7dd272b89cb8", "0dd73741-d5a8-491d-b9ab-7dd272b89cb8"];
    const one = (name: string, allow: boolean, method: string, target: string, body?: unknown) => ({ name, allow, method, target: api + target, body, job: "app" });
    const version = (id: string) => ({ bindings: [{ name: "DB", type: "d1", id }] });
    expect(
      run(
        text,
        [
          one("creates it", true, "POST", "/d1/database", { name: "shop" }),
          one("creates another", false, "POST", "/d1/database", { name: "billing" }),
          one("queries it", true, "POST", `/d1/database/${shop}/query`, { sql: "SELECT 1" }),
          one("queries another", false, "POST", `/d1/database/${billing}/query`, { sql: "SELECT 1" }),
          one("attaches it", true, "POST", "/workers/scripts/app/versions", version(shop)),
          one("attaches another", false, "POST", "/workers/scripts/app/versions", version(billing)),
          one("sets the secret", true, "PUT", "/workers/scripts/app/secrets", { name: "KEY", text: "x", type: "secret_text" }),
          one("sets another", false, "PUT", "/workers/scripts/app/secrets", { name: "OTHER", text: "x", type: "secret_text" }),
        ],
        { [shop]: "shop", [billing]: "billing" },
      ),
    ).toEqual([]);
  });

  it("refuses a rule that permits every action", () => {
    expect(() => run('@id("all") permit (principal, action, resource);', [{ ...upload, allow: true }])).toThrow("permits every action");
  });

  it("needs cases", () => {
    expect(run(policy, [])).toEqual(["there are no cases, so nothing shows that the policy works"]);
  });

  it("reports a case that is decided differently", () => {
    expect(run(policy, [{ ...upload, allow: false }])).toEqual([
      "upload: expected refused, got allowed (r2:put on files; rules: app-files)",
    ]);
  });

  it.each([
    ["a misspelled claim", policy.replace("context.ref ", "context.reff "), "reff"],
    ["an unknown action", policy.replace("r2:put", "r2:putt"), "r2:putt"],
    ["an unknown permission", '@id("a") permit (principal, action in Action::"d1:wirte", resource);', "d1:wirte"],
    ["a database's name in place of its ID", '@id("a") permit (principal, action in Action::"d1:write", resource == D1DatabaseName::"shop");', "impossible"],
    ["an optional field read unguarded", policy.replace("context has key && ", ""), "key"],
    ["a claim compared with a number", policy.replace('"10"', "10"), "type"],
  ])("refuses %s", (_name, text, mention) => {
    expect(run(text, []).join("\n")).toContain(mention);
  });

  it("reports a case for a job that is not described", () => {
    expect(run(policy, [{ ...upload, job: "other", allow: true }])).toEqual(["upload: there is no job other"]);
  });
});
