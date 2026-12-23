import type { ProcessDescriptor, ProcessEnv, ProcessSampleFacet } from "@flanksource/clicky-ui/data";
import { failure, type TraceRecord } from "../traces/api";

// The server reads the host's process groups live at /api/top
// (internal/server.TopHandler), and records them, when a host run arms the
// process_groups trace kind, as GroupSample rows (pkg/tracing/groups).

export const TOP_ENDPOINT = "/api/top";

/** The trace kind a host run records its process groups as. */
export const PROCESS_GROUPS_KIND = "process";

export const GROUP_KINDS = ["agent", "browser", "test", "build", "tool", "service", "app", "other"] as const;

export type GroupKind = (typeof GROUP_KINDS)[number];

/** What a set of processes use at one tick; a missing field is unknown, not zero. */
export interface Usage {
  processes: number;
  cpuPercent?: number;
  rssBytes: number;
  /** Disk swap; unavailable per process on macOS. */
  swapBytes?: number;
  /** macOS CMPRS: compressed and swapped-out pages, before compression. */
  compressedBytes?: number;
  memoryError?: string;
  /** Resource name to expiry, 120 seconds after its last excessive sample. */
  hogs?: Record<string, string>;
  diskReadBps?: number;
  diskWriteBps?: number;
  netRxBps?: number;
  netTxBps?: number;
  sockets?: number;
  connections?: number;
}

/** Where a group runs and on whose behalf. */
export interface GroupContext {
  cwd?: string;
  repo?: string;
  /** Canonical shared Git directory: identical across a repository's worktrees. */
  gitCommonDir?: string;
  branch?: string;
  agent?: string;
  session?: string;
  /** The session's title: the one its agent named it, or its opening prompt's. */
  sessionTitle?: string;
  workspace?: string;
  /** What cmux calls the workspace and the surface. */
  workspaceTitle?: string;
  surface?: string;
  surfaceTitle?: string;
  /** Why some of the context could not be read. */
  error?: string;
}

export const SCOPES = ["user", "system"] as const;

export type Scope = (typeof SCOPES)[number];

export type OriginSource = "brew-service" | "brew" | "app" | "apple" | "launchd";

/** Who runs a process and what started it (groups.Origin). */
export interface Origin {
  owner?: string;
  scope?: Scope;
  source?: OriginSource;
  /** The launchd domain of the job that started it. */
  domain?: "system" | "gui";
  label?: string;
  service?: string;
}

/** One group at one tick (groups.GroupSample). */
export interface GroupSample {
  sampledAt: string;
  tick: number;
  key: string;
  parentKey?: string;
  name: string;
  kind: GroupKind | "bucket";
  target?: string;
  pid: number;
  command: string;
  context: GroupContext;
  origin: Origin;
  self: Usage;
  total: Usage;
  /** What a gavel group's process publishes (gavel sdk status.Status); only its slots are read here. */
  gavel?: GavelStatus;
  gavelError?: string;
}

/** A slot a gavel process holds, or a pool it waits for (gavel sdk status.Lease). */
export interface GavelLease {
  /** "global" or "project/<id>". */
  pool: string;
  /** The git common directory of a project pool. */
  project?: string;
  limit: number;
  /** The slot held, -1 while waiting. */
  index: number;
  state: "held" | "waiting";
  since: string;
  command: string;
}

export interface GavelStatus {
  pid: number;
  command: string;
  slots: GavelLease[] | null;
}

/** What the whole host uses at one live tick (groups.HostUsage); the CPU shares are missing on the first tick. */
export interface HostUsage {
  cores: number;
  cpuUserPercent?: number;
  /** Kernel time. */
  cpuSystemPercent?: number;
  cpuIdlePercent?: number;
  memoryUsedBytes: number;
  memoryTotalBytes: number;
  swapUsedBytes: number;
  swapTotalBytes: number;
  /** Host-wide disk operations and bytes per second; missing on the first tick. */
  diskReadOps?: number;
  diskWriteOps?: number;
  diskReadBps?: number;
  diskWriteBps?: number;
  load1: number;
  load5: number;
  load15: number;
}

/** What reading a live tick cost telltale itself (groups.Overhead); the CPU is missing on the first tick. */
export interface Overhead {
  /** CPU used to collect Top samples and run their commands, as a share of one core over the last minute. */
  cpuPercent?: number;
  tickMillis: number;
}

export interface TopPolling {
  minimumIntervalMs: number;
}

/** Every group shown at one tick, parents before their children (groups.Frame); recorded frames hold no host or overhead. */
export interface Frame {
  sampledAt: string;
  tick: number;
  host?: HostUsage;
  overhead?: Overhead;
  polling?: TopPolling;
  groups: GroupSample[];
}

/** One process at one tick: who runs it, the group it is in and what it uses (groups.ProcessSample). */
export interface ProcessSample extends Usage {
  key: string;
  pid: number;
  ppid: number;
  name: string;
  command: string;
  groupKey: string;
  origin: Origin;
}

/** The processes a name or pid picks at one tick, with the host's use (server.TopProcesses). */
export interface TopProcesses {
  sampledAt: string;
  tick: number;
  host?: HostUsage;
  polling?: TopPolling;
  processes: ProcessSample[];
}

/** The processes running a program, or a process and those under it. */
export type ProcessTarget = { name: string } | { pid: number };

export interface TopQuery {
  /** Also read the processes no tool's group holds. */
  all: boolean;
  /** Read each process's network bytes with nettop. */
  net: boolean;
}

/** The latest frame of the host's process groups. */
export async function fetchTopFrame({ all, net }: TopQuery, signal?: AbortSignal): Promise<Frame> {
  const res = await fetch(topFrameUrl({ all, net }), { headers: { Accept: "application/json" }, ...(signal ? { signal } : {}) });
  if (!res.ok) throw await failure(res, "read process groups");
  return res.json() as Promise<Frame>;
}

export function topFrameUrl({ all, net }: TopQuery) {
  return `${TOP_ENDPOINT}?${new URLSearchParams({ all: String(all), net: String(net) })}`;
}

export function topFollow(url: string, everyMs: number | false): string | null {
  return everyMs === false ? null : `${url}&follow=1&everyMs=${everyMs}`;
}

export const TOP_PROCESSES_ENDPOINT = `${TOP_ENDPOINT}/processes`;

/** A process target, or the processes whose name, command or pid holds a search text. */
export type ProcessQuery = ProcessTarget | { q: string };

/** The latest reading of the processes running a program (name), of a process and those under it (pid), or of those matching a search (q), including those no group holds. */
export async function fetchTopProcesses(target: ProcessQuery, signal?: AbortSignal): Promise<TopProcesses> {
  const res = await fetch(topProcessesUrl(target), { headers: { Accept: "application/json" }, ...(signal ? { signal } : {}) });
  if (!res.ok) throw await failure(res, "read processes");
  return res.json() as Promise<TopProcesses>;
}

export function topProcessesUrl(target: ProcessQuery) {
  const pick: Record<string, string> = "name" in target ? { name: target.name } : "q" in target ? { q: target.q } : { pid: String(target.pid) };
  return `${TOP_PROCESSES_ENDPOINT}?${new URLSearchParams({ ...pick, all: "true" })}`;
}

const TOP_ACTION_ENDPOINT = `${TOP_ENDPOINT}/action`;

/** What POST /api/top/action does to one process, named by its start-qualified key (pid@start): SIGTERM it, SIGKILL it, or change its nice value (-20 to 19). */
export type ProcessAction =
  | { key: string; action: "terminate" }
  | { key: string; action: "signal"; signal: "SIGKILL" }
  | { key: string; action: "renice"; nice: number };

/** Acts on a process; the server refuses (409) one that exited or whose pid was reused since the key was read, and (403) one it may not touch. */
export async function applyProcessAction(request: ProcessAction): Promise<void> {
  const res = await fetch(TOP_ACTION_ENDPOINT, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(request) });
  if (!res.ok) throw await failure(res, `${request.action === "signal" ? request.signal : request.action} ${request.key}`);
}

export const TOP_FACETS_ENDPOINT = `${TOP_ENDPOINT}/facets`;

/** What a process runs with (groups.FacetsHeader): its context and its environment with secrets masked. It lists no open files, so it answers at once. */
export interface ProcessFacetsHeader {
  pid: number;
  key: string;
  name: string;
  command: string;
  context: GroupContext;
  environment?: ProcessEnv;
  environmentError?: string;
}

export const FACET_NAMES: ProcessSampleFacet[] = ["openFiles", "sockets", "ports", "connections"];

type FacetRows = Partial<Record<ProcessSampleFacet, ProcessDescriptor[]>>;

/** One step of a process's descriptors on the facets stream (groups.FacetFrame): a reset replaces what is held, a page appends rows, a delta removes and appends rows of a new reading; the last frame of a reading is complete. */
export interface FacetFrame {
  op: "reset" | "page" | "delta";
  readAt: string;
  header?: ProcessFacetsHeader;
  counts?: Record<ProcessSampleFacet, number>;
  rows?: FacetRows;
  removed?: FacetRows;
  complete: boolean;
}

/** A process's header and the descriptors of its latest reading, as far as the stream has delivered them: complete once every page arrived, counts being the reading's sizes. */
export interface ProcessFacets {
  header: ProcessFacetsHeader;
  readAt?: string;
  counts?: Record<ProcessSampleFacet, number>;
  descriptors: Record<ProcessSampleFacet, ProcessDescriptor[]>;
  complete: boolean;
}

/** Reads the header of a process the latest tick listed; a 404 means it did not list it. */
export async function fetchTopFacetsHeader(pid: number, signal?: AbortSignal): Promise<ProcessFacetsHeader> {
  const res = await fetch(topFacetsUrl(pid), { headers: { Accept: "application/json" }, ...(signal ? { signal } : {}) });
  if (!res.ok) throw await failure(res, `read process ${pid}`);
  return res.json() as Promise<ProcessFacetsHeader>;
}

export function topFacetsUrl(pid: number) {
  return `${TOP_FACETS_ENDPOINT}?${new URLSearchParams({ pid: String(pid), all: "true" })}`;
}

/** The facets stream of a process: followed every everyMs, or, while refresh is paused, one reading and then the end. */
export function topFacetsStream(pid: number, everyMs: number | false): string {
  return everyMs === false ? `${topFacetsUrl(pid)}&follow=1&once=1` : topFollow(topFacetsUrl(pid), everyMs)!;
}

/** A descriptor's identity: every field, as the server compares rows. */
const descriptorKey = (d: ProcessDescriptor) => [d.fd, d.type, d.name, d.protocol ?? "", d.state ?? "", d.localAddr ?? "", d.remoteAddr ?? "", d.port ?? 0].join("\u001f");

function withoutRows(rows: ProcessDescriptor[], removed: ProcessDescriptor[]): ProcessDescriptor[] {
  const pending = new Map<string, number>();
  for (const row of removed) pending.set(descriptorKey(row), (pending.get(descriptorKey(row)) ?? 0) + 1);
  const kept = rows.filter(row => {
    const left = pending.get(descriptorKey(row)) ?? 0;
    if (left === 0) return true;
    pending.set(descriptorKey(row), left - 1);
    return false;
  });
  const missing = [...pending.entries()].filter(([, left]) => left > 0);
  if (missing.length > 0) throw new Error(`facets delta removes ${missing.length} descriptor(s) this page does not hold, e.g. ${missing[0]![0]}`);
  return kept;
}

/** Applies one facets stream frame to what is held; a page or delta before any reset is a broken stream. */
export function mergeFacetFrame(previous: ProcessFacets | undefined, frame: FacetFrame): ProcessFacets {
  if (frame.op === "reset") {
    if (!frame.header || !frame.counts) throw new Error("facets reset frame has no header or counts");
    previous = { header: frame.header, descriptors: { openFiles: [], sockets: [], ports: [], connections: [] }, complete: false };
  } else if (!previous?.readAt) {
    throw new Error(`facets ${frame.op} frame arrived before any reset`);
  }
  const descriptors = { ...previous.descriptors };
  for (const facet of FACET_NAMES) {
    const removed = frame.removed?.[facet];
    if (removed?.length) descriptors[facet] = withoutRows(descriptors[facet], removed);
    const rows = frame.rows?.[facet];
    if (rows?.length) descriptors[facet] = [...descriptors[facet], ...rows];
  }
  return {
    header: frame.header ?? previous.header,
    readAt: frame.readAt,
    counts: frame.counts ?? previous.counts!,
    descriptors,
    complete: frame.complete,
  };
}

/** Rebuilds frames from a process_groups capture's rows: those of one tick make one frame, oldest first, rows in the order the capture holds them. */
export function framesFromRecords(records: TraceRecord[]): Frame[] {
  const byTick = new Map<number, GroupSample[]>();
  for (const record of records) {
    if (typeof record.tick !== "number") throw new Error(`process_groups row has no numeric tick: ${JSON.stringify(record)}`);
    if (typeof record.origin !== "object" || record.origin === null) throw new Error(`process_groups row has no origin (recorded before groups carried one?): ${JSON.stringify(record)}`);
    const row = record as unknown as GroupSample;
    const rows = byTick.get(row.tick);
    if (rows) rows.push(row);
    else byTick.set(row.tick, [row]);
  }
  return [...byTick.entries()]
    .sort(([a], [b]) => a - b)
    .map(([tick, groups]) => ({ sampledAt: groups[0]!.sampledAt, tick, groups }));
}
