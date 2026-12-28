import { createContext, useContext, useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { Button, Panel } from "@flanksource/clicky-ui/components";
import { createSession, printCode, type SetupState } from "./api";
import { fieldID } from "./model";
import { Command, TextField } from "./parts";

interface Session {
  /** There is no session: the code entry is shown, and what is under it waits, hidden. */
  locked: boolean;
  /** A request was answered 401. */
  expire: () => void;
}

const SessionContext = createContext<Session | null>(null);

export function useSession(): Session {
  const session = useContext(SessionContext);
  if (!session) throw new Error("setup pages render inside a SessionGate");
  return session;
}

/** Asks for a new code, which only the server's log shows. */
function NewCode() {
  const [pending, setPending] = useState(false);
  const [said, setSaid] = useState<{ failed: boolean; text: string }>();
  const ask = async () => {
    setPending(true);
    setSaid(undefined);
    try {
      await printCode();
      setSaid({ failed: false, text: "A new code is in the server's log. The last one no longer works." });
    } catch (failure) {
      setSaid({ failed: true, text: failure instanceof Error ? failure.message : String(failure) });
    }
    setPending(false);
  };
  return (
    <div className="space-y-2">
      <p className="text-sm text-muted-foreground">If the code was used already, or your session ended, have a new one printed. What you typed here stays.</p>
      <Button type="button" variant="outline" size="sm" loading={pending} onClick={() => void ask()}>Print a new code</Button>
      <p role="status" className={said?.failed ? "text-sm text-destructive" : "text-sm"}>{said?.text}</p>
    </div>
  );
}

function CodeEntry({ namespace, onSignIn }: { namespace: string; onSignIn: (code: string) => Promise<void> }) {
  const [code, setCode] = useState("");
  const [error, setError] = useState<string>();
  const [pending, setPending] = useState(false);
  useEffect(() => document.getElementById(fieldID("code"))?.focus(), []);
  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!code.trim()) {
      setError("Enter the code.");
      return;
    }
    setPending(true);
    setError(undefined);
    try {
      await onSignIn(code.trim());
    } catch (failure) {
      setError(failure instanceof Error ? failure.message : String(failure));
      setPending(false);
    }
  };
  return (
    <Panel title="Sign in to setup" className="max-w-2xl" bodyClassName="space-y-3">
      <p className="text-sm">The server prints a one-time code to its log when it starts. A code works once, for an hour.</p>
      <p className="text-sm text-muted-foreground">Look in the terminal where the server runs, or in its log:</p>
      <Command command={`kubectl logs ${namespace ? `-n ${namespace} ` : ""}deploy/<release>-server -c setup`} />
      <form onSubmit={submit} className="space-y-3" noValidate>
        <TextField field="code" label="One-time code" value={code} onChange={setCode} error={error} autoComplete="one-time-code" />
        <Button type="submit" loading={pending}>Continue</Button>
      </form>
      <NewCode />
    </Panel>
  );
}

/**
 * Keeps the setup pages behind a session. Once a session opened them they stay
 * mounted, hidden, while the code is asked for again, so that nothing typed is lost.
 */
export function SessionGate({ state, refetch, children }: {
  state: Extract<SetupState, { enabled: true }>;
  refetch: () => Promise<{ data?: SetupState; error: unknown }>;
  children: ReactNode;
}) {
  const [expired, setExpired] = useState(false);
  const locked = expired || !state.signedIn;
  const opened = useRef(false);
  if (!locked) opened.current = true;

  const content = useRef<HTMLDivElement>(null);
  const wasLocked = useRef(locked);
  useEffect(() => {
    if (wasLocked.current && !locked) content.current?.focus();
    wasLocked.current = locked;
  }, [locked]);

  const signIn = async (code: string) => {
    await createSession(code);
    const fresh = await refetch();
    if (fresh.error) throw fresh.error;
    if (!fresh.data?.enabled || !fresh.data.signedIn) {
      throw new Error("The code was accepted, but the browser did not keep the session cookie. Open this page over HTTPS or on localhost, and restart the server for a new code.");
    }
    setExpired(false);
  };

  return (
    <SessionContext.Provider value={{ locked, expire: () => setExpired(true) }}>
      {locked && <CodeEntry namespace={state.namespace} onSignIn={signIn} />}
      {opened.current && <div ref={content} tabIndex={-1} hidden={locked} className="outline-none">{children}</div>}
    </SessionContext.Provider>
  );
}
