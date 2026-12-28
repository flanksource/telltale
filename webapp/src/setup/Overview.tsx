import type { ReactNode } from "react";
import { Button, buttonVariants, Panel } from "@flanksource/clicky-ui/components";
import { Badge } from "@flanksource/clicky-ui/data";
import type { Part, PartStatus } from "./api";
import { AppLink, Command } from "./parts";
import type { SetupOn } from "./PlanReview";

const PARTS: Record<Part, { title: string; about: string; value: string; setUp: string }> = {
  access: { title: "Access broker", about: "Decides who gets access, and for how long.", value: "accessBroker.enabled", setUp: "Set up the access broker" },
  vault: { title: "Vault", about: "Splits a secret between people and clouds, so that nobody can open it alone.", value: "vault.enabled", setUp: "Set up the vault" },
};

function badgeOf({ installed, state }: PartStatus): { label: string; tone: "neutral" | "info" | "success" | "danger" } {
  if (state === "ready") return { label: "Ready", tone: "success" };
  if (state === "failed") return { label: "Failed", tone: "danger" };
  if (state === "starting") return { label: "Starting", tone: "info" };
  return { label: installed ? "Not set up" : "Not installed", tone: "neutral" };
}

const Do = ({ text, command }: { text: string; command: string }) => (
  <div className="space-y-1">
    <p className="text-sm">{text}</p>
    <Command command={command} />
  </div>
);

/** The one thing to do next with a part. */
function nextAction(part: Part, status: PartStatus, { cluster, namespace }: SetupOn, check: () => void): ReactNode {
  const { value, setUp } = PARTS[part];
  const space = namespace || "<namespace>";
  switch (status.state) {
    case "missing":
      // Outside a cluster nothing is installed, and the wizard shows what to run.
      return status.installed || !cluster
        ? <AppLink to={`/setup/${part}`} className={buttonVariants({ size: "sm" })}>{setUp}</AppLink>
        : <Do text="Install it with the chart, then come back here." command={`helm upgrade <release> <chart> --reset-then-reuse-values --set ${value}=true`} />;
    case "starting":
      return <Button type="button" size="sm" variant="outline" onClick={check}>Check again</Button>;
    case "failed":
      return part === "access"
        ? <Do text="Look at what its resource says." command={`kubectl describe accessbroker -n ${space} ${status.name ?? "telltale-access"}`} />
        : <Do text="Look at its pods and their logs." command={`kubectl get pods -n ${space}`} />;
    case "ready":
      return part === "access"
        ? <Do text="Sign in to the broker from your computer." command={`telltale access login --broker ${status.address ?? "<address>"}`} />
        : <Do text="Enrol a member." command="telltale vault enrol <member.yaml>" />;
  }
}

export function Overview({ state, check }: { state: SetupOn; check: () => void }) {
  return (
    <div className="@container max-w-4xl">
      <div className="grid gap-4 @2xl:grid-cols-2">
        {(Object.keys(PARTS) as Part[]).map(part => {
          const status = state[part];
          const badge = badgeOf(status);
          return (
            <section key={part} aria-label={PARTS[part].title} className="min-w-0">
              <Panel title={PARTS[part].title} actions={<Badge size="sm" variant="soft" tone={badge.tone}>{badge.label}</Badge>} bodyClassName="space-y-3">
                <p className="text-sm text-muted-foreground">{PARTS[part].about}</p>
                {status.message && <p className="break-words text-sm">{status.message}</p>}
                <div>{nextAction(part, status, state, check)}</div>
              </Panel>
            </section>
          );
        })}
      </div>
    </div>
  );
}
