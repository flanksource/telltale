import { Checkbox, CopyButton, Field, KeyValueField, SegmentedControl } from "@flanksource/clicky-ui/components";
import { accessErrors, accessInputOf, accessRequest, accessStepOf, addressOf, administratorsOf, EMPTY_ACCESS, PROVIDERS, redirectOf, type AccessDraft, type AccessStepId } from "./accessModel";
import { planAccess, type Provider } from "./api";
import { fieldID } from "./model";
import { ExternalLink, fieldError, TextField } from "./parts";
import { PlanReview, type InPlace, type SetupOn } from "./PlanReview";
import { useWizard, WizardFrame, type StepCopy, type Wizard } from "./Wizard";

const IDS: readonly AccessStepId[] = ["address", "signIn", "administrators", "route", "review"];

const COPY: Record<AccessStepId, StepCopy> = {
  address: { label: "Address", title: "Address of the broker", description: "People, workloads and every upstream know the broker by it." },
  signIn: { label: "Sign-in", title: "How people sign in", description: "The broker signs people in with your provider, through a client that you make there." },
  administrators: { label: "Administrators", title: "Administrators", description: "Who can see and end everybody's grants." },
  route: { label: "Route", title: "Route", description: "Optional: how requests for the address reach the broker." },
  review: { label: "Review", title: "Review and create", description: "Nothing is created until you say so." },
};

function summary(id: AccessStepId, draft: AccessDraft): string | undefined {
  if (id === "address") return addressOf(draft) || undefined;
  if (id === "signIn") return PROVIDERS[draft.provider];
  if (id === "administrators") return administratorsOf(draft).join(", ") || undefined;
  if (id === "route") return draft.withRoute ? `Gateway class ${draft.gatewayClassName}` : "none";
  return undefined;
}

type AccessWizardState = Wizard<AccessDraft, AccessStepId>;

function AddressStep({ wizard }: { wizard: AccessWizardState }) {
  const { draft, change, errorOf } = wizard;
  return (
    <>
      <TextField field="address" label="Address" value={draft.address} onChange={address => change({ address })} error={errorOf("address")} placeholder="https://access.example.com"
        helper="An https address without a path. Choose one to keep: if it changes, every upstream has to trust the new one." />
      <TextField field="name" label="Name" value={draft.name} onChange={name => change({ name })} error={errorOf("name")} helper="Of the AccessBroker resource and its Secret." />
    </>
  );
}

/** Where to make the client of a provider, with the address that it must send people back to. */
function ClientInstructions({ provider, redirect }: { provider: Provider; redirect: string }) {
  return (
    <div className="space-y-2 rounded-md border border-border p-3 text-sm">
      {provider === "google" && <p>Open <ExternalLink href="https://console.cloud.google.com/auth/clients">Clients in the Google Cloud console</ExternalLink> and create a client of the type <strong>Web application</strong>. Its only redirect URI is:</p>}
      {provider === "oidc" && <p>In your provider, create a client for a web application. Its tokens must have <code>email</code> and <code>email_verified</code>. Its only redirect URI is:</p>}
      <div className="flex items-center gap-2 rounded-md bg-muted p-2">
        <code className="min-w-0 flex-1 break-all font-mono text-xs">{redirect}</code>
        <CopyButton value={redirect} label="Copy the redirect address" />
      </div>
      <p className="text-muted-foreground">Keep the client ID and the client secret for below.</p>
    </div>
  );
}

function SignInStep({ wizard }: { wizard: AccessWizardState }) {
  const { draft, change, errorOf, planned } = wizard;
  const text = (key: "issuer" | "clientId" | "domain", label: string, helper: string, placeholder?: string) => (
    <TextField field={`signIn.${key}`} label={label} value={draft[key]} onChange={value => change({ [key]: value })} error={errorOf(`signIn.${key}`)} helper={helper} {...(placeholder ? { placeholder } : {})} />
  );
  return (
    <>
      <div id={fieldID("signIn.provider")}>
        <Field label="Sign-in provider" error={fieldError("signIn.provider", errorOf("signIn.provider"))} helper="GitHub can't be used: it has no OpenID Connect for people.">
          <SegmentedControl<Provider> aria-label="Sign-in provider" wrap value={draft.provider} onChange={provider => change({ provider })}
            options={(Object.keys(PROVIDERS) as Provider[]).map(id => ({ id, label: PROVIDERS[id] }))} />
        </Field>
      </div>
      <ClientInstructions provider={draft.provider} redirect={redirectOf(draft)} />
      {draft.provider === "oidc" && text("issuer", "Issuer", "The https address that its tokens name as iss.", "https://login.example.com")}
      {text("clientId", "Client ID", "As the provider shows it.")}
      <TextField field="signIn.clientSecret" label="Client secret" type="password" value={draft.clientSecret} onChange={clientSecret => change({ clientSecret })} error={errorOf("signIn.clientSecret")}
        helper={planned ? "Cleared after the plan was made. Type it only to make a new plan." : "Sent to the server once, to put into the broker's Secret."} />
      {draft.provider === "google" && text("domain", "Google Workspace domain", "Only accounts of this domain can sign in.", "example.com")}
      {draft.provider === "oidc" && (
        <Field label="Claims that a token must have" error={fieldError("signIn.require", errorOf("signIn.require"))} helper="Only people whose ID token has these can sign in, such as hd = example.com or org_id = org_123.">
          <KeyValueField id={fieldID("signIn.require")} value={draft.claims} onChange={claims => change({ claims: claims as Record<string, string> })} addLabel="Add a claim" keyLabel="Claim" />
        </Field>
      )}
    </>
  );
}

function AdministratorsStep({ wizard }: { wizard: AccessWizardState }) {
  return (
    <TextField field="administrators" label="Administrators" multiline value={wizard.draft.administrators} onChange={administrators => wizard.change({ administrators })} error={wizard.errorOf("administrators")}
      helper="One email on each line, as the provider knows it. An administrator can't confirm a privileged role for themselves." />
  );
}

function RouteStep({ wizard }: { wizard: AccessWizardState }) {
  const { draft, change, errorOf } = wizard;
  return (
    <>
      <Checkbox checked={draft.withRoute} onChange={withRoute => change({ withRoute })} label="Make a route with the Gateway API" />
      {draft.withRoute ? (
        <>
          <TextField field="route.gatewayClassName" label="Gateway class" value={draft.gatewayClassName} onChange={gatewayClassName => change({ gatewayClassName })} error={errorOf("route.gatewayClassName")} placeholder="envoy" />
          <Field label="Annotations" error={fieldError("route.annotations", errorOf("route.annotations"))}>
            <KeyValueField id={fieldID("route.annotations")} value={draft.annotations} onChange={annotations => change({ annotations: annotations as Record<string, string> })} addLabel="Add an annotation" />
          </Field>
        </>
      ) : <p className="text-sm text-muted-foreground">Put something of your own in front of the broker, which answers at {addressOf(draft)} with HTTPS.</p>}
    </>
  );
}

/** What to run where the server can't apply the plan. */
function inPlace(draft: AccessDraft, namespace: string): InPlace[] {
  const secret = `--secret-file secrets.enc.yaml --secret-name ${draft.name} --secret-namespace ${namespace}`;
  return [
    { text: "Make the signing key, into a file that SOPS encrypts.", command: `telltale access signing-key create ${secret}` },
    draft.provider === "google"
      ? { text: "Make the Google client and keep its secret in the same file. It asks for the project and a name.", command: `telltale access oauth-client create google --redirect ${redirectOf(draft)} ${secret}` }
      : { text: "Add the client secret to the same file, under the name that the Secret manifest above gives it.", command: "sops edit secrets.enc.yaml" },
    { text: "Create the Secret.", command: "sops --decrypt secrets.enc.yaml | kubectl apply -f -" },
    { text: "Save the AccessBroker manifest above as broker.yaml, and create it.", command: "kubectl apply -f broker.yaml" },
  ];
}

export function AccessWizard({ state }: { state: SetupOn }) {
  const wizard = useWizard<AccessDraft, AccessStepId>({
    initial: EMPTY_ACCESS, ids: IDS, copy: COPY, summary, validate: accessErrors, stepOf: accessStepOf, inputOf: accessInputOf,
    forget: draft => ({ ...draft, clientSecret: "" }),
    plan: draft => planAccess(accessRequest(draft)),
    replanFrom: "signIn",
  });
  return (
    <WizardFrame wizard={wizard}>
      {wizard.current === "address" && <AddressStep wizard={wizard} />}
      {wizard.current === "signIn" && <SignInStep wizard={wizard} />}
      {wizard.current === "administrators" && <AdministratorsStep wizard={wizard} />}
      {wizard.current === "route" && <RouteStep wizard={wizard} />}
      {wizard.current === "review" && wizard.plan && (
        <PlanReview plan={wizard.plan} state={state} runPath={run => `/setup/access/${encodeURIComponent(run)}`} lose={wizard.lose} refuse={wizard.refuse}
          secretNote="Enter the client secret again, and review."
          commands={inPlace(wizard.draft, wizard.plan.manifests[0]?.namespace || state.namespace || "<namespace>")} />
      )}
    </WizardFrame>
  );
}
