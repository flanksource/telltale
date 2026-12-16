import { UiActivity, UiBell, UiBoxes, UiCamera, UiChartLineUp, UiFileCode, UiFileCog, UiListTree, UiMemoryProfile, UiPluginModule, UiScroll, UiSliders, UiTerminal, UiWrench } from "@flanksource/clicky-ui/icons";

/** The tabs of the JVM diagnostics page in display order: `/jvm/:agent/<slug>`. No tab component is imported here, so the shell can list the tabs cheaply. */
export const JVM_SECTIONS = [
  { slug: "dashboard", label: "Dashboard", icon: UiActivity },
  { slug: "threads", label: "Threads", icon: UiListTree },
  { slug: "heap", label: "Heap", icon: UiMemoryProfile },
  { slug: "mbeans", label: "MBeans", icon: UiBoxes },
  { slug: "classes", label: "Classes", icon: UiFileCode },
  { slug: "logging", label: "Logging", icon: UiScroll },
  { slug: "expressions", label: "Expressions", icon: UiTerminal },
  { slug: "instrument", label: "Instrument", icon: UiWrench },
  { slug: "traces", label: "Traces", icon: UiChartLineUp },
  { slug: "notifications", label: "Notifications", icon: UiBell },
  { slug: "patches", label: "Patches", icon: UiFileCog },
  { slug: "extensions", label: "Extensions", icon: UiPluginModule },
  { slug: "snapshot", label: "Snapshot", icon: UiCamera },
  { slug: "operations", label: "Operations", icon: UiSliders },
] as const;

export type JvmSectionSlug = (typeof JVM_SECTIONS)[number]["slug"];

const JVM_SECTION_SLUGS: readonly JvmSectionSlug[] = JVM_SECTIONS.map(section => section.slug);
export const DEFAULT_JVM_SECTION: JvmSectionSlug = "dashboard";

export function isJvmSection(slug: string): slug is JvmSectionSlug {
  return (JVM_SECTION_SLUGS as readonly string[]).includes(slug);
}
