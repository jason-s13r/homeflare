import { useEffect, useMemo, useState } from "react";
import { Banner, Button, Dialog, Input, LayerCard, Loader, Select } from "@cloudflare/kumo";
import { FileIcon, FilePlusIcon, RocketLaunchIcon, TrashIcon } from "@phosphor-icons/react";
import { api, type App, type FileChange } from "../api";
import { notifyError, toasts, useLoad } from "../lib";
import { CodeEditor } from "../components/code-editor";
import { bytes } from "./r2";

// The code editor (/workers/<name>/edit): the current build's files, edited in the browser and
// deployed as a new build.
export function EditorTab({ app, onDeployed }: { app: App; onDeployed: () => void }) {
  const src = useLoad(() => api.source(app.name), [app.name]);
  const [edits, setEdits] = useState<Record<string, FileChange>>({});
  const [current, setCurrent] = useState<string>();
  const [busy, setBusy] = useState(false);

  const files = useMemo(() => {
    const base = (src.data?.files ?? []).filter((f) => edits[f.path] !== null);
    const added = Object.entries(edits)
      .filter(([p, c]) => c && !base.some((f) => f.path === p))
      .map(([p, c]) => ({ path: p, size: c!.content.length, text: true, content: c!.content }));
    return [...base, ...added].sort((a, b) => a.path.localeCompare(b.path));
  }, [src.data, edits]);

  useEffect(() => {
    if (current || !files.length) return;
    const main = files.find((f) => /^(src\/)?(index|worker|main)\.(m?[jt]s)$/.test(f.path)) ?? files.find((f) => f.text);
    setCurrent(main?.path);
  }, [files, current]);

  const file = files.find((f) => f.path === current);
  const value = current && edits[current] ? edits[current]!.content : (file?.content ?? "");
  const changed = Object.keys(edits).length;
  const fromElsewhere = src.data && ["wrangler", "git", "upload"].includes(src.data.source);

  const deploy = async () => {
    if (!changed) return;
    setBusy(true);
    try {
      await api.putSource(app.name, edits, { source: "editor" });
      toasts.add({ title: "Deployed", description: `${changed} file${changed === 1 ? "" : "s"} changed`, variant: "success" });
      setEdits({});
      src.reload();
      onDeployed();
    } catch (e) {
      notifyError(e, "Deploy failed");
    } finally {
      setBusy(false);
    }
  };

  if (src.error) return <Banner variant="error">{src.error.message}</Banner>;
  if (!src.data) return <Loader />;

  return (
    <>
      {fromElsewhere && (
        <Banner variant="default">
          This Worker was last deployed {src.data.source === "git" ? "from git" : "with Wrangler or an upload"}. Edits here work, but its next
          {src.data.source === "git" ? " push" : " deploy"} replaces them. {src.data.source === "wrangler" && "Wrangler uploads bundled code, so this is the bundle."}
        </Banner>
      )}
      <LayerCard className="mt-2 p-0">
        <LayerCard.Secondary className="flex flex-wrap items-center justify-between gap-2">
          <div className="md:hidden">
            <Select
              aria-label="File"
              className="w-56"
              items={Object.fromEntries(files.map((f) => [f.path, f.path]))}
              value={current ?? ""}
              onValueChange={(v) => setCurrent(String(v))}
            />
          </div>
          <span className="hidden font-mono text-sm md:inline">{current}</span>
          <div className="flex items-center gap-2">
            <span className="text-sm text-kumo-subtle">{changed ? `${changed} unsaved` : "No changes"}</span>
            <NewFile existing={files.map((f) => f.path)} onCreate={(p) => {
              setEdits({ ...edits, [p]: { content: "" } });
              setCurrent(p);
            }} />
            <Button variant="primary" size="sm" icon={RocketLaunchIcon} disabled={!changed} loading={busy} onClick={deploy}>
              Deploy
            </Button>
          </div>
        </LayerCard.Secondary>
        <LayerCard.Primary className="grid p-0 md:grid-cols-[15rem_1fr]">
          <ul className="hidden max-h-[70vh] overflow-y-auto border-r border-kumo-line py-1 md:block">
            {files.map((f) => (
              <li key={f.path} className="group flex items-center">
                <button
                  type="button"
                  onClick={() => setCurrent(f.path)}
                  className={`flex min-w-0 flex-1 items-center gap-2 px-3 py-1.5 text-left font-mono text-xs ${f.path === current ? "bg-kumo-tint font-semibold" : "hover:bg-kumo-tint"}`}
                >
                  <FileIcon className="shrink-0 text-kumo-subtle" />
                  <span className="truncate">{f.path}</span>
                  {edits[f.path] && <span className="text-kumo-warning" aria-label="changed">●</span>}
                </button>
                <button
                  type="button"
                  aria-label={`Delete ${f.path}`}
                  onClick={() => {
                    setEdits({ ...edits, [f.path]: null });
                    if (current === f.path) setCurrent(undefined);
                  }}
                  className="invisible px-2 text-kumo-subtle hover:text-kumo-danger group-hover:visible"
                >
                  <TrashIcon />
                </button>
              </li>
            ))}
          </ul>
          <div className="h-[70vh] min-w-0">
            {file && !file.text && !edits[file.path] ? (
              <p className="p-6 text-sm text-kumo-subtle">
                {file.path} isn't text ({bytes(file.size)}), so it can't be edited here. It's kept as it is when you deploy.
              </p>
            ) : current ? (
              <CodeEditor
                key={current}
                path={current}
                value={value}
                onChange={(v) => setEdits((e) => ({ ...e, [current]: { content: v } }))}
                onSave={deploy}
              />
            ) : (
              <p className="p-6 text-sm text-kumo-subtle">Pick a file.</p>
            )}
          </div>
        </LayerCard.Primary>
      </LayerCard>
      <p className="mt-2 text-xs text-kumo-subtle">Ctrl+S (⌘S) deploys. Files over 1 MB and binary files are kept but not shown.</p>
    </>
  );
}

function NewFile({ existing, onCreate }: { existing: string[]; onCreate: (path: string) => void }) {
  const [open, setOpen] = useState(false);
  const [path, setPath] = useState("");
  const clean = path.trim().replace(/^\.?\/+/, "");
  const bad = !clean || clean.includes("..") || existing.includes(clean);
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger render={(p) => <Button {...p} size="sm" icon={FilePlusIcon}>New file</Button>} />
      <Dialog size="sm" className="p-6">
        <Dialog.Title className="text-lg font-semibold">New file</Dialog.Title>
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (bad) return;
            onCreate(clean);
            setPath("");
            setOpen(false);
          }}
        >
          <Input className="mt-4 w-full font-mono" label="Path" placeholder="src/routes.js" value={path} onChange={(e) => setPath(e.target.value)} autoFocus />
          <div className="mt-6 flex justify-end gap-2">
            <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
            <Button type="submit" variant="primary" disabled={bad}>
              Add
            </Button>
          </div>
        </form>
      </Dialog>
    </Dialog.Root>
  );
}
