import type { ReactNode } from "react";
import { MonacoProvider } from "@flanksource/clicky-ui/monaco";
import EditorWorker from "monaco-editor/esm/vs/editor/editor.worker.js?worker";

// Java and YAML are tokenised on the main thread (Monarch), so every editor label needs only the base editor worker;
// the TypeScript, JSON, CSS and HTML language workers are not used by any editor in this app.
const getWorker = () => new EditorWorker();

/**
 * The Monaco worker host every editor in the app sits inside (JVM source, definition YAML). Import it only from a lazily
 * loaded module, so Monaco and its worker stay out of the first chunk.
 */
export default function MonacoHost({ children }: { children: ReactNode }) {
  return <MonacoProvider getWorker={getWorker}>{children}</MonacoProvider>;
}
