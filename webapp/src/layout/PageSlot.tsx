import { Children, useLayoutEffect, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { usePageChrome, type PageSlotName } from "./page-chrome";

/** Standalone views render inline; an AppShell host owns the slot containers and hides a bar while nothing is portalled into it. */
export function PageSlot({ name, children }: { name: PageSlotName; children: ReactNode }) {
  const chrome = usePageChrome();
  const occupy = chrome?.occupy;
  const occupied = Children.toArray(children).length > 0;
  useLayoutEffect(() => (occupied && occupy ? occupy(name) : undefined), [occupied, occupy, name]);
  if (!chrome) return children;
  const container = chrome.targets[name];
  return container ? createPortal(children, container) : null;
}
