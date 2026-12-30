import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { Button, Loading } from "@flanksource/clicky-ui/components";
import { pageSettings } from "./api";
import type { Door, Form, OpenDoor } from "./door";
import { Frame, NoAppYet, Problem, Promises } from "./parts";
import { Vaults } from "./Vaults";

function SignForm({ door, form }: { door: Door; form: Form }) {
  const at = useRef<HTMLDivElement>(null);
  useEffect(() => (at.current ? door.show(form, at.current) : undefined), [door, form]);
  return <div ref={at} className="flex min-h-96 justify-center" />;
}

function Welcome({ door, form }: { door: Door; form: Form }) {
  return (
    <Frame wide>
      <div className="grid items-start gap-10 md:grid-cols-2">
        <div className="space-y-6">
          <h1 className="text-balance text-3xl font-semibold tracking-tight sm:text-4xl">{form === "sign-up" ? "Start a vault with your iPhone" : "Your vaults"}</h1>
          <p className="leading-relaxed text-muted-foreground">{form === "sign-up" ? "Sign up, name your vault, and scan a code. Your iPhone makes the keys, and we run the vault's record for you." : "Sign in to see them, or to start another one."}</p>
          <Promises />
          {form === "sign-up" && <NoAppYet />}
        </div>
        <div className="space-y-3">
          <SignForm key={form} door={door} form={form} />
          <p className="text-center text-sm text-muted-foreground">This account lists your vaults. It can't open them.</p>
        </div>
      </div>
    </Frame>
  );
}

function Opened({ door, production, form }: { door: Door; production: boolean; form: Form }) {
  const person = useSyncExternalStore(door.watch, door.person);
  const [isLeaving, setLeaving] = useState(false);
  const signOut = () => { setLeaving(true); void door.signOut().finally(() => setLeaving(false)); };
  if (!person) return <Welcome door={door} form={form} />;
  return (
    <Frame aside={<span className="flex min-w-0 items-center gap-2 text-sm"><span className="truncate text-muted-foreground">{person.name}</span><Button type="button" size="sm" variant="ghost" loading={isLeaving} onClick={signOut}>Sign out</Button></span>}>
      <Vaults key={person.id} person={person} production={production} onSignOut={signOut} />
    </Frame>
  );
}

function Opening({ openDoor, form }: { openDoor: OpenDoor; form: Form }) {
  const settings = useQuery({ queryKey: ["page"], queryFn: pageSettings, staleTime: Infinity });
  const key = settings.data?.publishableKey;
  const door = useQuery({ queryKey: ["door", key], queryFn: () => openDoor(key!), enabled: key !== undefined, staleTime: Infinity, gcTime: Infinity });
  if (settings.data && door.data) return <Opened door={door.data} production={settings.data.production} form={form} />;
  if (settings.error) return <Frame><Problem onRetry={() => void settings.refetch()}>{settings.error.message}</Problem></Frame>;
  if (door.error) return <Frame><Problem onRetry={() => void door.refetch()}>Clerk, which signs you in, can't be reached. A blocker in your browser can cause that too.</Problem></Frame>;
  return <Frame><Loading variant="centered" label="One moment" /></Frame>;
}

/** The page of whoever signs up, or comes back. */
export function AccountPage({ openDoor, path = window.location.pathname }: { openDoor: OpenDoor; path?: string }) {
  const [client] = useState(() => new QueryClient({ defaultOptions: { queries: { retry: false, networkMode: "always" }, mutations: { networkMode: "always" } } }));
  return <QueryClientProvider client={client}><Opening openDoor={openDoor} form={path === "/sign-in" ? "sign-in" : "sign-up"} /></QueryClientProvider>;
}
