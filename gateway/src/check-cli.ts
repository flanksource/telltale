// node check.js <policy.cedar> <cases.json>

import { readFileSync } from "node:fs";
import { check } from "./check";

const [policy, cases] = process.argv.slice(2);
if (!policy || !cases) {
  console.error("usage: node check.js <policy.cedar> <cases.json>");
  process.exit(2);
}
const beside = (name: string) => readFileSync(new URL(name, import.meta.url));
const table = JSON.parse(readFileSync(cases, "utf8"));
const problems = check({
  core: new WebAssembly.Module(beside("core.wasm")),
  cedar: new WebAssembly.Module(beside("cedar.wasm")),
  schema: beside("gateway.cedarschema").toString(),
  policy: readFileSync(policy, "utf8"),
  table,
});
for (const problem of problems) console.error(`✗ ${problem}`);
if (problems.length) process.exit(1);
console.log(`✓ ${policy}: valid, and ${table.cases.length} requests are decided as expected by both engines`);
