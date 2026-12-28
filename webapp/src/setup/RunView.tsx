import { useEffect, useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import { Loading } from "@flanksource/clicky-ui/components";
import { Badge, Callout, CodeBlock } from "@flanksource/clicky-ui/data";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { fetchRun, isStatus, setupKeys, type Part, type Run, type RunEvent } from "./api";
import { AppLink, Command, ExternalLink } from "./parts";
import { useSession } from "./session";

const TITLES: Record<Part, Record<Run["state"], string>> = {
  access: { running: "Creating the access broker", done: "The access broker is ready", failed: "The access broker was not created" },
  vault: { running: "Creating the vault's settings", done: "The vault's settings are created", failed: "The vault's settings were not created" },
};

/** An access run that is done can leave a broker that doesn't run yet. */
const notReady = (part: Part, { state, result }: Run) => part === "access" && state === "done" && result?.ready !== true;

const STATES: Record<Run["state"], { label: string; tone: "info" | "success" | "danger" }> = {
  running: { label: "Running", tone: "info" },
  done: { label: "Done", tone: "success" },
  failed: { label: "Failed", tone: "danger" },
};

/** The run, polled each second while it runs. A 401 shows the code entry, and the same run is read again after it. */
function useRun(run: string) {
  const { locked, expire } = useSession();
  const query = useQuery({
    queryKey: setupKeys.run(run),
    queryFn: ({ signal }) => fetchRun(run, signal),
    enabled: !locked,
    retry: false,
    refetchOnWindowFocus: false,
    refetchInterval: current => {
      if (current.state.data && current.state.data.state !== "running") return false;
      return isStatus(current.state.error, 401) || isStatus(current.state.error, 404) ? false : 1_000;
    },
  });
  const unauthorized = isStatus(query.error, 401);
  useEffect(() => {
    if (unauthorized) expire();
  }, [unauthorized, query.errorUpdatedAt]);
  return query;
}

function Events({ events }: { events: RunEvent[] }) {
  return (
    <div role="log" aria-label="Progress" className="space-y-1">
      <ol className="divide-y divide-border rounded-md border border-border text-sm">
        {events.map((event, index) => (
          <li key={`${event.at}/${index}`} className="space-y-1 px-3 py-2">
            <div className="flex flex-wrap items-baseline justify-between gap-2">
              <span className="font-medium">{event.call}</span>
              <time dateTime={event.at} className="text-xs text-muted-foreground">{new Date(event.at).toLocaleTimeString()}</time>
            </div>
            {(event.options ?? []).map(option => <div key={option.name} className="break-all font-mono text-xs text-muted-foreground">{option.name}: {option.value}</div>)}
            {event.note && <div className="text-xs">{event.note}</div>}
          </li>
        ))}
      </ol>
    </div>
  );
}

function Finish({ result }: { result: NonNullable<Run["result"]> }) {
  return (
    <div className="space-y-4">
      {result.address && <p className="text-sm">Address: <ExternalLink href={result.address}>{result.address}</ExternalLink></p>}
      {(result.next ?? []).length > 0 && (
        <div className="space-y-2">
          <h3 className="text-sm font-semibold">What to do next</h3>
          {result.next!.map(next => (
            <div key={next.title} className="space-y-1">
              <p className="text-sm">{next.title}</p>
              <Command command={next.command} label={`Copy: ${next.title}`} />
            </div>
          ))}
        </div>
      )}
      {(result.files ?? []).length > 0 && (
        <div className="space-y-2">
          <h3 className="text-sm font-semibold">Files</h3>
          <p className="text-xs text-muted-foreground">None of these has a secret in it.</p>
          {result.files!.map(file => (
            <div key={file.name} className="space-y-1">
              <p className="font-mono text-xs">{file.name}</p>
              <CodeBlock language="yaml" source={file.text} copyable downloadable downloadFilename={file.name} />
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

export function RunView({ part, run }: { part: Part; run: string }) {
  const query = useRun(run);
  const heading = useRef<HTMLHeadingElement>(null);
  const state = query.data?.state;
  useEffect(() => heading.current?.focus(), [state]);
  const back = <p><AppLink to="/setup">Back to setup</AppLink></p>;
  if (!query.data) {
    if (!query.error) return <Loading variant="centered" label="Reading the run…" />;
    return (
      <div className="max-w-3xl space-y-3">
        <InlineError title="The run could not be read" error={query.error} onRetry={() => void query.refetch()} retrying={query.isFetching} />
        {isStatus(query.error, 404) && <p className="text-sm text-muted-foreground">The server no longer has this run. Setup shows what is there now.</p>}
        {back}
      </div>
    );
  }
  const { events, error, result } = query.data;
  const latest = events?.at(-1)?.call;
  return (
    <div className="max-w-3xl space-y-4">
      <header className="space-y-1">
        <h2 ref={heading} tabIndex={-1} className="text-lg font-semibold outline-none">{notReady(part, query.data) ? "The access broker is created, and not ready yet" : TITLES[part][query.data.state]}</h2>
        <p role="status" aria-label="Run state" className="flex flex-wrap items-center gap-2 text-sm text-muted-foreground">
          <Badge size="sm" variant="soft" tone={STATES[query.data.state].tone}>{STATES[query.data.state].label}</Badge>
          {query.data.state === "running" && latest}
        </p>
      </header>
      {error && <div role="alert"><Callout variant="caution" label="What went wrong"><p className="whitespace-pre-wrap break-words">{error}</p></Callout></div>}
      {query.error && !isStatus(query.error, 401) && <InlineError title="The run could not be read again" error={query.error} />}
      {events && events.length > 0 && <Events events={events} />}
      {notReady(part, query.data) && (
        <Callout variant="warning" title="Not ready yet">Signing in works once it is ready. <AppLink to="/setup">See its state in setup</AppLink></Callout>
      )}
      {query.data.state === "done" && result && <Finish result={result} />}
      {query.data.state !== "running" && back}
    </div>
  );
}
