import { useCallback, useMemo } from "react";
import { useHistoryRoute } from "@flanksource/clicky-ui/hooks";

export type SearchState<K extends string> = { [Key in K]?: string };
export type SearchStateChange = { replace: boolean };

/**
 * A surface's `state` / `onStateChange` pair stored in the page's search params under the surface's own keys.
 * A change to any of the `selection` keys pushes a history entry so Back restores the previous selection;
 * every other change replaces the entry. A surface that says `{ replace }` itself is obeyed. Unrelated params are kept.
 */
export function useSearchState<K extends string>(keys: readonly K[], selection: readonly K[] = []) {
  const options = useMemo(() => ({
    parse: (_pathname: string, search: string): SearchState<K> => {
      const params = new URLSearchParams(search);
      return Object.fromEntries(keys.flatMap(key => params.get(key) ? [[key, params.get(key)]] : [])) as SearchState<K>;
    },
    build: (state: SearchState<K>) => {
      const params = new URLSearchParams(window.location.search);
      for (const key of keys) {
        const value = state[key];
        if (value) params.set(key, value); else params.delete(key);
      }
      return `${window.location.pathname}${params.size ? `?${params}` : ""}${window.location.hash}`;
    },
  }), [keys]);
  const [state, navigate] = useHistoryRoute(options);
  const change = useCallback((next: SearchState<K>, change?: SearchStateChange) => {
    const navigation = selection.some(key => (next[key] ?? "") !== (state[key] ?? ""));
    navigate(() => next, { replace: change?.replace ?? !navigation });
  }, [navigate, selection, state]);
  return [state, change] as const;
}
