import { fetchJSON } from "@flanksource/clicky-ui/profiles";
import { otelSearchParams as searchParams, readOtelSearchValues } from "@flanksource/clicky-ui/data";
import type { OtelSearchValues as SearchValues, OtelSearchResult as SearchResult, OtelTrace as Trace, OtelSource as Source, OtelSearchForm as SearchForm } from "@flanksource/clicky-ui/data";
export { searchParams };
export type { OtelSearchValues as SearchValues, OtelSearchResult as SearchResult, OtelTrace as Trace, OtelSource as Source, OtelSearchForm as SearchForm } from "@flanksource/clicky-ui/data";

/** Searches traces, and says what each filter offers. */
export const TRACES_URL = "/api/otel";
export const fetchSources = () => fetchJSON<Source[]>("/api/otel/sources");
export const fetchForm = () => fetchJSON<SearchForm>("/api/otel/form");
export const fetchSpanRuns = () => fetchJSON<{ runs: { runId: string }[] }>("/api/traces?kind=spans").then(({ runs }) => runs.map(run => run.runId));
export const fetchTraces = (value: SearchValues, signal?: AbortSignal) => fetchJSON<SearchResult>(`${TRACES_URL}?${searchParams(value)}`, signal ? { signal } : undefined);
export const fetchTrace = (value: SearchValues, id: string) => fetchJSON<Trace>(`/api/otel/trace/${encodeURIComponent(id)}?${searchParams({source:value.source,run:value.run,index:value.index,format:value.format})}`);

const modeFilters = new Set(["services", "operations", "statuses", "attributes"]);
const searchKeys = new Set([
  ...modeFilters, "and", "source", "run", "index", "format", "minSpans", "traceId",
  "lookback", "from", "until", "minDuration", "maxDuration", "limit", "offset",
]);

export function readLocation(search: string, defaults: SearchValues): SearchValues {
  const values = { ...defaults };
  const filters = new URLSearchParams();
  for (const [key, value] of new URLSearchParams(search)) {
    if (!searchKeys.has(key)) continue;
    if (value === "" && !modeFilters.has(key)) {
      values[key] = undefined;
      filters.delete(key);
    } else {
      filters.append(key, value);
    }
  }
  return { ...values, ...readOtelSearchValues(filters) };
}

export function locationHref(pathname: string, values: SearchValues, defaults: SearchValues): string {
  const params = searchParams(values);
  // Preserve cleared defaults in route URLs while keeping them out of API requests.
  for (const key of searchParams(defaults).keys()) {
    if (searchKeys.has(key) && !params.has(key)) params.set(key, modeFilters.has(key) ? "{}" : "");
  }
  const query = params.toString();
  return query ? `${pathname}?${query}` : pathname;
}
