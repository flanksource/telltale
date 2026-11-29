import { InlineError } from "@flanksource/clicky-ui/rpc";

interface Retryable { refetch: () => unknown; isFetching: boolean; error: unknown }

/** One failed query: its error, with a Retry in the error's own action row that refetches it. */
export function RetryError({ title, query, className }: { title: string; query: Retryable; className?: string }) {
  return <InlineError title={title} error={query.error} onRetry={() => void query.refetch()} retrying={query.isFetching} {...(className ? { className } : {})} />;
}
