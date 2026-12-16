import { createContext, useCallback, useContext, useMemo, useState } from "react";

export type PageSlotName = "nav" | "header" | "actions";

export interface PageChrome {
  targets: Record<PageSlotName, HTMLElement | null>;
  occupy: (name: PageSlotName) => () => void;
}

const empty: Record<PageSlotName, number> = { nav: 0, header: 0, actions: 0 };

export const PageChromeContext = createContext<PageChrome | null>(null);
export const usePageChrome = () => useContext(PageChromeContext);

/** The shell side of the page slots: container refs to attach, the context value to provide, and which slots currently hold content. */
export function usePageChromeHost() {
  const [nav, setNav] = useState<HTMLElement | null>(null);
  const [header, setHeader] = useState<HTMLElement | null>(null);
  const [actions, setActions] = useState<HTMLElement | null>(null);
  const [counts, setCounts] = useState(empty);
  const occupy = useCallback((name: PageSlotName) => {
    setCounts(current => ({ ...current, [name]: current[name] + 1 }));
    return () => setCounts(current => ({ ...current, [name]: current[name] - 1 }));
  }, []);
  const chrome = useMemo<PageChrome>(() => ({ targets: { nav, header, actions }, occupy }), [nav, header, actions, occupy]);
  const occupied: Record<PageSlotName, boolean> = { nav: counts.nav > 0, header: counts.header > 0, actions: counts.actions > 0 };
  return { chrome, refs: { nav: setNav, header: setHeader, actions: setActions }, occupied };
}
