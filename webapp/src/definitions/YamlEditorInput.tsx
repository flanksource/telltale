import { MonacoEditor } from "@flanksource/clicky-ui/monaco";
import MonacoHost from "../monaco/MonacoHost";
import type { YamlEditorProps } from "./YamlEditor";

export default function YamlEditorInput(props: YamlEditorProps) {
  return <MonacoHost>
    <MonacoEditor {...props} language="yaml" height="32rem" onMount={instance => instance.updateOptions({ ariaLabel: "Definition YAML" })} />
  </MonacoHost>;
}
