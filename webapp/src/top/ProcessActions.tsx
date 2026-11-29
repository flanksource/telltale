import { useCallback, useRef, useState, type ReactNode } from "react";
import { Button, ConfirmDialog, Modal, Slider, SplitButton } from "@flanksource/clicky-ui/components";
import { Callout } from "@flanksource/clicky-ui/data";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { useQueryClient } from "@tanstack/react-query";
import { applyProcessAction, type ProcessAction } from "./api";

export interface ActionTarget { key: string; pid: number; name: string; command: string }

export type ActionChoice = "terminate" | "kill" | "renice";

interface Pending { process: ActionTarget; choice: ActionChoice }

type Outcome = { process: ActionTarget; verb: string } & ({ ok: true; message: string } | { ok: false; error: unknown });

const DEFAULT_NICE = 10;
const MIN_NICE = -20;
const MAX_NICE = 19;
/** How many processes' latest outcomes the page keeps. */
const MAX_OUTCOMES = 5;

const CONFIRMS = {
  terminate: {
    verb: "Terminate",
    effect: "Sends SIGTERM, which lets the process shut down cleanly.",
    request: (key: string): ProcessAction => ({ key, action: "terminate" }),
    done: (pid: number) => `SIGTERM sent to PID ${pid}.`,
  },
  kill: {
    verb: "Force kill",
    effect: "Sends SIGKILL, which cannot be caught: the process stops at once, without cleaning up.",
    request: (key: string): ProcessAction => ({ key, action: "signal", signal: "SIGKILL" }),
    done: (pid: number) => `SIGKILL sent to PID ${pid}.`,
  },
} as const;

/** Why the actions are not offered for a process, if they are not. The server acts only on a process named by pid and start time, and never on init. */
export function actionBlock(process: ActionTarget): string | undefined {
  if (process.pid <= 1) return "Not offered for init";
  if (!process.key.includes("@")) return `PID ${process.pid}'s start time is unknown, so it cannot be told from a process that later reuses the pid: the server refuses to act on it`;
  return undefined;
}

/** A request sent and not yet answered, whose dialog may be gone already. */
interface InFlight { process: ActionTarget; verb: string }

/**
 * The page's process actions: which action awaits confirmation, which requests are in flight, and what each process's latest action came to.
 * The outcomes live here, not in the table row or the dialog, because a successful kill removes the row on the next reading and Cancel
 * closes the dialog while the request may still land: whatever the server answers is reported here either way. A refusal is an outcome
 * here and not in the dialog's error slot: the dialog closes when the answer comes (a 409 or 403 will not change on a second try), and
 * the page keeps the answer until it is dismissed.
 */
export function useProcessActions() {
  const client = useQueryClient();
  const [pending, setPending] = useState<Pending>();
  const [inFlight, setInFlight] = useState<InFlight[]>([]);
  const [outcomes, setOutcomes] = useState<Outcome[]>([]);
  const sending = useRef(new Set<string>());
  const record = (outcome: Outcome) => setOutcomes(previous => [...previous.filter(other => other.process.key !== outcome.process.key), outcome].slice(-MAX_OUTCOMES));
  const choose = useCallback((process: ActionTarget, choice: ActionChoice) => {
    setOutcomes(previous => previous.filter(other => other.process.key !== process.key));
    setPending({ process, choice });
  }, []);
  async function send(request: ProcessAction, verb: string, done: string) {
    if (!pending) return;
    const { process } = pending;
    // One request per process at a time: a second press, or a second dialog for a process whose request is still out, does not fire.
    if (sending.current.has(process.key)) return;
    sending.current.add(process.key);
    setInFlight(previous => [...previous, { process, verb }]);
    try {
      await applyProcessAction(request);
      record({ process, verb, ok: true, message: done });
    } catch (error) {
      record({ process, verb, ok: false, error });
    } finally {
      sending.current.delete(process.key);
      setInFlight(previous => previous.filter(other => other.process.key !== process.key));
      // The answer closes the dialog that is open for this process, which may be a reopened one; another process's stays.
      setPending(current => (current?.process.key === process.key ? undefined : current));
    }
    await client.invalidateQueries({ queryKey: ["top-processes"] });
    await client.invalidateQueries({ queryKey: ["top-live"] });
  }
  return {
    pending,
    inFlight,
    outcomes,
    choose,
    cancel: () => setPending(undefined),
    dismiss: (key: string) => setOutcomes(previous => previous.filter(other => other.process.key !== key)),
    send,
  };
}

export type ProcessActionsController = ReturnType<typeof useProcessActions>;

/** A process's Terminate button, with force kill and renice behind its menu. It only chooses; the page confirms and sends. */
export function ProcessActionMenu({ process, onChoose }: { process: ActionTarget; onChoose: (process: ActionTarget, choice: ActionChoice) => void }) {
  const blocked = actionBlock(process);
  return (
    <div className="flex items-center gap-2" title={blocked} onClick={event => event.stopPropagation()}>
      <SplitButton
        size="sm"
        variant="outline"
        label="Terminate"
        title={`More actions for PID ${process.pid}`}
        disabled={blocked !== undefined}
        onClick={() => onChoose(process, "terminate")}
        items={[
          { label: "Force kill", onSelect: () => onChoose(process, "kill") },
          { label: "Renice…", onSelect: () => onChoose(process, "renice") },
        ]}
      />
    </div>
  );
}

interface ReniceDialogProps {
  open: boolean;
  who: string;
  command: ReactNode;
  pending: boolean;
  onClose: () => void;
  onApply: (nice: number) => void;
}

function ReniceDialog({ open, who, command, pending, onClose, onApply }: ReniceDialogProps) {
  const [nice, setNice] = useState(DEFAULT_NICE);
  return (
    <Modal
      open={open}
      size="sm"
      expandable={false}
      title={`Renice ${who}`}
      onClose={onClose}
      footer={
        <div className="flex justify-end gap-density-2">
          <Button type="button" variant="ghost" size="sm" onClick={onClose}>Cancel</Button>
          <Button type="button" size="sm" loading={pending} onClick={() => onApply(nice)}>Renice</Button>
        </div>
      }
    >
      <div className="space-y-density-3 text-sm">
        <p className="text-muted-foreground">Changes the CPU scheduling priority of {command}.</p>
        <Slider min={MIN_NICE} max={MAX_NICE} value={nice} onChange={setNice} editable ariaLabel="Nice value" />
        <p className="text-xs text-muted-foreground">Higher values reduce priority. Raising priority may require elevated permissions.</p>
      </div>
    </Modal>
  );
}

/** The confirmation of the chosen action, for the process it was chosen on. */
export function ProcessActionDialogs({ actions }: { actions: ProcessActionsController }) {
  // The dialogs keep naming their process while they close.
  const last = useRef<Pending | undefined>(undefined);
  if (actions.pending) last.current = actions.pending;
  if (!last.current) return null;
  const { process } = last.current;
  const who = `${process.name} (PID ${process.pid})`;
  const command = <code className="break-all">{process.command}</code>;
  const pending = actions.inFlight.some(request => request.process.key === process.key);
  return (
    <>
      {(["terminate", "kill"] as const).map(kind => (
        <ConfirmDialog
          key={kind}
          open={actions.pending?.choice === kind}
          variant="destructive"
          title={`${CONFIRMS[kind].verb} ${who}?`}
          message={<>{CONFIRMS[kind].effect} {command}</>}
          confirmLabel={CONFIRMS[kind].verb}
          pending={pending}
          onCancel={actions.cancel}
          onConfirm={() => void actions.send(CONFIRMS[kind].request(process.key), CONFIRMS[kind].verb, CONFIRMS[kind].done(process.pid))}
        />
      ))}
      <ReniceDialog
        key={process.key}
        open={actions.pending?.choice === "renice"}
        who={who}
        command={command}
        pending={pending}
        onClose={actions.cancel}
        onApply={nice => void actions.send({ key: process.key, action: "renice", nice }, "Renice", `PID ${process.pid} nice set to ${nice}.`)}
      />
    </>
  );
}

/** What each process's latest action came to: a refusal is an error, a success a note, each until dismissed or the process is acted on again; a request whose dialog was cancelled is shown as still out. */
export function ProcessActionOutcomes({ actions }: { actions: ProcessActionsController }) {
  return (
    <>
      {actions.inFlight.filter(request => request.process.key !== actions.pending?.process.key).map(({ process, verb }) => (
        <div key={process.key} role="status" className="min-w-0">
          <Callout variant="note" label={verb} className="my-0">{verb} of {process.name} (PID {process.pid}) was sent and has not been answered yet.</Callout>
        </div>
      ))}
      {actions.outcomes.map(outcome => {
        const { process } = outcome;
        const who = `${process.name} (PID ${process.pid})`;
        return (
          <div key={process.key} className="flex items-start gap-2">
            {outcome.ok
              ? <div role="status" className="min-w-0 flex-1"><Callout variant="note" label={outcome.verb} className="my-0">{outcome.message}</Callout></div>
              : <InlineError className="flex-1" title={`${outcome.verb} failed for ${who}`} error={outcome.error} />}
            <Button type="button" variant="ghost" size="sm" aria-label={`Dismiss ${outcome.verb} of ${who}`} onClick={() => actions.dismiss(process.key)}>Dismiss</Button>
          </div>
        );
      })}
    </>
  );
}
