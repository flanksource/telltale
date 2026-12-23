// Checks a policy before it is deployed: Cedar's own validator must accept it, and every case must be
// decided as expected by both the gateway's core and Cedar's own engine.

import * as cedar from "@cedar-policy/cedar-wasm/web";
import { type Access, type Answer, type ApiRequest, loadCore } from "./core";

export interface Cases {
  account: string;
  /** Claims by the name cases use for them. */
  jobs: Record<string, Record<string, string>>;
  /** One that no rule can allow, because the gateway does not know it, says so with unknown. */
  cases: ({ name: string; job: string; allow: boolean; unknown?: boolean; body?: unknown } & Omit<ApiRequest, "body">)[];
}

export interface CheckInput {
  core: WebAssembly.Module;
  cedar: WebAssembly.Module;
  schema: string;
  policy: string;
  table: Cases;
}

/** Everything wrong with the policy; empty when it may be deployed. */
export function check({ core: coreModule, cedar: cedarModule, schema, policy, table }: CheckInput): string[] {
  cedar.initSync({ module: cedarModule });
  const problems = validate(schema, policy);
  if (problems.length) return problems;
  if (!table.cases.length) return ["there are no cases, so nothing shows that the policy works"];
  const core = loadCore(coreModule, policy);
  for (const { name, job, allow, unknown = false, method, target, body = null } of table.cases) {
    const claims = table.jobs[job];
    if (!claims) {
      problems.push(`${name}: there is no job ${job}`);
      continue;
    }
    const answer = core.decide(table.account, { method, target, body }, claims);
    const decided = answer.access !== undefined && answer.decision.allow;
    if (decided !== allow) problems.push(`${name}: expected ${verdict(allow)}, got ${verdict(decided)}${why(answer)}`);
    else if (unknown !== (answer.unknown !== undefined)) {
      problems.push(`${name}: ${answer.unknown ? `is not a request the gateway knows, so it tests no rule${why(answer)}` : "the gateway knows this request"}`);
    }
    if (answer.access && official(policy, claims, answer.access) !== decided) {
      problems.push(`${name}: Cedar's own engine disagrees with the gateway, which says ${verdict(decided)}`);
    }
  }
  return problems;
}

function validate(schema: string, policy: string): string[] {
  const result = cedar.validate({ schema, policies: { staticPolicies: policy } });
  if (result.type === "failure") return result.errors.map(({ message }) => message);
  return [...result.validationErrors, ...result.validationWarnings].map(({ policyId, error }) => `${policyId}: ${error.message}`);
}

function official(policy: string, claims: Record<string, string>, access: Access): boolean {
  const { attachments = [], hostnames = [], key } = access;
  const result = cedar.isAuthorized({
    principal: { type: "Job", id: claims.sub },
    action: { type: "Action", id: access.operation },
    resource: access.resource,
    context: { ...claims, attachments, hostnames, ...(key && { key }) },
    policies: { staticPolicies: policy },
    entities: [],
  });
  if (result.type === "failure") throw new Error(result.errors.map(({ message }) => message).join("; "));
  return result.response.decision === "allow";
}

const verdict = (allow: boolean) => (allow ? "allowed" : "refused");

function why({ unknown, access, decision }: Answer): string {
  if (unknown) return ` (${unknown})`;
  return ` (${access?.operation} on ${access?.resource.id}; rules: ${decision.rules?.join(", ") ?? "none"})`;
}
