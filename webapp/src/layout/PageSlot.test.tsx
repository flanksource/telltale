import type { ReactNode } from "react";
import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { PageChromeContext, usePageChromeHost, type PageSlotName } from "./page-chrome";
import { PageSlot } from "./PageSlot";

const names: PageSlotName[] = ["nav", "header", "actions"];

function Host({ children }: { children: ReactNode }) {
  const { chrome, refs, occupied } = usePageChromeHost();
  return <PageChromeContext.Provider value={chrome}>
    {names.map(name => <div key={name} data-testid={`slot-${name}`} ref={refs[name]} />)}
    <output data-testid="occupied">{names.filter(name => occupied[name]).join(",")}</output>
    <main>{children}</main>
  </PageChromeContext.Provider>;
}

describe("PageSlot", () => {
  it("renders inline when no shell hosts it", () => {
    render(<main><PageSlot name="header"><p>standalone title</p></PageSlot></main>);
    expect(within(screen.getByRole("main")).getByText("standalone title")).toBeInTheDocument();
  });

  it.each(names)("portals %s content into its own container and nowhere else", name => {
    render(<Host><PageSlot name={name}><p>{`${name} content`}</p></PageSlot></Host>);
    expect(within(screen.getByTestId(`slot-${name}`)).getByText(`${name} content`)).toBeInTheDocument();
    for (const other of names.filter(candidate => candidate !== name)) expect(within(screen.getByTestId(`slot-${other}`)).queryByText(`${name} content`)).not.toBeInTheDocument();
    expect(within(screen.getByRole("main")).queryByText(`${name} content`)).not.toBeInTheDocument();
  });

  it("reports a slot as occupied only while it has content", () => {
    const { rerender } = render(<Host><PageSlot name="header">{false}</PageSlot><PageSlot name="actions">{null}</PageSlot></Host>);
    expect(screen.getByTestId("occupied")).toHaveTextContent("");
    rerender(<Host><PageSlot name="header"><p>title</p></PageSlot><PageSlot name="actions">{undefined}</PageSlot></Host>);
    expect(screen.getByTestId("occupied")).toHaveTextContent(/^header$/);
    rerender(<Host>{null}</Host>);
    expect(screen.getByTestId("occupied")).toHaveTextContent("");
  });

  it("stays occupied until the last of several contributors to a slot goes away", () => {
    const { rerender } = render(<Host><PageSlot name="actions"><p>first</p></PageSlot><PageSlot name="actions"><p>second</p></PageSlot></Host>);
    expect(screen.getByTestId("occupied")).toHaveTextContent(/^actions$/);
    rerender(<Host><PageSlot name="actions"><p>second</p></PageSlot></Host>);
    expect(screen.getByTestId("occupied")).toHaveTextContent(/^actions$/);
    rerender(<Host>{null}</Host>);
    expect(screen.getByTestId("occupied")).toHaveTextContent("");
  });
});
