import { useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Button, Combobox, Field, InputField } from "@flanksource/clicky-ui/components";
import { Callout } from "@flanksource/clicky-ui/data";
import type { JvmClassLoader, JvmClassPage, JvmClassSource } from "@flanksource/clicky-ui/jvm";
import { useRouter } from "@flanksource/clicky-ui/rpc";
import { call } from "./api";
import { jvmHref } from "./diagnostics";
import type { MethodTarget } from "./captures";
import { RetryError } from "./RetryError";

const MAX_TARGETS = 8;

let lastRowId = 0;
const newRowId = () => `method-${++lastRowId}`;

/** An id per row that follows the row, not its position, so a removed row takes its local state with it. A change in the number of rows from outside (Back, a recent method) starts the ids over. */
function useRowIds(rows: number) {
  const ids = useRef<string[]>([]);
  if (ids.current.length !== rows) ids.current = Array.from({ length: rows }, newRowId);
  return ids;
}

export function JvmMethodTargets({ agent, targets, onChange }: { agent: string; targets: MethodTarget[]; onChange: (targets: MethodTarget[]) => void }) {
  const loaders = useQuery({ queryKey: ["jvm-loaders", agent], queryFn: () => call(agent, "jvm.loaders", {}) as Promise<JvmClassLoader[]> });
  const ids = useRowIds(targets.length);
  const remove = (index: number) => { ids.current = ids.current.filter((_, at) => at !== index); onChange(targets.filter((_, at) => at !== index)); };
  const add = () => { ids.current = [...ids.current, newRowId()]; onChange([...targets, { class: "", method: "", loader: "" }]); };
  return <div className="space-y-3">
    {targets.map((row, index) => <TargetFields key={ids.current[index]} agent={agent} row={row} index={index} loaders={loaders.data ?? []} change={next => onChange(targets.map((other, at) => at === index ? next : other))} remove={() => remove(index)} removable={targets.length > 1} />)}
    {loaders.error && <RetryError title="Class loaders unavailable" query={loaders} />}
    <div className="flex flex-wrap items-center gap-3"><Button type="button" variant="outline" disabled={targets.length >= MAX_TARGETS} onClick={add}>Add method</Button><p className="text-xs text-muted-foreground">Up to eight methods share one event budget and call tree.</p></div>
  </div>;
}

type TargetProps = { agent: string; row: MethodTarget; index: number; loaders: JvmClassLoader[]; change: (row: MethodTarget) => void; remove: () => void; removable: boolean };

function TargetFields({ agent, row, index, loaders, change, remove, removable }: TargetProps) {
  const { renderLink } = useRouter();
  const [query, setQuery] = useState(row.class);
  const [overloads, setOverloads] = useState(false);
  const methods = useQuery({ queryKey: ["jvm-class-source", agent, row.class, row.loader], queryFn: () => call(agent, "jvm.classes.source", { class: row.class, ...(row.loader ? { loader: row.loader } : {}) }) as Promise<JvmClassSource>, enabled: overloads && !!row.class });
  const classes = useQuery({ queryKey: ["jvm-method-classes", agent, query, row.loader], queryFn: () => call(agent, "jvm.classes", { query, ...(row.loader ? { loader: row.loader } : {}), includePlatform: true, limit: 100 }) as Promise<JvmClassPage>, enabled: !!query.trim() });
  const definitions = classes.data?.classes.filter(item => item.name === row.class) ?? [];
  const ambiguous = definitions.length > 1 && !row.loader;
  const loaderOptions = [{ value: "", label: "Resolve unique definition" }, ...loaders.filter(loader => !loader.virtual).map(loader => ({ value: loader.hash, label: `${loader.label} · ${loader.hash}` })), ...(row.loader && !loaders.some(loader => loader.hash === row.loader) ? [{ value: row.loader, label: row.loader }] : [])];
  return <fieldset className="min-w-0 space-y-2 rounded border p-3"><legend className="px-1 text-xs font-medium">Method {index + 1}</legend>
    <div className="flex flex-wrap items-end gap-3">
      <Field className="min-w-0 flex-1" label="Class" htmlFor={`capture-class-${index}`}>
        <Combobox id={`capture-class-${index}`} ariaLabel={`Class ${index + 1}`} value={row.class} onChange={value => { setOverloads(false); change({ ...row, class: value, method: "" }); }} onSearch={setQuery} options={[...new Set(classes.data?.classes.map(item => item.name))].map(name => ({ value: name, label: name }))} loading={classes.isFetching} />
      </Field>
      <Button type="button" variant="ghost" disabled={!removable} onClick={remove}>Remove method {index + 1}</Button>
    </div>
    <Field label="Method selector" htmlFor={`capture-method-${index}`} required helper="Enter a method name, wildcard or full JVM descriptor. Loading overloads is optional and requires decompilation.">
      <InputField id={`capture-method-${index}`} required inputClassName="font-mono" value={row.method} onChange={value => change({ ...row, method: value })} placeholder="compute(J)D or compute*" />
    </Field>
    <div className="space-y-2">
      <Button type="button" size="sm" variant="outline" disabled={!row.class || methods.isFetching} loading={methods.isFetching} aria-label={`Load overloads of method ${index + 1}`} onClick={() => setOverloads(true)}>Load method overloads</Button>
      {methods.error && <RetryError title="Method overloads unavailable" query={methods} />}
      {methods.data && <Field label="Available overloads" htmlFor={`capture-overload-${index}`}><Combobox id={`capture-overload-${index}`} ariaLabel={`Overload ${index + 1}`} allowCustomValue={false} value={row.method} onChange={method => change({ ...row, method })} options={methods.data.methods.map(method => ({ value: `${method.name}${method.descriptor}`, label: `${method.name}${method.descriptor}` }))} placeholder="Choose an overload" /></Field>}
    </div>
    <Field label="Class loader" htmlFor={`capture-loader-${index}`} required={definitions.length > 1}>
      <Combobox id={`capture-loader-${index}`} ariaLabel={`Class loader ${index + 1}`} allowCustomValue={false} invalid={ambiguous} value={row.loader} onChange={loader => change({ ...row, loader })} options={loaderOptions} placeholder="Resolve unique definition" />
    </Field>
    {ambiguous && <Callout variant="warning" label="Ambiguous class" className="my-0">Several loaders define this class. Select a concrete loader before instrumenting.</Callout>}
    {classes.error && <RetryError title="Classes unavailable" query={classes} />}
    {row.class && renderLink({ to: jvmHref(agent, "classes", { class: row.class, ...(row.loader ? { loader: row.loader } : {}), ...(row.method ? { method: row.method } : {}) }), children: "Browse source and overloads", className: "text-xs underline" })}
  </fieldset>;
}
