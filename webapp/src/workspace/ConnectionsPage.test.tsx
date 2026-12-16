import { render } from "@testing-library/react";
import { RouterProvider, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import { describe, expect, it, vi } from "vitest";
import { inBody, inSlot, SlotHost } from "../top/testSlots";
import ConnectionsPage from "./ConnectionsPage";

vi.mock("@flanksource/clicky-ui/connections", () => ({
  ConnectionsPage: ({ selected }: { selected?: string }) => <output data-testid="editor">{selected ?? "none"}</output>,
}));

describe("the connections page", () => {
  it("publishes its title and the link to query a connection through the shell slots", () => {
    function Harness() {
      const router = useMemoryRouter("/connections/orders");
      return <RouterProvider adapter={router}><SlotHost><ConnectionsPage selected="orders" /></SlotHost></RouterProvider>;
    }
    render(<Harness />);
    expect(inSlot("nav").getByRole("heading", { name: "Connections", level: 1 })).toBeInTheDocument();
    expect(inSlot("actions").getByRole("link", { name: "Query a connection" })).toHaveAttribute("href", "/query");
    expect(inBody().queryByRole("heading")).not.toBeInTheDocument();
    expect(inBody().getByTestId("editor")).toHaveTextContent("orders");
  });
});
