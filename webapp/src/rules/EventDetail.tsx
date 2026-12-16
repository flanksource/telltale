import { Section } from "@flanksource/clicky-ui/components";
import { Callout, CodeBlock, JsonView } from "@flanksource/clicky-ui/data";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import type { RuleEvent } from "./api";
import { HookLabel } from "./RuleStatus";
import { TargetsView } from "./TargetsView";

export function EventDetail({ event }: { event: RuleEvent }) {
  const { decision, result } = event;
  const targetErrors = result?.targets?.filter(target => target.error) ?? [];
  return <div className="space-y-3 p-3">
    {decision && <Section title="Decision" collapsible={false} summary={<HookLabel hook={decision.hook} />}><TargetsView targets={decision.targets} /></Section>}
    {result && <Section title="Result" collapsible={false} summary={result.exitCode !== undefined ? `exit code ${result.exitCode}` : undefined}>
      <div className="space-y-2">
        {result.coalesced && <Callout variant="note" label="Coalesced">Coalesced with an identical action from the same sample.</Callout>}
        {result.error && <InlineError title="Hook failed" error={result.error} />}
        {targetErrors.length > 0 && <ul className="text-sm text-destructive">{targetErrors.map(target => <li key={target.key} className="break-all">{target.key}: {target.error}</li>)}</ul>}
      </div>
    </Section>}
    {result?.stdout && <Section title="Standard output" collapsible={false}><CodeBlock source={result.stdout} /></Section>}
    {result?.stderr && <Section title="Standard error" collapsible={false}><CodeBlock source={result.stderr} /></Section>}
    <Section title="Full event" defaultOpen={false}><JsonView data={event} /></Section>
  </div>;
}
