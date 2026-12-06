import type { RuleEvent } from "./api";

export type EventRow = { id: string; at: string; rule: string; group: string; incident: string; kind: string; outcome: string; mode: string; step: string; event: RuleEvent };

export function toEventRows(events: RuleEvent[]): EventRow[] {
  return events.map(event => ({
    id: `${event.mode}:${event.kind}:${event.incident.id}:${event.incident.step}:${event.at}`,
    at: event.at, rule: event.incident.rule, group: event.incident.group, incident: event.incident.id, kind: event.kind,
    outcome: event.result?.status || event.incident.state, mode: event.mode || "unknown",
    step: event.decision ? String(event.decision.incident.step + 1) : "—", event,
  })).reverse();
}
