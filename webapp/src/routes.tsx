import { lazy, Suspense, useEffect, useRef, type ReactNode } from "react";
import { Button, ErrorWrapper, Loading, type ErrorWrapperProps } from "@flanksource/clicky-ui/components";
import { ErrorDetails } from "@flanksource/clicky-ui/data";
import { useRouter } from "@flanksource/clicky-ui/rpc";
import { reloadPage } from "./reload";
import type { Part } from "./setup/api";

const OverviewPage = lazy(() => import("./overview/OverviewPage"));
const TopPage = lazy(() => import("./top/TopPage"));
const ProcessPage = lazy(() => import("./top/ProcessPage"));
const ConnectionsPage = lazy(() => import("./workspace/ConnectionsPage"));
const AgentsPage = lazy(() => import("./workspace/AgentsPage"));
const JvmPage = lazy(() => import("./jvm/JvmPage"));
const ArmPage = lazy(() => import("./workspace/ArmPage"));
const QueryPage = lazy(() => import("./workspace/QueryPage"));
const RecordsPage = lazy(() => import("./workspace/RecordsPage"));
const OtelPage = lazy(() => import("./otel/OtelPage"));
const DefinitionsPage = lazy(() => import("./definitions/DefinitionsPage"));
const StoragePage = lazy(() => import("./storage/StoragePage"));
const SetupPage = lazy(() => import("./setup/SetupPage"));

export type Route =
  | { page: "overview" }
  | { page: "definitions"; name?: string }
  | { page: "top" }
  | { page: "process"; target: string }
  | { page: "connections" | "query"; id?: string }
  | { page: "agents" }
  | { page: "jvm"; agent: string; section?: string }
  | { page: "arm"; agent?: string; probe?: string }
  | { page: "records"; run: string; kind: string; stream: string }
  | { page: "otel"; traceId?: string }
  | { page: "storage"; storeId?: string }
  | { page: "setup"; part?: Part; run?: string }
  | { page: "notFound"; pathname: string };

/** /setup, /setup/<part>, and a run of it at /setup/<part>/<run>. */
function setupRoute([, part, run]: RegExpExecArray): Route {
  return { page: "setup", ...(part ? { part: part as Part } : {}), ...(run ? { run: decodeURIComponent(run) } : {}) };
}

/** The page a path names: /, /top, or /top/<pid or program name>, the name percent-encoded. */
export function matchRoute(pathname: string): Route {
  const path = pathname.length > 1 ? pathname.replace(/\/+$/, "") : pathname;
  if (path === "/") return { page: "overview" };
  if (path === "/top") return { page: "top" };
  if (path === "/agents") return { page: "agents" };
  if (path === "/arm") return { page: "arm" };
  if (path === "/connections") return { page: "connections" };
  if (path === "/query") return { page: "query" };
  if (path === "/otel") return { page: "otel" };
  if (path === "/definitions") return { page: "definitions" };
  if (path === "/storage") return { page: "storage" };
  const definition = /^\/definitions\/([^/]+)$/.exec(path);
  const otel = /^\/otel\/([^/]+)$/.exec(path);
  const workspace = /^\/(connections|query)\/([^/]+)$/.exec(path);
  const arm = /^\/arm\/([^/]+)(?:\/([^/]+))?$/.exec(path);
  const jvm = /^\/jvm\/([^/]+)(?:\/([^/]+))?$/.exec(path);
  const records = /^\/records\/([^/]+)\/([^/]+)\/([^/]+)$/.exec(path);
  const storage = /^\/storage\/([^/]+)$/.exec(path);
  const setup = /^\/setup(?:\/(access|vault)(?:\/([^/]+))?)?$/.exec(path);
  try {
    if (jvm) return { page: "jvm", agent: decodeURIComponent(jvm[1]!), ...(jvm[2] ? { section: decodeURIComponent(jvm[2]) } : {}) };
    if (definition) return { page: "definitions", name: decodeURIComponent(definition[1]!) };
    if (otel) return { page: "otel", traceId: decodeURIComponent(otel[1]!) };
    if (workspace) return { page: workspace[1] as "connections" | "query", id: decodeURIComponent(workspace[2]!) };
    if (arm) return { page: "arm", agent: decodeURIComponent(arm[1]!), ...(arm[2] ? { probe: decodeURIComponent(arm[2]) } : {}) };
    if (records) return { page: "records", run: decodeURIComponent(records[1]!), kind: decodeURIComponent(records[2]!), stream: decodeURIComponent(records[3]!) };
    if (storage) return { page: "storage", storeId: decodeURIComponent(storage[1]!) };
    if (setup) return setupRoute(setup);
  } catch { return { page: "notFound", pathname }; }
  const process = /^\/top\/([^/]+)$/.exec(path);
  if (process) {
    try {
      return { page: "process", target: decodeURIComponent(process[1]!) };
    } catch {
      return { page: "notFound", pathname };
    }
  }
  return { page: "notFound", pathname };
}

function Page({ loading, children }: { loading: string; children: ReactNode }) {
  return <Suspense fallback={<Loading variant="centered" label={loading} />}>{children}</Suspense>;
}

/** A heading that takes focus when it appears, so a keyboard or screen-reader user lands on what replaced the page they were on. */
function FocusedHeading({ children }: { children: ReactNode }) {
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => heading.current?.focus(), []);
  return <h1 ref={heading} tabIndex={-1} className="text-lg font-semibold outline-none">{children}</h1>;
}

/**
 * What shows in place of a page that threw while rendering, inside the shell: what was wrong, and the ways out.
 * Reload page is always there: React keeps a lazy page chunk that failed to load rejected, so Reset and the links
 * cannot recover it, and the overview link does nothing when the overview is the page that failed.
 */
function PageFailure({ failure }: { failure: Parameters<NonNullable<ErrorWrapperProps["renderFallback"]>>[0] }) {
  const { renderLink, pathname } = useRouter();
  const { reset } = failure;
  const failedPath = useRef(pathname);
  const failedSearch = useRef(window.location.search);
  // Another path is another page to try; going back to a query the page can read (the browser's back button changes only the query) clears the failure too.
  useEffect(() => { if (pathname !== failedPath.current) reset(); }, [pathname, reset]);
  useEffect(() => {
    const onNavigate = () => { if (window.location.search !== failedSearch.current) reset(); };
    window.addEventListener("popstate", onNavigate);
    return () => window.removeEventListener("popstate", onNavigate);
  }, [reset]);
  const query = window.location.search !== "";
  return (
    <div role="alert" className="min-w-0 space-y-3">
      <FocusedHeading>This page could not be shown</FocusedHeading>
      <ErrorDetails title="Error details" diagnostics={failure.diagnostics} />
      <div className="flex flex-wrap items-center gap-3 text-sm">
        <Button type="button" variant="outline" size="sm" onClick={reloadPage}>Reload page</Button>
        {query && (
          <Button type="button" variant="outline" size="sm" onClick={() => { window.history.replaceState(window.history.state, "", `${window.location.pathname}${window.location.hash}`); reset(); }}>
            Reload without the query string
          </Button>
        )}
        {pathname !== "/" && renderLink({ to: "/", className: "underline underline-offset-4", children: "Back to the overview" })}
      </div>
    </div>
  );
}

/** Shows what is inside, or, if it throws while rendering, the failure view in its place and the rest of the shell around it. */
export function PageBoundary({ children }: { children: ReactNode }) {
  return <ErrorWrapper renderFallback={failure => <PageFailure failure={failure} />}>{children}</ErrorWrapper>;
}

/**
 * The page of the current location. The boundary is keyed on the page, not the path: a page's own sub-navigation
 * (the JVM tabs, a selected connection, a probe in the arming form) must not remount it, which would drop keyboard
 * focus and scroll positions. A failure still clears when the path changes (see `PageFailure`), and a different
 * page starts afresh. What the path param identifies the page by (a definition, a trace, the agent being armed, a
 * record stream, a process) keys the page itself, so moving to another entity starts it afresh.
 */
export function AppRoutes() {
  const route = matchRoute(useRouter().pathname);
  return <PageBoundary key={route.page}><RoutedPage route={route} /></PageBoundary>;
}

function NotFound({ pathname }: { pathname: string }) {
  const { renderLink } = useRouter();
  return (
    <div role="alert" className="space-y-2">
      <FocusedHeading>Page not found</FocusedHeading>
      <p>No page at {pathname}.</p>
      {renderLink({ to: "/", className: "underline underline-offset-4", children: "Back to the overview" })}
    </div>
  );
}

function RoutedPage({ route }: { route: Route }) {
  switch (route.page) {
    case "definitions": return <Page loading="Loading trace definitions…"><DefinitionsPage key={route.name ?? ""} {...(route.name ? { name: route.name } : {})} /></Page>;
    case "otel": return <Page loading="Loading trace search…"><OtelPage key={route.traceId ?? ""} traceId={route.traceId} /></Page>;
    case "connections": return <Page loading="Loading connections…"><ConnectionsPage selected={route.id} /></Page>;
    case "agents": return <Page loading="Loading agents…"><AgentsPage /></Page>;
    case "jvm": return <Page loading="Loading JVM diagnostics…"><JvmPage key={route.agent} agent={route.agent} {...(route.section ? { section: route.section } : {})} /></Page>;
    case "arm": return <Page loading="Loading arming form…"><ArmPage key={route.agent ?? ""} agent={route.agent} probe={route.probe} /></Page>;
    case "query": return <Page loading="Loading query workspace…"><QueryPage selected={route.id} /></Page>;
    case "records": return <Page loading="Loading result profile…"><RecordsPage key={`${route.run}/${route.kind}/${route.stream}`} run={route.run} kind={route.kind} stream={route.stream} /></Page>;
    case "storage": return <Page loading="Loading storage…"><StoragePage storeId={route.storeId} /></Page>;
    case "setup": return <Page loading="Loading setup…"><SetupPage key={route.part ?? ""} {...(route.part ? { part: route.part } : {})} {...(route.run ? { run: route.run } : {})} /></Page>;
    case "overview": return <Page loading="Loading overview…"><OverviewPage /></Page>;
    case "top": return <Page loading="Loading process groups…"><TopPage /></Page>;
    case "process": return <Page loading="Loading processes…"><ProcessPage key={route.target} target={route.target} /></Page>;
    case "notFound": return <NotFound key={route.pathname} pathname={route.pathname} />;
  }
}
