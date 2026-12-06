import { Button } from "@flanksource/clicky-ui/components";
import { useRouter } from "@flanksource/clicky-ui/rpc";
import { PageSlot } from "../layout/PageSlot";

/**
 * The shell's nav slot for one definition: the way back to the list and the definition's name as the page title.
 * A definition not yet written has no page of its own to leave, so its way back is `onDiscard`, which drops it.
 */
export function DefinitionNav({ name, onDiscard }: { name: string; onDiscard?: () => void }) {
  const { renderLink } = useRouter();
  return <PageSlot name="nav"><div className="flex min-w-0 items-center gap-3">
    {onDiscard
      ? <Button type="button" variant="link" size="sm" className="h-auto shrink-0 p-0" title="Discards this new definition" onClick={onDiscard}>All definitions</Button>
      : renderLink({ to: "/definitions", className: "shrink-0 text-sm text-primary underline", children: "All definitions" })}
    <h1 className="truncate text-sm font-semibold" title={name}>{name}</h1>
  </div></PageSlot>;
}
