import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useJvm, useJvmStatus, type JvmCompilation, type JvmCompileRequest } from "@flanksource/clicky-ui/jvm";
import { Button, Checkbox, JsonSchemaForm, Loading, Panel, Select } from "@flanksource/clicky-ui/components";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import { call, extensionFile, persistParameters, selectedParameters, type Operation } from "./api";
import { jvmHref } from "./diagnostics";
import { JvmResults } from "./JvmResults";
import { SourceEditor } from "./SourceEditor";

const RESTORE_DURATIONS = [{ value: "120", label: "2 minutes" }, { value: "300", label: "5 minutes" }, { value: "900", label: "15 minutes" }];

function compileRequest(params: Record<string, unknown>): JvmCompileRequest {
  const { class: name, source, loader, method, classpath } = params;
  if (typeof name !== "string" || typeof source !== "string") throw new Error("Compile preview needs a class and its source");
  return { class: name, source, ...(typeof loader === "string" && loader ? { loader } : {}), ...(typeof method === "string" && method ? { method } : {}), ...(typeof classpath === "string" && classpath ? { classpath } : {}) };
}

/** The generic, catalog-driven form for an operation without a dedicated surface. */
export function OperationForm({ agent, operation }: { agent: string; operation: Operation }) {
  const status = useJvmStatus();
  const { client, keys } = useJvm();
  const runtime = status.data?.allowMutation;
  const queryClient = useQueryClient();
  const { navigate } = useRouter();
  const [params, setParams] = useState<Record<string, unknown>>(() => {
    const selected = selectedParameters(window.location.search);
    return { ...(operation.name === "jvm.classes.patch" ? { leaseSeconds: 120 } : {}), ...Object.fromEntries(Object.entries(selected).filter(([key]) => key in (operation.paramsSchema.properties ?? {}))) };
  });
  const [allowMutation, setAllowMutation] = useState(false);
  const [preview, setPreview] = useState<{ params: string; success: boolean; value: JvmCompilation }>();
  const [file, setFile] = useState<File>();
  const [fileError, setFileError] = useState<string>();
  const patch = operation.name === "jvm.classes.patch";
  const hasSource = "source" in (operation.paramsSchema.properties ?? {});
  const compileParams = Object.fromEntries(Object.entries(params).filter(([key]) => key !== "leaseSeconds"));
  const compileIdentity = JSON.stringify(compileParams);
  const upload = operation.name === "jvm.extensions.install" || operation.name === "jvm.extensions.replace";
  const source = String(params.source ?? "");
  const execute = useMutation({
    mutationFn: async (submitted: { params: Record<string, unknown>; file?: File; allowMutation: boolean }) =>
      call(agent, operation.name, upload && submitted.file ? { ...submitted.params, jar: await extensionFile(submitted.file) } : submitted.params, { allowMutation: submitted.allowMutation }),
    onSuccess: () => { void queryClient.invalidateQueries({ queryKey: ["jvm-catalog", agent] }); void queryClient.invalidateQueries({ queryKey: keys.all }); },
  });
  const compile = useMutation({
    mutationFn: (submitted: Record<string, unknown>) => client.compileClass(compileRequest(submitted)),
    onSuccess: (value, submitted) => setPreview({ params: JSON.stringify(submitted), success: value.success, value }),
  });
  const submitLabel = execute.isPending ? "Executing…" : patch ? "Apply patch" : operation.name === "jvm.groovy.eval" ? "Run script" : operation.name === "jvm.ognl.eval" ? "Evaluate expression" : operation.title;
  const blocked = execute.isPending || (operation.mutates && (!allowMutation || runtime !== true)) || (hasSource && !source.trim()) || (upload && !file) || (patch && (!preview?.success || preview.params !== compileIdentity));
  return <div className="min-w-0 space-y-4">
    <Panel title={operation.title}>
      <form className="space-y-3" onSubmit={event => { event.preventDefault(); execute.mutate({ params, file, allowMutation }); }}>
        {operation.description && <p className="text-sm text-muted-foreground">{operation.description}</p>}
        {operation.name === "jvm.groovy.eval" && <label className="block text-sm">Load Groovy file<input type="file" accept=".groovy,text/plain" className="block w-full" onChange={event => { const script = event.target.files?.[0]; if (!script) return; setFileError(undefined); void script.text().then(text => setParams(current => ({ ...current, source: text }))).catch((error: unknown) => setFileError(error instanceof Error ? error.message : String(error))); }} /></label>}
        <JsonSchemaForm schema={operation.paramsSchema} value={params} onChange={value => { setParams(value); persistParameters(value); execute.reset(); }} size="sm" idPrefix="jvm-operation" showPreferencesMenu={false} persistPreferences={false} hiddenKeys={[...(upload ? ["jar"] : []), ...(patch ? ["leaseSeconds"] : []), ...(hasSource ? ["source"] : [])]} />
        {hasSource && <section className="space-y-2"><h3 className="text-sm font-medium">Source (required)</h3><SourceEditor value={source} onChange={text => { setParams(current => ({ ...current, source: text })); execute.reset(); }} language={operation.name === "jvm.groovy.eval" ? "groovy" : "java"} path={`${agent}/${operation.name}`} diagnostics={preview?.params === compileIdentity ? preview.value.diagnostics : []} /></section>}
        {patch && <label className="block text-sm">Restore original bytecode after<Select value={String(params.leaseSeconds)} onChange={event => setParams(current => ({ ...current, leaseSeconds: Number(event.target.value) }))} options={RESTORE_DURATIONS} /></label>}
        {upload && <label className="block text-sm">Extension JAR<input type="file" accept=".jar,application/java-archive" required className="block w-full" onChange={event => setFile(event.target.files?.[0])} /></label>}
        {operation.mutates && <label className="flex items-start gap-2 text-sm"><Checkbox checked={allowMutation} disabled={runtime !== true} onChange={setAllowMutation} />Allow this operation to change the JVM</label>}
        {operation.mutates && runtime === undefined && <Loading label="Checking runtime capabilities…" />}
        {operation.mutates && runtime === false && <p className="text-sm text-muted-foreground">Runtime mutations are disabled for this agent. Enable them in the agent configuration before running this operation. Your draft is retained.</p>}
        <div className="flex flex-wrap gap-2">
          {patch && <Button type="button" variant="outline" disabled={compile.isPending || !params.class || !source.trim()} onClick={() => compile.mutate(compileParams)}>Compile preview</Button>}
          <Button type="submit" disabled={blocked}>{submitLabel}</Button>
        </div>
        {(execute.error || compile.error || fileError) && <InlineError title="Operation failed" error={fileError ? new Error(fileError) : execute.error ?? compile.error} />}
        {patch && <p className="text-sm text-muted-foreground">Compile the current source before applying it. Original bytecode is restored automatically after the selected duration.</p>}
      </form>
    </Panel>
    {preview && <Panel title="Compile preview"><JvmResults value={preview.value} /></Panel>}
    {execute.data !== undefined && <Panel title="Result"><JvmResults value={execute.data} onClass={(name, loader) => navigate(jvmHref(agent, "classes", { class: name, loader }))} /></Panel>}
  </div>;
}
