import { afterEach, describe, expect, it, vi } from "vitest";
import { deployAgents, fetchDeployedTargets } from "./api";

afterEach(() => vi.unstubAllGlobals());

const TABLE = "╭──────────┬────────╮\n│target    │state   │\n├──────────┼────────┤\n│deployer/a│deployed│\n╰──────────┴────────╯\n";

describe("runCommand", () => {
  it.each([
    ["Preview the deployer", "/api/v1/jvm/deploy", () => deployAgents({ deployer: "kind: Deployer", dryRun: true })],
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
