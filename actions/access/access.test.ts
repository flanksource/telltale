import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { chmodSync, existsSync, mkdtempSync, readFileSync, readdirSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { beforeEach, describe, expect, it } from "vitest";
import { archive, commandLine, install, version } from "./telltale.mjs";

const here = dirname(fileURLToPath(import.meta.url));
const broker = "https://access.example.com";
let temp = "";
beforeEach(() => {
  temp = mkdtempSync(join(tmpdir(), "telltale-action-"));
});

describe("the command line", () => {
  it("has every input", () => {
    const env = { INPUT_BROKER: broker, INPUT_ROLES: "dns-read\n  deploy \n\n", INPUT_DURATION: "20m", INPUT_REASON: "Release 1", INPUT_VARIABLES: "deploy=DEPLOY" };
    expect(commandLine(env)).toEqual(["access", "github-actions", "dns-read", "deploy", "--broker", broker, "--duration", "20m", "--reason", "Release 1", "--variable", "deploy=DEPLOY"]);
  });

  it.each([["", "roles is empty"], ["dns\n--release", "not the name of a role"]])("refuses the roles %j", (roles, why) => {
    expect(() => commandLine({ INPUT_BROKER: broker, INPUT_ROLES: roles })).toThrow(why);
  });
});

describe("the release", () => {
  it("is the input's, or else the tag of the action", () => {
    expect(version({ INPUT_VERSION: "v1.2.3", GITHUB_ACTION_REF: "v0.0.1" })).toBe("v1.2.3");
    expect(version({ GITHUB_ACTION_REF: "v0.0.1" })).toBe("v0.0.1");
  });

  it.each(["", "main", "0a1b2c3", "v1", "v1.2.3/../../evil"])("cannot be %j", (ref) => {
    expect(() => version({ GITHUB_ACTION_REF: ref })).toThrow("set version");
  });

  it("is there for the runner", () => {
    expect(archive({ platform: "linux", arch: "x64" })).toBe("telltale_linux_amd64.tar.gz");
    expect(() => archive({ platform: "win32", arch: "x64" })).toThrow("no telltale for win32");
  });
});

describe("the download", () => {
  const name = "telltale_linux_amd64.tar.gz";
  const served = (listed?: string) => {
    writeFileSync(join(temp, "telltale"), "#!/bin/sh\n");
    chmodSync(join(temp, "telltale"), 0o755);
    execFileSync("tar", ["-czf", name, "telltale"], { cwd: temp });
    const content = readFileSync(join(temp, name));
    const sum = createHash("sha256").update(content).digest("hex");
    return async (url: string) => {
      expect(url).toContain("https://github.com/flanksource/telltale/releases/download/v1.2.3/");
      return new Response(url.endsWith("checksums.txt") ? (listed ?? `${sum}  ${name}\n${"0".repeat(64)}  other.tar.gz\n`) : content);
    };
  };

  it("is used once it is the file that the release lists", async () => {
    const telltale = await install({ tag: "v1.2.3", name, directory: temp, request: served() as typeof fetch });
    expect(readFileSync(telltale, "utf8")).toBe("#!/bin/sh\n");
  });

  it.each([[`${"0".repeat(64)}  ${name}\n`, "not the file"], ["", "no checksum"]])("is not used otherwise", async (listed, why) => {
    await expect(install({ tag: "v1.2.3", name, directory: temp, request: served(listed) as typeof fetch })).rejects.toThrow(why);
    expect(readdirSync(temp).filter((file) => file.startsWith("telltale-"))).toEqual([]);
  });
});

describe("the steps", () => {
  const step = (file: string, env: Record<string, string>, status = 0) => {
    const telltale = join(temp, "telltale");
    writeFileSync(telltale, `#!/bin/sh\necho "$@" >> "${temp}/ran"\nexit ${status}\n`);
    chmodSync(telltale, 0o755);
    const state = join(temp, "state");
    const ran = spawnSync(process.execPath, [join(here, file)], {
      encoding: "utf8",
      env: { PATH: process.env.PATH, INPUT_BROKER: broker, INPUT_ROLES: "dns", INPUT_TELLTALE: telltale, GITHUB_STATE: state, RUNNER_TEMP: temp, ...env },
    });
    const read = (name: string) => (existsSync(join(temp, name)) ? readFileSync(join(temp, name), "utf8") : "");
    return { status: ran.status, output: ran.stdout, ran: read("ran"), state: read("state"), telltale };
  };

  it("run telltale, and remember which", () => {
    const { status, ran, state, telltale } = step("main.mjs", {});
    expect({ status, ran, state }).toEqual({ status: 0, ran: `access github-actions dns --broker ${broker} --duration 15m\n`, state: `telltale_binary=${telltale}\n` });
  });

  it("fail with telltale, in one line", () => {
    const { status, output } = step("main.mjs", {}, 3);
    expect(status).toBe(1);
    expect(output).toMatch(/^::error title=Telltale access::telltale ended with 3[^\n]*\n$/);
  });

  it("give the roles back at the end", () => {
    const { status, ran } = step("post.mjs", { STATE_telltale_grants: "a,b", STATE_telltale_binary: join(temp, "telltale") });
    expect({ status, ran }).toEqual({ status: 0, ran: `access github-actions --release --broker ${broker}\n` });
  });

  it("do nothing at the end where nothing was given", () => {
    expect(step("post.mjs", {})).toMatchObject({ status: 0, ran: "" });
  });
});
