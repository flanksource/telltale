import { afterEach, describe, expect, it, vi } from "vitest";
import { deployAgents, fetchDeployedTargets } from "./api";

afterEach(() => vi.unstubAllGlobals());

const TABLE = "╭──────────┬────────╮\n│target    │state   │\n├──────────┼────────┤\n│deployer/a│deployed│\n╰──────────┴────────╯\n";

describe("runCommand", () => {
  it.each([
    ["Preview the deployer", "/api/v1/jvm/deploy", () => deployAgents({ deployer: "kind: Deployer", dryRun: true, cluster: {} })],
    ["List deployed targets", "/api/v1/jvm/deployers", () => fetchDeployedTargets()],
  ])("%s names its endpoint and the first line of an output that is not JSON, not the parser's message", async (what, endpoint, call) => {
    vi.stubGlobal("fetch", vi.fn(async () => Response.json({ success: true, output: TABLE })));
    const failure = await call().catch((error: Error) => error);
    expect(failure).toBeInstanceOf(Error);
    expect((failure as Error).message).toContain(`${what}: POST ${endpoint} answered success, but its output is not JSON`);
    expect((failure as Error).message).toContain(JSON.stringify("╭──────────┬────────╮"));
    expect((failure as Error).message).not.toContain("Unexpected token");
  });
});

describe("deployAgents", () => {
  it("deploys through the picked kubeconfig and context, leaving them out when the defaults are kept", async () => {
    const fetchMock = vi.fn(async () => Response.json({ success: true, output: "[]" }));
    vi.stubGlobal("fetch", fetchMock);
    const kubeconfig = "/home/example/.kube/staging";
    const kubecontext = "staging-cluster";
    await deployAgents({ deployer: "kind: Deployer", dryRun: true, cluster: { kubeconfig, kubecontext } });
    await deployAgents({ deployer: "kind: Deployer", dryRun: false, cluster: {} });
    expect(fetchMock.mock.calls.map(call => JSON.parse(String((call as unknown as [string, RequestInit])[1].body)))).toEqual([
      { deployer: "kind: Deployer", "dry-run": true, kubeconfig, context: kubecontext, format: "json" },
      { deployer: "kind: Deployer", format: "json" },
    ]);
  });
});
