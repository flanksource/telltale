import { Loading } from "@flanksource/clicky-ui/components";
import { Badge, Callout } from "@flanksource/clicky-ui/data";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import type { Hook } from "./api";
import type { useRulesStatus } from "./useRules";

export function StateBadge({ state }: { state: string }) {
  const status = ["failed", "breached", "error"].includes(state) ? "error" : ["pending", "recovering", "unknown"].includes(state) ? "warning" : ["succeeded", "closed", "clear"].includes(state) ? "success" : "info";
  return <Badge variant="status" status={status}>{state}</Badge>;
}
export function HookLabel({ hook }: { hook: Hook }) {
  return <span>{hook.type === "renice" ? `renice → ${hook.nice}` : hook.type === "signal" ? hook.signal : hook.type === "session-interrupt" ? `${hook.via} interrupt${hook.key ? ` · ${hook.key}` : ""}` : hook.command?.join(" ")}</span>;
}
export function RulesStatus({ query }: { query: ReturnType<typeof useRulesStatus> }) {
  if (query.error && !query.data) return <InlineError title="Could not read the rule status" error={query.error} onRetry={() => void query.refetch()} retrying={query.isFetching} />;
  const status = query.data;
  if (!status) return <Loading label="Reading monitoring status…" />;
  if (!status.enabled) return <Callout variant="note" label="Rules disabled">Start Telltale with <code>serve --rules &lt;file&gt;</code> to observe resource rules. Add <code>--enforce-rules</code> to execute configured hooks.</Callout>;
  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center gap-3 text-sm">
        <Badge variant="status" status={status.enforcing ? "warning" : "info"}>{status.enforcing ? "Enforcing" : "Observation only"}</Badge>
        <span>Active incidents: {status.incidents.filter(incident => incident.state !== "closed").length}</span>
        <time aria-label="Latest rule sample" dateTime={status.sampledAt} className="text-muted-foreground">{status.sampledAt?.startsWith("0001") ? "Waiting for first sample" : `Sampled ${new Date(status.sampledAt).toLocaleTimeString()}`}</time>
      </div>
      <p className="text-xs text-muted-foreground">Refresh controls update this view. Background rule evaluation continues while refresh is paused.</p>
      {status.error && <InlineError title="Rule evaluation failed" error={status.error} />}
    </div>
  );
}
