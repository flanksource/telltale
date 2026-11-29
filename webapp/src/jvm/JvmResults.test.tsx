import { fireEvent, render, screen } from "@testing-library/react";
import { RouterProvider, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import { afterEach, expect, it } from "vitest";
import { JvmResults } from "./JvmResults";

afterEach(() => window.history.replaceState(null, "", "/"));

function InRouter({ agent }: { agent: string }) {
  const events = [{ kind: "enter", frame: 1, threadId: 7, probeSeq: 1, class: "example.Worker", method: "compute", descriptor: "(J)D" }, { kind: "return", frame: 1, threadId: 7, probeSeq: 2, value: 4 }];
  return <RouterProvider adapter={useMemoryRouter("/")}><JvmResults agent={agent} value={events} /></RouterProvider>;
}

it("ties the call tree of its method events to the agent, so each traced method links to its source", async () => {
  render(<InRouter agent="java/test" />);
  expect(await screen.findByRole("link", { name: "Inspect method source" })).toHaveAttribute("href", expect.stringContaining("/jvm/java%2Ftest/classes?class=example.Worker"));
});

it("narrows the rows by the filter, keeps it in the URL by replacing the history entry, and shows an empty state without losing the filter", () => {
  window.history.replaceState(null, "", "/jvm/java%2Ftest/operations?op=jvm.loaders");
  const entries = window.history.length;
  render(<JvmResults value={[{ hash: "12ab", label: "Application" }, { hash: "34cd", label: "Platform" }]} />);
  expect(screen.getByText("Application")).toBeInTheDocument();
  fireEvent.change(screen.getByLabelText("Filter results"), { target: { value: "plat" } });
  expect(screen.queryByText("Application")).toBeNull();
  expect(screen.getByText("Platform")).toBeInTheDocument();
  expect(window.location.search).toBe("?op=jvm.loaders&resultFilter=plat");
  expect(window.history.length).toBe(entries);
  fireEvent.change(screen.getByLabelText("Filter results"), { target: { value: "zzz" } });
  expect(screen.getByText("No matching results")).toBeInTheDocument();
  expect(screen.getByLabelText("Filter results")).toHaveValue("zzz");
});

it("shows compiler diagnostics when the native response includes its class output list", () => {
  render(<JvmResults value={{ success: false, classes: [], classpathEntries: 4, diagnostics: [{ kind: "ERROR", line: 5, column: 12, message: "String cannot be converted to double" }] }} />);
  expect(screen.getByText("Compilation failed")).toBeInTheDocument();
  expect(screen.getByRole("alert")).toHaveTextContent("ERROR · 5:12 · String cannot be converted to double");
});
