import { useHistoryRoute } from "@flanksource/clicky-ui/hooks";
import { readMethodTargets, writeMethodTargets, type MethodTarget } from "./captures";

/** The methods in the URL, or why they cannot be read: a `target` that is not `loader|class#method` names itself in `invalid`. */
export interface MethodRoute { targets: MethodTarget[]; invalid?: string }

const BLANK: MethodTarget = { class: "", method: "", loader: "" };

const options = {
  parse: (_pathname: string, search: string): MethodRoute => {
    try { return { targets: readMethodTargets(search) }; } catch (error) { return { targets: [BLANK], invalid: (error as Error).message }; }
  },
  build: (route: MethodRoute) => {
    const search = writeMethodTargets(window.location.search, route.targets);
    return `${window.location.pathname}${search ? `?${search}` : ""}${window.location.hash}`;
  },
};

/**
 * The methods to instrument, in the page's `target` parameters (one per method, `loader|class#method`), or a lone `class`, `method`
 * and `loader` when a link seeded it. `useSearchState` holds one value per key, so the repeated `target` has its own route; like it,
 * it writes only its own keys. Edits replace the history entry. `dropInvalid` removes every `target` parameter, which is the only way out of an `invalid` one.
 */
export function useMethodTargets() {
  const [route, navigate] = useHistoryRoute(options);
  return {
    targets: route.targets,
    invalid: route.invalid,
    setTargets: (targets: MethodTarget[]) => navigate(() => ({ targets }), { replace: true }),
    dropInvalid: () => navigate(() => ({ targets: [BLANK] }), { replace: true }),
  };
}
