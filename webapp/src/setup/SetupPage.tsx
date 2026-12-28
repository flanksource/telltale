import { Loading, Panel } from "@flanksource/clicky-ui/components";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { PageSlot } from "../layout/PageSlot";
import { AccessWizard } from "./AccessWizard";
import { useSetupState, type Part } from "./api";
import { Overview } from "./Overview";
import { AppLink, Command } from "./parts";
import { RunView } from "./RunView";
import { SessionGate } from "./session";
import { VaultWizard } from "./VaultWizard";

const TITLES: Record<Part, string> = { access: "Access broker", vault: "Vault" };

function Chrome({ part }: { part: Part | undefined }) {
  const heading = <h1 className="whitespace-nowrap text-sm font-semibold">{part ? TITLES[part] : "Setup"}</h1>;
  return (
    <PageSlot name="nav">
      {part ? (
        <nav aria-label="Breadcrumb" className="flex min-w-0 items-center gap-2 text-sm">
          <AppLink to="/setup" className="shrink-0 text-primary underline">Setup</AppLink>
          <span aria-hidden className="text-muted-foreground">›</span>
          {heading}
        </nav>
      ) : heading}
    </PageSlot>
  );
}

function SetupOff() {
  return (
    <Panel title="Setup is off" className="max-w-2xl" bodyClassName="space-y-3 text-sm">
      <p>Setup lets this server create an access broker and a vault, so it is off until you turn it on. Start the server with:</p>
      <Command command="telltale serve --setup" />
      <p>With the Helm chart, set <code>setup.enabled</code> to <code>true</code> and upgrade the release.</p>
    </Panel>
  );
}

/** /setup, /setup/access and /setup/vault, and under each the run that creates it. */
export default function SetupPage({ part, run }: { part?: Part; run?: string }) {
  const state = useSetupState();
  const chrome = <Chrome part={part} />;
  if (!state.data) {
    return <>
      {chrome}
      {state.error
        ? <InlineError title="The server could not be asked about setup" error={state.error} onRetry={() => void state.refetch()} retrying={state.isFetching} />
        : <Loading variant="centered" label="Loading setup…" />}
    </>;
  }
  const data = state.data;
  if (!data.enabled) return <>{chrome}<SetupOff /></>;
  return <>
    {chrome}
    <SessionGate state={data} refetch={state.refetch}>
      {!part && <Overview state={data} check={() => void state.refetch()} />}
      {part && run && <RunView key={run} part={part} run={run} />}
      {part === "access" && !run && <AccessWizard state={data} />}
      {part === "vault" && !run && <VaultWizard state={data} />}
    </SessionGate>
  </>;
}
