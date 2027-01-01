import { readFileSync } from "node:fs";
import { Miniflare } from "miniflare";
import { afterAll, beforeAll, expect, it } from "vitest";

// The tables of the access broker in Cloudflare's own database. pkg/access/broker has the specs of its steps, on SQLite.
// They rely on what is here: a trigger is part of the statement that sets it off.

let miniflare: Miniflare;
let database: Awaited<ReturnType<Miniflare["getD1Database"]>>;

const schema = readFileSync(new URL("../../pkg/access/broker/schema.sql", import.meta.url), "utf8");
const run = (statement: string) => database.prepare(statement).run();
const events = async () => {
  const { results } = await database.prepare("SELECT event FROM access_events ORDER BY id").all();
  return (results as { event: string }[]).map(({ event }) => event);
};

beforeAll(async () => {
  miniflare = new Miniflare({ modules: true, script: "export default {}", compatibilityDate: "2026-07-01", d1Databases: { DB: "access" } });
  database = await miniflare.getD1Database("DB");
  for (const statement of schema.replace(/^\s*--.*$/gm, "").split(/^(?=CREATE )/m).slice(1)) await run(statement.trim());
});
afterAll(() => miniflare.dispose());

it("records each change of a grant with the change itself, or makes neither", async () => {
  await run(`INSERT INTO access_grants (id, policy, role, digest, issuer, subject, client, claims, device, access, reason, seconds, state, confirms, approves, created, ends, event, event_at, event_issuer, event_subject, event_rules)
    VALUES ('g', 'staging', 'admin', 'd', 'google', 'ada', 'cli', '{}', 'laptop', 'local-proxy', 'OPS-1', 600, 'requested', 1, 1, 1, 1000, 'requested', 1, 'google', 'ada', '')`);
  const change = (event: string, set: string) => run(`UPDATE access_grants SET event = '${event}', ${set} WHERE id = 'g' AND state = 'requested'`);

  await expect(change("approved", "state = 'approved', approved = 2")).rejects.toThrow("CHECK constraint failed");
  expect((await change("confirmed", "confirmed = 2")).meta.changes).toBeGreaterThan(0);
  expect((await run("UPDATE access_grants SET event = 'x' WHERE id = 'other'")).meta.changes).toBe(0);

  await run("CREATE TRIGGER full BEFORE INSERT ON access_events BEGIN SELECT RAISE(ABORT, 'disk full'); END");
  await expect(change("revoked", "state = 'revoked'")).rejects.toThrow("disk full");
  await run("DROP TRIGGER full");
  expect(await database.prepare("SELECT state FROM access_grants").first("state")).toBe("requested");
  expect(await events()).toEqual(["requested", "confirmed"]);
});

it.each(["UPDATE access_events SET subject = 'x'", "DELETE FROM access_events", "DELETE FROM access_grants"])("refuses %s", async (statement) => {
  await expect(run(statement)).rejects.toThrow("append-only");
});
