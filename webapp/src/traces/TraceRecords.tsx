import { useQuery } from "@tanstack/react-query";
import { QueryBrowser } from "@flanksource/clicky-ui/data";
import { Loading, type JsonSchemaObject } from "@flanksource/clicky-ui/components";
import { fetchJSON } from "@flanksource/clicky-ui/profiles";
import { runMount, traceRecordsUrl, type TraceRef } from "./api";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { executeRecordQuery, recordQueryColumns, type RecordProfileColumn } from "./recordQuery";
import { InvocationView } from "../jvm/InvocationView";

/**
 * `runOnMount` runs the seeded query once when the browser for this recording appears. The seed is the `q` of the address, empty when it has none,
 * and an empty query means every record of the capture, so the browser always allows it. Without `runOnMount` it waits for Search.
 */
export function TraceRecords({ run, kind, stream, runOnMount }: { run: string; kind: string; stream: string; runOnMount?: boolean }) {
  const params = new URLSearchParams(window.location.search);
  const mount = runMount(run);
  const ref: TraceRef = { kind, stream, afterSeq: Number(params.get("afterSeq") ?? 0), toSeq: Number(params.get("toSeq") ?? 0) };
  const url = traceRecordsUrl(mount, ref);
  const schema = useQuery({ queryKey: ["record-query-schema", url], queryFn: async () => {
    const profile = await fetchJSON<{ optionsSchema: JsonSchemaObject; columns: RecordProfileColumn[] }>(url, { headers: { Accept: "application/schema+json" } });
    return { ...profile, columns: recordQueryColumns(profile.columns) };
  }, retry: false });
  return <div className="flex h-full min-h-0 min-w-0 flex-col">
    {schema.isPending && <Loading variant="centered" label="Loading result profile…" />}
    {schema.error && <InlineError title="Could not load the result profile" error={schema.error} retrying={schema.isFetching} onRetry={() => void schema.refetch()} />}
    {schema.data && <QueryBrowser key={url} id={url} title="Records" language="text" queryLabel="Search" allowEmptyQuery runOnMount={runOnMount} initialQuery={params.get("q") ?? ""}
      onQueryChange={q => { const next = new URLSearchParams(window.location.search); if (q) next.set("q", q); else next.delete("q"); window.history.replaceState(null, "", `${window.location.pathname}${next.size ? `?${next}` : ""}`); }}
      optionsSchema={schema.data.optionsSchema} execute={request => executeRecordQuery({ mount, ref, columns: schema.data.columns, request })}
      {...(kind === "jvm_trace" ? { renderResults: ({ result, defaultView }) => <div className="flex min-h-0 flex-1 flex-col"><InvocationView mount={mount} stream={stream} rows={result.rows ?? []} />{defaultView}</div> } : {})}
      className="min-h-0 flex-1"
    />}
  </div>;
}
