import { describe, expect, it, vi } from "vitest";
import { UiActivity } from "@flanksource/clicky-ui/icons";
import type { Agent } from "../agents/api";
import type { ProcessSample } from "../top/api";
import type { RunTraces } from "../traces/api";
import { PAGE_SECTIONS } from "../layout/pages";
import { runPath, searchGroups } from "./commands";

function proc(pid: number, name: string, command: string): ProcessSample {
  return { key: `${pid}:1`, pid, ppid: 1, name, command, groupKey: `other:user:${name}`, origin: { owner: "acme", scope: "user" }, processes: 1, rssBytes: 1024 };
}

const node = proc(4242, "node", "node server.js");
const nodeWorker = proc(4243, "node", "node worker.js");

const attached: RunTraces = {
  runId: "run-attached", mount: "/api/traces/run-attached", dir: "/data/run-attached", status: "succeeded", pid: 4242,
  captures: [{ kind: "http", ref: { kind: "http", stream: "proxy-1" } }],
};

/** The process and run groups; the page and JVM commands have their own specs below. */
function shape(groups: ReturnType<typeof searchGroups>) {
  return groups.filter(group => group.id !== "pages").map(group => ({ id: group.id, items: group.items.map(item => [item.id, item.label, item.description, item.keywords]) }));
}

describe("searchGroups", () => {
  it("offers a typed pid that no live process has, the live processes and programs, and the runs naming it", () => {
    const groups = searchGroups({ query: " 42 ", processes: [node, nodeWorker], runs: [attached], navigate: vi.fn() });

    expect(shape(groups)).toEqual([
      { id: "pid", items: [["pid:42", "Process 42", "and the processes under it", ["42"]]] },
      { id: "processes", items: [
        ["process:4242", "node", "pid 4242 · node server.js", ["4242"]],
        ["process:4243", "node", "pid 4243 · node worker.js", ["4243"]],
      ] },
      { id: "programs", items: [["program:node", "node", "2 processes", ["4242", "node server.js", "4243", "node worker.js"]]] },
      { id: "runs", items: [["run:run-attached", "run-attached", "pid 4242", ["succeeded", "4242", "http"]]] },
    ]);
  });

  it("drops the pid shortcut when a live process has exactly that pid", () => {
    const groups = searchGroups({ query: "4242", processes: [node], navigate: vi.fn() });
    expect(groups.map(group => group.id)).toEqual(["pages", "processes", "programs"]);
  });

  it("shows only the runs before anything is typed", () => {
    const groups = searchGroups({ query: "", processes: [node], runs: [attached], navigate: vi.fn() });
    expect(groups.map(group => group.id)).toEqual(["pages", "runs"]);
  });

  it.each([
    ["pid", "pid:42", "42", "/top/42"],
    ["process", "process:4242", "4242x", "/top/4242"],
    ["program", "program:Google Chrome Helper (GPU)", "chrome", "/top/Google%20Chrome%20Helper%20(GPU)"],
    ["run", "run:run-attached", "run", "/?run=run-attached"],
  ])("opens a %s's page", (_, id, query, to) => {
    const navigate = vi.fn();
    const chrome = proc(9001, "Google Chrome Helper (GPU)", "/Applications/Chrome");
    const item = searchGroups({ query, processes: [node, chrome], runs: [attached], navigate })
      .flatMap(group => group.items).find(candidate => candidate.id === id);

    item!.onSelect!({ item: item!, query, close: vi.fn() });

    expect(navigate).toHaveBeenCalledWith(to);
  });

  it("puts the run id in the overview's run parameter, escaped", () => {
    expect(runPath("run a&b")).toBe("/?run=run+a%26b");
  });
});

const JVM_TABS = [{ slug: "dashboard", label: "Dashboard", icon: UiActivity }, { slug: "heap", label: "Heap", icon: UiActivity }, { slug: "mbeans", label: "MBeans", icon: UiActivity }];

const javaAgent = (agentId: string, service: string): Agent => ({
  agentId, service, connected: true, group: "ns-prod", runtime: { lang: "java", version: "21" }, resource: {}, labels: {}, probes: [],
});
const goAgent: Agent = { ...javaAgent("go/edge-1", "edge"), runtime: { lang: "go", version: "1.24" } };

describe("the page commands", () => {
  it("lists every page of the shared page catalog, the one the sidebar is built from, before anything is typed", () => {
    const [pages] = searchGroups({ query: "", navigate: vi.fn() });
    expect(pages!.heading).toBe("Pages");
    const catalog = PAGE_SECTIONS.flatMap(section => section.items);
    expect(catalog).toHaveLength(8);
    expect(pages!.items.map(item => [item.label, item.id, item.keywords])).toEqual(catalog.map(page => [page.label, `page:${page.to}`, [...page.keywords]]));
  });

  it.each([
    ["page:/", "/"], ["page:/otel", "/otel"], ["page:/arm", "/arm"], ["page:/query", "/query"],
  ])("opens %s", (id, to) => {
    const navigate = vi.fn();
    const item = searchGroups({ query: "", navigate })[0]!.items.find(candidate => candidate.id === id)!;
    item.onSelect!({ item, query: "", close: vi.fn() });
    expect(navigate).toHaveBeenCalledWith(to);
  });
});

describe("the JVM commands", () => {
  const agents = [javaAgent("java/orders-4242", "orders"), goAgent, javaAgent("deployer/prod/billing-0", "billing")];

  it("gives each connected Java agent a group with a command for every JVM tab, and none to other runtimes", () => {
    const groups = searchGroups({ query: "heap", agents, jvmTabs: JVM_TABS, navigate: vi.fn() }).filter(group => group.id.startsWith("jvm:"));
    expect(groups.map(group => [group.id, group.heading])).toEqual([["jvm:java/orders-4242", "JVM · orders"], ["jvm:deployer/prod/billing-0", "JVM · billing"]]);
    expect(groups[0]!.items.map(item => [item.id, item.label, item.description])).toEqual([
      ["jvm:java/orders-4242:dashboard", "Dashboard", "orders · java/orders-4242"],
      ["jvm:java/orders-4242:heap", "Heap", "orders · java/orders-4242"],
      ["jvm:java/orders-4242:mbeans", "MBeans", "orders · java/orders-4242"],
    ]);
  });

  it("navigates to the agent's tab with the agent id escaped", () => {
    const navigate = vi.fn();
    const item = searchGroups({ query: "heap", agents, jvmTabs: JVM_TABS, navigate }).flatMap(group => group.items).find(candidate => candidate.id === "jvm:java/orders-4242:heap")!;
    item.onSelect!({ item, query: "heap", close: vi.fn() });
    expect(navigate).toHaveBeenCalledWith("/jvm/java%2Forders-4242/heap");
  });

  it("matches an agent by its service name or id, whichever tab is typed", () => {
    const items = searchGroups({ query: "", agents, jvmTabs: JVM_TABS, navigate: vi.fn() }).filter(group => group.id.startsWith("jvm:")).flatMap(group => group.items);
    expect(items.every(item => item.keywords!.includes("jvm") && item.keywords!.some(keyword => keyword === "orders" || keyword === "billing"))).toBe(true);
  });

  it("shows only the first few tabs of each agent until something is typed, then all of them", () => {
    const many = [...JVM_TABS, ...["threads", "classes", "logging"].map(slug => ({ slug, label: slug, icon: UiActivity }))];
    const idle = searchGroups({ query: "", agents: [agents[0]!], jvmTabs: many, navigate: vi.fn() }).find(group => group.id.startsWith("jvm:"))!;
    const typing = searchGroups({ query: "s", agents: [agents[0]!], jvmTabs: many, navigate: vi.fn() }).find(group => group.id.startsWith("jvm:"))!;
    expect([idle.limit, typing.limit]).toEqual([4, undefined]);
  });

  it("offers none until the tab list and the agents are read", () => {
    expect(searchGroups({ query: "heap", agents, navigate: vi.fn() }).some(group => group.id.startsWith("jvm:"))).toBe(false);
    expect(searchGroups({ query: "heap", jvmTabs: JVM_TABS, navigate: vi.fn() }).some(group => group.id.startsWith("jvm:"))).toBe(false);
  });
});
