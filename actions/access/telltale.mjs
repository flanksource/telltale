import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdtemp, writeFile } from "node:fs/promises";
import { join } from "node:path";

const releases = "https://github.com/flanksource/telltale/releases/download";
const release = /^v\d+\.\d+\.\d+$/;

export const input = (name, env = process.env) => (env[`INPUT_${name.toUpperCase()}`] ?? "").trim();
export const lines = (text) => text.split("\n").map((line) => line.trim()).filter(Boolean);

/** What telltale is run with, from the inputs. */
export function commandLine(env = process.env) {
  const roles = lines(input("roles", env));
  if (roles.length === 0) throw new Error("roles is empty: name one or more, each on its own line");
  // It would be read as an option, and not as a role.
  const odd = roles.find((role) => role.startsWith("-"));
  if (odd) throw new Error(`${odd} is not the name of a role`);
  const command = ["access", "github-actions", ...roles, "--broker", input("broker", env), "--duration", input("duration", env) || "15m"];
  if (input("reason", env)) command.push("--reason", input("reason", env));
  for (const variable of lines(input("variables", env))) command.push("--variable", variable);
  return command;
}

/** The release to download, which has to be said: "latest" would change without anybody's doing. */
export function version(env = process.env) {
  const wanted = input("version", env) || env.GITHUB_ACTION_REF || "";
  if (!release.test(wanted)) throw new Error(`set version to a release of telltale, such as v0.0.53: the action is not taken from the tag of one${wanted ? `, but from ${wanted}` : ""}`);
  return wanted;
}

export function archive({ platform, arch } = process) {
  const system = { linux: "linux", darwin: "darwin" }[platform];
  const machine = { x64: "amd64", arm64: "arm64" }[arch];
  if (!system || !machine) throw new Error(`there is no telltale for ${platform} on ${arch}`);
  return `telltale_${system}_${machine}.tar.gz`;
}

/** Downloads telltale into its own directory, once it is the file that the release lists. */
export async function install({ tag, name, directory, request = fetch }) {
  const download = async (file) => {
    const answer = await request(`${releases}/${tag}/${file}`, { signal: AbortSignal.timeout(120_000) });
    if (!answer.ok) throw new Error(`download ${file} of telltale ${tag}: ${answer.status}`);
    return Buffer.from(await answer.arrayBuffer());
  };
  const [listed, content] = await Promise.all([download("checksums.txt"), download(name)]);
  const wanted = lines(listed.toString()).map((line) => line.split(/\s+\*?/)).find(([, file]) => file === name)?.[0];
  if (!wanted) throw new Error(`telltale ${tag} lists no checksum of ${name}`);
  if (createHash("sha256").update(content).digest("hex") !== wanted) throw new Error(`${name} of telltale ${tag} is not the file that its checksum is of`);
  const own = await mkdtemp(join(directory, "telltale-"));
  await writeFile(join(own, name), content);
  execFileSync("tar", ["-xzf", name, "telltale"], { cwd: own });
  return join(own, "telltale");
}

/** Runs telltale, whose output is GitHub's to read. */
export function run(telltale, command) {
  const { status, error } = spawnSync(telltale, command, { stdio: "inherit" });
  if (error) throw error;
  if (status !== 0) throw new Error(`telltale ended with ${status}: see its message above`);
}

export function fail(error) {
  console.log(`::error title=Telltale access::${error.message.replaceAll("%", "%25").replaceAll("\r", "%0D").replaceAll("\n", "%0A")}`);
  process.exitCode = 1;
}
