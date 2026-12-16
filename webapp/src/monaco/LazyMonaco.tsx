import { lazy, Suspense, useMemo, useState, type ComponentType, type ReactNode } from "react";
import { ErrorWrapper } from "@flanksource/clicky-ui/components";
import { InlineError } from "@flanksource/clicky-ui/rpc";

export interface LazyMonacoProps<P extends object> {
  /** Must be stable (a module-level function): a new one rebuilds the lazy component. */
  load: () => Promise<{ default: ComponentType<P> }>;
  props: P;
  loading: ReactNode;
  failureTitle: string;
}

/**
 * A Monaco-bearing component loaded on first use, so the page that holds it does not carry Monaco. A chunk that cannot load
 * (a stale hash after a redeploy) fails here, in its own place with a Retry, and not in the route's failure view. A rejected
 * `React.lazy` stays rejected, so Retry builds a new one.
 */
export function LazyMonaco<P extends object>({ load, props, loading, failureTitle }: LazyMonacoProps<P>) {
  const [attempt, setAttempt] = useState(0);
  const Component = useMemo(() => lazy(load), [load, attempt]);
  return (
    <ErrorWrapper renderFallback={({ error, reset }) => (
      <InlineError title={failureTitle} error={error} onRetry={() => { setAttempt(count => count + 1); reset(); }} />
    )}>
      <Suspense fallback={loading}><Component {...props} /></Suspense>
    </ErrorWrapper>
  );
}
