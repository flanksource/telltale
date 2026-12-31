import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Loading } from "@flanksource/clicky-ui/components";
import { accountOf, HubError, type Account, type Code, type PageSettings, type Vault } from "./api";
import type { Person } from "./door";
import { NameStep, type Name } from "./NameStep";
import { Problem, Step } from "./parts";
import { ScanStep } from "./ScanStep";
import { CompareStep, DiscardedStep, Kind, ReadyStep } from "./VaultSteps";

type View =
  | { at: "home" }
  | { at: "name"; name?: Name }
  | { at: "scan"; name: Name; code: Code }
  | { at: "vault"; genesis: string }
  | { at: "discarded"; name: Name };

type Begun = Vault & { genesis: string };

const POLL = 2000;
const isBegun = (vault: Vault | undefined): vault is Begun => vault?.genesis !== undefined;
const called = (vaults: Vault[] | undefined, name: Name) => vaults?.find(vault => vault.organization === name.organization && vault.environment === name.environment);

const STATES: Record<Vault["state"], string> = {
  reserved: "Waits for your iPhone",
  claimed: "An iPhone is starting it",
  begun: "Not confirmed yet",
  confirmed: "Ready",
};

function List({ account, vaults, focus, onOpen, onCode, onAnother }: {
  account: Account;
  vaults: Vault[];
  focus: boolean;
  onOpen: (genesis: string) => void;
  onCode: (name: Name, code: Code) => void;
  onAnother: () => void;
}) {
  const reserve = useMutation({ mutationFn: account.code, onSuccess: (code, name) => onCode(name, code) });
  return (
    <Step title="Your vaults" focus={focus}>
      <ul className="divide-y divide-border rounded-lg border border-border">
        {vaults.map(vault => (
          <li key={`${vault.environment}/${vault.organization}`} className="flex flex-wrap items-center justify-between gap-3 p-4">
            <div className="min-w-0">
              <p className="flex items-center gap-2 font-medium"><span className="truncate">{vault.organization}</span><Kind vault={vault} /></p>
              <p className="text-sm text-muted-foreground">{STATES[vault.state]}</p>
            </div>
            {isBegun(vault) ? (
              <Button type="button" variant={vault.state === "begun" ? "default" : "outline"} aria-label={`${vault.state === "begun" ? "Compare" : "Open"} ${vault.organization}`} onClick={() => onOpen(vault.genesis)}>{vault.state === "begun" ? "Compare" : "Open"}</Button>
            ) : (
              <Button type="button" variant="outline" aria-label={`Get a code for ${vault.organization}`} loading={reserve.isPending} onClick={() => reserve.mutate({ organization: vault.organization, environment: vault.environment })}>Get a code</Button>
            )}
          </li>
        ))}
      </ul>
      {reserve.error && <Problem>{reserve.error.message}</Problem>}
      <Button type="button" variant="outline" onClick={onAnother}>Start another vault</Button>
      <p className="text-sm text-muted-foreground">This account lists your vaults. It can't open them. That takes your iPhone.</p>
    </Step>
  );
}

/** From a name to a vault that is ready, and the list of those that somebody has. */
export function Vaults({ person, production, app, onSignOut }: { person: Person; production: boolean; app: PageSettings["app"]; onSignOut: () => void }) {
  const account = useMemo(() => accountOf(person), [person]);
  const [view, setView] = useState<View>({ at: "home" });
  const [hasMoved, setMoved] = useState(false);
  const go = (next: View) => { setMoved(true); setView(next); };
  const client = useQueryClient();
  const queryKey = ["vaults", person.id];
  const list = useQuery({
    queryKey,
    queryFn: account.vaults,
    refetchInterval: query => (view.at === "scan" && !isBegun(called(query.state.data, view.name)) ? POLL : false),
  });
  const vaults = list.data;
  if (list.error instanceof HubError && list.error.status === 401) return <Problem onRetry={onSignOut} retry="Sign in again">You're not signed in any more.</Problem>;
  if (!vaults) return list.error ? <Problem onRetry={() => void list.refetch()}>{list.error.message}</Problem> : <Loading variant="centered" label="Looking for your vaults" />;

  // No phone has a new code yet, whatever the hub said of the one before.
  const scan = (name: Name, code: Code) => {
    client.setQueryData<Vault[]>(queryKey, all => all?.map(vault => (vault === called(all, name) ? { ...vault, state: "reserved" } : vault)));
    go({ at: "scan", name, code });
  };
  const home = () => { go({ at: "home" }); void list.refetch(); };
  const naming = (name?: Name) => (
    <NameStep account={account} production={production} start={name} focus={hasMoved} onCode={scan} {...(vaults.length > 0 ? { onBack: home } : {})} />
  );
  const show = () => {
    if (view.at === "name") return naming(view.name);
    if (view.at === "discarded") return <DiscardedStep organization={view.name.organization} onAgain={() => go({ at: "name", name: view.name })} onHome={home} />;
    const vault = view.at === "scan" ? called(vaults, view.name) : view.at === "vault" ? vaults.find(one => one.genesis === view.genesis) : undefined;
    if (isBegun(vault)) {
      return vault.state === "confirmed"
        ? <ReadyStep key="ready" vault={vault} onHome={home} onAnother={() => go({ at: "name" })} />
        : <CompareStep key={vault.genesis} account={account} vault={vault} onConfirmed={list.refetch} onDiscarded={() => { go({ at: "discarded", name: vault }); void list.refetch(); }} />;
    }
    if (view.at === "scan") {
      const { name } = view;
      return <ScanStep key={view.code.link} account={account} name={name} code={view.code} vault={vault} app={app} look={async () => called((await list.refetch({ throwOnError: true })).data, name)} onCode={code => scan(name, code)} onBack={() => go({ at: "name", name })} />;
    }
    if (vaults.length === 0) return naming();
    return <List account={account} vaults={vaults} focus={hasMoved} onOpen={genesis => go({ at: "vault", genesis })} onCode={scan} onAnother={() => go({ at: "name" })} />;
  };
  return (
    <div className="space-y-6">
      {list.error && <div role="status" className="rounded-md bg-muted p-3 text-sm">{list.error.message} This page tries again by itself.</div>}
      {show()}
    </div>
  );
}
