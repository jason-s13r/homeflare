import { useEffect, useRef, useState } from "react";
import { Badge, Banner, Button, Dialog, Empty, Loader, Table } from "@cloudflare/kumo";
import {
  ArrowClockwiseIcon,
  CheckCircleIcon,
  CircleNotchIcon,
  ClockIcon,
  CopyIcon,
  GitBranchIcon,
  GitCommitIcon,
  MinusCircleIcon,
  PencilSimpleIcon,
  XCircleIcon,
} from "@phosphor-icons/react";
import { api, type App, type Build, type BuildStatus, type GitConfig, type GitInput } from "../api";
import { ago, fullDate, notifyError, short, toasts, useLoad } from "../lib";
import { GitForm } from "../components/git-form";
import { WebhookEndpoint } from "../components/webhook-endpoint";
import { Section } from "./worker";

export const statusBadge: Record<BuildStatus, { label: string; variant: "success" | "error" | "info" | "secondary"; icon: typeof CheckCircleIcon }> = {
  queued: { label: "Queued", variant: "secondary", icon: ClockIcon },
  running: { label: "Building", variant: "info", icon: CircleNotchIcon },
  success: { label: "Success", variant: "success", icon: CheckCircleIcon },
  failure: { label: "Failed", variant: "error", icon: XCircleIcon },
  canceled: { label: "Canceled", variant: "secondary", icon: MinusCircleIcon },
};

export function BuildStatusBadge({ status }: { status: BuildStatus }) {
  const s = statusBadge[status];
  return (
    <Badge variant={s.variant}>
      <span className="inline-flex items-center gap-1">
        <s.icon className={status === "running" ? "animate-spin" : ""} />
        {s.label}
      </span>
    </Badge>
  );
}

export function BuildsTab({ app, onDeployed }: { app: App; onDeployed: () => void }) {
  const git = useLoad(() => api.git(app.name), [app.name]);
  const list = useLoad(() => api.builds(app.name), [app.name]);
  const [selected, setSelected] = useState<string>();
  const [editing, setEditing] = useState(false);
  const [busy, setBusy] = useState(false);

  const active = list.data?.some((b) => b.status === "queued" || b.status === "running");
  useEffect(() => {
    if (!active) return;
    const t = setInterval(list.reload, 3000);
    return () => clearInterval(t);
  }, [active, list.reload]);
  // A build that finished with a deployment changes the Worker.
  const lastDeployed = list.data?.find((b) => b.deployment)?.deployment;
  const seen = useRef(lastDeployed);
  useEffect(() => {
    if (lastDeployed && seen.current !== undefined && lastDeployed !== seen.current) onDeployed();
    seen.current = lastDeployed;
  }, [lastDeployed, onDeployed]);

  useEffect(() => {
    if (!selected && list.data?.length) setSelected(list.data[0].id);
  }, [list.data, selected]);

  const save = async (input: GitInput, build: boolean) => {
    setBusy(true);
    try {
      const res = await api.putGit(app.name, { ...input, build });
      for (const m of res.messages) toasts.add({ title: "Repository saved", description: m.message, variant: "warning" });
      if (!res.messages.length) toasts.add({ title: build ? "Connected; building now" : "Saved", variant: "success" });
      setEditing(false);
      setSelected(undefined);
      git.reload();
      list.reload();
    } catch (e) {
      notifyError(e, "Couldn't save the repository");
    } finally {
      setBusy(false);
    }
  };

  const buildNow = async () => {
    try {
      const b = await api.startBuild(app.name);
      setSelected(b.result.id);
      list.reload();
    } catch (e) {
      notifyError(e, "Couldn't start a build");
    }
  };

  if (git.error) return <Banner variant="error">{git.error.message}</Banner>;
  if (git.loading && git.data === undefined) return <Loader />;
  const cfg = git.data;

  return (
    <>
      {!cfg && !editing ? (
        <Section
          title="Git repository"
          description="Not connected. Connect one to build and deploy this Worker on every push."
          actions={
            <Button size="sm" icon={GitBranchIcon} onClick={() => setEditing(true)}>
              Connect
            </Button>
          }
        />
      ) : editing || !cfg ? (
        <Section
          title={cfg ? "Edit repository" : "Connect a git repository"}
          description="Pushes to the branch build and deploy this Worker, like Cloudflare's Workers Builds."
        >
          <div className="p-4">
            <GitForm
              app={app.name}
              initial={cfg}
              busy={busy}
              submitLabel={cfg ? "Save" : "Connect and build"}
              onSubmit={(input) => save(input, !cfg)}
              onCancel={() => setEditing(false)}
            />
          </div>
        </Section>
      ) : (
        <RepoSummary app={app} cfg={cfg} onEdit={() => setEditing(true)} onBuild={buildNow} onDisconnected={git.reload} onEndpoint={git.reload} />
      )}

      {cfg && (
        <Section title="Builds" description="The latest builds, newest first. Pick one to see its log.">
          {!list.data?.length ? (
            <Empty size="sm" title="No builds yet" description="Push to the branch, or press Build now." />
          ) : (
            <BuildsTable builds={list.data} selected={selected} onSelect={setSelected} />
          )}
        </Section>
      )}
      {cfg && selected && list.data?.some((b) => b.id === selected) && (
        <BuildLog app={app.name} build={list.data.find((b) => b.id === selected)!} onCancel={list.reload} />
      )}
    </>
  );
}

function RepoSummary({
  app,
  cfg,
  onEdit,
  onBuild,
  onDisconnected,
  onEndpoint,
}: {
  app: App;
  cfg: GitConfig;
  onEdit: () => void;
  onBuild: () => void;
  onDisconnected: () => void;
  onEndpoint: () => void;
}) {
  const [hook, setHook] = useState(false);
  const web = cfg.repo.replace(/\.git$/, "");
  return (
    <Section
      title="Git repository"
      description={cfg.poll ? "Homeflare checks the branch every few minutes, and builds on webhook pushes." : "Builds run on webhook pushes and Build now."}
      actions={
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="primary" icon={ArrowClockwiseIcon} onClick={onBuild}>
            Build now
          </Button>
          <Button size="sm" icon={PencilSimpleIcon} onClick={onEdit}>
            Edit
          </Button>
          <Disconnect app={app.name} onDone={onDisconnected} />
        </div>
      }
    >
      <dl className="grid grid-cols-[7rem_minmax(0,1fr)] gap-x-3 gap-y-2 px-4 py-3 text-sm md:grid-cols-[8rem_minmax(0,1fr)] [&_dd]:break-all">
        <dt className="text-kumo-subtle">Repository</dt>
        <dd className="min-w-0 truncate">
          <a href={web} target="_blank" rel="noreferrer" className="font-mono text-kumo-link hover:underline">
            {web.replace(/^https?:\/\//, "")}
          </a>
          {cfg.has_token && <Badge variant="outline" className="ml-2">token</Badge>}
        </dd>
        <dt className="text-kumo-subtle">Branch</dt>
        <dd className="flex items-center gap-1 font-mono">
          <GitBranchIcon /> {cfg.branch}
        </dd>
        {cfg.root_dir && (
          <>
            <dt className="text-kumo-subtle">Root directory</dt>
            <dd className="font-mono">{cfg.root_dir}</dd>
          </>
        )}
        <dt className="text-kumo-subtle">Build command</dt>
        <dd className="font-mono">{cfg.build_command || <span className="text-kumo-subtle">none</span>}</dd>
        {cfg.output_dir && (
          <>
            <dt className="text-kumo-subtle">Output directory</dt>
            <dd className="font-mono">{cfg.output_dir}</dd>
          </>
        )}
        <dt className="text-kumo-subtle">Deploy command</dt>
        <dd className="font-mono">
          {cfg.deploy_command ||
            (cfg.output_dir ? (
              <span className="text-kumo-subtle">static assets from {cfg.output_dir}</span>
            ) : (
              cfg.default_deploy_command
            ))}
        </dd>
        {Object.keys(cfg.vars).length > 0 && (
          <>
            <dt className="text-kumo-subtle">Build variables</dt>
            <dd className="font-mono">{Object.keys(cfg.vars).join(", ")}</dd>
          </>
        )}
      </dl>
      <div className="border-t border-kumo-line px-4 py-3 text-sm">
        <button type="button" className="font-medium text-kumo-link" onClick={() => setHook(!hook)}>
          {hook ? "Hide webhook details" : cfg.account_id ? "Webhook details" : "Set up a push webhook"}
        </button>
        {cfg.account_id && <HookControl app={app.name} cfg={cfg} onChange={onEndpoint} />}
        {hook && (
          <div className="mt-3 space-y-3">
            <p className="text-kumo-subtle">
              In the repository's settings, add a webhook for push events with this URL and secret, content type <code>application/json</code>. GitHub,
              Forgejo, Gitea and GitLab all work.
            </p>
            <Copyable label="Payload URL" value={cfg.webhook_url} />
            <Copyable label="Secret" value={cfg.webhook_secret} secret />
            <WebhookEndpoint onChange={onEndpoint} />
          </div>
        )}
      </div>
    </Section>
  );
}

// HookControl creates the push webhook on the git host through the
// Worker's git account, or shows the one Homeflare created.
function HookControl({ app, cfg, onChange }: { app: string; cfg: GitConfig; onChange: () => void }) {
  const [busy, setBusy] = useState(false);
  const act = async (fn: () => Promise<unknown>, done: string) => {
    setBusy(true);
    try {
      await fn();
      toasts.add({ title: done, variant: "success" });
      onChange();
    } catch (e) {
      notifyError(e, "Webhook");
    } finally {
      setBusy(false);
    }
  };
  const internal = /^https:\/\/api\./.test(cfg.webhook_url) && /github\.com|gitlab\.com/.test(cfg.repo);
  return (
    <div className="mb-3 flex flex-wrap items-center gap-3">
      {cfg.hook_created ? (
        <>
          <span className="flex items-center gap-1.5 text-sm">
            <CheckCircleIcon className="text-kumo-success" weight="fill" /> Push webhook set up on the git host
          </span>
          {cfg.hook_stale && (
            <Button size="sm" variant="primary" loading={busy} onClick={() => act(() => api.setupHook(app), "Webhook updated")}>
              Update to the new address
            </Button>
          )}
          <Button size="sm" variant="ghost" loading={busy} onClick={() => act(() => api.removeHook(app), "Webhook removed")}>
            Remove
          </Button>
        </>
      ) : (
        <>
          <Button size="sm" loading={busy} onClick={() => act(() => api.setupHook(app), "Webhook created")}>
            Create push webhook
          </Button>
          <span className="text-xs text-kumo-subtle">
            {internal
              ? "This host is on the internet: switch on public webhooks below first, or it can't reach Homeflare."
              : "Uses the git account's token, which needs permission to manage webhooks."}
          </span>
        </>
      )}
    </div>
  );
}

function Copyable({ label, value, secret }: { label: string; value: string; secret?: boolean }) {
  const [show, setShow] = useState(!secret);
  return (
    <div>
      <div className="text-xs font-medium text-kumo-subtle">{label}</div>
      <div className="mt-1 flex items-center gap-2">
        <code className="min-w-0 flex-1 truncate rounded bg-kumo-tint px-2 py-1 font-mono text-xs">{show ? value : "•".repeat(24)}</code>
        {secret && (
          <Button size="xs" variant="ghost" onClick={() => setShow(!show)}>
            {show ? "Hide" : "Show"}
          </Button>
        )}
        <Button
          size="xs"
          variant="ghost"
          shape="square"
          aria-label={`Copy ${label}`}
          icon={CopyIcon}
          onClick={() => navigator.clipboard.writeText(value).then(() => toasts.add({ title: `${label} copied`, variant: "success" }))}
        />
      </div>
    </div>
  );
}

function Disconnect({ app, onDone }: { app: string; onDone: () => void }) {
  const [open, setOpen] = useState(false);
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger render={(p) => <Button {...p} size="sm" variant="secondary-destructive">Disconnect</Button>} />
      <Dialog size="sm" className="p-6">
        <Dialog.Title className="text-lg font-semibold">Disconnect the repository?</Dialog.Title>
        <Dialog.Description className="mt-2 text-sm text-kumo-subtle">
          Pushes stop deploying {app}. The Worker, its deployments and its build history stay.
        </Dialog.Description>
        <div className="mt-6 flex justify-end gap-2">
          <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
          <Button
            variant="destructive"
            onClick={async () => {
              try {
                await api.deleteGit(app);
                setOpen(false);
                onDone();
              } catch (e) {
                notifyError(e);
              }
            }}
          >
            Disconnect
          </Button>
        </div>
      </Dialog>
    </Dialog.Root>
  );
}

const triggerLabel = { push: "Push", poll: "New commit", manual: "Manual" };

function duration(b: Build) {
  if (!b.started_on) return "";
  const end = b.finished_on ? Date.parse(b.finished_on) : Date.now();
  const s = Math.max(0, Math.round((end - Date.parse(b.started_on)) / 1000));
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${s % 60}s`;
}

function BuildsTable({ builds, selected, onSelect }: { builds: Build[]; selected?: string; onSelect: (id: string) => void }) {
  return (
    <Table>
      <Table.Header>
        <Table.Row>
          <Table.Head>Status</Table.Head>
          <Table.Head>Commit</Table.Head>
          <Table.Head className="hidden md:table-cell">Trigger</Table.Head>
          <Table.Head>Started</Table.Head>
          <Table.Head className="hidden md:table-cell">Duration</Table.Head>
        </Table.Row>
      </Table.Header>
      <Table.Body>
        {builds.map((b) => (
          <Table.Row
            key={b.id}
            onClick={() => onSelect(b.id)}
            className={`cursor-pointer ${b.id === selected ? "bg-kumo-tint" : "hover:bg-kumo-tint"}`}
          >
            <Table.Cell>
              <BuildStatusBadge status={b.status} />
            </Table.Cell>
            <Table.Cell className="max-w-0 md:max-w-md">
              <div className="flex min-w-0 items-center gap-2">
                <GitCommitIcon className="shrink-0 text-kumo-subtle" />
                <code className="shrink-0 font-mono text-sm">{b.commit ? b.commit.slice(0, 7) : "—"}</code>
                <span className="hidden truncate text-sm md:inline">{b.message}</span>
              </div>
              <div className="truncate pl-6 text-xs text-kumo-subtle">
                <span className="md:hidden">{b.message}</span>
                {b.author && <span className="hidden md:inline">{b.author}</span>}
              </div>
            </Table.Cell>
            <Table.Cell className="hidden md:table-cell">{triggerLabel[b.trigger] ?? b.trigger}</Table.Cell>
            <Table.Cell>
              <span title={fullDate(b.started_on ?? b.created_on)}>{ago(b.started_on ?? b.created_on)}</span>
            </Table.Cell>
            <Table.Cell className="hidden md:table-cell">{duration(b)}</Table.Cell>
          </Table.Row>
        ))}
      </Table.Body>
    </Table>
  );
}

// ANSI colour codes from npm and Wrangler; the log is shown as plain text.
const stripAnsi = (s: string) => s.replace(/\x1b\[[0-9;?]*[A-Za-z]/g, "");

function BuildLog({ app, build, onCancel }: { app: string; build: Build; onCancel: () => void }) {
  const [text, setText] = useState("");
  const pre = useRef<HTMLPreElement>(null);
  const live = build.status === "running" || build.status === "queued";

  useEffect(() => {
    setText("");
    if (!live) {
      fetch(api.buildLogURL(app, build.id), { credentials: "same-origin" })
        .then((r) => r.text())
        .then((t) => setText(stripAnsi(t)));
      return;
    }
    const src = new EventSource(api.buildLogURL(app, build.id, true));
    src.addEventListener("log", (e) => setText((t) => t + stripAnsi((e as MessageEvent).data + "\n")));
    src.addEventListener("done", () => {
      src.close();
      onCancel();
    });
    return () => src.close();
    // Reconnect only when the build changes, or goes from live to finished.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [app, build.id, live]);

  useEffect(() => {
    const el = pre.current;
    if (el && live) el.scrollTop = el.scrollHeight;
  }, [text, live]);

  return (
    <Section
      title={`Build ${short(build.id)}`}
      description={build.error ?? (build.deployment ? `Deployed version ${short(build.deployment)}` : undefined)}
      actions={
        live ? (
          <Button
            size="sm"
            onClick={async () => {
              try {
                await api.cancelBuild(app, build.id);
                onCancel();
              } catch (e) {
                notifyError(e);
              }
            }}
          >
            Cancel build
          </Button>
        ) : undefined
      }
    >
      <pre
        ref={pre}
        className="max-h-[60vh] overflow-auto whitespace-pre-wrap break-words bg-neutral-950 p-4 font-mono text-xs leading-5 text-neutral-100"
      >
        {text || (live ? "Waiting for the builder…" : "")}
      </pre>
    </Section>
  );
}
