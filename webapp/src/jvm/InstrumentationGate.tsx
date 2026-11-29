import type { ReactNode } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Button, Loading } from "@flanksource/clicky-ui/components";
import { Callout } from "@flanksource/clicky-ui/data";
import { useJvm, useJvmStatus } from "@flanksource/clicky-ui/jvm";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { attachInstrumentation } from "./api";
import { RetryError } from "./RetryError";
import { useMutationConsent } from "./useMutationConsent";

/**
 * Attaching here is `attachInstrumentation(agent)`, the one named way past the `call()` guard in `api.ts`. The guard covers only
 * operations sent through `call()`: capture runs started through the trace API, the CLI or the arm wizard can attach too (observer
 * captures do, before the agent checks the mutation flag), and nothing here sees them. It sends `jvm.loaders` with
 * `allowMutation: true`, the lightest operation whose handler attaches the agent (a helper JDK process loads it into the running JVM).
 * The flag changes nothing in the agent: the Java dispatcher checks it only for mutating scopes and `jvm.loaders` is read-scoped, and the Go
 * client only refuses catalog-mutating operations sent without it. The protection is this component and the guard: the button is enabled
 * only while `jvm.status` reports `allowMutation: true` and the operator has ticked the consent box.
 */
function AttachInstrumentation({ agent, what }: { agent: string; what: string }) {
  const { keys } = useJvm();
  const queryClient = useQueryClient();
  const consent = useMutationConsent("Allow attaching instrumentation");
  const attach = useMutation({
    mutationFn: () => attachInstrumentation(agent),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: keys.status }),
  });
  return <Callout variant="warning" label={`${what} needs instrumentation`} className="my-0">
    <div className="space-y-2">
      <p>This JVM has no instrumentation attached, and this needs it: asking the JVM for it would attach the agent. Nothing has been asked yet. Attaching launches a helper JDK process that loads the Telltale agent into the running JVM, and affects every application in it.</p>
      {consent.gate}
      <Button type="button" size="sm" variant="outline" disabled={!consent.allowed || attach.isPending} loading={attach.isPending} onClick={() => attach.mutate()}>Attach instrumentation</Button>
      {attach.error && <InlineError title="Could not attach instrumentation" error={attach.error} />}
    </div>
  </Callout>;
}

/** What this JVM reports about its instrumentation and mutation permission, once known; the status read's own loading and failure otherwise. */
export function WithInstrumentation({ children }: { children: (jvm: { attached: boolean; allowMutation: boolean }) => ReactNode }) {
  const status = useJvmStatus();
  if (!status.data) return status.isError ? <RetryError title="Cannot read this JVM's status" query={status} /> : <Loading label="Checking whether instrumentation is attached…" />;
  return <>{children({ attached: status.data.instrumentation === true, allowMutation: status.data.allowMutation })}</>;
}

/** Renders `children` only while this JVM has instrumentation attached; otherwise the state and the gated action that attaches it, and nothing is asked of the JVM. */
export function InstrumentationGate({ agent, what, children }: { agent: string; what: string; children: ReactNode }) {
  return <WithInstrumentation>{({ attached }) => attached ? children : <AttachInstrumentation agent={agent} what={what} />}</WithInstrumentation>;
}
