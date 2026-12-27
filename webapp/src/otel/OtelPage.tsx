import { useEffect, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Loading } from "@flanksource/clicky-ui/components";
import { fetchJSON } from "@flanksource/clicky-ui/profiles";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import {
  fetchForm,
  fetchSources,
  fetchSpanRuns,
  fetchTrace,
  locationHref,
  readLocation,
  type SearchValues,
  type SearchResult,
  type Source,
  TRACES_URL,
} from "./api";
import { OtelTraceSearch, OtelTraceDetail as TraceDetail, useTraceLookup, useTraceSearch } from "@flanksource/clicky-ui/data";
import { otelDurationOf as durationOf } from "@flanksource/clicky-ui/data";
import { PageSlot } from "../layout/PageSlot";

const TITLE = "OpenTelemetry traces";

function Title({ backTo }: { backTo?: string }) {
  const { renderLink } = useRouter();
  return <PageSlot name="nav"><div className="flex min-w-0 items-center gap-3">
    {backTo && renderLink({ to: backTo, children: "Back to trace search", className: "shrink-0 text-sm text-primary underline" })}
    <h1 className="whitespace-nowrap text-sm font-semibold">{TITLE}</h1>
  </div></PageSlot>;
}

function TraceSearch({ sources, traceId, defaults, initial }: { sources: Source[]; traceId?: string; defaults: SearchValues; initial: SearchValues }) {
  const { navigate } = useRouter();
  const client = useQueryClient();
  const [value, setValue] = useState<SearchValues>(initial);
  const [selectedSpan, setSelectedSpan] = useState(() => new URLSearchParams(window.location.search).get("span"));
  useEffect(() => {
    const restore = () => { setSelectedSpan(new URLSearchParams(window.location.search).get("span")); setValue(readLocation(window.location.search, defaults)); };
    window.addEventListener("popstate", restore);
    return () => window.removeEventListener("popstate", restore);
  }, [defaults]);
  const runs = useQuery({ queryKey: ["otel-span-runs"], queryFn: fetchSpanRuns, enabled: !traceId, retry: false });
  const search = useTraceSearch({
    queryKey: ["otel-search", value], enabled: !traceId, baseUrl: TRACES_URL, value,
    read: (url, signal) => fetchJSON<SearchResult>(url, { signal }),
  });
  const lookup = useTraceLookup(TRACES_URL, value);
  const detail = useQuery({
    queryKey: ["otel-trace", value.source, value.run, value.index, value.format, traceId],
    queryFn: () => fetchTrace(value, traceId!),
    enabled: !!traceId,
    retry: false,
  });
  const update = (next: Partial<SearchValues>) => {
    const merged = { ...value, ...next };
    setValue(merged);
    navigate(searchHref("/otel", merged), { replace: true });
  };
  const searchHref = (pathname: string, values: SearchValues) => locationHref(pathname, values, defaults);
  const href = (id: string) => searchHref(`/otel/${encodeURIComponent(id)}`, value);

  if (traceId)
    return (
      <>
        <Title backTo={searchHref("/otel", value)} />
        {detail.isPending && <Loading variant="centered" label="Loading trace…" />}
        {detail.error && <InlineError title="Could not load the trace" error={detail.error} retrying={detail.isFetching} onRetry={() => void detail.refetch()} />}
        {detail.data && <div className="min-h-0 min-w-0 flex-1 overflow-auto"><TraceDetail trace={detail.data} {...(selectedSpan ? { selectedSpanId: selectedSpan } : {})} onSelectSpan={id => { setSelectedSpan(id); const params = new URLSearchParams(window.location.search); params.set("span", id); navigate(`/otel/${encodeURIComponent(traceId)}?${params}`, { replace: true }); }} /></div>}
      </>
    );
  return (
    <>
      <Title />
      <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-auto">
        <OtelTraceSearch value={value} sources={sources} runs={runs.data ?? []} lookup={lookup} {...(search.data ? { result: search.data } : {})} loading={search.isFetching} continuation={search.continuation} scroll={search.scroll} {...(search.error ? { error: search.error.message } : {})} onChange={update} onOpen={id => navigate(href(id))} href={href} onCancel={() => void client.cancelQueries({ queryKey: ["otel-search", value] })} onRetry={search.refresh} />
      </div>
    </>
  );
}

function Page({ children }: { children: ReactNode }) {
  return <div className="flex h-full min-h-0 min-w-0 flex-col gap-3">{children}</div>;
}

export default function OtelPage({ traceId }: { traceId?: string }) {
  const { renderLink } = useRouter();
  const form = useQuery({ queryKey: ["otel-form"], queryFn: fetchForm, retry: false, staleTime: Infinity });
  const sources = useQuery({ queryKey: ["otel-sources"], queryFn: fetchSources, retry: false });
  const failed = form.error ? form : sources.error ? sources : undefined;
  if (failed) {
    return <Page><Title /><InlineError title="Could not load the trace search" error={failed.error} retrying={failed.isFetching} onRetry={() => void failed.refetch()} /></Page>;
  }
  if (!form.data || !sources.data) return <Page><Title /><Loading variant="centered" label="Loading trace search…" /></Page>;
  let initial: SearchValues;
  try {
    initial = readLocation(window.location.search, form.data.defaults);
    durationOf(initial);
  } catch (error) {
    return (
      <Page>
        <Title />
        <InlineError title="Invalid trace search URL" error={error instanceof Error ? error.message : String(error)} />
        {renderLink({ to: "/otel", children: "Clear search", className: "w-fit underline" })}
      </Page>
    );
  }
  return <Page><TraceSearch key={traceId ?? "search"} sources={sources.data} traceId={traceId} defaults={form.data.defaults} initial={initial} /></Page>;
}
