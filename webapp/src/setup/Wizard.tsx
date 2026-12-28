import { useEffect, useLayoutEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { Button } from "@flanksource/clicky-ui/components";
import { Callout } from "@flanksource/clicky-ui/data";
import { UiArrowLeft, UiArrowRight } from "@flanksource/clicky-ui/icons";
import { Stepper, useStepper, type Step } from "../arm/stepper";
import { PageSlot } from "../layout/PageSlot";
import { isStatus, SetupError, type Plan } from "./api";
import { fieldID, normalizeField, type FieldError } from "./model";
import { useSession } from "./session";

export interface StepCopy {
  label: string;
  title: string;
  description: string;
}

interface Jump<Id> {
  to: Id;
  field?: string;
}

type FocusRequest = { field?: string };

export interface WizardOptions<Draft, Id extends string> {
  initial: Draft;
  /** In order; the last one is the review of the plan. */
  ids: readonly Id[];
  copy: Record<Id, StepCopy>;
  summary: (id: Id, draft: Draft) => string | undefined;
  validate: (draft: Draft, planned: boolean) => FieldError[];
  stepOf: (field: string) => Id | undefined;
  /** The input that shows a refusal of the server's field; without one it is shown above the step. */
  inputOf: (field: string, message: string, draft: Draft) => FieldError | undefined;
  /** The draft without the secrets, which is what stays once the plan is made. */
  forget: (draft: Draft) => Draft;
  plan: (draft: Draft) => Promise<Plan>;
  /** Where to go when the server no longer has the plan. */
  replanFrom: Id;
}

/** The focusable control of a field: itself, or the first inside it. */
function focusField(field: string) {
  const element = document.getElementById(fieldID(field));
  const control = element?.matches("input, textarea, select, button") ? element : element?.querySelector<HTMLElement>('input, textarea, select, button:not([tabindex="-1"])');
  control?.focus();
}

/** The draft, the steps and the plan of one setup wizard. */
export function useWizard<Draft, Id extends string>({ initial, ids, copy, summary, validate, stepOf, inputOf, forget, plan, replanFrom }: WizardOptions<Draft, Id>) {
  const session = useSession();
  const review = ids[ids.length - 1]!;
  const [draft, setDraft] = useState<Draft>(initial);
  /** Steps whose errors are shown: those the user tried to leave, or was sent back to. */
  const [shown, setShown] = useState<ReadonlySet<Id>>(new Set());
  const [refused, setRefused] = useState<{ field?: string; message: string; step?: Id } | null>(null);
  const [held, setHeld] = useState<{ plan: Plan; key: string } | null>(null);
  const [planning, setPlanning] = useState(false);
  const [notice, setNotice] = useState<string>();
  const [jump, setJump] = useState<Jump<Id> | null>(null);
  const [focus, setFocus] = useState<FocusRequest | null>(null);

  const planned = held !== null && held.key === JSON.stringify(draft);
  const invalid = validate(draft, planned);
  const invalidOn = (id: Id) => invalid.filter(error => stepOf(error.field) === id || (stepOf(error.field) === undefined && id === ids[0]));
  const steps: Step<Id>[] = ids.map(id => {
    const chosen = summary(id, draft);
    return { id, label: copy[id].label, description: copy[id].description, ...(chosen ? { summary: chosen } : {}) };
  });
  const stepper = useStepper({ steps, isReady: id => invalidOn(id).length === 0 });
  const current = stepper.current;

  useEffect(() => {
    if (!jump) return;
    setJump(null);
    stepper.goTo(jump.to);
    setFocus(jump.field ? { field: jump.field } : {});
  }, [jump, stepper]);

  const errorOf = (field: string) => {
    if (refused?.field === field) return refused.message;
    const step = stepOf(field) ?? ids[0]!;
    return shown.has(step) ? invalid.find(error => error.field === field)?.message : undefined;
  };
  const errorCount = (shown.has(current) ? invalidOn(current).length : 0) + (refused?.step === current ? 1 : 0);

  const show = (id: Id) => {
    setShown(previous => new Set(previous).add(id));
    setJump({ to: id, field: invalidOn(id)[0]!.field });
  };

  const makePlan = async () => {
    const wrong = ids.find(id => id !== review && invalidOn(id).length > 0);
    if (wrong) return show(wrong);
    setPlanning(true);
    setRefused(null);
    try {
      const made = await plan(draft);
      const kept = forget(draft);
      setDraft(kept);
      setHeld({ plan: made, key: JSON.stringify(kept) });
      setNotice(undefined);
      setJump({ to: review });
    } catch (failure) {
      if (isStatus(failure, 401)) session.expire();
      else refuse(failure);
    } finally {
      setPlanning(false);
    }
  };

  /** Shows a refusal of the server on its field, or where the user is. */
  const refuse = (failure: unknown) => {
    const message = failure instanceof Error ? failure.message : String(failure);
    const field = failure instanceof SetupError && failure.field ? normalizeField(failure.field) : undefined;
    const step = field ? stepOf(field) : undefined;
    const input = field && step ? inputOf(field, message, draft) : undefined;
    setRefused(input ? { ...input, step } : { message });
    if (step) setJump({ to: step, ...(input ? { field: input.field } : {}) });
  };

  return {
    draft,
    plan: planned ? held.plan : undefined,
    /** A plan was made and nothing but its secret has gone since. */
    planned,
    planning,
    current,
    ids,
    review,
    steps,
    stepper,
    notice,
    general: refused && !refused.field ? refused.message : undefined,
    focus,
    errorOf,
    errorCount,
    copy: copy[current],
    change: (changes: Partial<Draft>) => {
      setDraft(previous => ({ ...previous, ...changes }));
      setRefused(null);
    },
    next: () => {
      if (invalidOn(current).length > 0) return show(current);
      if (ids[ids.indexOf(current) + 1] !== review) {
        stepper.next();
        setFocus({});
      } else if (planned) setJump({ to: review });
      else void makePlan();
    },
    back: () => {
      stepper.back();
      setFocus({});
    },
    goTo: (id: Id) => {
      stepper.goTo(id);
      setFocus({});
    },
    canSelect: (id: Id) => !planning && (id !== review || planned) && stepper.canEnter(id),
    refuse,
    lose: (message: string) => {
      setHeld(null);
      setNotice(message);
      setJump({ to: replanFrom });
    },
  };
}

export type Wizard<Draft, Id extends string> = ReturnType<typeof useWizard<Draft, Id>>;

const FORM_ID = "setup-step";

/** A rail of steps beside one question at a time, as the arm wizard lays them out. */
export function WizardFrame<Draft, Id extends string>({ wizard, children }: { wizard: Wizard<Draft, Id>; children: ReactNode }) {
  const { locked } = useSession();
  const heading = useRef<HTMLHeadingElement>(null);
  const { focus, current, review, steps } = wizard;
  // Before anybody sees the step, or types into what had the focus before it.
  useLayoutEffect(() => {
    if (!focus) return;
    if (focus.field) focusField(focus.field);
    else heading.current?.focus();
  }, [focus]);
  const submit = (event: FormEvent) => {
    event.preventDefault();
    wizard.next();
  };
  const rail = { steps, value: current, onChange: wizard.goTo, canSelect: wizard.canSelect };
  return (
    <div className="@container">
      <div className="grid gap-4 @3xl:grid-cols-[230px_minmax(0,1fr)]">
        <nav aria-label="Setup steps" className="min-w-0 @3xl:border-r @3xl:border-border @3xl:pr-3">
          {/* The wrappers carry the query: on the lists, Clicky UI's later .hidden and .flex would beat it. */}
          <div className="@max-3xl:hidden"><Stepper aria-label="Setup steps" {...rail} /></div>
          <div className="@3xl:hidden"><Stepper aria-label="Setup steps (compact)" {...rail} variant="pills" /></div>
        </nav>
        <section className="min-w-0 max-w-3xl space-y-4">
          <header className="space-y-1">
            <h2 ref={heading} tabIndex={-1} className="text-lg font-semibold outline-none">{wizard.copy.title}</h2>
            <p className="text-sm text-muted-foreground">{wizard.copy.description}</p>
          </header>
          {wizard.notice && <Callout variant="warning" label="Make the plan again">{wizard.notice}</Callout>}
          {wizard.general && <div role="alert"><Callout variant="caution" label="Not done">{wizard.general}</Callout></div>}
          {current === review ? children : (
            <form id={FORM_ID} noValidate onSubmit={submit}>
              <fieldset disabled={wizard.planning} className="min-w-0 space-y-4">{children}</fieldset>
            </form>
          )}
        </section>
      </div>
      {!locked && <Actions wizard={wizard} />}
    </div>
  );
}

function Actions<Draft, Id extends string>({ wizard }: { wizard: Wizard<Draft, Id> }) {
  const { current, ids, review, errorCount } = wizard;
  const index = ids.indexOf(current);
  return (
    <PageSlot name="actions">
      <div className="ml-auto flex shrink-0 flex-wrap items-center justify-end gap-2">
        {errorCount > 0 && <span role="status" className="text-xs text-destructive">{errorCount === 1 ? "1 thing to fix" : `${errorCount} things to fix`}</span>}
        {index > 0 && <Button type="button" variant="outline" size="sm" disabled={wizard.planning} onClick={wizard.back}><UiArrowLeft className="mr-1" /> Back</Button>}
        {current !== review && (
          <Button type="submit" form={FORM_ID} size="sm" loading={wizard.planning} loadingLabel="Making the plan">
            {ids[index + 1] === review ? "Review" : "Next"} <UiArrowRight className="ml-1" />
          </Button>
        )}
      </div>
    </PageSlot>
  );
}
