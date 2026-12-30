import { useState, type FormEvent } from "react";
import { useMutation } from "@tanstack/react-query";
import { Button, Field, InputField, Section } from "@flanksource/clicky-ui/components";
import { fieldError } from "../setup/parts";
import { fieldID } from "../setup/model";
import { HubError, type Account, type Code, type Environment } from "./api";
import { NoIPhone, Problem, Promises, Step } from "./parts";

export interface Name {
  organization: string;
  environment: Environment;
}

/** As the hub has it, in pkg/vault/hub/hosting.go. */
const NAME = /^[a-z0-9][a-z0-9-]{1,38}[a-z0-9]$/;
const RULE = "3 to 40 lower-case letters, digits and hyphens, with no hyphen at either end.";

function HowThisWorks() {
  return (
    <Section title="How this works" defaultOpen={false}>
      <div className="space-y-2 text-sm leading-relaxed">
        <p>Your iPhone makes your keys, and signs the first entry of your vault's record. Telltale keeps that record for you, and can add nothing in your name.</p>
        <p>Because Telltale runs it, it could go offline, refuse an entry, or show two people different versions. Witnesses in a policy protect against different versions.</p>
        <p>Your account here is with Clerk, which knows your email and when you sign in. It can't see your vault. Whoever takes over your account sees the list of your vaults, and can't read or change one without your phone.</p>
      </div>
    </Section>
  );
}

function Environments({ value, production, onChange }: { value: Environment; production: boolean; onChange: (value: Environment) => void }) {
  const choice = (is: Environment, title: string, text: string, disabled: boolean) => (
    <label className={`flex gap-3 rounded-lg border p-3 ${value === is ? "border-primary" : "border-border"} ${disabled ? "text-muted-foreground" : "cursor-pointer"}`}>
      <input type="radio" name="environment" value={is} checked={value === is} disabled={disabled} onChange={() => onChange(is)} className="mt-1 accent-[var(--primary)]" />
      <span className="text-sm"><span className="block font-medium">{title}</span><span className="text-muted-foreground">{text}</span></span>
    </label>
  );
  return (
    <fieldset className="space-y-2">
      <legend className="mb-2 text-sm font-medium">What it is for</legend>
      {choice("test", "Test", "To try it out. Don't put real secrets in.", false)}
      {choice("production", "Production", production ? "For real secrets." : "Not open yet.", !production)}
    </fieldset>
  );
}

export function NameStep({ account, production, start, focus, onCode, onBack }: {
  account: Account;
  production: boolean;
  start?: Name;
  focus: boolean;
  onCode: (name: Name, code: Code) => void;
  onBack?: () => void;
}) {
  const [organization, setOrganization] = useState(start?.organization ?? "");
  const [environment, setEnvironment] = useState<Environment>(start?.environment ?? "test");
  const [isShown, setShown] = useState(false);
  const reserve = useMutation({ mutationFn: account.code, onSuccess: (code, name) => onCode(name, code) });
  const refused = reserve.error;
  const isAboutName = refused instanceof HubError && (refused.status === 409 || refused.status === 400);
  const taken = refused instanceof HubError && refused.status === 409 ? `${reserve.variables?.organization} is taken. Choose another name.` : refused?.message;
  const wrong = isShown && !NAME.test(organization) ? RULE : isAboutName ? taken : undefined;
  const submit = (event: FormEvent) => {
    event.preventDefault();
    setShown(true);
    if (NAME.test(organization)) reserve.mutate({ organization, environment });
    else document.getElementById(fieldID("organization"))?.focus();
  };
  return (
    <Step title="Name your vault" count="Step 1 of 3" focus={focus}>
      <form noValidate onSubmit={submit} className="space-y-6">
        <Field label="Your organization" htmlFor={fieldID("organization")} error={fieldError("organization", wrong)} helper="Such as acme. Everybody in the vault sees it, and it can't be changed later.">
          <InputField
            id={fieldID("organization")}
            value={organization}
            onChange={value => { setOrganization(value.trim().toLowerCase()); reserve.reset(); }}
            invalid={!!wrong}
            aria-describedby={wrong ? `${fieldID("organization")}-error` : undefined}
            autoCapitalize="none"
            autoComplete="off"
            spellCheck={false}
            inputClassName="text-base"
          />
        </Field>
        <Environments value={environment} production={production} onChange={setEnvironment} />
        <Promises />
        {refused && !isAboutName && <Problem>{refused.message}</Problem>}
        <div className="flex flex-wrap gap-2">
          <Button type="submit" size="lg" loading={reserve.isPending} loadingLabel="Checking the name">Get a code for my phone</Button>
          {onBack && <Button type="button" size="lg" variant="ghost" onClick={onBack}>Back to my vaults</Button>}
        </div>
      </form>
      <div className="space-y-2"><HowThisWorks /><NoIPhone /></div>
    </Step>
  );
}
