import type { JvmSectionSlug } from "./section-list";

export function jvmHref(agent: string, section: JvmSectionSlug, selection: Record<string, string>) {
  const params = new URLSearchParams(selection);
  return `/jvm/${encodeURIComponent(agent)}/${section}${params.size ? `?${params}` : ""}`;
}
