import { fireEvent, render, screen, within } from "@testing-library/react";
import { RouterProvider, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { GroupsTable } from "./GroupsTable";
import { DEFAULT_VIEW, type GroupsView } from "./groups";
import { group, othersFrame, sampleFrame, usage } from "./testFrames";
import fixture from "../../../testdata/top-grouping.json";
import type { Frame } from "./api";

beforeEach(() => localStorage.clear());

function renderTable(overrides: Partial<GroupsView> = {}, groups = sampleFrame().groups) {
  const onViewChange = vi.fn();
  render(<GroupsTable groups={groups} view={{ ...DEFAULT_VIEW, ...overrides }} onViewChange={onViewChange} />);
  return onViewChange;
}

const bodyRows = () => screen.getAllByRole("row").slice(1);
const lead = (row: HTMLElement) => row.querySelector<HTMLElement>("[data-tree-depth]")!;
const outline = () => bodyRows().map(row => `${lead(row).dataset.treeDepth}:${lead(row).textContent}`);
const rowOf = (name: RegExp) => screen.getByRole("row", { name });
const cells = (name: RegExp) => within(rowOf(name)).getAllByRole("cell").map(cell => cell.textContent);
const sortButton = (name: string) => screen.getByRole("button", { name });

describe("GroupsTable", () => {
  it("reveals a pinned other-process hog and still lets its parent be collapsed and reopened", () => {
    const frame = othersFrame();
    for (const group of frame.groups) {
      if (group.key === "other:user" || group.name === "Slack") group.total.hogs = { memory: "2026-10-25T10:02:00Z" };
    }
    renderTable({}, frame.groups);
    expect(screen.getByText("Slack")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Collapse other" }));
    expect(screen.queryByText("Slack")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Expand other" }));
    expect(screen.getByText("Slack")).toBeInTheDocument();
  });

  it("shows aggregate repository buckets and folds their tools", () => {
    renderTable({ groupBy: "repo" }, fixture.frame.groups as Frame["groups"]);
    fireEvent.click(screen.getByRole("button", { name: "Collapse acme" }));
    expect(screen.getByRole("button", { name: "Expand acme" })).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("vitest")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Expand acme" }));
    expect(screen.getByText("vitest")).toBeInTheDocument();
  });

  it("shows a bucket's aggregate procs, CPU and RSS", () => {
    renderTable({ groupBy: "repo" }, fixture.frame.groups as Frame["groups"]);
    const bucket = bodyRows().find(row => lead(row).textContent === "acme")!;
    expect(within(bucket).getAllByRole("cell").slice(1, 4).map(cell => cell.textContent)).toEqual(["4", "70.0", "700 B"]);
  });

  it("shows each group's total, a dash for what is unknown and nothing for a zero", () => {
    renderTable();
    // Group, Procs, CPU %, RSS, Compressed, Swap, Disk read/s, Disk write/s, Net in/s, Net out/s, Sockets, Origin, Owner, Context
    expect(cells(/^vitest/)).toEqual(["vitesttest", "2", "30.0", "300 MiB", "–", "–", "–", "–", "1.5 KiB/s", "–", "–", "", "", ""]);
    // claude's disk write rate is 0 B/s: blank, where its unknown net rates stay dashes.
    expect(cells(/^claude/)).toEqual(["claude 01234567agent", "5", "12.5", "600 MiB", "–", "–", "2 KiB/s", "", "–", "–", "7", "", "", "telltale@main claude:0123456… cmux:workspa…"]);
  });

  it("rounds a fractional byte rate to whole bytes", () => {
    renderTable({}, [group({ key: "g", name: "g", total: usage({ diskReadBps: 784.0994866276818, netTxBps: 17.23295575005894 }) })]);
    expect(cells(/^g/).slice(6, 10)).toEqual(["784 B/s", "–", "–", "17 B/s"]);
  });

  it("nests a child under its parent, one step deeper, keeping the tree order", () => {
    renderTable();
    expect(outline()).toEqual(["0:claude 01234567agent", "1:vitesttest", "1:chromebrowser", "0:gavelbuild"]);
    const [claude, vitest] = bodyRows().map(row => parseFloat(lead(row).style.paddingLeft));
    expect(vitest).toBeGreaterThan(claude!);
  });

  it("badges a group's kind by tone and leaves a tool or app kind plain", () => {
    renderTable({ showOther: true }, [...sampleFrame().groups, group({ key: "t", name: "plain", kind: "tool" })]);
    expect(within(lead(rowOf(/^vitest/))).getByText("test")).toBeInTheDocument();
    expect(within(lead(rowOf(/^plain/))).queryByText("tool")).not.toBeInTheDocument();
  });

  it("flags a hog with a badge and a tinted row", () => {
    const frame = sampleFrame();
    frame.groups[1]!.total.hogs = { memory: "2026-10-25T10:05:00Z" };
    renderTable({}, frame.groups);
    expect(within(lead(rowOf(/^vitest/))).getByText("memory hog")).toBeInTheDocument();
    expect(rowOf(/^vitest/).className).toContain("bg-destructive/10");
    expect(rowOf(/^gavel/).className).not.toContain("bg-destructive/10");
  });

  it.each([
    ["a single core, where vitest's 30% passes the 25% bar", 1, true],
    ["four cores, where 30% of 400% is well under it", 4, false],
  ])("flags a CPU hog against %s", (_name, cores, flagged) => {
    render(<GroupsTable groups={sampleFrame().groups} view={DEFAULT_VIEW} onViewChange={vi.fn()} cores={cores} />);
    expect(within(lead(rowOf(/^vitest/))).queryByText("CPU hog") !== null).toBe(flagged);
  });

  it("offers a group's own use, apart from its descendants, as the title of its cell", () => {
    renderTable();
    const claude = within(rowOf(/^claude/)).getAllByRole("cell");
    expect([claude[2]!, claude[3]!, claude[4]!].map(cell => cell.querySelector("[title]")!.getAttribute("title"))).toEqual(["self 0.5", "self 100 MiB", "self –"]);
  });

  it("sorts by a column's header, highest first, then flips the direction of the sorted one", () => {
    const onViewChange = renderTable();
    fireEvent.click(sortButton("RSS"));
    expect(onViewChange).toHaveBeenLastCalledWith({ sort: "rss", dir: "desc" });
    fireEvent.click(sortButton("CPU %"));
    expect(onViewChange).toHaveBeenLastCalledWith({ dir: "asc" });
    fireEvent.click(sortButton("Group"));
    expect(onViewChange).toHaveBeenLastCalledWith({ sort: "name", dir: "asc" });
  });

  it("flips an ascending sorted column back to descending", () => {
    const onViewChange = renderTable({ sort: "rss", dir: "asc" });
    fireEvent.click(sortButton("RSS"));
    expect(onViewChange).toHaveBeenLastCalledWith({ dir: "desc" });
  });

  it("marks the sorted column with its direction and keeps the order the view holds", () => {
    renderTable({ sort: "rss", dir: "asc" });
    expect(screen.getByRole("columnheader", { name: /^RSS/ })).toHaveAttribute("aria-sort", "ascending");
    expect(screen.getByRole("columnheader", { name: /^CPU %/ })).toHaveAttribute("aria-sort", "none");
    expect(outline().map(line => line.split(":")[1])).toEqual(["claude 01234567agent", "chromebrowser", "vitesttest", "gavelbuild"]);
  });

  it("does not offer to sort the trend, origin, owner or context", () => {
    render(<GroupsTable groups={sampleFrame().groups} view={DEFAULT_VIEW} onViewChange={vi.fn()} trend={{}} />);
    for (const name of ["Trend", "Origin", "Owner", "Context"]) expect(screen.queryByRole("button", { name })).not.toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: /^Trend/ })).toBeInTheDocument();
  });

  it("keeps a collapsed group collapsed when the view is re-sorted", () => {
    const view = { ...DEFAULT_VIEW, groupBy: "repo" } as const;
    const groups = fixture.frame.groups as Frame["groups"];
    const { rerender } = render(<GroupsTable groups={groups} view={view} onViewChange={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Collapse acme" }));
    rerender(<GroupsTable groups={groups} view={{ ...view, sort: "rss", dir: "asc" }} onViewChange={vi.fn()} />);
    expect(screen.getByRole("button", { name: "Expand acme" })).toBeInTheDocument();
    expect(screen.queryByText("vitest")).not.toBeInTheDocument();
  });

  it("opens a group the filter matches inside, lets it be closed meanwhile, and restores the earlier choices when the filter is cleared", () => {
    const groups = fixture.frame.groups as Frame["groups"];
    const view = { ...DEFAULT_VIEW, groupBy: "repo" } as const;
    const { rerender } = render(<GroupsTable groups={groups} view={view} onViewChange={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Collapse acme" }));
    expect(screen.queryByText("vitest")).not.toBeInTheDocument();

    rerender(<GroupsTable groups={groups} view={{ ...view, q: "vitest" }} onViewChange={vi.fn()} />);
    expect(screen.getByText("vitest")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Collapse acme" }));
    expect(screen.queryByText("vitest")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Expand acme" }));
    expect(screen.getByText("vitest")).toBeInTheDocument();

    rerender(<GroupsTable groups={groups} view={view} onViewChange={vi.fn()} />);
    expect(screen.getByRole("button", { name: "Expand acme" })).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("vitest")).not.toBeInTheDocument();
  });

  it("forgets what was closed during a filter once it is cleared", () => {
    const groups = fixture.frame.groups as Frame["groups"];
    const view = { ...DEFAULT_VIEW, groupBy: "repo" } as const;
    const { rerender } = render(<GroupsTable groups={groups} view={{ ...view, q: "vitest" }} onViewChange={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Collapse acme" }));
    rerender(<GroupsTable groups={groups} view={view} onViewChange={vi.fn()} />);
    expect(screen.getByText("vitest")).toBeInTheDocument();
    rerender(<GroupsTable groups={groups} view={{ ...view, q: "vitest" }} onViewChange={vi.fn()} />);
    expect(screen.getByText("vitest")).toBeInTheDocument();
  });

  it("does not let the Group column, which holds the expand and collapse controls, be hidden", () => {
    renderTable({ groupBy: "repo" }, fixture.frame.groups as Frame["groups"]);
    fireEvent.contextMenu(screen.getByRole("columnheader", { name: /^Group/ }));
    expect(screen.getByRole("checkbox", { name: /^Group/ })).toBeDisabled();
    expect(screen.getByRole("checkbox", { name: /Swap/ })).toBeEnabled();
  });

  it("says when there are no groups", () => {
    renderTable({}, []);
    expect(screen.getByText("No process groups yet.")).toBeInTheDocument();
  });

  it("says when the filters leave no group, keeping the column headers", () => {
    renderTable({ q: "no-such-tool" });
    expect(screen.getByText("No group matches these filters.")).toBeInTheDocument();
    expect(sortButton("CPU %")).toBeInTheDocument();
  });

  it("draws a CPU trend per group when given one", () => {
    render(<GroupsTable groups={sampleFrame().groups} view={DEFAULT_VIEW} onViewChange={vi.fn()} trend={{ "claude:1": [1, 5, 3] }} />);
    expect(within(rowOf(/^claude/)).getByRole("img", { name: "CPU trend, latest 3.0%, peak 5.0%" })).toBeInTheDocument();
    expect(within(rowOf(/^gavel/)).queryByRole("img")).not.toBeInTheDocument();
  });

  it("remembers the widths and visibility of its columns under its own storage keys", () => {
    renderTable();
    fireEvent.contextMenu(screen.getByRole("columnheader", { name: /^Swap/ }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Swap/ }));
    expect(Object.keys(localStorage).filter(key => key.startsWith("telltale.top.groups"))).not.toEqual([]);
    expect(screen.queryByRole("columnheader", { name: /^Swap/ })).not.toBeInTheDocument();
  });
});

function renderLive(initialPath = "/top", overrides: Partial<GroupsView> = {}) {
  function Harness() {
    const router = useMemoryRouter(initialPath);
    return (
      <RouterProvider adapter={router}>
        <output data-testid="path">{router.pathname}</output>
        <GroupsTable groups={othersFrame().groups} view={{ ...DEFAULT_VIEW, showOther: true, ...overrides }} onViewChange={vi.fn()} linkGroups />
      </RouterProvider>
    );
  }
  render(<Harness />);
}

describe("GroupsTable origin, scope and the other processes tree", () => {
  it("shows what started a group and who owns it, in the Origin and Owner columns", () => {
    renderLive();
    // Group, Procs, CPU %, RSS, Compressed, Swap, Disk read/s, Disk write/s, Net in/s, Net out/s, Sockets, Origin, Owner, Context
    expect(cells(/^postgresql@17/).slice(-3)).toEqual(["brew:postgresql@17", "moshe (user)", ""]);
    expect(screen.getByRole("columnheader", { name: /^Origin/ })).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: /^Owner/ })).toBeInTheDocument();
  });

  it("starts the synthetic other parents collapsed, and expands one to its programs, indented under it", () => {
    renderLive();
    expect(outline()).toEqual(["0:other", "0:postgresql@17service", "0:system"]);
    fireEvent.click(screen.getByRole("button", { name: "Expand other" }));
    expect(outline()).toEqual(["0:other", "1:Slack", "0:postgresql@17service", "0:system"]);
    fireEvent.click(screen.getByRole("button", { name: "Collapse other" }));
    expect(screen.queryByRole("row", { name: /^Slack/ })).not.toBeInTheDocument();
  });

  it("shows a program that matches the text filter though its parent is collapsed", () => {
    renderLive("/top", { q: "slack" });
    expect(outline()).toEqual(["0:other", "1:Slack"]);
  });

  it("filters by scope, keeping the synthetic parent of the scope's programs", () => {
    renderLive("/top", { scope: "system" });
    expect(outline()).toEqual(["0:system"]);
  });

  it("links a program's group to its name (encoded), a service's group to its pid, and the synthetic parents to nothing", () => {
    renderLive("/top", { q: "" });
    fireEvent.click(screen.getByRole("button", { name: "Expand system" }));
    expect(screen.getByRole("link", { name: "com.apple.WebKit.Networking" })).toHaveAttribute("href", "/top/com.apple.WebKit.Networking");
    expect(screen.getByRole("link", { name: "postgresql@17" })).toHaveAttribute("href", "/top/900");
    expect(screen.queryByRole("link", { name: "system" })).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "other" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("link", { name: "postgresql@17" }));
    expect(screen.getByTestId("path")).toHaveTextContent("/top/900");
  });

  it("does not link groups unless asked to (recorded groups' processes may be gone)", () => {
    renderTable();
    expect(screen.queryAllByRole("link")).toEqual([]);
  });
});
