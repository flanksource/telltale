import { useEffect, useMemo, useState } from "react";
import { Badge, expandAllTree, Sparkline, TreeDataTable, type BadgeTone, type DataTableColumn, type TreeExpansion } from "@flanksource/clicky-ui/data";
import type { SortState } from "@flanksource/clicky-ui/hooks";
import { useRouter } from "@flanksource/clicky-ui/rpc";
import { applyHeaderSort } from "../monitoring/headerSort";
import type { GroupSample, Usage } from "./api";
import { isCPUHog } from "./cpu";
import { hogLabel, isPinned } from "./hogs";
import {
  cellText, contextText, formatBytes, formatCount, formatPercent, formatRate, groupLabel, groupPath, groupTree, isSyntheticOther, originText, SORT_KEYS,
  type GroupNode, type GroupsView, type SortKey,
} from "./groups";

interface Metric {
  key: SortKey;
  label: string;
  value: (usage: Usage) => number | undefined;
  format: (value: number | undefined) => string;
}

const METRICS: Metric[] = [
  { key: "procs", label: "Procs", value: usage => usage.processes, format: formatCount },
  { key: "cpu", label: "CPU %", value: usage => usage.cpuPercent, format: formatPercent },
  { key: "rss", label: "RSS", value: usage => usage.rssBytes, format: formatBytes },
  { key: "compressed", label: "Compressed", value: usage => usage.compressedBytes, format: formatBytes },
  { key: "swap", label: "Swap", value: usage => usage.swapBytes, format: formatBytes },
  { key: "diskRead", label: "Disk read/s", value: usage => usage.diskReadBps, format: formatRate },
  { key: "diskWrite", label: "Disk write/s", value: usage => usage.diskWriteBps, format: formatRate },
  { key: "netRx", label: "Net in/s", value: usage => usage.netRxBps, format: formatRate },
  { key: "netTx", label: "Net out/s", value: usage => usage.netTxBps, format: formatRate },
  { key: "sockets", label: "Sockets", value: usage => usage.sockets, format: formatCount },
];

/** A kind without a tone is shown plain: its name says enough. */
const KIND_TONE: Partial<Record<GroupSample["kind"], BadgeTone>> = {
  agent: "info", browser: "neutral", test: "success", build: "neutral", service: "success",
};

const STORAGE_KEY = "telltale.top.groups";
const TREE_ACCESSORS = { getChildren: (node: GroupNode) => node.children, getKey: (node: GroupNode) => node.key };

function hogOf(group: GroupSample, cores: number | undefined): string {
  return hogLabel(group.total, group.sampledAt) || (isCPUHog(group.total.cpuPercent, cores) ? "CPU hog" : "");
}

/** The synthetic other:<scope> parents start closed unless they hold a pinned hog; every other parent starts open. */
function startsOpen({ group }: GroupNode): boolean {
  return !isSyntheticOther(group) || isPinned(group.total, group.sampledAt);
}

function ownerText({ origin }: GroupSample): string {
  return [origin.owner, origin.scope && `(${origin.scope})`].filter(Boolean).join(" ");
}

function GroupName({ group, link, cores }: { group: GroupSample; link: boolean; cores: number | undefined }) {
  const { renderLink } = useRouter();
  const label = groupLabel(group);
  const path = link ? groupPath(group) : undefined;
  const tone = KIND_TONE[group.kind];
  const hog = hogOf(group, cores);
  return (
    <span className="inline-flex min-w-0 items-center gap-1.5">
      <span className={group.kind === "bucket" ? "truncate font-medium" : "truncate"} title={group.command || label}>
        {path ? renderLink({ to: path, className: "hover:underline", children: label, title: `Processes of ${label}` }) : label}
      </span>
      {tone && <Badge size="xs" tone={tone} variant="outline">{group.kind}</Badge>}
      {hog && <Badge size="xs" tone="danger" variant="soft">{hog}</Badge>}
    </span>
  );
}

function TrendCell({ values }: { values: number[] }) {
  if (values.length < 2) return <span className="text-muted-foreground">–</span>;
  return (
    <span role="img" aria-label={`CPU trend, latest ${values.at(-1)!.toFixed(1)}%, peak ${Math.max(...values).toFixed(1)}%`}>
      <span aria-hidden="true"><Sparkline values={values} width={64} height={16} /></span>
    </span>
  );
}

interface ColumnOptions {
  trend: Record<string, number[]> | undefined;
  link: boolean;
  cores: number | undefined;
}

function groupColumns({ trend, link, cores }: ColumnOptions): DataTableColumn<GroupNode>[] {
  const muted = "whitespace-nowrap text-muted-foreground";
  return [
    { key: "name", label: "Group", minWidth: 240, hideable: false, render: (_value, { group }) => <GroupName group={group} link={link} cores={cores} /> },
    ...(trend ? [{ key: "trend", label: "Trend", sortable: false, render: (_value: unknown, { group }: GroupNode) => <TrendCell values={trend[group.key] ?? []} /> }] : []),
    ...METRICS.map((metric): DataTableColumn<GroupNode> => ({
      key: metric.key,
      label: metric.label,
      align: "right",
      cellClassName: "whitespace-nowrap tabular-nums",
      render: (_value, { group }) => {
        const title = group.total.memoryError && (metric.key === "swap" || metric.key === "compressed") ? group.total.memoryError : `self ${metric.format(metric.value(group.self))}`;
        return <span title={title}>{cellText(metric.value(group.total), metric.format)}</span>;
      },
    })),
    { key: "origin", label: "Origin", sortable: false, cellClassName: muted, render: (_value, { group }) => originText(group.origin) },
    { key: "owner", label: "Owner", sortable: false, cellClassName: muted, render: (_value, { group }) => ownerText(group) },
    {
      key: "context", label: "Context", sortable: false, cellClassName: "text-muted-foreground",
      render: (_value, { group }) => <span className="block max-w-[16rem] truncate" title={group.context.error ?? contextText(group.context)}>{contextText(group.context)}</span>,
    },
  ];
}

/** The view's change for a header click: a new column starts highest first (names A to Z) and the sorted one flips direction. */
function viewSortChange(view: GroupsView, next: SortState | null): Partial<GroupsView> {
  const chosen = applyHeaderSort({ current: { key: view.sort, dir: view.dir }, next, keys: SORT_KEYS, firstDir: key => (key === "name" ? "asc" : "desc") });
  return chosen.key === view.sort ? { dir: chosen.dir } : { sort: chosen.key, dir: chosen.dir };
}

export interface GroupsTableProps {
  cores?: number;
  groups: GroupSample[];
  view: GroupsView;
  onViewChange: (next: Partial<GroupsView>) => void;
  /** Each group's CPU % over the readings kept, by group key; adds a trend column. */
  trend?: Record<string, number[]>;
  /** Link each group to the page of its processes: only for live groups, whose processes still run. */
  linkGroups?: boolean;
}

/** One frame's groups as a tree table: each group's total (its own use as the title of a cell), ordered within each parent by the view's column. The processes no tool holds hang under a closed other:<scope> group. */
export function GroupsTable({ groups, view, onViewChange, trend, linkGroups = false, cores }: GroupsTableProps) {
  const [overrides, setOverrides] = useState<TreeExpansion>({});
  const tree = useMemo(() => groupTree(groups, view), [groups, view]);
  const filtering = view.q.trim() !== "";
  // A text filter opens every group so no match is hidden; closing one while it is active lasts until the filter is cleared and leaves the choices made without it alone.
  const [filterClosed, setFilterClosed] = useState<TreeExpansion>({});
  useEffect(() => { if (!filtering) setFilterClosed({}); }, [filtering]);
  const expanded = useMemo(
    () => (filtering ? { ...expandAllTree(tree, TREE_ACCESSORS, true), ...filterClosed } : overrides),
    [filtering, tree, overrides, filterClosed],
  );
  const columns = useMemo(() => groupColumns({ trend, link: linkGroups, cores }), [trend, linkGroups, cores]);
  return (
    <TreeDataTable<GroupNode>
      roots={tree}
      columns={columns}
      treeColumn="name"
      {...TREE_ACCESSORS}
      getAriaLabel={node => groupLabel(node.group)}
      defaultExpanded={startsOpen}
      expanded={expanded}
      onExpandedChange={next => (filtering ? setFilterClosed(Object.fromEntries(Object.entries(next).filter(([, open]) => !open))) : setOverrides(next))}
      sort={{ key: view.sort, dir: view.dir }}
      onSortChange={next => onViewChange(viewSortChange(view, next))}
      getRowClassName={({ group }) => (hogOf(group, cores) ? "bg-destructive/10" : undefined)}
      emptyMessage={groups.length === 0 ? "No process groups yet." : "No group matches these filters."}
      resizableColumns
      persistColumnWidths
      columnResizeStorageKey={`${STORAGE_KEY}.widths`}
      hideableColumns
      persistColumnVisibility
      columnVisibilityStorageKey={`${STORAGE_KEY}.columns`}
    />
  );
}
