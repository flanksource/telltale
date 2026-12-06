import type { SortDir, SortState } from "@flanksource/clicky-ui/hooks";

export interface HeaderSort<K extends string> {
  key: K;
  dir: SortDir;
}

/**
 * What a header click on a table's sort cycle (ascending, descending, off) means for a view that always has a sort:
 * a new column starts in `firstDir`, the sorted column takes the direction the table moved to, and "off" flips it instead.
 */
export function applyHeaderSort<K extends string>({ current, next, keys, firstDir }: {
  current: HeaderSort<K>;
  next: SortState | null;
  keys: readonly K[];
  firstDir: (key: K) => SortDir;
}): HeaderSort<K> {
  if (next === null) return { key: current.key, dir: current.dir === "desc" ? "asc" : "desc" };
  if (!(keys as readonly string[]).includes(next.key)) throw new Error(`Unknown sort column "${next.key}"`);
  const key = next.key as K;
  return key === current.key ? { key, dir: next.dir } : { key, dir: firstDir(key) };
}
