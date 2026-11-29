import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Button, Field, InputField, Loading, Modal, Select } from "@flanksource/clicky-ui/components";
import { Badge, DataTable, type DataTableColumn } from "@flanksource/clicky-ui/data";
import { UiFilePlus, UiWarningTriangle } from "@flanksource/clicky-ui/icons";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import { PageSlot } from "../layout/PageSlot";
import { definitionKeys, useDefinition, useDefinitions, useDefinitionSchema, type DefinitionLayer, type DefinitionSchema, type DefinitionSummary, type StoredDefinition } from "./api";
import { DefinitionEditor, LayerBadge } from "./DefinitionEditor";
import { DefinitionNav } from "./DefinitionNav";
import { emptyDefinition } from "./model";

type DefinitionRow = DefinitionSummary & Record<string, unknown>;

function useSaved() {
  const queryClient = useQueryClient();
  const { navigate, pathname } = useRouter();
  return (saved: StoredDefinition) => {
    queryClient.setQueryData(definitionKeys.one(saved.name), saved);
    void queryClient.invalidateQueries({ queryKey: definitionKeys.list });
    const target = `/definitions/${encodeURIComponent(saved.name)}`;
    if (pathname !== target) navigate(target);
  };
}

function NewDefinitionDialog({ open, onClose, onCreate }: { open: boolean; onClose: () => void; onCreate: (name: string, layer: DefinitionLayer, schema: DefinitionSchema) => void }) {
  const schema = useDefinitionSchema();
  const [name, setName] = useState("");
  const writable = schema.data?.layers.filter(layer => layer.writable) ?? [];
  const [layer, setLayer] = useState<DefinitionLayer | "">("");
  const chosen = layer || writable[0]?.name;
  return (
    <Modal open={open} onClose={onClose} title="New trace definition" size="sm">
      {schema.isPending && <Loading label="Loading the definition schema…" />}
      {schema.isError && <InlineError title="Could not load the definition schema" error={schema.error} retrying={schema.isFetching} onRetry={() => void schema.refetch()} />}
      {schema.data && (
        <form className="space-y-3" onSubmit={event => { event.preventDefault(); if (chosen) onCreate(name.trim(), chosen, schema.data); }}>
          <Field label="Name" htmlFor="new-definition-name" helper="The file name, and the prefix of each capture's default name.">
            <InputField id="new-definition-name" value={name} onChange={setName} placeholder="checkout" autoFocus />
          </Field>
          <Field label="Save to" htmlFor="new-definition-layer">
            <Select id="new-definition-layer" value={chosen ?? ""} onChange={event => setLayer(event.target.value as DefinitionLayer)} options={writable.map(candidate => ({ value: candidate.name, label: `${candidate.name} (${candidate.dir})` }))} />
          </Field>
          {writable.length === 0 && <InlineError title="Cannot create a definition" error="The server offers no writable layer to save a definition to." />}
          <Button type="submit" disabled={!name.trim() || !chosen}>Create</Button>
        </form>
      )}
    </Modal>
  );
}

const definitionColumns = (renderLink: ReturnType<typeof useRouter>["renderLink"]): DataTableColumn<DefinitionRow>[] => [
  { key: "name", label: "Name", render: (_, row) => renderLink({ to: `/definitions/${encodeURIComponent(row.name)}`, className: "font-medium text-primary underline-offset-4 hover:underline", children: row.name }) },
  { key: "layer", label: "Layer", render: (_, row) => <LayerBadge layer={row.layer} /> },
  {
    key: "description", label: "Description", grow: true, minWidth: 200,
    render: (_, row) => row.problem
      ? <Badge tone="danger" icon={UiWarningTriangle} wrap>{row.problem}</Badge>
      : <span className="text-muted-foreground">{row.description}</span>,
  },
  ...(["proxy", "instrument", "collect"] as const).map((section): DataTableColumn<DefinitionRow> => ({
    key: section, label: section[0]!.toUpperCase() + section.slice(1), align: "right",
    render: (_, row) => <span aria-label={`${section} captures`}>{row.counts[section]}</span>,
  })),
];

function DefinitionList() {
  const definitions = useDefinitions();
  const { renderLink } = useRouter();
  const onSaved = useSaved();
  const [dialogOpen, setDialogOpen] = useState(false);
  const [creating, setCreating] = useState<{ name: string; layer: DefinitionLayer; schema: DefinitionSchema } | null>(null);
  if (creating) {
    return (
      <DefinitionEditor schema={creating.schema} source={{ name: creating.name, layer: creating.layer, resourceVersion: "", definition: emptyDefinition(creating.name), entries: [] }} onSaved={onSaved} onDiscard={() => setCreating(null)} />
    );
  }
  return (
    <div className="flex h-full min-h-0 flex-col gap-3">
      <PageSlot name="nav"><h1 className="whitespace-nowrap text-sm font-semibold" title="What telltale traces, kept apart from any one run of it: proxies, instrumentation and collectors">Trace definitions</h1></PageSlot>
      <PageSlot name="actions">
        <span className="min-w-0 text-sm text-muted-foreground">A run names a definition and adds its command or pid and duration.</span>
        <Button type="button" size="sm" className="ml-auto" onClick={() => setDialogOpen(true)}><UiFilePlus className="mr-1" />New definition</Button>
      </PageSlot>
      {definitions.isError && <InlineError title="Could not list the trace definitions" error={definitions.error} retrying={definitions.isFetching} onRetry={() => void definitions.refetch()} />}
      {!definitions.isError && (
        <div className="min-h-0 flex-1">
          <DataTable
            data={(definitions.data ?? []) as DefinitionRow[]}
            columns={definitionColumns(renderLink)}
            getRowId={row => `${row.layer}:${row.name}`}
            loading={definitions.isPending}
            emptyMessage="No trace definitions yet. Create one, or save a TraceDefinition YAML file under .telltale/traces/."
            showFullscreenControl={false}
          />
        </div>
      )}
      <NewDefinitionDialog
        open={dialogOpen}
        onClose={() => setDialogOpen(false)}
        onCreate={(name, layer, schema) => { setDialogOpen(false); setCreating({ name, layer, schema }); }}
      />
    </div>
  );
}

function DefinitionPage({ name }: { name: string }) {
  const definition = useDefinition(name);
  const schema = useDefinitionSchema();
  const queryClient = useQueryClient();
  const { navigate } = useRouter();
  const onSaved = useSaved();
  const [reloads, setReloads] = useState(0);
  const failed = definition.isError ? definition : schema.isError ? schema : undefined;
  if (failed) return <div className="flex flex-col gap-3"><DefinitionNav name={name} /><InlineError title={`Could not load trace definition ${name}`} error={failed.error} retrying={failed.isFetching} onRetry={() => void failed.refetch()} /></div>;
  if (definition.isPending || schema.isPending) return <div className="h-full"><DefinitionNav name={name} /><Loading variant="centered" label={`Loading trace definition ${name}…`} /></div>;
  const stored = definition.data!;
  return (
    <DefinitionEditor
      key={`${stored.layer}:${stored.resourceVersion}:${reloads}`}
      schema={schema.data!}
      source={stored}
      onSaved={onSaved}
      onReload={() => void definition.refetch().then(() => setReloads(count => count + 1))}
      onDeleted={() => {
        queryClient.removeQueries({ queryKey: definitionKeys.one(name) });
        void queryClient.invalidateQueries({ queryKey: definitionKeys.list });
        navigate("/definitions");
      }}
    />
  );
}

/** The trace definitions the server's config dirs hold, or one of them in the editor. */
export default function DefinitionsPage({ name }: { name?: string }) {
  return name ? <DefinitionPage name={name} /> : <DefinitionList />;
}
