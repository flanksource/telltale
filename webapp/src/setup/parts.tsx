import type { ReactNode } from "react";
import { CopyButton, Field, InputField } from "@flanksource/clicky-ui/components";
import { useRouter } from "@flanksource/clicky-ui/rpc";
import { fieldID } from "./model";

/** A command to copy and run elsewhere. */
export function Command({ command, label = "Copy command" }: { command: string; label?: string }) {
  return (
    <div className="flex items-start gap-2 rounded-md bg-muted p-2">
      <code className="min-w-0 flex-1 whitespace-pre-wrap break-all font-mono text-xs">{command}</code>
      <CopyButton value={command} label={label} />
    </div>
  );
}

/** The error of a field, with an id for its input to name as what describes it. */
export function fieldError(field: string, error: string | undefined): ReactNode {
  return error && <span id={`${fieldID(field)}-error`}>{error}</span>;
}

export function TextField({ field, label, value, onChange, error, helper, type = "text", placeholder, autoComplete = "off", multiline, optional }: {
  field: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  error: string | undefined;
  helper?: ReactNode;
  type?: string;
  placeholder?: string;
  autoComplete?: string;
  multiline?: boolean;
  optional?: boolean;
}) {
  const id = fieldID(field);
  const shared = {
    id,
    value,
    onChange,
    autoComplete,
    invalid: !!error,
    spellCheck: false,
    ...(placeholder ? { placeholder } : {}),
    ...(error ? { "aria-describedby": `${id}-error` } : {}),
  };
  return (
    <Field label={label} htmlFor={id} required={!optional} error={fieldError(field, error)} helper={helper}>
      {multiline ? <InputField as="textarea" rows={4} {...shared} /> : <InputField type={type} {...shared} />}
    </Field>
  );
}

/** A link of the app that looks like a button or a line of text. */
export function AppLink({ to, className = "text-primary underline underline-offset-4", children }: { to: string; className?: string; children: ReactNode }) {
  const { renderLink } = useRouter();
  return <>{renderLink({ to, className, children })}</>;
}

export function ExternalLink({ href, children }: { href: string; children: ReactNode }) {
  return <a href={href} target="_blank" rel="noreferrer" className="text-primary underline underline-offset-4">{children}</a>;
}
