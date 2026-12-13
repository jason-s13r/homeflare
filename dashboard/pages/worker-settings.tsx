import { useEffect, useState } from "react";
import { useLocation } from "wouter";
import { Banner, Button, Checkbox, ClipboardText, Dialog, Input } from "@cloudflare/kumo";
import { ArchiveIcon, ArrowClockwiseIcon, PlayIcon, StopIcon, TrashIcon } from "@phosphor-icons/react";
import { api, type App, type ConvertJob } from "../api";
import { notifyError, toasts, useLoad } from "../lib";
import { Section } from "./worker";
import { pickedRuntime, RuntimePicker, runtimeReady } from "../components/runtime-picker";

type Action = "start" | "stop" | "restart" | "archive" | "unarchive";

// Runs a lifecycle action, with a toast and a reload when it's done.
function useAction(app: App, onChange: () => void) {
  const [busy, setBusy] = useState<Action>();
  const run = async (action: Action, done: string) => {
    setBusy(action);
    try {
      await api.appAction(app.name, action);
      toasts.add({ title: done, variant: "success" });
      onChange();
    } catch (e) {
      notifyError(e);
    } finally {
      setBusy(undefined);
    }
  };
  return { busy, run };
}

// Start, stop and restart: on the Runtime tab, or Settings for a pool's Worker. An archived Worker has no
// runtime to control: Settings brings it back.
export function PowerSection({ app, onChange }: { app: App; onChange: () => void }) {
  const { busy, run } = useAction(app, onChange);
  if (app.archived) return null;
  // One row: the state on the left, the buttons on the right. What each
  // button does is in its tooltip.
  return (
    <Section
      title="Process"
      description={
        app.stopped
          ? "Stopped: stays stopped across restarts and deploys."
          : app.runtime_name === "pool"
            ? `Runs in the pool ${app.pool}. Restart restarts the whole pool, one instance at a time, so its other Workers restart too; Stop takes only this Worker out.`
            : `The Worker's ${app.runtime_name ?? "celld"} runtime on this node.`
      }
      actions={
        <div className="flex flex-wrap gap-2">
          {app.stopped ? (
            <Button
              size="sm"
              variant="primary"
              icon={PlayIcon}
              loading={busy === "start"}
              disabled={!app.current}
              title="Starts the current deployment and keeps it running at boot."
              onClick={() => run("start", `${app.name} started`)}
            >
              Start
            </Button>
          ) : (
            <>
              <Button
                size="sm"
                icon={ArrowClockwiseIcon}
                loading={busy === "restart"}
                title="A fresh runtime process. Durable Objects and storage carry on; in-flight requests and WebSockets drop."
                onClick={() => run("restart", `${app.name} restarted`)}
              >
                Restart
              </Button>
              <Button
                size="sm"
                icon={StopIcon}
                loading={busy === "stop"}
                title="Stops serving requests, cron triggers and alarms, and doesn't start at boot. Deploys still record new versions."
                onClick={() => run("stop", `${app.name} stopped`)}
              >
                Stop
              </Button>
            </>
          )}
        </div>
      }
    />
  );
}

// Archive and delete, on the Settings tab.
export function SettingsTab({ app, onChange }: { app: App; onChange: () => void }) {
  const { busy, run } = useAction(app, onChange);
  return (
    <>
      {app.archived ? (
        <Section title="Archived" description="The Worker has no runtime and its domains are offline. Its data, deployments and settings are kept.">
          <div className="flex flex-wrap items-center gap-3 p-4">
            <Button variant="primary" icon={PlayIcon} loading={busy === "unarchive"} onClick={() => run("unarchive", `${app.name} is running again`)}>
              Unarchive
            </Button>
            <span className="text-sm text-kumo-subtle">Sets up its runtime again, starts its current deployment and brings its domains back.</span>
          </div>
        </Section>
      ) : (
        <Section
          title="Archive"
          description="Removes the runtime unit and takes the domains offline, keeping all data, deployments and settings. Builds and deploys pause until you unarchive it."
          actions={
            <Button icon={ArchiveIcon} loading={busy === "archive"} onClick={() => run("archive", `${app.name} archived`)}>
              Archive
            </Button>
          }
        />
      )}
      {!app.archived && <RuntimeSection app={app} onChange={onChange} />}
      {!app.archived && <ConvertSection app={app} onChange={onChange} />}
      <Section title="Delete" description="Removes the Worker from Homeflare.">
        <div className="p-4">
          <DeleteWorker app={app} />
        </div>
      </Section>
    </>
  );
}

const runtimes = {
  celld: "A celld pool of its own: just this Worker, in a celld fleet named after it. Its data lives in the fleet's bucket.",
  pool: "A workerd pool: Workers of the pool run together in a workerd cluster and share its D1, KV and R2. Moving in doesn't copy data: to bring a celld Worker's data, use Convert to workerd. Service bindings, queue consumers and Workflow bindings reach only Workers in the same pool.",
} as const;

const describe = (target: string) => (target.startsWith("pool:") ? runtimes.pool : runtimes.celld);
const label = (target: string) =>
  target.startsWith("pool:") ? `the workerd pool ${target.slice(5)}` : "a celld pool of its own";

// Moves the Worker between celld and the workerd pools, deploying
// its current build on the new one.
function RuntimeSection({ app, onChange }: { app: App; onChange: () => void }) {
  const current = app.runtime_name === "pool" ? `pool:${app.pool}` : (app.runtime_name ?? "celld");
  const [target, setTarget] = useState<string>();
  const [newPool, setNewPool] = useState("");
  const accounts = useLoad(api.accounts);
  const accountId = accounts.data?.find((a) => a.homeflare_pool === (app.runtime_name === "pool" ? app.pool : app.name))?.id;
  const choice = target ?? (current === "celld" ? "pool:default" : "celld");
  const other = pickedRuntime(choice, newPool);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const move = async () => {
    setBusy(true);
    try {
      await api.setRuntime(app.name, other);
      toasts.add({ title: `${app.name} runs on ${label(other)}`, variant: "success" });
      setOpen(false);
      onChange();
    } catch (e) {
      notifyError(e, `Couldn't move ${app.name} to ${label(other)}`);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Section title="Runtime" description={describe(current)}>
      <div className="p-4">
        <Dialog.Root open={open} onOpenChange={setOpen}>
          <div className="flex flex-col gap-3 md:flex-row md:items-end md:justify-between">
            <div className="flex flex-col gap-2 text-sm text-kumo-subtle">
              <span>
                Runs on <b className="text-kumo-default">{label(current)}</b>.
              </span>
              {accountId && (
                <span className="flex items-center gap-2">
                  Account ID <ClipboardText text={accountId} size="sm" className="font-mono" />
                </span>
              )}
            </div>
            <div className="flex items-end gap-2">
              <RuntimePicker label="Move to" value={choice} onChange={setTarget} newPool={newPool} onNewPool={setNewPool} exclude={current} />
              <Button disabled={!app.current || !runtimeReady(choice, newPool)} onClick={() => setOpen(true)}>
                Move
              </Button>
            </div>
          </div>
          <Dialog size="base" className="p-6">
            <Dialog.Title className="mb-2 text-lg font-semibold">
              Move {app.name} to {label(other)}?
            </Dialog.Title>
            <div className="flex flex-col gap-3 text-sm">
              <p>{describe(other)}</p>
              <Banner variant="alert">
                Data isn't copied. On {label(other)} the Worker starts with empty Durable Objects, and D1, KV and R2 that weren't already there. Its data on {label(current)} stays.
                {current.startsWith("pool:") && " A pool's D1, KV and R2 stay with the pool: outside it, the Worker can't bind them."}
              </Banner>
              <p className="text-kumo-subtle">
                The current deployment is deployed on {label(other)}. If that fails, the Worker goes back to {label(current)}.
              </p>
            </div>
            <div className="mt-4 flex justify-end gap-2">
              <Button onClick={() => setOpen(false)}>Cancel</Button>
              <Button variant="primary" loading={busy} onClick={move}>
                Move
              </Button>
            </div>
          </Dialog>
        </Dialog.Root>
      </div>
    </Section>
  );
}

// Converts a celld Worker into a workerd pool of its own, with its data;
// shows the latest conversion while it runs and after.
function ConvertSection({ app, onChange }: { app: App; onChange: () => void }) {
  const onCelld = app.runtime_name !== "pool";
  const [job, setJob] = useState<ConvertJob>();
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    let live = true;
    let timer: ReturnType<typeof setTimeout>;
    const poll = () =>
      api
        .convertJob(app.name)
        .then((j) => {
          if (!live) return;
          setJob((prev) => {
            if (prev?.state === "running" && j.state !== "running") onChange();
            return j;
          });
          if (j.state === "running") timer = setTimeout(poll, 2000);
        })
        .catch(() => {});
    poll();
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [app.name, job?.started]);
  if (!job && (!onCelld || !app.current)) return null;
  const start = async () => {
    setBusy(true);
    try {
      setJob(await api.convert(app.name));
      setOpen(false);
    } catch (e) {
      notifyError(e, `Couldn't convert ${app.name}`);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Section
      title="Convert to workerd"
      description={
        onCelld
          ? "Turns this celld Worker into a workerd pool of its own, named after it, and copies its data: Durable Objects, D1, KV and R2. The account ID stays the same."
          : "This Worker's conversion from celld, since Homeflare last started."
      }
    >
      <div className="flex flex-col gap-3 p-4">
        {job && (
          <div className="flex flex-col gap-2 text-sm">
            <span>
              {job.state === "running" && <>Converting: <b>{job.step}</b></>}
              {job.state === "done" && <>Converted to the workerd pool {app.name}.</>}
              {job.state === "failed" && <>Conversion failed; {app.name} is back on celld with its data.</>}
            </span>
            {job.error && <Banner variant="error">{job.error}</Banner>}
            <pre className="max-h-64 overflow-auto rounded bg-kumo-elevated p-2 font-mono text-xs whitespace-pre-wrap">{job.log.join("\n")}</pre>
          </div>
        )}
        {onCelld && app.current && job?.state !== "running" && (
          <Dialog.Root open={open} onOpenChange={setOpen}>
            <div>
              <Button onClick={() => setOpen(true)}>Convert to workerd</Button>
            </div>
            <Dialog size="base" className="p-6">
              <Dialog.Title className="mb-2 text-lg font-semibold">Convert {app.name} to workerd?</Dialog.Title>
              <div className="flex flex-col gap-3 text-sm">
                <p>
                  {app.name} stops, its data is exported from its fleet bucket, and it's deployed into a new workerd pool {app.name} with the same account ID. Then
                  its data is imported there.
                </p>
                <Banner variant="alert">Requests fail while it converts. If a step fails, {app.name} goes back to celld; its fleet bucket isn't changed.</Banner>
              </div>
              <div className="mt-4 flex justify-end gap-2">
                <Button onClick={() => setOpen(false)}>Cancel</Button>
                <Button variant="primary" loading={busy} onClick={start}>
                  Convert
                </Button>
              </div>
            </Dialog>
          </Dialog.Root>
        )}
      </div>
    </Section>
  );
}

function DeleteWorker({ app }: { app: App }) {
  const [, navigate] = useLocation();
  const [open, setOpen] = useState(false);
  const [withData, setWithData] = useState(false);
  const [confirm, setConfirm] = useState("");
  const [busy, setBusy] = useState(false);
  const del = async () => {
    setBusy(true);
    try {
      const res = await api.deleteApp(app.name, withData);
      toasts.add({
        title: `Deleted ${app.name}`,
        description:
          app.runtime_name === "pool"
            ? `Its Durable Objects stay in the pool ${app.pool}.`
            : withData
              ? `${res.objects} stored objects removed.`
              : "Its data is still in the fleet bucket.",
        variant: "success",
      });
      for (const w of res.warnings) toasts.add({ title: "Not everything was removed", description: w, variant: "warning" });
      navigate("/workers");
    } catch (e) {
      notifyError(e, "Couldn't delete the Worker");
      setBusy(false);
    }
  };
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
        <p className="text-sm text-kumo-subtle">
          Removes its runtime, custom domains (and their DNS records), deployments, builds, logs and settings. To keep everything for later, archive it
          instead.
        </p>
        <Dialog.Trigger render={(p) => <Button {...p} variant="destructive" icon={TrashIcon}>Delete Worker</Button>} />
      </div>
      <Dialog size="base" className="p-6">
        <Dialog.Title className="text-lg font-semibold">Delete {app.name}?</Dialog.Title>
        <div className="mt-3 space-y-4 text-sm">
          <p>This can't be undone. Its runtime, domains, deployments, builds, logs, variables and secrets go.</p>
          {app.runtime_name === "pool" ? (
            <Banner variant="default">
              Its Durable Objects stay in the pool {app.pool}'s bucket, where a new Worker of the same name in the pool picks them up again, and the
              pool's D1, KV and R2 stay with the pool. Deleting the pool once it's empty deletes them.
            </Banner>
          ) : (
            <>
              <Checkbox
                label="Also delete its data: Durable Objects, D1 databases, KV namespaces and R2 objects in its fleet"
                checked={withData}
                onCheckedChange={(v) => setWithData(Boolean(v))}
              />
              {!withData && (
                <Banner variant="default">The data stays in the fleet bucket. A new Worker with the same name picks it up again.</Banner>
              )}
            </>
          )}
          <Input label={`Type ${app.name} to confirm`} className="w-full font-mono" value={confirm} onChange={(e) => setConfirm(e.target.value)} />
        </div>
        <div className="mt-6 flex justify-end gap-2">
          <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
          <Button variant="destructive" disabled={confirm !== app.name} loading={busy} onClick={del}>
            Delete{withData ? " with data" : ""}
          </Button>
        </div>
      </Dialog>
    </Dialog.Root>
  );
}
