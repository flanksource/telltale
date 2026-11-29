import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { Combobox, DetailEmptyState, InputField, Loading } from "@flanksource/clicky-ui/components";
import { attachesInstrumentation, catalog, type Operation } from "./api";
import { InstrumentationGate } from "./InstrumentationGate";
import { OperationForm } from "./OperationForm";
import { RetryError } from "./RetryError";
import { useSearchState } from "./state";

const OPERATION_KEYS = ["op", "opFilter"] as const;
const OPERATION_SELECTION = ["op"] as const;

function useCatalog(agent: string) {
  return useQuery({ queryKey: ["jvm-catalog", agent], queryFn: () => catalog(agent), retry: false });
}

function CatalogState({ agent, children }: { agent: string; children: (operations: Operation[]) => ReactNode }) {
  const operations = useCatalog(agent);
  if (operations.isPending) return <Loading label="Loading diagnostic operations…" />;
  if (operations.error) return <RetryError title="Diagnostic operations unavailable" query={operations} />;
  return children(operations.data);
}

export function JvmOperations({ agent }: { agent: string }) {
  const [state, change] = useSearchState(OPERATION_KEYS, OPERATION_SELECTION);
  const filter = state.opFilter ?? "";
  return <div className="h-full space-y-3 overflow-auto p-3"><CatalogState agent={agent}>{operations => {
    const selected = operations.find(item => item.name === state.op);
    const options = operations.filter(item => item.name === state.op || `${item.name} ${item.title}`.toLowerCase().includes(filter.toLowerCase())).map(item => ({ value: item.name, label: item.title, description: item.name }));
    return <>
      <div className="flex flex-wrap items-end gap-3">
        <label className="text-sm">Filter operations<InputField value={filter} onChange={opFilter => change({ ...state, opFilter })} /></label>
        <label className="min-w-64 text-sm">Operation<Combobox ariaLabel="Operation" value={state.op ?? ""} options={options} allowCustomValue={false} placeholder="Choose an operation" onChange={op => change({ ...state, op })} /></label>
      </div>
      {!state.op && <DetailEmptyState label="Choose an operation to run." description="Operations with a dedicated tab are listed here too; extension operations only appear here." />}
      {state.op && !selected && <DetailEmptyState label={`${state.op} is not available on this agent.`} description="Reload after installing or unloading an extension." />}
      {selected && (attachesInstrumentation(selected.name, {})
        ? <InstrumentationGate key={`${agent}:${selected.name}`} agent={agent} what={selected.title}><OperationForm agent={agent} operation={selected} /></InstrumentationGate>
        : <OperationForm key={`${agent}:${selected.name}`} agent={agent} operation={selected} />)}
    </>;
  }}</CatalogState></div>;
}
