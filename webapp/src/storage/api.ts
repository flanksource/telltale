import { fetchJSON } from "@flanksource/clicky-ui/profiles";
import { withBase } from "../base";

const storageAPI = "/api/v1/storage";
export const refreshMs = 15_000;

export type KindCount = {
  kind: string;
  count: number;
};

export type RecordStore = {
  id: string;
  name: string;
  source: string;
  path: string;
  version?: number;
  active: boolean;
  archived: boolean;
  modifiedAt?: string;
  recordCount: number | null;
  kinds: KindCount[];
  sizeBytes: number | null;
  ingestRate: number | null;
  queryRate: number | null;
  error?: string;
};

export interface Bucket {
  start: string;
  ingestRate: number | null;
  queryRate: number | null;
}

export interface RateHistory {
  storeId: string;
  from: string;
  until: string;
  bucketSeconds: number;
  buckets: Bucket[];
}

export const fetchStores = (signal: AbortSignal) => fetchJSON<RecordStore[]>(withBase(storageAPI), { signal });

export function fetchHistory(storeId: string, signal: AbortSignal, range?: { from: string; until: string }) {
  const search = range ? `?${new URLSearchParams(range)}` : "";
  return fetchJSON<RateHistory>(`${withBase(storageAPI)}/${encodeURIComponent(storeId)}/history${search}`, { signal });
}
