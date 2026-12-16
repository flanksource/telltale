import { useRouter } from "@flanksource/clicky-ui/rpc";
import { PageSlot } from "../layout/PageSlot";
import { TraceRecords } from "../traces/TraceRecords";

export default function RecordsPage({ run, kind, stream }: { run: string; kind: string; stream: string }) {
  const { renderLink } = useRouter();
  return <div className="flex h-full min-h-0 min-w-0 flex-col gap-3">
    <PageSlot name="nav"><div className="flex min-w-0 items-center gap-3">
      {renderLink({ to: `/?run=${encodeURIComponent(run)}`, children: "Back to trace run", className: "shrink-0 text-sm text-primary underline" })}
      <h1 className="truncate text-sm font-semibold">Query {kind} records</h1>
    </div></PageSlot>
    <PageSlot name="actions"><span className="min-w-0 break-all text-sm text-muted-foreground">{run} · {stream}</span></PageSlot>
    <div className="min-h-0 flex-1"><TraceRecords run={run} kind={kind} stream={stream} /></div>
  </div>;
}
