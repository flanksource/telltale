import { useMemo, type ReactNode } from "react";
import { AppShell, DensitySwitcher, ErrorWrapper, ThemeSwitcher } from "@flanksource/clicky-ui/components";
import { createEventHub, EventSourceProvider } from "@flanksource/clicky-ui/hooks";
import { InlineError, RouterProvider, useBrowserRouter, useRouter } from "@flanksource/clicky-ui/rpc";
import { AppRoutes, matchRoute, PageBoundary } from "./routes";
import { basenameRouter, BASE_PATH } from "./base";
import { CommandSearch } from "./search/CommandSearch";
import TracesPage from "./traces/TracesPage";
import { PageChromeContext, usePageChromeHost } from "./layout/page-chrome";
import { pageSections } from "./layout/pages";
import { useSetupState } from "./setup/api";

const bodyHeaderStack = "[&>[data-slot=app-shell-body-header-content]]:flex-col [&>[data-slot=app-shell-body-header-content]]:items-stretch";

/** The search throwing leaves the rest of the shell working, and says so with a Retry. */
function SearchBoundary({ children }: { children: ReactNode }) {
  return <ErrorWrapper renderFallback={({ error, reset }) => <InlineError title="Search is unavailable" error={error} onRetry={reset} />}>{children}</ErrorWrapper>;
}

function Shell() {
  const { pathname } = useRouter();
  const page = matchRoute(pathname).page;
  const viewer = new URLSearchParams(window.location.search).get("viewer") === "1";
  const { chrome, refs, occupied } = usePageChromeHost();
  const setup = useSetupState({ enabled: !viewer }).data?.enabled === true;
  const bodyBarEmpty = !occupied.header && !occupied.actions;
  return <PageChromeContext.Provider value={chrome}>
    <AppShell
      brand={<span className="font-semibold">Telltale</span>}
      nav={<div ref={refs.nav} className="flex min-w-0 items-center gap-3" />}
      contentWidth="full"
      contentClassName="flex min-h-0 flex-col"
      bodyHeader={<div ref={refs.header} className="min-w-0" />}
      bodyActions={<div ref={refs.actions} className="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-2" />}
      bodyHeaderClassName={bodyBarEmpty ? `hidden ${bodyHeaderStack}` : bodyHeaderStack}
      search={viewer ? undefined : <SearchBoundary><CommandSearch /></SearchBoundary>}
      collapsedStorageKey="telltale:sidebar-collapsed"
      navSections={viewer ? [] : pageSections(setup).map(section => ({
        label: section.label,
        items: section.items.map(({ key, label, icon, to, activeOn }) => ({ key, label, icon, to, active: activeOn.includes(page) })),
      }))}
      actions={<><DensitySwitcher /><ThemeSwitcher /></>}
    >
      <div className="flex h-full min-h-0 min-w-0 flex-col p-3">
        {viewer ? <PageBoundary><TracesPage /></PageBoundary> : <AppRoutes />}
      </div>
    </AppShell>
  </PageChromeContext.Provider>;
}

export default function App() {
  const browser = useBrowserRouter();
  const router = useMemo(() => basenameRouter(browser), [browser]);
  const events = useMemo(() => createEventHub({ resume: true }), []);
  const content = <RouterProvider adapter={router}><Shell /></RouterProvider>;
  return BASE_PATH ? content : <EventSourceProvider value={events}>{content}</EventSourceProvider>;
}
