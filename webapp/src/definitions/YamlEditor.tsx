import type { ComponentType } from "react";
import { Loading } from "@flanksource/clicky-ui/components";
import { LazyMonaco } from "../monaco/LazyMonaco";

export type YamlEditorProps =
  | { value: string; path: string; readOnly: true; onChange?: never }
  | { value: string; path: string; readOnly?: false; onChange: (value: string) => void };

type EditorModule = { default: ComponentType<YamlEditorProps> };

const loadMonaco = (): Promise<EditorModule> => import("./YamlEditorInput");

/**
 * Monaco with YAML highlighting, loaded on first use so the definitions list does not carry the editor.
 * A chunk that cannot load (a stale hash after a redeploy) fails here, in the tab, and keeps the draft around it.
 */
export function YamlEditor({ load = loadMonaco, ...props }: YamlEditorProps & { load?: () => Promise<EditorModule> }) {
  return (
    <div className="min-w-0">
      <LazyMonaco load={load} props={props as YamlEditorProps} failureTitle="The YAML editor could not be loaded"
        loading={<Loading variant="centered" label="Loading YAML editor…" className="h-[32rem]" />} />
    </div>
  );
}
