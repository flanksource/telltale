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

const run = (text: string, cases: CheckInput["table"]["cases"]) =>
  check({ ...modules, policy: text, table: { account, jobs: { app: { sub: "s", repository_id: "10", ref: "refs/heads/main" } }, cases } });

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
    ["an optional field read unguarded", policy.replace("context has key && ", ""), "key"],
    ["a claim compared with a number", policy.replace('"10"', "10"), "type"],
  ])("refuses %s", (_name, text, mention) => {
    expect(run(text, []).join("\n")).toContain(mention);
  });

  it("reports a case for a job that is not described", () => {
    expect(run(policy, [{ ...upload, job: "other", allow: true }])).toEqual(["upload: there is no job other"]);
  });
});
