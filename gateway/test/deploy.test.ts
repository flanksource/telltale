import { execFile } from "node:child_process";
import { fileURLToPath } from "node:url";
import type { Miniflare } from "miniflare";
import { afterAll, beforeAll, beforeEach, expect, it } from "vitest";
import { account, example, sign, start, type Sent } from "./gateway";

// What Cloudflare's own tools send changes with their version, and the gateway refuses what it does not know. So
// they deploy an app through the built gateway here, before a release does it for real.

let miniflare: Miniflare;
let sent: Sent[];

const version = "11111111-2222-4333-8444-555555555555";

/** As much of Cloudflare's answers as the tools read. */
function answer(request: Sent) {
  sent.push(request);
  return { success: true, errors: [], messages: [], result: result(request) };
}

function result({ method, url }: Sent): unknown {
  const path = new URL(url).pathname.replace(/^\/client\/v4(\/accounts\/[0-9a-f]+)?/, "");
  switch (`${method} ${path}`) {
    case "GET /workers/services/app":
      return { default_environment: { environment: "production", script: { id: "app", tag: "1", tags: [], last_deployed_from: "wrangler" } } };
    case "GET /workers/workers/app":
      return { id: "1", name: "app", subdomain: { enabled: false, previews_enabled: false } };
    case "GET /workers/scripts/app/deployments":
      return { deployments: [{ id: version, strategy: "percentage", versions: [{ version_id: version, percentage: 100 }] }] };
    case "GET /workers/scripts/app/subdomain":
      return { enabled: false, previews_enabled: false };
    case "GET /workers/scripts/app/schedules":
      return { schedules: [] };
    case "GET /workers/scripts/app/settings":
      return { bindings: [], tags: [] };
    case "GET /workers/scripts/app/secrets":
    case "GET /workers/domains/records":
      return [];
    case "POST /workers/scripts/app/assets-upload-session":
      return { jwt: "uploaded", buckets: [] };
    case "POST /workers/scripts/app/versions":
      return { id: version, startup_time_ms: 1, metadata: { has_preview: false }, resources: { script: { etag: "1" } } };
    case "GET /zones":
      return [{ id: account, name: "example.com", account: { id: account } }];
    default:
      return {};
  }
}

beforeAll(async () => {
  miniflare = await start(example, answer, 1000);
});
beforeEach(() => {
  sent = [];
});
afterAll(() => miniflare.dispose());

async function run(tool: string, ...args: string[]) {
  const env = {
    PATH: process.env.PATH, HOME: process.env.HOME, CI: "true", DO_NOT_TRACK: "1", WRANGLER_SEND_METRICS: "false",
    CLOUDFLARE_API_BASE_URL: new URL("/client/v4", await miniflare.ready).href, CLOUDFLARE_API_TOKEN: sign(), CLOUDFLARE_ACCOUNT_ID: account,
  };
  const cwd = fileURLToPath(new URL(`app/${tool}`, import.meta.url));
  return new Promise<{ code: unknown; output: string }>((resolve) => {
    execFile(`${cwd}/node_modules/.bin/${tool}`, args, { cwd, env, timeout: 60_000 }, (error, stdout, stderr) => resolve({ code: error ? error.code : 0, output: stdout + stderr }));
  });
}

it.each(["wrangler", "cf"])("lets %s deploy an app", async (tool) => {
  const { code, output } = await run(tool, "deploy");
  expect(code, `${output}\n${sent.map(({ method, url, body }) => `${method} ${url} ${body.slice(0, 900)}`).join("\n")}`).toBe(0);
  const changes = sent.filter(({ method }) => method !== "GET").map(({ method, url }) => `${method} ${new URL(url).pathname.split("/scripts/")[1]}`);
  expect(changes.sort()).toEqual([
    "PATCH app/script-settings",
    "POST app/assets-upload-session",
    "POST app/deployments",
    "POST app/subdomain",
    "POST app/versions",
    "PUT app/domains/records",
    "PUT app/schedules",
  ]);
}, 90_000);
