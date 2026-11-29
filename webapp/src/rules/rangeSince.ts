import { resolveDateMath } from "@flanksource/clicky-ui/data";

export function sinceInstant(start: string, now: Date): string {
  if (!start.trim()) return "";
  const instant = resolveDateMath(start, now);
  if (!instant) throw new Error(`Could not read the start time ${JSON.stringify(start)}: use a date, an RFC 3339 date-time, or an offset such as now-1h.`);
  return instant.toISOString();
}
