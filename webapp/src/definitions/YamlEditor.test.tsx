import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { errorCardOf } from "../test/errorCard";

const mounted = vi.fn();

vi.mock("monaco-editor/esm/vs/editor/editor.worker.js?worker", () => ({ default: class EditorWorker {} }));
vi.mock("@flanksource/clicky-ui/monaco", () => ({
  MonacoProvider: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  MonacoEditor: (props: { value: string; language: string; path: string; readOnly?: boolean; height?: string; onChange?: (value: string) => void; onMount?: (instance: unknown, monaco: unknown) => void }) => {
    mounted(props);
    return <textarea data-testid="monaco" data-language={props.language} data-path={props.path} readOnly={props.readOnly} value={props.value} onChange={event => props.onChange?.(event.target.value)} />;
  },
}));

import { YamlEditor } from "./YamlEditor";

describe("the definition YAML editor", () => {
  it("edits the text as YAML under a .yaml model path, handing every change to the caller", async () => {
    const onChange = vi.fn();
    render(<YamlEditor value="kind: TraceDefinition" onChange={onChange} path="checkout.yaml" />);
    const editor = await screen.findByTestId("monaco");
    expect(editor).toHaveAttribute("data-language", "yaml");
    expect(editor).toHaveAttribute("data-path", "checkout.yaml");
    expect(editor).toHaveValue("kind: TraceDefinition");
    fireEvent.change(editor, { target: { value: "kind: Other" } });
    expect(onChange).toHaveBeenCalledWith("kind: Other");
  });

  it("shows a chunk that cannot load inside the editor's own place, and loads it on Retry", async () => {
    const real = await import("./YamlEditorInput");
    const load = vi.fn().mockRejectedValueOnce(new Error("Failed to fetch dynamically imported module: /assets/YamlEditorInput-abc123.js")).mockResolvedValue(real);
    render(<YamlEditor value="a: 1" path="x.yaml" onChange={() => undefined} load={load} />);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("The YAML editor could not be loaded");
    expect(alert).toHaveTextContent("Failed to fetch dynamically imported module");
    fireEvent.click(within(errorCardOf(alert)).getByRole("button", { name: "Retry" }));
    expect(await screen.findByTestId("monaco")).toHaveValue("a: 1");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(load).toHaveBeenCalledTimes(2);
  });

  it("is read-only when asked, and names itself for assistive technology once mounted", async () => {
    render(<YamlEditor value="a: 1" path="ps.yaml" readOnly />);
    expect(await screen.findByTestId("monaco")).toHaveAttribute("readonly");
    const updateOptions = vi.fn();
    await waitFor(() => expect(mounted).toHaveBeenCalled());
    mounted.mock.lastCall![0].onMount({ updateOptions }, {});
    expect(updateOptions).toHaveBeenCalledWith({ ariaLabel: "Definition YAML" });
  });
});
