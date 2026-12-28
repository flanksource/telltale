import { Button, Field, Section, Select } from "@flanksource/clicky-ui/components";
import { Callout } from "@flanksource/clicky-ui/data";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { useEffect, useRef, useState } from "react";
import { applyPlan, fetchRun, isStatus, planKey, type KeyPlace, type Plan } from "./api";
import { fieldID } from "./model";
import { Command, fieldError, TextField } from "./parts";
import { useSession } from "./session";
import { keyCommand, keyRequest, type KeyDraft, type VaultDraft } from "./vaultModel";
import type { Wizard } from "./Wizard";

const PLACES: { value: KeyPlace; label: string }[] = [{ value: "aws-kms", label: "AWS KMS" }, { value: "gcp-kms", label: "Google Cloud KMS" }];
const POLL = 1_000;

/** The key that encrypts the ledger's seed: one that is there, or one that the server makes. */
export function SeedKeyFields<Id extends string>({ wizard }: { wizard: Wizard<VaultDraft, Id> }) {
  const { draft, change, errorOf } = wizard;
  const production = draft.environment === "production";
  const error = errorOf("seedKey.in");
  const id = fieldID("seedKey.in");
  return (
    <>
      <Field label="Key that encrypts the ledger's seed" htmlFor={id} required={production} error={fieldError("seedKey.in", error)}
        helper={production ? "A production ledger needs one. Whoever has the seed can sign as the ledger." : "Without one, whoever can read the Secret can sign as the ledger."}>
        <Select id={id} value={draft.keyIn} aria-invalid={!!error} aria-describedby={error ? `${id}-error` : undefined}
          onChange={event => change({ keyIn: event.target.value as VaultDraft["keyIn"], keyId: "" })}
          options={[{ value: "", label: production ? "Choose…" : "None, for a test" }, ...PLACES]} />
      </Field>
      {draft.keyIn && <>
        <TextField field="seedKey.keyId" label="Key ID" value={draft.keyId} onChange={keyId => change({ keyId })} error={errorOf("seedKey.keyId")}
          placeholder={draft.keyIn === "aws-kms" ? "arn:aws:kms:eu-west-1:123456789012:key/…" : "projects/acme/locations/europe-west1/keyRings/telltale/cryptoKeys/…"}
          helper="This server uses it once, to encrypt the seed. The ledger uses it each time it starts." />
        {draft.keyIn === "aws-kms" && <TextField field="seedKey.region" optional label="Region of the key" value={draft.keyRegion} onChange={keyRegion => change({ keyRegion })} error={errorOf("seedKey.region")} placeholder="eu-west-1" />}
        <MakeKey key={draft.keyIn} place={draft.keyIn} organization={draft.organization.trim()} region={draft.keyRegion} made={(keyId, keyRegion) => change({ keyId, keyRegion })} />
      </>}
    </>
  );
}

/** Shows what a new key takes, and has the server make it once the user agrees. */
function MakeKey({ place, organization, region, made }: { place: KeyPlace; organization: string; region: string; made: (keyId: string, region: string) => void }) {
  const session = useSession();
  const [allow, setAllow] = useState("");
  const [ring, setRing] = useState("");
  const [plan, setPlan] = useState<Plan>();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<unknown>(null);
  const [done, setDone] = useState(false);
  const gone = useRef(false);
  useEffect(() => {
    gone.current = false;
    return () => { gone.current = true; };
  }, []);

  const draft: KeyDraft = { place, organization, allow, region, ring };
  const edit = (set: (value: string) => void) => (value: string) => {
    set(value);
    setPlan(undefined);
    setDone(false);
  };
  const during = async (work: () => Promise<void>) => {
    setBusy(true);
    setFailure(null);
    try {
      await work();
    } catch (refused) {
      if (gone.current) return;
      if (isStatus(refused, 401)) session.expire();
      else setFailure(refused);
    } finally {
      if (!gone.current) setBusy(false);
    }
  };
  const show = () => during(async () => {
    const planned = await planKey(keyRequest(draft));
    if (!gone.current) setPlan(planned);
  });
  const make = () => during(async () => {
    const id = plan!.id;
    // A plan can be applied once, whatever becomes of it.
    setPlan(undefined);
    const { run } = await applyPlan(id);
    for (;;) {
      const { state, error, result } = await fetchRun(run);
      if (gone.current) return;
      if (state === "failed") throw new Error(error);
      if (state === "done") {
        if (!result?.key) throw new Error("The server made a key and did not say which one.");
        made(result.key.keyId, result.key.region ?? "");
        setDone(true);
        return;
      }
      await new Promise(resolve => setTimeout(resolve, POLL));
    }
  });
  return (
    <Section title="Make a new key" summary="With this server's own cloud identity">
      <div className="space-y-3">
        <TextField field="newKey.allow" label="Who may use it" value={allow} onChange={edit(setAllow)} error={undefined}
          placeholder={place === "aws-kms" ? "arn:aws:iam::123456789012:role/telltale-ledger" : "serviceAccount:ledger@acme.iam.gserviceaccount.com"}
          helper="The ledger's cloud identity, and this server's, which encrypts the seed. Separate them with commas." />
        {place === "gcp-kms" && <TextField field="newKey.ring" label="Key ring" value={ring} onChange={edit(setRing)} error={undefined} placeholder="projects/acme/locations/europe-west1/keyRings/telltale" helper="It is made if it is not there." />}
        {!plan && <Button type="button" variant="outline" size="sm" loading={busy} loadingLabel="One moment" onClick={() => void show()}>Show what this makes</Button>}
        {plan && (
          <div className="space-y-2 text-sm">
            <ol aria-label="What this makes" className="list-decimal space-y-1 pl-5">{plan.steps.map(text => <li key={text}>{text}</li>)}</ol>
            {plan.warnings.map(text => <p key={text} className="text-muted-foreground">{text}</p>)}
            <Button type="button" size="sm" loading={busy} loadingLabel="Making the key" onClick={() => void make()}>Make this key</Button>
          </div>
        )}
        {done && <div role="status"><Callout variant="tip" title="The key is ready">Its ID is filled in above.</Callout></div>}
        {failure !== null && (
          <div className="space-y-2">
            <InlineError title="The key was not made" error={failure} />
            <p className="text-sm">If this server isn't allowed to make keys, run this where you are signed in to the cloud, and enter the key's ID above:</p>
            <Command command={keyCommand(draft)} />
          </div>
        )}
      </div>
    </Section>
  );
}
