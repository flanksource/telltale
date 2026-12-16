import { render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";

const WORKER_LABELS = ["editorWorkerService", "yaml", "java"];
const provided = vi.hoisted(() => ({ getWorker: undefined as undefined | ((label: string) => unknown) }));

vi.mock("monaco-editor/esm/vs/editor/editor.worker.js?worker", () => ({ default: class EditorWorker { readonly kind = "base-editor-worker"; } }));
vi.mock("@flanksource/clicky-ui/monaco", () => ({
  MonacoProvider: ({ getWorker, children }: { getWorker: (label: string) => unknown; children: React.ReactNode }) => {
    provided.getWorker = getWorker;
    return <>{children}</>;
  },
}));

import MonacoHost from "./MonacoHost";

it.each(WORKER_LABELS)("serves the base editor worker, a fresh one per request, for the %s label", label => {
  render(<MonacoHost><p>editor</p></MonacoHost>);
  expect(screen.getByText("editor")).toBeInTheDocument();
  const first = provided.getWorker?.(label);
  expect(first).toMatchObject({ kind: "base-editor-worker" });
  expect(provided.getWorker?.(label)).not.toBe(first);
});
