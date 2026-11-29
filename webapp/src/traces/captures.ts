import type { TraceRef } from "./api";

type Entry = [key: string, text: string];

function scalarText(value: string | number | boolean): string {
  if (typeof value === "number") return Number.isInteger(value) ? value.toLocaleString() : String(value);
  return String(value);
}

function collect(value: Record<string, unknown>, prefix: string, entries: Entry[], seen: Map<string, number>) {
  for (const [name, field] of Object.entries(value)) {
    const path = `${prefix}${name}`;
    if (field === null || field === undefined) continue;
    if (typeof field === "object" && !Array.isArray(field) && Object.keys(field).length > 0) {
      collect(field as Record<string, unknown>, `${path}.`, entries, seen);
      continue;
    }
    const occurrences = (seen.get(path) ?? 0) + 1;
    seen.set(path, occurrences);
    const key = occurrences === 1 ? path : `${path} (${occurrences})`;
    if (Array.isArray(field)) entries.push([key, `${field.length} ${field.length === 1 ? "item" : "items"}`]);
    else if (typeof field === "object") entries.push([key, "{}"]);
    else entries.push([key, scalarText(field as string | number | boolean)]);
  }
}

/**
 * A capture's summary as key and text pairs: scalars as they are (integers grouped, other numbers exactly),
 * arrays by length, empty objects as "{}", nested objects by dotted key. A key two paths share gets a "(2)" suffix.
 */
export function summaryEntries(summary: Record<string, unknown> | undefined): Entry[] {
  const entries: Entry[] = [];
  if (summary) collect(summary, "", entries, new Map());
  return entries;
}

/** The records page of ref's stream within run, over the capture's own sequence window. */
export function recordsHref(run: string, ref: TraceRef): string {
  const window = new URLSearchParams();
  if (ref.afterSeq) window.set("afterSeq", String(ref.afterSeq));
  if (ref.toSeq) window.set("toSeq", String(ref.toSeq));
  const query = window.toString();
  return `/records/${encodeURIComponent(run)}/${encodeURIComponent(ref.kind)}/${encodeURIComponent(ref.stream)}${query ? `?${query}` : ""}`;
}
