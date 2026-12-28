import { Button, Field, Select, Panel } from "@flanksource/clicky-ui/components";
import { UiAdd, UiCheck, UiTrash } from "@flanksource/clicky-ui/icons";
import { useState } from "react";
import { planVault, type VaultLevel } from "./api";
import { fieldID } from "./model";
import { Command, fieldError, TextField } from "./parts";
import { PlanReview, type SetupOn } from "./PlanReview";
import { SeedKeyFields } from "./SeedKeyFields";
import { EMPTY_VAULT, LEVELS, vaultErrors, vaultInputOf, vaultRequest, vaultStepOf, type Administrator, type VaultDraft, type VaultStepId } from "./vaultModel";
import { useWizard, WizardFrame, type StepCopy, type Wizard } from "./Wizard";

const IDS: readonly VaultStepId[] = ["level", "organization", "administrators", "ledger", "review"];

const COPY: Record<VaultStepId, StepCopy> = {
  level: { label: "Level", title: "Where the vault runs", description: "A vault holds shares of secrets. What it can prove about itself depends on where it runs." },
  organization: { label: "Organization", title: "Organization", description: "Whose ledger this is." },
  administrators: { label: "Administrators", title: "Administrators", description: "Who signs members, policies and secrets, and how many of them have to." },
  ledger: { label: "Ledger", title: "Ledger", description: "Where others reach your organization's ledger, and what protects the key that it signs with." },
  review: { label: "Review", title: "Review and create", description: "Nothing is created until you say so. The ledger is made the same way for both levels." },
};

function summary(id: VaultStepId, draft: VaultDraft): string | undefined {
  if (id === "level") return draft.level ? LEVELS[draft.level].title : undefined;
  if (id === "organization") return [draft.organization, draft.environment].filter(Boolean).join(", ") || undefined;
  if (id === "administrators") return draft.administrators.map(administrator => administrator.name).filter(Boolean).join(", ") || undefined;
  if (id === "ledger") return draft.ledgerUrl || undefined;
  return undefined;
}

type VaultWizardState = Wizard<VaultDraft, VaultStepId>;

/** Both levels side by side, what each proves and who can still get at its shares. Neither is chosen for the user. */
function LevelStep({ wizard }: { wizard: VaultWizardState }) {
  const error = wizard.errorOf("level");
  return (
    <div id={fieldID("level")} className="space-y-2">
      <div className="@container">
        <div className="grid gap-3 @xl:grid-cols-2">
          {(Object.keys(LEVELS) as VaultLevel[]).map(level => {
            const { title, choose, proven, reach } = LEVELS[level];
            const chosen = wizard.draft.level === level;
            return (
              <section key={level} aria-label={title} className="flex">
                <Panel title={title} tone={chosen ? "info" : "default"} className="flex w-full flex-col" bodyClassName="flex-1 space-y-2 text-sm">
                  <dl className="space-y-2">
                    <div><dt className="text-xs font-medium text-muted-foreground">What is proven</dt><dd>{proven}</dd></div>
                    <div><dt className="text-xs font-medium text-muted-foreground">Who can still get at its shares</dt><dd>{reach}</dd></div>
                  </dl>
                  <Button type="button" size="sm" variant={chosen ? "default" : "outline"} aria-pressed={chosen} aria-describedby={error ? `${fieldID("level")}-error` : undefined} onClick={() => wizard.change({ level })}>
                    {chosen && <UiCheck className="mr-1" />}{choose}
                  </Button>
                </Panel>
              </section>
            );
          })}
        </div>
      </div>
      {error && <p id={`${fieldID("level")}-error`} className="text-xs text-destructive">{error}</p>}
      <p className="text-sm text-muted-foreground">A pod is weaker than an AWS machine: its cluster vouches for it, so whoever administers the cluster could use its shares. Everything that shows such a vault says so.</p>
    </div>
  );
}

function OrganizationStep({ wizard }: { wizard: VaultWizardState }) {
  const { draft, change, errorOf } = wizard;
  const error = errorOf("environment");
  return (
    <>
      <TextField field="organization" label="Organization" value={draft.organization} onChange={organization => change({ organization })} error={errorOf("organization")} placeholder="acme" />
      <Field label="Environment" htmlFor={fieldID("environment")} required error={fieldError("environment", error)} helper="A ledger is test or production for good: this can't be changed later.">
        <Select id={fieldID("environment")} placeholder="Choose…" value={draft.environment} aria-invalid={!!error} aria-describedby={error ? `${fieldID("environment")}-error` : undefined}
          onChange={event => change({ environment: event.target.value as VaultDraft["environment"] })}
          options={[{ value: "test", label: "Test" }, { value: "production", label: "Production" }]} />
      </Field>
    </>
  );
}

function AdministratorRow({ wizard, administrator, index, onPrivateKey }: { wizard: VaultWizardState; administrator: Administrator; index: number; onPrivateKey: () => void }) {
  const { draft, change, errorOf } = wizard;
  const set = (changes: Partial<Administrator>) => change({ administrators: draft.administrators.map(other => (other.row === administrator.row ? { ...other, ...changes } : other)) });
  return (
    <div role="group" aria-label={`Administrator ${index + 1}`} className="space-y-2 rounded-md border border-border p-3">
      <TextField field={`administrators.${index}.name`} label="Name" value={administrator.name} onChange={name => set({ name })} error={errorOf(`administrators.${index}.name`)} placeholder="alice" />
      <TextField field={`administrators.${index}.key`} label="signKey" value={administrator.key} error={errorOf(`administrators.${index}.key`)} helper="The long line that telltale vault keys printed."
        onChange={key => {
          if (!key.includes("PRIVATE KEY")) return set({ key });
          set({ key: "" });
          onPrivateKey();
        }} />
      {draft.administrators.length > 1 && (
        <Button type="button" variant="ghost" size="sm" aria-label={`Remove administrator ${index + 1}`} onClick={() => change({ administrators: draft.administrators.filter(other => other.row !== administrator.row) })}>
          <UiTrash className="mr-1" /> Remove
        </Button>
      )}
    </div>
  );
}

function AdministratorsStep({ wizard }: { wizard: VaultWizardState }) {
  const { draft, change, errorOf } = wizard;
  const [pastedPrivate, setPastedPrivate] = useState(false);
  const add = () => change({ administrators: [...draft.administrators, { row: Math.max(...draft.administrators.map(other => other.row)) + 1, name: "", key: "" }] });
  return (
    <>
      <div className="space-y-2 text-sm">
        <p>Each administrator makes their keys on their own device, and sends you the <code>signKey</code> that this prints. Keys stay on each person's own device: this page never asks for a private one.</p>
        <Command command="telltale vault keys" />
      </div>
      {pastedPrivate && <div role="alert" className="text-sm text-destructive">That was a private key, so it was removed. Paste the signKey, and keep the private key on its device.</div>}
      {draft.administrators.map((administrator, index) => <AdministratorRow key={administrator.row} wizard={wizard} administrator={administrator} index={index} onPrivateKey={() => setPastedPrivate(true)} />)}
      <Button type="button" variant="outline" size="sm" onClick={add}><UiAdd className="mr-1" /> Add an administrator</Button>
      <TextField field="need" label="How many have to sign" type="number" value={draft.need} onChange={need => change({ need })} error={errorOf("need")} />
    </>
  );
}

function LedgerStep({ wizard }: { wizard: VaultWizardState }) {
  return (
    <>
      <TextField field="ledgerUrl" optional label="Ledger's address" value={wizard.draft.ledgerUrl} onChange={ledgerUrl => wizard.change({ ledgerUrl })} error={wizard.errorOf("ledgerUrl")} placeholder="https://ledger.example.com"
        helper={`Where other organizations and vaults reach the ledger${wizard.draft.environment === "production" ? ", with https" : ""}. If you don't know it yet, leave it empty, and add it to network.yaml before you give that to others.`} />
      <SeedKeyFields wizard={wizard} />
    </>
  );
}

export function VaultWizard({ state }: { state: SetupOn }) {
  const wizard = useWizard<VaultDraft, VaultStepId>({
    initial: EMPTY_VAULT, ids: IDS, copy: COPY, summary, validate: vaultErrors, stepOf: vaultStepOf, inputOf: vaultInputOf,
    forget: draft => draft,
    plan: draft => planVault(vaultRequest(draft)),
    replanFrom: "ledger",
  });
  return (
    <WizardFrame wizard={wizard}>
      {wizard.current === "level" && <LevelStep wizard={wizard} />}
      {wizard.current === "organization" && <OrganizationStep wizard={wizard} />}
      {wizard.current === "administrators" && <AdministratorsStep wizard={wizard} />}
      {wizard.current === "ledger" && <LedgerStep wizard={wizard} />}
      {wizard.current === "review" && wizard.plan && (
        <PlanReview plan={wizard.plan} state={state} lose={wizard.lose} refuse={wizard.refuse} secretNote="Review again to make a new one."
          runPath={run => `/setup/vault/${encodeURIComponent(run)}`}
          commands={[{ text: "On your own computer, this asks for the organization, the administrators and how many sign, and writes network.yaml and the ledger's seed.", command: "telltale vault init" }]} />
      )}
    </WizardFrame>
  );
}
