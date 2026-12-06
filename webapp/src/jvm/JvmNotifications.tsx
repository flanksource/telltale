import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Button, Field, InputField, Workspace } from "@flanksource/clicky-ui/components";
import { DataTable, type DataTableColumn } from "@flanksource/clicky-ui/data";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { call } from "./api";
import { goDurationMs } from "./captures";
import { JvmCaptureResults } from "./JvmCaptureResults";
import { JvmRecordings } from "./JvmRecordings";
import { RetryError } from "./RetryError";
import { useSearchState, type SearchState } from "./state";
import { StoredStateNotice } from "./StoredStateNotice";
import { useRecordings } from "./useRecordings";

interface Subscriber extends Record<string, unknown> { id: string; mbean: string; queued: number; dropped: number; active: boolean }

const KEYS = ["objectName", "mbean", "notificationTypes", "recording", "recordingFilter", "recordingState"] as const;
const SELECTION = ["recording"] as const;
const DEFAULT_MBEAN = "java.lang:type=GarbageCollector,*";
const MAX_CAPACITY = 50000;
const subscriberColumns: DataTableColumn<Subscriber>[] = [
  { key: "mbean", label: "MBean", minWidth: 180, sortable: true },
  { key: "queued", label: "Queued", align: "right", sortable: true },
  { key: "dropped", label: "Dropped", align: "right", sortable: true },
  { key: "active", label: "Active", render: (_, row) => row.active ? "Yes" : "No" },
];

function validDuration(duration: string) {
  try { return goDurationMs(duration) > 0; } catch { return false; }
}

export function JvmNotifications({ agent }: { agent: string }) {
  const [url, change] = useSearchState(KEYS, SELECTION);
  const [mbean, setMBean] = useState(() => url.objectName ?? url.mbean ?? DEFAULT_MBEAN);
  const [types, setTypes] = useState(url.notificationTypes ?? "");
  const [duration, setDuration] = useState("5m");
  const [capacity, setCapacity] = useState("500");
  const selected = url.recording ?? "";
  const { query, recordings, start, stop, stoppingId, stopFailure, bookkeeping, forgetBookkeeping } = useRecordings(agent, "jvm_notifications");
  const active = recordings.find(row => row.run.runId === selected);
  const write = (next: SearchState<(typeof KEYS)[number]>) => change({ ...url, ...next });
  const size = Number(capacity);
  const ready = !!mbean.trim() && validDuration(duration) && Number.isInteger(size) && size >= 1 && size <= MAX_CAPACITY;
  const arm = () => start.mutate({ duration, traces: { jvm_notifications: { enabled: true, target: { seam: "agent", agent }, mbean: mbean.trim(), types: types.split(",").map(value => value.trim()).filter(Boolean), capacity: size } } }, { onSuccess: run => write({ recording: run.runId }) });
  const form = <form className="space-y-3 rounded border p-3" onSubmit={event => { event.preventDefault(); arm(); }}>
    <p className="text-sm text-muted-foreground">Record JMX notifications and decoded garbage collections into a durable capture.</p>
    <Field label="MBean object name or pattern" htmlFor="notification-mbean" required><InputField id="notification-mbean" required value={mbean} onChange={value => { setMBean(value); write({ mbean: value, objectName: "" }); }} /></Field>
    <Field label="Notification type prefixes" htmlFor="notification-types"><InputField id="notification-types" value={types} onChange={value => { setTypes(value); write({ notificationTypes: value }); }} placeholder="Comma-separated; blank captures all types" /></Field>
    <div className="grid gap-3 sm:grid-cols-2">
      <Field label="Capture duration" htmlFor="notification-duration" required><InputField id="notification-duration" required invalid={!validDuration(duration)} value={duration} onChange={setDuration} /></Field>
      <Field label="Buffer capacity" htmlFor="notification-capacity" required helper={`1 to ${MAX_CAPACITY.toLocaleString()} notifications.`}><InputField id="notification-capacity" required type="number" min={1} max={MAX_CAPACITY} step={1} value={capacity} onChange={setCapacity} /></Field>
    </div>
    {start.error && <InlineError title="Could not arm the recording" error={start.error} />}
    {bookkeeping !== undefined && <StoredStateNotice title="The recording is armed, but this browser could not remember it" error={bookkeeping} onForgotten={forgetBookkeeping} />}
    <Button type="submit" disabled={start.isPending || !ready} loading={start.isPending}>Arm recording</Button>
  </form>;
  return <Workspace className="h-full min-h-0 flex-1 rounded border" storageKey={`telltale.jvm.${agent}.notifications`} panes={[
    { id: "recordings", label: "Notification recordings", location: "center", collapsible: false, contentClassName: "flex min-h-0 flex-col gap-4 overflow-auto p-3", content: <>{form}<JvmRecordings recordings={recordings} loading={query.isPending} refreshing={query.isFetching} error={query.error} selected={selected} onSelect={row => write({ recording: row.run.runId })} onRefresh={() => void query.refetch()}
      filter={url.recordingFilter ?? ""} onFilterChange={recordingFilter => write({ recordingFilter })} state={url.recordingState ?? ""} onStateChange={recordingState => write({ recordingState })} /></> },
    { id: "events", label: "Notification stream", location: "bottom", height: 400, contentClassName: "flex min-h-0 flex-col overflow-hidden p-3", content: <JvmCaptureResults agent={agent} recording={active} stop={run => stop.mutate(run)} stopping={stoppingId === active?.run.runId} stopFailure={stopFailure} /> },
    { id: "subscribers", label: "Active subscribers", location: "right", width: 350, minWidth: 280, contentClassName: "flex min-h-0 flex-col overflow-auto p-3", content: <Subscribers agent={agent} /> },
  ]} />;
}

function Subscribers({ agent }: { agent: string }) {
  const subscribers = useQuery({ queryKey: ["jvm-notification-subscribers", agent], queryFn: ({ signal }) => call(agent, "jvm.notifications.list", {}, { signal }) as Promise<Subscriber[]>, refetchInterval: 2000, retry: false });
  return <div className="flex h-full min-h-64 min-w-0 flex-col gap-3"><p className="text-xs text-muted-foreground">Subscribers held by this JVM. Queued and dropped counts expose buffer pressure.</p>
    {subscribers.error && <RetryError title="Subscribers unavailable" query={subscribers} />}
    <DataTable columns={subscriberColumns} data={subscribers.data ?? []} getRowId={row => row.id} loading={subscribers.isPending} emptyMessage="No active notification subscribers" />
  </div>;
}
