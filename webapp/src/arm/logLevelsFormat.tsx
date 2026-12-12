import { useState } from "react";
import { Button, Field, InputField, Select, defineFormExtension, type FieldTypeProps } from "@flanksource/clicky-ui/components";

type OverrideDraft = { name: string; level: string; original?: string };
const emptyDraft: OverrideDraft = { name: "", level: "" };

function LogLevelOverrides({ field, fieldId, value, onChange, readOnly }: FieldTypeProps) {
  const levels = (value ?? {}) as Record<string, string>;
  const [draft, setDraft] = useState(emptyDraft);
  const entries = Object.entries(levels);
  const choices = field.schema["x-telltale-log-level-options"];
  if (!Array.isArray(choices) || choices.length === 0 || !choices.every(choice => typeof choice === "string")) {
    throw new Error("Temporary log levels require level choices in the capture schema");
  }
  const save = () => {
    const next = { ...levels };
    if (draft.original !== undefined) delete next[draft.original];
    onChange({ ...next, [draft.name]: draft.level });
    setDraft(emptyDraft);
  };

  const remove = (name: string) => {
    const next = { ...levels };
    delete next[name];
    onChange(next);
    if (name === draft.original) setDraft(emptyDraft);
  };

  return <div id={fieldId} className="max-w-xl space-y-2">
    {entries.length > 0 && <ul aria-label="Logger overrides" className="divide-y divide-border rounded-md border border-border">
      {entries.map(([name, level]) => {
        const label = name || "Unnamed logger";
        return <li key={name} className="flex flex-wrap items-center gap-2 px-2 py-1 text-xs">
          <span className="min-w-0 flex-1 break-words font-medium">{label}</span>
          <span className="text-muted-foreground">{level}</span>
          {!readOnly && <>
            <Button type="button" size="sm" variant="ghost" aria-label={`Edit ${label}`} onClick={() => setDraft({ name, level, original: name })}>Edit</Button>
            <Button type="button" size="sm" variant="ghost" aria-label={`Remove ${label}`} onClick={() => remove(name)}>Remove</Button>
          </>}
        </li>;
      })}
    </ul>}
    {!readOnly && <LogLevelEditor fieldId={fieldId} choices={choices} levels={levels} draft={draft} setDraft={setDraft} save={save} />}
  </div>;
}

function LogLevelEditor({ fieldId, choices, levels, draft, setDraft, save }: {
  fieldId: string;
  choices: string[];
  levels: Record<string, string>;
  draft: OverrideDraft;
  setDraft: (draft: OverrideDraft) => void;
  save: () => void;
}) {
  const duplicate = draft.name !== draft.original && Object.hasOwn(levels, draft.name);
  const nameRequired = draft.original !== "";
  const canSave = (!nameRequired || draft.name.trim() !== "") && draft.level !== "" && !duplicate;
  const available = draft.level && !choices.includes(draft.level) ? [...choices, draft.level] : choices;
  const nameId = `${fieldId}-logger`;
  const levelId = `${fieldId}-level`;
  return <div className="space-y-2">
    <Field label="Logger name or pattern" htmlFor={nameId} required={nameRequired} error={duplicate ? "An override for this logger already exists." : undefined}>
      <InputField id={nameId} value={draft.name} placeholder="e.g. orders.*" invalid={duplicate} onChange={name => setDraft({ ...draft, name })} />
    </Field>
    <Field label="Log level" htmlFor={levelId} required>
      <Select id={levelId} value={draft.level} onChange={event => setDraft({ ...draft, level: event.target.value })} options={[
        { value: "", label: "Select a level", disabled: true },
        ...available.map(level => ({ value: level, label: level.slice(0, 1).toUpperCase() + level.slice(1) })),
      ]} />
    </Field>
    <div className="flex flex-wrap gap-2">
      <Button type="button" size="sm" variant="outline" disabled={!canSave} onClick={save}>{draft.original === undefined ? "Add override" : "Save override"}</Button>
      {draft.original !== undefined && <Button type="button" size="sm" variant="ghost" onClick={() => setDraft(emptyDraft)}>Cancel edit</Button>}
    </div>
  </div>;
}

export const logLevelsFormExtension = defineFormExtension({ name: "telltale-log-levels", formats: { "telltale-log-levels": LogLevelOverrides } });
