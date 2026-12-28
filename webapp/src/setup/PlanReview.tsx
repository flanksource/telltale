import { useState } from "react";
import { Button, Section } from "@flanksource/clicky-ui/components";
import { Callout, CodeBlock } from "@flanksource/clicky-ui/data";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import { applyPlan, isStatus, SetupError, type Plan, type SetupState } from "./api";
import { Command } from "./parts";
import { useSession } from "./session";

export type SetupOn = Extract<SetupState, { enabled: true }>;

export interface InPlace {
  text: string;
  command: string;
}

const listed = (words: string[]) => (words.length > 1 ? `${words.slice(0, -1).join(", ")} and ${words.at(-1)}` : words.join(""));

function Manifests({ plan }: { plan: Plan }) {
  return (
    <div className="space-y-2">
      <h3 className="text-sm font-semibold">Manifests</h3>
      <p className="text-xs text-muted-foreground">The server has hidden every secret value.</p>
      {plan.manifests.map(manifest => (
        <Section key={`${manifest.kind}/${manifest.name}`} title={`${manifest.kind} ${manifest.name}`} summary={manifest.namespace}>
          <CodeBlock language="yaml" source={manifest.yaml} copyable />
        </Section>
      ))}
    </div>
  );
}

function CannotApply({ state, commands }: { state: SetupOn; commands: InPlace[] }) {
  return (
    <div className="space-y-3">
      <Callout variant="warning" title="This server can't make these">
        {state.cluster
          ? "The server isn't allowed to create them here. With the chart, setup.enabled gives it that right."
          : "The server isn't running in a Kubernetes cluster, so it has nowhere to create them."}
      </Callout>
      <p className="text-sm">Nothing was created. Read the manifests above, and use these in place:</p>
      <ol aria-label="Commands to use in place" className="space-y-2">
        {commands.map(({ text, command }) => (
          <li key={command} className="space-y-1">
            <p className="text-sm">{text}</p>
            <Command command={command} />
          </li>
        ))}
      </ol>
    </div>
  );
}

/**
 * The plan, and the one button that makes it. lose says that the server no longer
 * has the plan; refuse shows a refusal on its field.
 */
export function PlanReview({ plan, state, commands, runPath, lose, refuse, secretNote }: {
  plan: Plan;
  state: SetupOn;
  commands: InPlace[];
  runPath: (run: string) => string;
  lose: (message: string) => void;
  refuse: (failure: unknown) => void;
  /** What to do again to make a new plan. */
  secretNote: string;
}) {
  const session = useSession();
  const { navigate } = useRouter();
  const [pending, setPending] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const apply = async () => {
    setPending(true);
    setFailure(null);
    try {
      const { run } = await applyPlan(plan.id);
      navigate(runPath(run), { replace: true });
    } catch (refused) {
      setPending(false);
      if (isStatus(refused, 401)) {
        session.expire();
        lose(`Your session ended, and the plan went with it. ${secretNote}`);
      } else if (isStatus(refused, 404)) lose(`The server no longer has the plan: it keeps one for 15 minutes. ${secretNote}`);
      else if (refused instanceof SetupError && refused.field) refuse(refused);
      else setFailure(refused);
    }
  };
  const kinds = listed(plan.manifests.map(manifest => manifest.kind));
  const names = listed(plan.manifests.map(manifest => `${manifest.kind} ${manifest.name}`));
  const namespace = plan.manifests[0]?.namespace;
  return (
    <div className="space-y-4">
      <div className="space-y-1">
        <h3 className="text-sm font-semibold">What happens</h3>
        <ol className="list-decimal space-y-1 pl-5 text-sm">{plan.steps.map(text => <li key={text}>{text}</li>)}</ol>
      </div>
      {plan.warnings.length > 0 && (
        <Callout variant="warning" title="Before you go on">
          <ul className="space-y-1">{plan.warnings.map(text => <li key={text}>{text}</li>)}</ul>
        </Callout>
      )}
      <Manifests plan={plan} />
      {state.canApply ? (
        <div className="space-y-2">
          <p className="text-sm">This creates {names}{namespace ? ` in the namespace ${namespace}` : ""}. Nothing that exists is overwritten.</p>
          {failure !== null && <InlineError title="Nothing was created" error={failure} />}
          <Button type="button" loading={pending} loadingLabel="Creating" onClick={() => void apply()}>Create {kinds}</Button>
        </div>
      ) : <CannotApply state={state} commands={commands} />}
    </div>
  );
}
