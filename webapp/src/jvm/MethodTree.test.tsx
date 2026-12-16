import { render, screen } from "@testing-library/react";
import { RouterProvider, useMemoryRouter } from "@flanksource/clicky-ui/rpc";
import { expect, it } from "vitest";
import { MethodTree } from "./MethodTree";
import type { MethodEvent } from "./results";

const returned: MethodEvent[] = [
  { kind: "enter", frame: 1, threadId: 7, probeSeq: 1, class: "example.Worker", method: "compute", descriptor: "(J)D" },
  { kind: "return", frame: 1, threadId: 7, probeSeq: 2, value: 4, durationNs: 1_000_000 },
];
const threw: MethodEvent[] = [
  { kind: "enter", frame: 1, threadId: 7, probeSeq: 1, class: "example.Worker", method: "compute" },
  { kind: "throw", frame: 1, threadId: 7, probeSeq: 2, error: "java.lang.IllegalStateException: out of stock" },
];

function Harness({ events, agent }: { events: MethodEvent[]; agent?: string }) {
  return <RouterProvider adapter={useMemoryRouter("/")}><MethodTree events={events} {...(agent ? { agent } : {})} /></RouterProvider>;
}

it("links a traced method to its source in Classes of the agent, with its descriptor", async () => {
  render(<Harness events={returned} agent="java/test" />);
  const link = await screen.findByRole("link", { name: "Inspect method source" });
  expect(link).toHaveAttribute("href", `/jvm/${encodeURIComponent("java/test")}/classes?${new URLSearchParams({ class: "example.Worker", method: "compute(J)D" })}`);
});

it("shows a recorded exception as text, not as an alert, so expanding a tree does not announce every one", async () => {
  render(<Harness events={threw} />);
  expect(await screen.findByText("java.lang.IllegalStateException: out of stock")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).toBeNull();
});

it("offers no source link when the tree is not tied to an agent", async () => {
  render(<Harness events={returned} />);
  await screen.findByText("compute");
  expect(screen.queryByRole("link", { name: "Inspect method source" })).toBeNull();
});
