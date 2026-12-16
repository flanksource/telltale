import type { ReactNode } from "react";
import type { JvmDiagnosticsSection } from "@flanksource/clicky-ui/jvm";
import { JvmDashboard } from "./JvmDashboard";
import { JvmExtensions } from "./JvmExtensions";
import { JvmHeapHistogram } from "./JvmHeapHistogram";
import { JvmInstrument } from "./JvmInstrument";
import { JvmNotifications } from "./JvmNotifications";
import { JvmOperations } from "./JvmOperations";
import { ClassesTab, ExpressionsTab, LoggingTab, MBeansTab, PatchesTab, ThreadsTab } from "./JvmSurfaces";
import { JvmSnapshot } from "./JvmSnapshot";
import { JvmTraces } from "./JvmTraces";
import { JVM_SECTIONS, type JvmSectionSlug } from "./section-list";

const scrolled = (content: ReactNode) => <div className="h-full overflow-auto p-3">{content}</div>;

const RENDER: Record<JvmSectionSlug, (agent: string) => ReactNode> = {
  dashboard: agent => <JvmDashboard agent={agent} />,
  threads: agent => <ThreadsTab agent={agent} />,
  heap: agent => scrolled(<JvmHeapHistogram agent={agent} />),
  mbeans: agent => <MBeansTab agent={agent} />,
  classes: agent => <ClassesTab agent={agent} />,
  logging: () => <LoggingTab />,
  expressions: agent => <ExpressionsTab agent={agent} />,
  instrument: agent => scrolled(<JvmInstrument agent={agent} />),
  traces: agent => scrolled(<JvmTraces agent={agent} />),
  notifications: agent => scrolled(<JvmNotifications agent={agent} />),
  patches: agent => <PatchesTab agent={agent} />,
  extensions: agent => scrolled(<JvmExtensions agent={agent} />),
  snapshot: agent => scrolled(<JvmSnapshot agent={agent} />),
  operations: agent => <JvmOperations agent={agent} />,
};

/** `patched` is the number of patched classes, shown on the Patches tab; `undefined` while the patch register cannot be read, so the tab does not claim none are patched. */
export function jvmDiagnosticsSections({ agent, patched }: { agent: string; patched: number | undefined }): JvmDiagnosticsSection[] {
  return JVM_SECTIONS.map(({ slug, label, icon }) => ({
    id: slug, label, icon, ...(slug === "patches" && patched !== undefined ? { count: patched } : {}), render: () => RENDER[slug](agent),
  }));
}
