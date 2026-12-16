import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { Button, Checkbox, DetailEmptyState, Field, FilterBar, InputField } from "@flanksource/clicky-ui/components";
import { Callout, DataTable, type DataTableColumn } from "@flanksource/clicky-ui/data";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { call } from "./api";
import { useSearchState } from "./state";
import { formatBytes } from "../top/groups";

interface HeapClass extends Record<string, unknown> { rank: number; className: string; instances: number; bytes: number; loader?: string }
/** jvm.heap.histogram: whole-heap totals, and the classes matching the pattern cut to top, largest first. */
interface HeapHistogram { collectedAt: string; live: boolean; totalInstances: number; totalBytes: number; matched: number; rows: HeapClass[] }

const KEYS = ["classPattern"] as const;
const POSITIVE_INTEGER = /^[1-9]\d*$/;

const columns: DataTableColumn<HeapClass>[] = [
  { key: "rank", label: "#", align: "right", sortable: true },
  { key: "className", label: "Class", minWidth: 240, sortable: true, render: (_, row) => <span className="break-all font-mono">{row.className}</span> },
  { key: "instances", label: "Instances", align: "right", sortable: true, render: (_, row) => row.instances.toLocaleString() },
  { key: "bytes", label: "Bytes", align: "right", sortable: true, render: (_, row) => formatBytes(row.bytes) },
  { key: "loader", label: "Module or loader", sortable: true, render: (_, row) => row.loader ?? "—" },
];

function Summary({ histogram }: { histogram: HeapHistogram }) {
  return <p role="status" className="text-sm text-muted-foreground">
    {histogram.live ? "Live objects" : "All objects"} · {formatBytes(histogram.totalBytes)} in {histogram.totalInstances.toLocaleString()} instances · {histogram.matched} classes matched · {new Date(histogram.collectedAt).toLocaleString()}
  </p>;
}

/** jvm.heap.histogram: the heap's classes by retained bytes, read through GC.class_histogram. */
export function JvmHeapHistogram({ agent }: { agent: string }) {
  const [url, change] = useSearchState(KEYS);
  const classPattern = url.classPattern ?? "";
  const [rows, setRows] = useState("100");
  const [live, setLive] = useState(false);
  const valid = POSITIVE_INTEGER.test(rows);
  const read = useMutation({
    mutationFn: () => call(agent, "jvm.heap.histogram", { top: Number(rows), ...(classPattern.trim() ? { classPattern: classPattern.trim() } : {}), live }) as Promise<HeapHistogram>,
  });
  return <div className="flex min-w-0 flex-col gap-3">
    <p className="text-sm text-muted-foreground">Classes by retained bytes, largest first. Totals cover the whole heap.</p>
    <FilterBar overflowMode="wrap" search={{ value: classPattern, onChange: classPattern => change({ classPattern }), debounceMs: 0, ariaLabel: "Class pattern", placeholder: "com.example.*" }}
      trailing={<Button type="button" size="sm" disabled={!valid || read.isPending} loading={read.isPending} onClick={() => read.mutate()}>Read histogram</Button>}>
      <Field className="w-36" label="Rows" htmlFor="heap-rows" {...(valid ? {} : { error: "Rows must be a positive whole number" })}><InputField id="heap-rows" type="number" min={1} step={1} invalid={!valid} value={rows} onChange={setRows} /></Field>
      <Checkbox checked={live} onChange={setLive} label="Count only live objects" />
    </FilterBar>
    {live && <Callout variant="warning" label="Forces a full GC" className="my-0">Counting only live objects forces a full garbage collection first: a stop-the-world pause on the JVM being diagnosed. Leave it off unless unreachable objects are hiding the answer.</Callout>}
    {read.error && <InlineError title="Heap histogram unavailable" error={read.error} onRetry={() => read.mutate()} retrying={read.isPending} />}
    {read.data && <Summary histogram={read.data} />}
    {read.data
      ? <div className="flex h-96 min-h-0 min-w-0 flex-col"><DataTable data={read.data.rows} columns={columns} defaultSort={{ key: "bytes", dir: "desc" }} getRowId={row => `${row.rank}:${row.className}`} emptyMessage="No classes match this pattern" /></div>
      : !read.error && <DetailEmptyState label="No histogram yet" description="Read the histogram to list the heap's classes. Reading does not pause the JVM unless live counting is on." />}
  </div>;
}
