import { ConnectionsPage as ConnectionEditor } from "@flanksource/clicky-ui/connections";
import { useRouter } from "@flanksource/clicky-ui/rpc";
import { PageSlot } from "../layout/PageSlot";

export default function ConnectionsPage({ selected }: { selected?: string }) {
  const { navigate, renderLink } = useRouter();
  return <div className="flex h-full min-h-0 min-w-0 flex-col gap-3">
    <PageSlot name="nav"><h1 className="whitespace-nowrap text-sm font-semibold" title="Connections from shared and application configuration are read-only here">Connections</h1></PageSlot>
    <PageSlot name="actions">
      <span className="text-sm text-muted-foreground">Workspace connections are editable; shared and application configuration is read-only.</span>
      {renderLink({ to: "/query", children: "Query a connection", className: "ml-auto text-sm text-primary underline" })}
    </PageSlot>
    <div className="min-h-0 flex-1 overflow-auto">
      <ConnectionEditor
        apiBase="/api/v1"
        selected={selected}
        onSelect={id => navigate(id ? `/connections/${encodeURIComponent(id)}` : "/connections")}
        connectionHref={id => `/connections/${encodeURIComponent(id)}`}
        readOnlyHint="Edit the connection in its source configuration file."
      />
    </div>
  </div>;
}
