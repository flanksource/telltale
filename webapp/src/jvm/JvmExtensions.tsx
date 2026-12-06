import { useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, ConfirmDialog, DetailEmptyState, Modal } from "@flanksource/clicky-ui/components";
import { Badge, Callout, DataTable, type DataTableColumn } from "@flanksource/clicky-ui/data";
import { UiUpload } from "@flanksource/clicky-ui/icons";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { call, extensionFile } from "./api";
import { RetryError } from "./RetryError";
import { useMutationConsent } from "./useMutationConsent";

export interface Extension extends Record<string, unknown> { id: string; version: string; digest: string; active: number; status: "active" | "failed"; operations: string[] }

const MAX_BYTES = 16 * 1024 * 1024;
type Installing = { replacing?: Extension } | undefined;

function parseExtensions(value: unknown): Extension[] {
  if (!Array.isArray(value)) throw new Error("jvm.extensions.list: expected an array of extensions");
  const malformed = value.find(row => !row || typeof row.id !== "string" || typeof row.version !== "string" || !Array.isArray(row.operations) || typeof row.active !== "number");
  if (malformed !== undefined) throw new Error(`jvm.extensions.list: malformed extension ${JSON.stringify(malformed)}`);
  return value as Extension[];
}

function InstallDialog({ agent, installing, onClose, onInstalled, onSettled }: { agent: string; installing: NonNullable<Installing>; onClose: () => void; onInstalled: (id: string) => void; onSettled: () => void }) {
  const input = useRef<HTMLInputElement>(null);
  const [file, setFile] = useState<File>();
  const replacing = installing.replacing;
  const install = useMutation({
    mutationFn: async (jar: File) => call(agent, replacing ? "jvm.extensions.replace" : "jvm.extensions.install", { jar: await extensionFile(jar) }, { allowMutation: true }) as Promise<{ installed: string }>,
    onSuccess: result => onInstalled(result.installed),
    onSettled,
  });
  const oversized = file !== undefined && file.size > MAX_BYTES;
  return <Modal open onClose={onClose} title={replacing ? `Replace ${replacing.id}` : "Install extension"} size="md" error={install.error?.message}
    footer={<div className="flex justify-end gap-2"><Button type="button" variant="outline" onClick={onClose}>Cancel</Button><Button type="button" disabled={!file || oversized || install.isPending} loading={install.isPending} onClick={() => file && install.mutate(file)}>{replacing ? "Replace extension" : "Install extension"}</Button></div>}>
    <div className="space-y-3">
      <p className="text-sm text-muted-foreground">{replacing ? `The JAR's own extension id decides what it replaces, so it must declare ${replacing.id}. The running version is unloaded first, which fails while it has active calls.` : "The JAR declares exactly one extension provider. Installing fails if its id is already loaded; use Replace for that."} Uploads are limited to 16 MiB.</p>
      <input ref={input} type="file" accept=".jar,application/java-archive" aria-label="Extension JAR" className="sr-only" tabIndex={-1} onChange={event => setFile(event.target.files?.[0])} />
      <div className="flex items-center gap-3"><Button type="button" variant="outline" onClick={() => input.current?.click()}>Choose JAR</Button><span className="min-w-0 truncate text-sm font-mono">{file ? file.name : "No file chosen"}</span></div>
      {oversized && <InlineError title="Extension is too large" error="Extension exceeds 16 MiB" />}
    </div>
  </Modal>;
}

function columns({ allowed, onReplace, onUnload }: { allowed: boolean; onReplace: (row: Extension) => void; onUnload: (row: Extension) => void }): DataTableColumn<Extension>[] {
  const busy = (row: Extension) => row.active > 0 ? "This extension has active calls or scripts" : undefined;
  return [
    { key: "id", label: "Extension", sortable: true, render: (_, row) => <span className="font-mono">{row.id}</span> },
    { key: "version", label: "Version", sortable: true },
    { key: "status", label: "Status", sortable: true, render: (_, row) => <Badge size="sm" tone={row.status === "failed" ? "danger" : "success"} clickToCopy={false}>{row.status}</Badge> },
    { key: "operations", label: "Operations", render: (_, row) => row.operations.length === 0 ? "—" : <span className="break-all font-mono text-xs">{row.operations.join(", ")}</span> },
    { key: "active", label: "Active calls", align: "right", sortable: true },
    { key: "digest", label: "SHA-256", render: (_, row) => <span className="font-mono text-xs" title={row.digest}>{row.digest.slice(0, 12)}</span> },
    { key: "actions", label: "Actions", render: (_, row) => <div className="flex gap-2">
      <Button size="sm" variant="outline" disabled={!allowed || row.active > 0} title={busy(row)} aria-label={`Replace ${row.id}`} onClick={() => onReplace(row)}>Replace</Button>
      <Button size="sm" variant="outline" disabled={!allowed || row.active > 0} title={busy(row)} aria-label={`Unload ${row.id}`} onClick={() => onUnload(row)}>Unload</Button>
    </div> },
  ];
}

/** The hot extensions loaded in this JVM: `jvm.extensions.list`, with install, replace and unload behind the mutation gate. */
export function JvmExtensions({ agent }: { agent: string }) {
  const queryClient = useQueryClient();
  const consent = useMutationConsent("Allow extension changes");
  const [installing, setInstalling] = useState<Installing>();
  const [unloading, setUnloading] = useState<Extension>();
  const list = useQuery({ queryKey: ["jvm-extensions", agent], queryFn: async ({ signal }) => parseExtensions(await call(agent, "jvm.extensions.list", {}, { signal })), retry: false });
  const changed = () => { void queryClient.invalidateQueries({ queryKey: ["jvm-extensions", agent] }); void queryClient.invalidateQueries({ queryKey: ["jvm-catalog", agent] }); };
  const unload = useMutation({ mutationFn: (row: Extension) => call(agent, "jvm.extensions.unload", { id: row.id }, { allowMutation: true }), onSettled: changed });
  const [replaced, setReplaced] = useState<{ expected: string; installed: string; wasLoaded: boolean }>();
  return <div className="flex min-w-0 flex-col gap-3">
    <div className="flex flex-wrap items-center justify-between gap-3">
      <p className="text-sm text-muted-foreground">Diagnostic extensions are JARs loaded into this JVM without restarting it. Their operations appear under Operations.</p>
      <div className="flex flex-wrap items-center gap-3">{consent.gate}<Button type="button" size="sm" disabled={!consent.allowed} onClick={() => { setReplaced(undefined); setInstalling({}); }}><UiUpload className="size-4" />Install extension</Button></div>
    </div>
    {list.error && <RetryError title="Extensions unavailable" query={list} />}
    {replaced && replaced.expected !== replaced.installed && <Callout variant="warning" label="A different extension was installed" className="my-0">The JAR declared {replaced.installed}, not {replaced.expected}, so it {replaced.wasLoaded ? `replaced the loaded ${replaced.installed}` : `was installed as a new extension`}. {replaced.expected} was not changed.</Callout>}
    {list.data && list.data.length === 0 && <DetailEmptyState label="No extensions are loaded." description="Install a JAR to add its operations to this JVM." />}
    {list.data && list.data.length > 0 && <div className="flex h-96 min-h-0 min-w-0 flex-col"><DataTable data={list.data} columns={columns({ allowed: consent.allowed, onReplace: row => { setReplaced(undefined); setInstalling({ replacing: row }); }, onUnload: row => { unload.reset(); setUnloading(row); } })} defaultSort={{ key: "id" }} getRowId={row => row.id} emptyMessage="No extensions are loaded" /></div>}
    {installing && <InstallDialog agent={agent} installing={installing} onClose={() => setInstalling(undefined)} onSettled={changed} onInstalled={id => { if (installing.replacing) setReplaced({ expected: installing.replacing.id, installed: id, wasLoaded: !!list.data?.some(row => row.id === id) }); setInstalling(undefined); }} />}
    <ConfirmDialog open={!!unloading} variant="destructive" title={`Unload ${unloading?.id ?? ""}?`} message="Its operations disappear from this JVM's catalog and its resources are closed. The JAR stays cached and can be installed again." confirmLabel="Unload" pending={unload.isPending} error={unload.error?.message} onCancel={() => setUnloading(undefined)} onConfirm={() => { if (unloading) unload.mutate(unloading, { onSuccess: () => setUnloading(undefined) }); }} />
  </div>;
}
