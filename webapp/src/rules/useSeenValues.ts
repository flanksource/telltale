import { useEffect, useState } from "react";

const SEPARATOR = "\u0000";

export function useSeenValues(values: readonly string[]): string[] {
  const [seen, setSeen] = useState<string[]>([]);
  const key = values.join(SEPARATOR);
  useEffect(() => {
    const incoming = key.split(SEPARATOR).filter(Boolean);
    setSeen(previous => incoming.every(value => previous.includes(value)) ? previous : [...new Set([...previous, ...incoming])].sort());
  }, [key]);
  return seen;
}
