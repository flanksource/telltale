import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Button, Combobox, Field, Loading } from "@flanksource/clicky-ui/components";
import { loadInvocation } from "./invocation";
import { MethodTree } from "./MethodTree";
import { RetryError } from "./RetryError";
import type { MethodEvent } from "./results";

const identity = (event: MethodEvent) => `${event.key}:${event.threadId}:${event.frame}`;

export function InvocationView({ mount, stream, rows }: { mount: string; stream: string; rows: Record<string, unknown>[] }) {
  const [selected, setSelected] = useState<MethodEvent>();
  const choices: Array<[string, MethodEvent]> = [...new Map(rows.filter((row): row is Record<string, unknown> & MethodEvent => typeof row.frame === "number" && typeof row.threadId === "number" && typeof row.kind === "string").map(event => [identity(event), event])).entries()];
  if (selected && !choices.some(([id]) => id === identity(selected))) choices.unshift([identity(selected), selected]);
  const query = useQuery({ queryKey: ["jvm-invocation", mount, stream, selected?.key, selected?.threadId, selected?.frame], queryFn: ({ signal }) => loadInvocation({ mount, stream, seed: selected!, signal }), enabled: !!selected, retry: false });
  return <details open className="max-h-96 shrink-0 overflow-auto border-b p-2"><summary className="cursor-pointer text-sm font-medium">Method invocation</summary>
    <div className="space-y-2 py-2">
      <Field label="Load a call from this result page" htmlFor="invocation-call" helper="Loads the parent invocation and nested calls across all result pages, independently of search and filters. Missing events and truncated values remain marked.">
        <Combobox id="invocation-call" ariaLabel="Call to load" allowCustomValue={false} placeholder="Choose a call" value={selected ? identity(selected) : ""} onChange={id => setSelected(choices.find(([choice]) => choice === id)?.[1])}
          options={choices.map(([id, event]) => ({ value: id, label: `${event.class}.${event.method} · thread ${event.threadId} · frame ${event.frame}` }))} />
      </Field>
      {query.isFetching && <Loading label="Loading invocation snapshot…" />}
      {query.error && <RetryError title="Invocation unavailable" query={query} />}
      {selected && <Button size="sm" variant="outline" disabled={query.isFetching} onClick={() => void query.refetch()}>Refresh invocation</Button>}
      {query.data && <MethodTree events={query.data} />}
    </div>
  </details>;
}
