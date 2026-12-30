import type { ReactNode } from "react";
import { useMutation } from "@tanstack/react-query";
import { Button, Section } from "@flanksource/clicky-ui/components";
import { Badge, Callout } from "@flanksource/clicky-ui/data";
import { ExternalLink } from "../setup/parts";
import type { Account, Vault } from "./api";
import { GUIDES, Problem, Step } from "./parts";

/** Whether it was their own phone that began the vault. */
export function CompareStep({ account, vault, onConfirmed, onDiscarded }: {
  account: Account;
  vault: Vault & { genesis: string };
  onConfirmed: () => Promise<unknown>;
  onDiscarded: () => void;
}) {
  const confirm = useMutation({ mutationFn: () => account.confirm(vault.genesis), onSuccess: onConfirmed });
  const discard = useMutation({ mutationFn: () => account.discard(vault.genesis), onSuccess: onDiscarded });
  const error = confirm.error ?? discard.error;
  const isBusy = confirm.isPending || discard.isPending;
  return (
    <Step title="Does your iPhone show the same?" count="Step 3 of 3">
      <p className="rounded-xl border border-border bg-muted/40 px-4 py-8 text-center text-3xl font-bold tracking-tight sm:text-4xl">{vault.mark}</p>
      <p className="text-sm leading-relaxed">A phone just started <strong>{vault.organization}</strong>. Give yours a moment to finish. If it then shows other words, or says that somebody else used the code, choose <strong>No</strong>, which throws that vault away.</p>
      {error && <Problem>{error.message}</Problem>}
      <div className="flex flex-col gap-2 sm:flex-row">
        <Button type="button" size="lg" loading={confirm.isPending} disabled={isBusy} onClick={() => { discard.reset(); confirm.mutate(); }}>Yes, that's mine</Button>
        <Button type="button" size="lg" variant="outline" loading={discard.isPending} disabled={isBusy} onClick={() => { confirm.reset(); discard.mutate(); }}>No, throw it away</Button>
      </div>
    </Step>
  );
}

export function DiscardedStep({ organization, onAgain, onHome }: { organization: string; onAgain: () => void; onHome: () => void }) {
  return (
    <Step title="That vault is gone">
      <p className="text-sm leading-relaxed">Whoever used your code has nothing of yours. The name <strong>{organization}</strong> is free again. If the app on your iPhone still shows a vault, choose <strong>It's different</strong> there, and start over.</p>
      <p className="text-sm leading-relaxed">Next time, don't let anybody else see the code.</p>
      <div className="flex flex-wrap gap-2">
        <Button type="button" size="lg" onClick={onAgain}>Start again</Button>
        <Button type="button" size="lg" variant="ghost" onClick={onHome}>My vaults</Button>
      </div>
    </Step>
  );
}

function Item({ title, guide, children }: { title: string; guide: string; children: ReactNode }) {
  return (
    <li className="space-y-1 pl-1">
      <p className="font-medium">{title}</p>
      <p className="text-muted-foreground">{children} <ExternalLink href={guide}>How to</ExternalLink></p>
    </li>
  );
}

export function ReadyStep({ vault, onHome, onAnother }: { vault: Vault; onHome: () => void; onAnother: () => void }) {
  return (
    <Step title={`${vault.organization} is ready`}>
      <div className="flex items-center gap-2 text-sm"><Kind vault={vault} /><span className="text-muted-foreground">Your iPhone administers it.</span></div>
      <Callout variant="warning" label="Only one administrator">
        Until you add another one, whoever loses that iPhone loses the vault. Nobody can manage it again, and we can't recover it.
      </Callout>
      <div className="space-y-3">
        <h2 className="text-lg font-semibold">Before your first secret</h2>
        <ol className="list-decimal space-y-4 pl-5 text-sm leading-relaxed marker:text-muted-foreground">
          <Item title="Add a second administrator" guide={GUIDES.administrators}>A colleague, or your own Mac. In the app, choose Add administrator, and read them the three words.</Item>
          <Item title="Add a second person's device" guide={GUIDES.devices}>One person can't satisfy a policy alone. This takes the telltale command for now.</Item>
          <Item title="Run a vault service" guide={GUIDES.service}>It does the operations, on a server of your own. Telltale doesn't run it for you.</Item>
          <Item title="Store the first secret" guide={GUIDES.secret}>{vault.environment === "test" ? "This vault is for tests, so make one up." : "With the telltale command."}</Item>
        </ol>
        <p className="text-sm text-muted-foreground">This page can't tell which of these you have done.</p>
      </div>
      <Section title="I lost my iPhone" defaultOpen={false}>
        <div className="space-y-3 text-sm leading-relaxed">
          <p>If there is another administrator, they can remove that iPhone in their app, and add your new one.</p>
          <p>If there is none, this vault can't be recovered. It keeps its name, and counts as one of your vaults. You can start a new one.</p>
          <Button type="button" variant="outline" onClick={onAnother}>Start a new vault</Button>
        </div>
      </Section>
      <Button type="button" variant="outline" onClick={onHome}>My vaults</Button>
    </Step>
  );
}

export function Kind({ vault }: { vault: Vault }) {
  return <Badge size="sm" clickToCopy={false} tone={vault.environment === "test" ? "neutral" : "info"}>{vault.environment === "test" ? "Test" : "Production"}</Badge>;
}
