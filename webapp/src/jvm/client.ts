import { jvmOperationClient, type JvmDiagnosticsClient } from "@flanksource/clicky-ui/jvm";
import { call } from "./api";

/** The shared client over this agent's operations. Every call goes through `call`, which refuses the ones that would attach instrumentation to a JVM that has none. */
export function agentJvmClient(agent: string): JvmDiagnosticsClient {
  return jvmOperationClient((operation, params, { allowMutation, signal }) => call(agent, operation, params, { allowMutation, signal }));
}
