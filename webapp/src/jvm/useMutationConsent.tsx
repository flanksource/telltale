import { useState, type ReactNode } from "react";
import { MutationGate, mutationAllowed, useJvmStatus } from "@flanksource/clicky-ui/jvm";

/**
 * The operator's opt-in to one surface's writes. `allowed` is true only while the agent reports
 * `allowMutation: true` and the operator has ticked `gate`; send nothing that changes the JVM otherwise.
 */
export function useMutationConsent(label: string): { allowed: boolean; gate: ReactNode } {
  const status = useJvmStatus();
  const [consent, setConsent] = useState(false);
  const state = { runtime: status.data?.allowMutation, permitted: true, consent, requireConsent: true };
  return { allowed: mutationAllowed(state), gate: <MutationGate {...state} label={label} onConsentChange={setConsent} /> };
}
