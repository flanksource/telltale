import type { Route } from "../routes";
import { UiActivity, UiBranchFlow, UiDatabase, UiLayoutDashboard, UiListChecks, UiPlugsConnected, UiRecord, UiServerProcess, UiWrench } from "@flanksource/clicky-ui/icons";

/** One top-level destination: the sidebar item and the ⌘K page command are both made from it. */
export interface PageEntry {
  key: string;
  label: string;
  to: string;
  icon: typeof UiActivity;
  /** The routes (`Route["page"]`) on which this destination is the current one. */
  activeOn: readonly Route["page"][];
  /** Words, beside the label, that find it in the command palette. */
  keywords: readonly string[];
}

export interface PageSection {
  label: string;
  items: readonly PageEntry[];
}

/** The destinations of the app, grouped and ordered as the sidebar shows them. */
export const PAGE_SECTIONS: readonly PageSection[] = [
  { label: "Observe", items: [
    { key: "overview", label: "Overview", to: "/", icon: UiLayoutDashboard, activeOn: ["overview"], keywords: ["runs", "recorded"] },
    { key: "top", label: "Top", to: "/top", icon: UiActivity, activeOn: ["top", "process"], keywords: ["processes", "process groups"] },
    { key: "otel", label: "Traces", to: "/otel", icon: UiBranchFlow, activeOn: ["otel"], keywords: ["opentelemetry", "spans"] },
  ] },
  { label: "Capture", items: [
    { key: "arm", label: "Arm captures", to: "/arm", icon: UiRecord, activeOn: ["arm"], keywords: ["record", "start", "capture"] },
    { key: "definitions", label: "Definitions", to: "/definitions", icon: UiListChecks, activeOn: ["definitions"], keywords: ["trace definitions", "yaml"] },
  ] },
  { label: "Targets", items: [
    { key: "agents", label: "Agents", to: "/agents", icon: UiServerProcess, activeOn: ["agents", "jvm"], keywords: ["deploy", "java"] },
    { key: "connections", label: "Connections", to: "/connections", icon: UiPlugsConnected, activeOn: ["connections"], keywords: ["datasources"] },
  ] },
  { label: "Explore", items: [
    { key: "query", label: "Query", to: "/query", icon: UiDatabase, activeOn: ["query", "records"], keywords: ["sql", "explore"] },
    { key: "storage", label: "Storage", to: "/storage", icon: UiDatabase, activeOn: ["storage"], keywords: ["record stores", "disk", "ingestion"] },
  ] },
];

/** Listed only when the server says that setup is enabled. */
const SETUP_SECTION: PageSection = { label: "Set up", items: [
  { key: "setup", label: "Setup", to: "/setup", icon: UiWrench, activeOn: ["setup"], keywords: ["access broker", "vault", "bootstrap"] },
] };

export const pageSections = (setup: boolean): readonly PageSection[] => (setup ? [...PAGE_SECTIONS, SETUP_SECTION] : PAGE_SECTIONS);
