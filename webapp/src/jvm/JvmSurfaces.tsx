import { useState, type ComponentType, type ReactNode } from "react";
import { Loading } from "@flanksource/clicky-ui/components";
import { UiFileCode } from "@flanksource/clicky-ui/icons";
import { ClassesSurface, ExpressionSurface, LoggingSurface, MBeansSurface, PatchesSurface, ThreadsSurface, type ExpressionLanguage, type ExpressionSurfaceState } from "@flanksource/clicky-ui/jvm";
import type { StackFrameActions } from "@flanksource/clicky-ui/data";
import { InlineError, useRouter } from "@flanksource/clicky-ui/rpc";
import { jvmHref } from "./diagnostics";
import { LazyMonaco } from "../monaco/LazyMonaco";
import { InstrumentationGate } from "./InstrumentationGate";
import { useSearchState } from "./state";

const loadMonacoHost = (): Promise<{ default: ComponentType<{ children: ReactNode }> }> => import("../monaco/MonacoHost");

const THREADS_KEYS = ["thread", "sort", "states", "q"] as const;
const MBEANS_KEYS = ["q", "mbean", "view"] as const;
const CLASSES_KEYS = ["class", "loader", "method", "q", "platform", "line"] as const;
const LOGGING_KEYS = ["q"] as const;
const EXPRESSION_KEYS = ["language"] as const;

const THREADS_SELECTION = ["thread"] as const;
const MBEANS_SELECTION = ["mbean"] as const;
const CLASSES_SELECTION = ["class", "loader"] as const;
const LINK_CLASS = "inline-flex items-center gap-1 rounded border border-border px-2 py-1 text-xs hover:bg-muted";

export function ThreadsTab({ agent }: { agent: string }) {
  const [state, change] = useSearchState(THREADS_KEYS, THREADS_SELECTION);
  const { renderLink } = useRouter();
  const frameActions: StackFrameActions = frame => frame.kind !== "frame" || !frame.class ? null : renderLink({
    to: jvmHref(agent, "classes", { class: frame.class, ...(frame.method ? { method: frame.method } : {}) }),
    title: `Open ${frame.class} in Classes`,
    className: "text-muted-foreground hover:text-foreground",
    children: <><UiFileCode className="size-3.5" /><span className="sr-only">Open {frame.class} in Classes</span></>,
  });
  return <ThreadsSurface state={state} onStateChange={change} frameActions={frameActions} />;
}

export function MBeansTab({ agent }: { agent: string }) {
  const [state, change] = useSearchState(MBEANS_KEYS, MBEANS_SELECTION);
  const { renderLink } = useRouter();
  return <MBeansSurface state={state} onStateChange={change} notificationsFooter={info => renderLink({
    to: jvmHref(agent, "notifications", { objectName: info.objectName }), className: "text-sm text-primary underline", children: "Record notifications from this MBean",
  })} />;
}

export function ClassesTab({ agent }: { agent: string }) {
  const [state, change] = useSearchState(CLASSES_KEYS, CLASSES_SELECTION);
  const { navigate, renderLink } = useRouter();
  return <InstrumentationGate agent={agent} what="Classes">
    <LazyMonaco load={loadMonacoHost} loading={<Loading label="Loading the source editor…" />} failureTitle="The source editor could not be loaded" props={{
      children: <ClassesSurface state={state} onStateChange={change}
        onTraceMethod={target => navigate(jvmHref(agent, "instrument", target))}
        sourceActions={source => renderLink({
          to: `/arm/${encodeURIComponent(agent)}/jvm_redefine?${new URLSearchParams({ class: source.class, loader: source.loader, ...(state.method ? { method: state.method } : {}) })}`,
          className: LINK_CLASS, children: "Record as capture",
        })} />,
    }} />
  </InstrumentationGate>;
}

export function LoggingTab() {
  const [state, change] = useSearchState(LOGGING_KEYS);
  return <LoggingSurface state={state} onStateChange={change} />;
}

export function PatchesTab({ agent }: { agent: string }) {
  const { renderLink } = useRouter();
  return <PatchesSurface renderClassLink={patch => renderLink({
    to: jvmHref(agent, "classes", { class: patch.class, loader: patch.loader }), className: "break-all font-mono hover:underline", children: patch.class,
  })} />;
}

function expressionLanguage(value: string | undefined): ExpressionLanguage | undefined {
  if (value === undefined || value === "ognl" || value === "groovy") return value;
  throw new Error(`Unsupported expression language "${value}"; use ognl or groovy.`);
}

export function ExpressionsTab({ agent }: { agent: string }) {
  const [url, change] = useSearchState(EXPRESSION_KEYS);
  const [expression, setExpression] = useState("");
  let language: ExpressionLanguage | undefined;
  try { language = expressionLanguage(url.language); } catch (error) { return <InlineError title="Expression language" error={error} />; }
  const state: ExpressionSurfaceState = { ...(language ? { language } : {}), expression };
  return <ExpressionSurface historyKey={agent} state={state} onStateChange={next => { setExpression(next.expression ?? ""); if (next.language !== language) change(next.language ? { language: next.language } : {}); }} />;
}
