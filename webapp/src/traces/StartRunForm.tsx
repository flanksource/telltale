import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, JsonSchemaForm, Loading, Select, type JsonSchemaFormError, type JsonSchemaObject } from "@flanksource/clicky-ui/components";
import { UiLoader } from "@flanksource/clicky-ui/icons";
import { createOperationsApiClient, InlineError, useOperationLookupFetcher } from "@flanksource/clicky-ui/rpc";
import { useDefinitions } from "../definitions/api";
import { applicableStartValues } from "../arm/model";
import { StartDefinitionForm } from "../definitions/StartDefinitionForm";
import { fetchStartForm, startRun, StartRunError, type RunTraces, type StartForm, type StartRequest } from "./api";

export interface StartRunFormProps {
  agent?: string;
  probe?: string;
  initialParams?: Record<string, unknown>;
  /** Called with the run the server started. */
  onStarted: (run: RunTraces) => void;
}

function StartRunFields({ form, onStarted, agent, probe, initialParams }: StartRunFormProps & { form: StartForm }) {
  const lookupClient = useMemo(() => createOperationsApiClient(), []);
  const lookupFetcher = useOperationLookupFetcher(lookupClient);
  const queryClient = useQueryClient();
  const [value, setValue] = useState<StartRequest>(() => agent && probe ? {
    ...form.defaults, command: "",
    traces: { [probe]: { ...initialParams, enabled: true, target: { seam: "agent", agent } } },
  } : form.defaults);
  const start = useMutation({
    mutationFn: startRun,
    onSuccess: run => {
      void queryClient.invalidateQueries({ queryKey: ["trace-runs"] });
      onStarted(run);
    },
  });
  const fieldErrors: JsonSchemaFormError[] = start.error instanceof StartRunError
    ? start.error.errors.filter(error => error.instancePath !== "")
    : [];
  const formError = start.error instanceof StartRunError
    ? start.error.errors.filter(error => error.instancePath === "").map(error => error.message).join("; ")
    : start.error;

  return (
    <form
      className="space-y-3"
      onSubmit={event => {
        event.preventDefault();
        start.mutate(applicableStartValues(form, value));
      }}
    >
      <JsonSchemaForm
        schema={form.schema as JsonSchemaObject}
        value={value}
        onChange={next => setValue(applicableStartValues(form, next))}
        {...(lookupFetcher ? { lookupFetcher } : {})}
        errors={fieldErrors}
        hiddenKeys={["definition"]}
        size="sm"
        idPrefix="trace-start"
        showPreferencesMenu={false}
        persistPreferences={false}
      />
      {formError && <InlineError title="Could not start the run" error={formError} />}
      <Button type="submit" disabled={start.isPending}>
        {start.isPending && <UiLoader className="mr-1 animate-spin" />}
        Start run
      </Button>
    </form>
  );
}

/** Which saved definition a run starts from; empty keeps the captures inline. */
function DefinitionPicker({ value, onChange }: { value: string; onChange: (next: string) => void }) {
  const definitions = useDefinitions();
  return (
    <div className="space-y-2 text-sm">
      <div className="flex flex-wrap items-center gap-3">
        <label htmlFor="trace-start-definition">Definition</label>
        <div className="min-w-48 max-w-full flex-1 sm:max-w-sm">
          <Select id="trace-start-definition" value={value} disabled={definitions.isPending} onChange={event => onChange(event.target.value)}
            options={[
              { value: "", label: "None: choose the captures below" },
              ...(definitions.data ?? []).map(definition => ({
                value: definition.name, disabled: !!definition.problem,
                label: `${definition.name} (${definition.layer})${definition.problem ? ": unreadable" : ""}`,
              })),
            ]} />
        </div>
        {definitions.isPending && <Loading label="Loading definitions…" />}
      </div>
      {definitions.isError && <InlineError title="Could not list the trace definitions" error={definitions.error} retrying={definitions.isFetching} onRetry={() => void definitions.refetch()} />}
    </div>
  );
}

/**
 * The form that starts a run on the server: a saved trace definition plus the
 * run's command or pid, or a shell command and the captures armed around it.
 */
export function StartRunForm(props: StartRunFormProps) {
  const [definition, setDefinition] = useState("");
  const form = useQuery({ queryKey: ["trace-start-form"], queryFn: fetchStartForm, retry: false, staleTime: Infinity });
  if (form.isPending) return <Loading label="Loading the start form…" />;
  if (form.isError) return <InlineError title="Could not load the start form" error={form.error} retrying={form.isFetching} onRetry={() => void form.refetch()} />;
  const captures = (form.data.schema as JsonSchemaObject).properties?.traces;
  if (props.probe && (!captures || typeof captures !== "object" || !captures.properties?.[props.probe])) {
    return <InlineError title="Cannot arm this probe" error={`Probe ${props.probe} has no armable trace kind on this server.`} />;
  }
  // Arming one agent probe is an inline start by construction.
  if (props.probe) return <StartRunFields form={form.data} {...props} />;
  return (
    <div className="space-y-3">
      <DefinitionPicker value={definition} onChange={setDefinition} />
      {definition
        ? <StartDefinitionForm key={definition} definition={definition} onStarted={props.onStarted} />
        : <StartRunFields form={form.data} {...props} />}
    </div>
  );
}
