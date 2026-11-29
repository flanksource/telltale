import type { ReactNode } from "react";
import { screen, within } from "@testing-library/react";
import { PageChromeContext, usePageChromeHost, type PageSlotName } from "../layout/page-chrome";

const NAMES: PageSlotName[] = ["nav", "header", "actions"];

/** A stand-in for the shell: a container per page slot beside the page's own body. */
export function SlotHost({ children }: { children: ReactNode }) {
  const { chrome, refs, occupied } = usePageChromeHost();
  return (
    <PageChromeContext.Provider value={chrome}>
      {NAMES.map(name => <div key={name} data-testid={`slot-${name}`} ref={refs[name]} />)}
      <output data-testid="occupied">{NAMES.filter(name => occupied[name]).join(",")}</output>
      <main>{children}</main>
    </PageChromeContext.Provider>
  );
}

/** What the page put into one of the shell's slots. */
export const inSlot = (name: PageSlotName) => within(screen.getByTestId(`slot-${name}`));
export const inBody = () => within(screen.getByRole("main"));
