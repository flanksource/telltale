import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { LazyMonaco } from "./LazyMonaco";

beforeEach(() => { vi.spyOn(console, "error").mockImplementation(() => {}); });
afterEach(() => vi.restoreAllMocks());

const Editor = ({ text }: { text: string }) => <textarea aria-label="editor" readOnly value={text} />;
const LOADING = <p>loading the editor</p>;

it("shows the loading state, then the loaded component with its props", async () => {
  render(<LazyMonaco load={async () => ({ default: Editor })} props={{ text: "kind: A" }} loading={LOADING} failureTitle="The editor could not be loaded" />);
  expect(screen.getByText("loading the editor")).toBeInTheDocument();
  expect(await screen.findByLabelText("editor")).toHaveValue("kind: A");
});

it("shows a chunk that cannot load in its own place, and rebuilds the lazy component on Retry so the second load can succeed", async () => {
  const load = vi.fn()
    .mockRejectedValueOnce(new Error("Failed to fetch dynamically imported module: /assets/Editor-abc123.js"))
    .mockResolvedValue({ default: Editor });
  render(<div><h2>around</h2><LazyMonaco load={load} props={{ text: "kind: B" }} loading={LOADING} failureTitle="The editor could not be loaded" /></div>);
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("The editor could not be loaded");
  expect(alert).toHaveTextContent("Failed to fetch dynamically imported module");
  expect(screen.getByRole("heading", { name: "around" })).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: /Retry/ }));
  expect(await screen.findByLabelText("editor")).toHaveValue("kind: B");
  expect(load).toHaveBeenCalledTimes(2);
  expect(screen.queryByRole("alert")).toBeNull();
});
