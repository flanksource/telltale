import { useMemo, type ReactNode } from "react";
import { DetailEmptyState, Loading } from "@flanksource/clicky-ui/components";
import { useQueryClient } from "@tanstack/react-query";
import { JvmDiagnosticsWorkspace, JvmProvider, jvmKeys, summarisePatches, useJvmPatches, useJvmStatus } from "@flanksource/clicky-ui/jvm";
import { useRouter } from "@flanksource/clicky-ui/rpc";
import { agentJvmClient } from "./client";
import { jvmHref } from "./diagnostics";
import { JvmChrome, PatchCallout } from "./JvmChrome";
import { RetryError } from "./RetryError";
import { DEFAULT_JVM_SECTION, isJvmSection } from "./section-list";
import { jvmDiagnosticsSections } from "./sections";

const STATUS_FRESH_MS = 5_000;

function JvmDiagnostics({ agent, section }: { agent: string; section: string }) {
  const { navigate, renderLink } = useRouter();
  const status = useJvmStatus();
  const patches = useJvmPatches();
  const header = <PatchCallout agent={agent} />;
  let body: ReactNode;
  if (!status.data) {
    // The surfaces mount status observers; mounting them on an errored status query refetches it, which would flip this page between error and workspace.
    body = status.isError ? <RetryError title="Cannot read this JVM's status" query={status} /> : <Loading label="Checking runtime capabilities…" />;
  } else if (!isJvmSection(section)) {
    body = <div className="space-y-3">{header}<DetailEmptyState label={`There is no JVM diagnostics tab named ${section}.`} description={renderLink({ to: jvmHref(agent, DEFAULT_JVM_SECTION, {}), className: "underline underline-offset-4", children: "Open the dashboard" })} /></div>;
  } else {
    body = <JvmDiagnosticsWorkspace header={header} active={section} sections={jvmDiagnosticsSections({ agent, patched: patches.data && summarisePatches(patches.data).patched })}
      onActiveChange={slug => { if (!isJvmSection(slug)) throw new Error(`Unknown JVM section ${slug}`); if (slug !== section) navigate(jvmHref(agent, slug, {})); }} />;
  }
  return <>
    <JvmChrome agent={agent} section={isJvmSection(section) ? section : DEFAULT_JVM_SECTION} />
    {body}
  </>;
}

/** `/jvm/:agent/<section>`: one JVM's diagnostics on the shared clicky-ui surfaces, through the agent's operation protocol. */
export default function JvmPage({ agent, section = DEFAULT_JVM_SECTION }: { agent: string; section?: string }) {
  const client = useMemo(() => agentJvmClient(agent), [agent]);
  const queryClient = useQueryClient();
  // The status bar, the patch callout and the surfaces each observe the one status query; a status read in the last
  // few seconds serves a surface that mounts, so the agent is asked once per poll, not once per observer.
  useMemo(() => queryClient.setQueryDefaults(jvmKeys(agent).status, { staleTime: STATUS_FRESH_MS }), [queryClient, agent]);
  return <JvmProvider client={client} scope={agent}><JvmDiagnostics agent={agent} section={section} /></JvmProvider>;
}
