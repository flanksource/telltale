import type { ComponentType } from "react";
import { Loading } from "@flanksource/clicky-ui/components";
import type { JvmCompilation } from "@flanksource/clicky-ui/jvm";
import { LazyMonaco } from "../monaco/LazyMonaco";

export interface SourceEditorProps { value: string; onChange: (value: string) => void; language: string; path: string; diagnostics?: JvmCompilation["diagnostics"] }

const loadEditor = (): Promise<{ default: ComponentType<SourceEditorProps> }> => import("./SourceEditorInput");

export function SourceEditor(props: SourceEditorProps) {
  return <div className="min-w-0"><LazyMonaco load={loadEditor} props={props} loading={<Loading label="Loading source editor…" />} failureTitle="The source editor could not be loaded" /></div>;
}
