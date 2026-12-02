import { useEffect, useRef } from "react";
import { EditorView, basicSetup } from "codemirror";
import { EditorState, type Extension } from "@codemirror/state";
import { javascript } from "@codemirror/lang-javascript";
import { html } from "@codemirror/lang-html";
import { css } from "@codemirror/lang-css";
import { json } from "@codemirror/lang-json";
import { markdown } from "@codemirror/lang-markdown";
import { oneDark } from "@codemirror/theme-one-dark";
import { useDarkMode } from "./charts";

function language(path: string): Extension[] {
  const ext = path.split(".").pop()?.toLowerCase() ?? "";
  switch (ext) {
    case "js":
    case "mjs":
    case "cjs":
      return [javascript()];
    case "jsx":
      return [javascript({ jsx: true })];
    case "ts":
    case "mts":
      return [javascript({ typescript: true })];
    case "tsx":
      return [javascript({ typescript: true, jsx: true })];
    case "html":
    case "htm":
      return [html()];
    case "css":
      return [css()];
    case "json":
    case "jsonc":
      return [json()];
    case "md":
      return [markdown()];
    default:
      return [];
  }
}

// A CodeMirror editor for one file. Remount (key) it to switch files.
export function CodeEditor(props: { path: string; value: string; onChange: (v: string) => void; onSave?: () => void }) {
  const host = useRef<HTMLDivElement>(null);
  const dark = useDarkMode();
  const latest = useRef(props);
  latest.current = props;

  useEffect(() => {
    const view = new EditorView({
      parent: host.current!,
      state: EditorState.create({
        doc: props.value,
        extensions: [
          basicSetup,
          ...language(props.path),
          ...(dark ? [oneDark] : []),
          EditorView.lineWrapping,
          EditorView.theme({ "&": { height: "100%", fontSize: "13px" }, ".cm-scroller": { fontFamily: "var(--font-mono, ui-monospace, monospace)" } }),
          EditorView.updateListener.of((u) => {
            if (u.docChanged) latest.current.onChange(u.state.doc.toString());
          }),
          EditorView.domEventHandlers({
            keydown: (e) => {
              if ((e.metaKey || e.ctrlKey) && e.key === "s") {
                e.preventDefault();
                latest.current.onSave?.();
                return true;
              }
              return false;
            },
          }),
        ],
      }),
    });
    return () => view.destroy();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [props.path, dark]);

  return <div ref={host} className="h-full min-h-0 overflow-hidden" />;
}
