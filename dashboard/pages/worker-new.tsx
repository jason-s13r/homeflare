import { useRef, useState, type ReactNode } from "react";
import { useLocation } from "wouter";
import {
  Banner,
  Button,
  Checkbox,
  Input,
  LayerCard,
  Text,
} from "@cloudflare/kumo";
import {
  ArrowLeftIcon,
  CodeIcon,
  FileHtmlIcon,
  GitBranchIcon,
  HandWavingIcon,
  UploadSimpleIcon,
} from "@phosphor-icons/react";
import { api, type FileChange, type GitInput } from "../api";
import { GitForm } from "../components/git-form";
import { pickedRuntime, RuntimePicker, runtimeReady } from "../components/runtime-picker";
import { notifyError, toasts, useLoad, workerPath } from "../lib";
import { PageHeader } from "../components/page-header";
import { bytes } from "./r2";

type Kind = "git" | "hello" | "html" | "upload";

const today = () => new Date().toISOString().slice(0, 10);

const wranglerJSON = (name: string, extra: Record<string, unknown>) =>
  JSON.stringify(
    {
      $schema: "node_modules/wrangler/config-schema.json",
      name,
      compatibility_date: today(),
      ...extra,
    },
    null,
    2,
  ) + "\n";

const helloWorld = `export default {
  async fetch(request, env, ctx) {
    const url = new URL(request.url);
    return new Response(\`Hello from \${url.hostname}!\\n\`, {
      headers: { "content-type": "text/plain; charset=utf-8" },
    });
  },
};
`;

const htmlPage = (name: string) => `<!doctype html>
<html lang="en">
  <head>
    <meta charset="utf-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1" />
    <title>${name}</title>
    <style>
      body { font-family: system-ui, sans-serif; max-width: 40rem; margin: 4rem auto; padding: 0 1rem; line-height: 1.5; }
    </style>
  </head>
  <body>
    <h1>${name}</h1>
    <p>Edit <code>public/index.html</code> with Edit code and deploy.</p>
  </body>
</html>
`;

const kinds: {
  kind: Kind;
  icon: ReactNode;
  title: string;
  description: string;
}[] = [
  {
    kind: "git",
    icon: <GitBranchIcon size={28} />,
    title: "Import a repository",
    description:
      "Build and deploy from git on every push. Any Wrangler project works.",
  },
  {
    kind: "hello",
    icon: <HandWavingIcon size={28} />,
    title: "Start with Hello World",
    description:
      "A JavaScript Worker with a fetch handler, ready to edit in the browser.",
  },
  {
    kind: "html",
    icon: <FileHtmlIcon size={28} />,
    title: "Static HTML page",
    description:
      "One index.html served as a static asset. Add more files in the editor.",
  },
  {
    kind: "upload",
    icon: <UploadSimpleIcon size={28} />,
    title: "Upload static files",
    description:
      "Drop a folder of HTML, CSS, JS and images, such as a built single-page app.",
  },
];

export function NewWorkerPage() {
  const [, navigate] = useLocation();
  const [kind, setKind] = useState<Kind>();

  return (
    <>
      <PageHeader
        above={
          <Button
            variant="ghost"
            size="sm"
            icon={ArrowLeftIcon}
            onClick={() => navigate("/workers")}
          >
            Workers
          </Button>
        }
        title="Create a Worker"
        description={
          <>
            Start from a template or upload files. To deploy a Wrangler project
            from your machine, point Wrangler at this Homeflare (see{" "}
            <a className="text-kumo-link hover:underline" href="/workers">
              Workers
            </a>
            ).
          </>
        }
      />
      <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-4">
        {kinds.map((k) => (
          <button
            key={k.kind}
            type="button"
            onClick={() => setKind(k.kind)}
            className={`rounded-lg border p-4 text-left transition ${kind === k.kind ? "border-kumo-brand ring-1 ring-kumo-brand" : "border-kumo-line hover:border-kumo-subtle"} bg-kumo-base`}
          >
            <div className="text-kumo-brand">{k.icon}</div>
            <div className="mt-2 font-semibold">{k.title}</div>
            <div className="mt-1 text-sm text-kumo-subtle">{k.description}</div>
          </button>
        ))}
      </div>
      {kind === "git" && (
        <ImportForm
          onCreated={(name) => navigate(workerPath(name, "deployments"))}
        />
      )}
      {kind && kind !== "git" && (
        <CreateForm
          key={kind}
          kind={kind}
          onCreated={(name) =>
            navigate(
              workerPath(name, kind === "upload" ? "overview" : "edit"),
            )
          }
        />
      )}
    </>
  );
}

type Picked = { path: string; file: File };

function useNameCheck(name: string) {
  const apps = useLoad(api.apps);
  return !name
    ? undefined
    : !/^[a-z0-9]([a-z0-9-]{0,43}[a-z0-9])?$/.test(name)
      ? "Use lowercase letters, digits and hyphens, up to 45 characters, starting and ending with a letter or digit."
      : apps.data?.some((a) => a.name === name && (a.current || a.git))
        ? "A Worker with this name exists. Pick another name, or connect the repository from that Worker's Deployments tab."
        : undefined;
}

function NameInput({
  name,
  setName,
  error,
  description = "Also its subdomain.",
}: {
  name: string;
  setName: (n: string) => void;
  error?: string;
  description?: string;
}) {
  return (
    <Input
      className="w-full max-w-md font-mono"
      label="Worker name"
      description={description}
      placeholder="my-worker"
      value={name}
      onChange={(e) => setName(e.target.value.toLowerCase())}
      error={error}
      autoFocus
    />
  );
}

function ImportForm({ onCreated }: { onCreated: (name: string) => void }) {
  const [name, setName] = useState("");
  const [runtime, setRuntime] = useState("");
  const [newPool, setNewPool] = useState("");
  const nameError = useNameCheck(name);
  const [busy, setBusy] = useState(false);
  const submit = async (input: GitInput) => {
    if (!name || nameError || !runtimeReady(runtime, newPool)) return;
    setBusy(true);
    try {
      const res = await api.putGit(name, { ...input, build: true, runtime: pickedRuntime(runtime, newPool) });
      for (const m of res.messages)
        toasts.add({
          title: "Connected",
          description: m.message,
          variant: "warning",
        });
      onCreated(name);
    } catch (e) {
      notifyError(e, "Couldn't connect the repository");
    } finally {
      setBusy(false);
    }
  };
  return (
    <LayerCard className="mt-4">
      <LayerCard.Primary>
        <GitForm
          submitLabel="Connect and deploy"
          busy={busy}
          onSubmit={submit}
          onRepoPicked={(r) => {
            // Like Cloudflare, name the Worker after the repository unless it has a name.
            const suggested = (r.full_name.split("/").pop() ?? "")
              .toLowerCase()
              .replace(/[^a-z0-9-]+/g, "-")
              .replace(/^-+|-+$/g, "")
              .slice(0, 45);
            setName((n) => n || suggested);
          }}
        >
          <NameInput
            name={name}
            setName={setName}
            error={nameError}
            description="Also its subdomain. The Wrangler config's name must match it."
          />
          <RuntimePicker value={runtime} onChange={setRuntime} newPool={newPool} onNewPool={setNewPool} withDefault />
        </GitForm>
      </LayerCard.Primary>
    </LayerCard>
  );
}

function CreateForm({
  kind,
  onCreated,
}: {
  kind: Kind;
  onCreated: (name: string) => void;
}) {
  const [name, setName] = useState("");
  const [spa, setSpa] = useState(true);
  const [picked, setPicked] = useState<Picked[]>([]);
  const [busy, setBusy] = useState(false);
  const [runtime, setRuntime] = useState("");
  const [newPool, setNewPool] = useState("");

  const nameError = useNameCheck(name);
  const ready =
    name &&
    !nameError &&
    runtimeReady(runtime, newPool) &&
    (kind !== "upload" ||
      picked.some((p) => p.path === "index.html" || p.path.endsWith(".html")));

  const create = async () => {
    setBusy(true);
    try {
      const files: Record<string, FileChange> = {};
      if (kind === "hello") {
        files["wrangler.json"] = {
          content: wranglerJSON(name, {
            main: "src/index.js",
            observability: { enabled: true },
          }),
        };
        files["src/index.js"] = { content: helloWorld };
      } else {
        const assets = {
          directory: "./public",
          not_found_handling:
            kind === "upload" && spa ? "single-page-application" : "404-page",
        };
        files["wrangler.json"] = { content: wranglerJSON(name, { assets }) };
        if (kind === "html")
          files["public/index.html"] = { content: htmlPage(name) };
        for (const p of picked)
          files[`public/${p.path}`] = {
            content: await base64(p.file),
            encoding: "base64",
          };
      }
      await api.putSource(name, files, { fresh: true, source: "dashboard", runtime: pickedRuntime(runtime, newPool) });
      onCreated(name);
    } catch (e) {
      notifyError(e, "Couldn't create the Worker");
    } finally {
      setBusy(false);
    }
  };

  return (
    <LayerCard className="mt-4">
      <LayerCard.Primary className="space-y-4">
        <NameInput name={name} setName={setName} error={nameError} />
        <RuntimePicker value={runtime} onChange={setRuntime} newPool={newPool} onNewPool={setNewPool} withDefault />
        {kind === "upload" && (
          <>
            <DropZone picked={picked} onPick={setPicked} />
            <Checkbox
              label="Single-page app: serve index.html for paths with no matching file"
              checked={spa}
              onCheckedChange={(v) => setSpa(Boolean(v))}
            />
            {picked.length > 0 && !ready && name && !nameError && (
              <Banner variant="default">
                Add an index.html, or any .html file, so the site has a page to
                serve.
              </Banner>
            )}
          </>
        )}
        <div className="flex items-center gap-3">
          <Button
            variant="primary"
            icon={CodeIcon}
            disabled={!ready}
            loading={busy}
            onClick={create}
          >
            Deploy
          </Button>
          {kind !== "upload" && (
            <Text variant="secondary">
              It opens in the Editor once it's running.
            </Text>
          )}
        </div>
      </LayerCard.Primary>
    </LayerCard>
  );
}

function DropZone({
  picked,
  onPick,
}: {
  picked: Picked[];
  onPick: (p: Picked[]) => void;
}) {
  const files = useRef<HTMLInputElement>(null);
  const folder = useRef<HTMLInputElement>(null);
  const [over, setOver] = useState(false);
  const total = picked.reduce((n, p) => n + p.file.size, 0);

  const take = (list: Picked[]) =>
    onPick(
      stripCommonFolder(
        list.filter(
          (p) => !/(^|\/)(\.git|node_modules|\.DS_Store)(\/|$)/.test(p.path),
        ),
      ),
    );

  return (
    <div
      onDragOver={(e) => {
        e.preventDefault();
        setOver(true);
      }}
      onDragLeave={() => setOver(false)}
      onDrop={async (e) => {
        e.preventDefault();
        setOver(false);
        take(await droppedFiles(e.dataTransfer));
      }}
      className={`rounded-lg border-2 border-dashed p-6 text-center ${over ? "border-kumo-brand bg-kumo-tint" : "border-kumo-line"}`}
    >
      <UploadSimpleIcon size={28} className="mx-auto text-kumo-subtle" />
      <p className="mt-2 text-sm">Drop a folder or files here, or</p>
      <div className="mt-2 flex justify-center gap-2">
        <Button size="sm" onClick={() => folder.current?.click()}>
          Choose folder
        </Button>
        <Button size="sm" onClick={() => files.current?.click()}>
          Choose files
        </Button>
      </div>
      <input
        ref={folder}
        type="file"
        hidden
        multiple
        {...({ webkitdirectory: "" } as Record<string, string>)}
        onChange={(e) =>
          take(
            [...(e.target.files ?? [])].map((f) => ({
              path: f.webkitRelativePath || f.name,
              file: f,
            })),
          )
        }
      />
      <input
        ref={files}
        type="file"
        hidden
        multiple
        onChange={(e) =>
          take(
            [...(e.target.files ?? [])].map((f) => ({ path: f.name, file: f })),
          )
        }
      />
      {picked.length > 0 && (
        <div className="mx-auto mt-4 max-w-md text-left">
          <p className="text-sm font-medium">
            {picked.length} file{picked.length === 1 ? "" : "s"}, {bytes(total)}
          </p>
          <ul className="mt-1 max-h-40 overflow-y-auto font-mono text-xs text-kumo-subtle">
            {picked.slice(0, 200).map((p) => (
              <li key={p.path} className="truncate">
                {p.path}
              </li>
            ))}
            {picked.length > 200 && <li>and {picked.length - 200} more</li>}
          </ul>
        </div>
      )}
    </div>
  );
}

// A picked folder arrives as "site/index.html", "site/css/a.css"; the folder
// itself is the site root, so its name comes off.
function stripCommonFolder(list: Picked[]): Picked[] {
  const first = list[0]?.path.split("/")[0];
  if (!first || !list.every((p) => p.path.startsWith(first + "/"))) return list;
  return list.map((p) => ({ ...p, path: p.path.slice(first.length + 1) }));
}

async function droppedFiles(dt: DataTransfer): Promise<Picked[]> {
  const entries = [...dt.items]
    .map((i) => i.webkitGetAsEntry())
    .filter((e): e is FileSystemEntry => !!e);
  if (!entries.length)
    return [...dt.files].map((f) => ({ path: f.name, file: f }));
  const out: Picked[] = [];
  const walk = async (
    entry: FileSystemEntry,
    prefix: string,
  ): Promise<void> => {
    if (entry.isFile) {
      const file = await new Promise<File>((ok, fail) =>
        (entry as FileSystemFileEntry).file(ok, fail),
      );
      out.push({ path: prefix + entry.name, file });
    } else if (entry.isDirectory) {
      const reader = (entry as FileSystemDirectoryEntry).createReader();
      for (;;) {
        const batch = await new Promise<FileSystemEntry[]>((ok, fail) =>
          reader.readEntries(ok, fail),
        );
        if (!batch.length) break;
        for (const e of batch) await walk(e, prefix + entry.name + "/");
      }
    }
  };
  for (const e of entries) await walk(e, "");
  return out;
}

async function base64(file: File): Promise<string> {
  const buf = new Uint8Array(await file.arrayBuffer());
  let s = "";
  for (let i = 0; i < buf.length; i += 0x8000)
    s += String.fromCharCode(...buf.subarray(i, i + 0x8000));
  return btoa(s);
}
