import { Button } from "@flanksource/clicky-ui/components";
import { InlineError } from "@flanksource/clicky-ui/rpc";
import { forgetStored, StoredStateError } from "./captures";

/** Something this browser remembers cannot be read. It names the problem and, when it knows what is kept where, offers to forget it. */
export function StoredStateNotice({ title, error, onForgotten }: { title: string; error: unknown; onForgotten: () => void }) {
  return <div className="space-y-2">
    <InlineError title={title} error={error} />
    {error instanceof StoredStateError && <Button type="button" size="sm" variant="outline" onClick={() => { forgetStored(error.key); onForgotten(); }}>Forget what this browser kept</Button>}
  </div>;
}
