import { useState } from "react";
import { useLocation } from "wouter";
import { Banner, Button, Checkbox, Dialog, Input } from "@cloudflare/kumo";
import { ArchiveIcon, ArrowClockwiseIcon, PlayIcon, StopIcon, TrashIcon } from "@phosphor-icons/react";
import { api, type App } from "../api";
import { notifyError, toasts } from "../lib";
import { Section } from "./worker";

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

// Start, stop and restart, on the Runtime tab. An archived Worker has no
// runtime to control: Settings brings it back.
export function PowerSection({ app, onChange }: { app: App; onChange: () => void }) {
  const { busy, run } = useAction(app, onChange);
  if (app.archived) return null;
  return (
    <Section title="Process" description={app.stopped ? "Stopped: it stays stopped across restarts and deploys until you start it." : "The Worker's celld runtime on this node."}>
      <div className="divide-y divide-kumo-line">
        {app.stopped ? (
          <Row
            title="Start"
            text="Starts the current deployment and keeps it running at boot."
            button={
              <Button variant="primary" icon={PlayIcon} loading={busy === "start"} disabled={!app.current} onClick={() => run("start", `${app.name} started`)}>
                Start
              </Button>
            }
          />
        ) : (
          <>
            <Row
              title="Restart"
              text="A fresh runtime process. Durable Objects and storage carry on; in-flight requests and WebSockets drop."
              button={
                <Button icon={ArrowClockwiseIcon} loading={busy === "restart"} onClick={() => run("restart", `${app.name} restarted`)}>
                  Restart
                </Button>
              }
            />
            <Row
              title="Stop"
              text="Stops serving requests, cron triggers and alarms, and doesn't start at boot. Deploys still record new versions."
              button={
                <Button icon={StopIcon} loading={busy === "stop"} onClick={() => run("stop", `${app.name} stopped`)}>
                  Stop
                </Button>
              }
            />
          </>
        )}
      </div>
    </Section>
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
      <Section title="Delete" description="Removes the Worker from Homeflare.">
        <div className="p-4">
          <DeleteWorker app={app} />
        </div>
      </Section>
    </>
  );
}

function Row({ title, text, button }: { title: string; text: string; button: React.ReactNode }) {
  return (
    <div className="flex flex-col gap-3 p-4 md:flex-row md:items-center md:justify-between">
      <div>
        <div className="font-medium">{title}</div>
        <div className="text-sm text-kumo-subtle">{text}</div>
      </div>
      <div className="shrink-0">{button}</div>
    </div>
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
        description: withData ? `${res.objects} stored objects removed.` : "Its data is still in the fleet bucket.",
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
          <Checkbox
            label="Also delete its data: Durable Objects, D1 databases, KV namespaces and R2 objects in its fleet"
            checked={withData}
            onCheckedChange={(v) => setWithData(Boolean(v))}
          />
          {!withData && (
            <Banner variant="default">The data stays in the fleet bucket. A new Worker with the same name picks it up again.</Banner>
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
