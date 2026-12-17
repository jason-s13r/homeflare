import { useState } from "react";
import { Badge, Button } from "@cloudflare/kumo";
import { ArrowClockwiseIcon, CloudArrowDownIcon, PlayIcon, StopIcon } from "@phosphor-icons/react";
import { api, type Process, type ProcessAction, type Quadlet } from "../api";
import { notify, notifyError } from "../lib";

const isUp = (p: Process) => p.state === "running" || p.state === "active";
// A container whose image comes from a registry (not built here).
const pullable = (p: Process) => p.kind === "container" && !!p.image && !p.image.startsWith("localhost/") && !p.image.startsWith("sha256:");

const done: Record<ProcessAction, string> = {
  start: "started",
  stop: "stopped",
  restart: "restarted",
  pull: "pulled",
  update: "updated",
};

/** A badge for a container whose tag now names a newer image than it runs. */
export function NewerImageBadge({ p }: { p: Process }) {
  if (!p.newer_image) return null;
  return (
    <span title="A newer image for its tag is on this machine. Restart it (Quadlet) or recreate it to run it.">
      <Badge variant="orange">new image</Badge>
    </span>
  );
}

/**
 * Start, stop, restart and update one of the user's own containers or
 * service units. A Quadlet container goes through its systemd unit, which
 * makes a new container from the image its tag names now.
 */
export function ProcessActions({ p, onDone }: { p: Process; onDone: () => void }) {
  const [busy, setBusy] = useState<ProcessAction>();
  if (!p.controllable || (p.kind !== "container" && p.kind !== "unit")) return null;
  const run = async (action: ProcessAction) => {
    setBusy(action);
    try {
      const r = await api.processAction(p.kind, p.name, action);
      if (action === "pull" || action === "update") {
        if (r.note) notify(`${p.name}: ${r.newer_image ? "still on the old image" : "nothing to pull"}`, r.note);
        else if (r.newer_image) notify(`${p.name}: newer image ready`, "Restart it to run the new image.");
        else if (r.restarted) notify(`${p.name}: now runs the newest image`);
        else notify(`${p.name}: already runs the newest image`);
      } else {
        notify(`${p.name} ${done[action]}`, r.note);
      }
      onDone();
    } catch (e) {
      notifyError(e, `Couldn't ${action === "update" ? "update" : action} ${p.name}`);
    } finally {
      setBusy(undefined);
    }
  };
  const via = p.kind === "unit" ? `the unit ${p.name}` : p.unit ? `its unit ${p.unit}` : "Podman";
  return (
    <>
      {isUp(p) ? (
        <>
          <Button size="sm" icon={ArrowClockwiseIcon} loading={busy === "restart"} disabled={!!busy} title={`Restarts it through ${via}.`} onClick={() => run("restart")}>
            Restart
          </Button>
          <Button size="sm" icon={StopIcon} loading={busy === "stop"} disabled={!!busy} title={`Stops it through ${via}.`} onClick={() => run("stop")}>
            Stop
          </Button>
        </>
      ) : (
        <Button size="sm" variant="primary" icon={PlayIcon} loading={busy === "start"} disabled={!!busy} title={`Starts it through ${via}.`} onClick={() => run("start")}>
          Start
        </Button>
      )}
      {pullable(p) && (
        <Button
          size="sm"
          icon={CloudArrowDownIcon}
          loading={busy === "update"}
          disabled={!!busy}
          title={`Pulls ${p.image} if the registry has a newer one, and restarts it if it isn't running the newest.`}
          onClick={() => run("update")}
        >
          Update image
        </Button>
      )}
    </>
  );
}

/**
 * Restart or update every one of the user's own containers and units in a
 * pod or Quadlet application, one at a time.
 */
export function GroupActions({ members, quadlets = [], onDone }: { members: Process[]; quadlets?: Quadlet[]; onDone: () => void }) {
  const [busy, setBusy] = useState<"restart" | "update" | "start">();
  const own = members.filter((m) => m.controllable && (m.kind === "container" || m.kind === "unit"));
  // A Quadlet app with nothing running: start its pod's unit (which starts
  // its containers), else each container's.
  const startable = quadlets.filter((q) => q.name.endsWith(".pod")).length
    ? quadlets.filter((q) => q.name.endsWith(".pod"))
    : quadlets.filter((q) => q.name.endsWith(".container"));
  if (!own.some(isUp) && startable.length > 0) {
    const start = async () => {
      setBusy("start");
      try {
        for (const q of startable) await api.processAction("unit", q.unit, "start");
        notify(`Started ${startable.map((q) => q.unit).join(", ")}`);
      } catch (e) {
        notifyError(e, "Couldn't start it");
      } finally {
        setBusy(undefined);
        onDone();
      }
    };
    return (
      <Button size="sm" variant="primary" icon={PlayIcon} loading={busy === "start"} title={`Starts ${startable.map((q) => q.unit).join(", ")}.`} onClick={start}>
        Start
      </Button>
    );
  }
  if (own.length === 0) return null;
  // A Quadlet pod restarts as one: its unit stops and starts its containers.
  const podUnits = quadlets.filter((q) => q.name.endsWith(".pod")).map((q) => q.unit);
  const run = async (action: "restart" | "update") => {
    setBusy(action);
    if (action === "restart" && podUnits.length > 0) {
      try {
        for (const u of podUnits) await api.processAction("unit", u, "restart");
        notify(`Restarted ${podUnits.join(", ")}`);
      } catch (e) {
        notifyError(e, "Couldn't restart it");
      } finally {
        setBusy(undefined);
        onDone();
      }
      return;
    }
    const list = action === "update" ? own.filter(pullable) : own.filter(isUp);
    const updated: string[] = [];
    const waiting: string[] = [];
    const failed: string[] = [];
    for (const p of list) {
      try {
        const r = await api.processAction(p.kind as "container" | "unit", p.name, action);
        if (r.restarted && !r.newer_image) updated.push(p.name);
        if (r.newer_image) waiting.push(p.name);
      } catch (e) {
        failed.push(`${p.name}: ${e instanceof Error ? e.message : String(e)}`);
      }
    }
    setBusy(undefined);
    onDone();
    if (failed.length) notifyError(new Error(failed.join("\n")), `${failed.length} of ${list.length} failed`);
    if (action === "restart") {
      if (list.length > failed.length) notify(`Restarted ${list.length - failed.length} of ${list.length}`);
    } else {
      notify(
        updated.length ? `Updated ${updated.join(", ")}` : "Every image is already the newest",
        waiting.length ? `Still on the old image: ${waiting.join(", ")}. Recreate them to run it.` : undefined,
      );
    }
  };
  return (
    <>
      <Button size="sm" icon={ArrowClockwiseIcon} loading={busy === "restart"} disabled={!!busy} title={podUnits.length ? `Restarts the pod: systemctl --user restart ${podUnits.join(" ")}` : "Restarts its running containers and units, one at a time."} onClick={() => run("restart")}>
        Restart all
      </Button>
      {own.some(pullable) && (
        <Button
          size="sm"
          icon={CloudArrowDownIcon}
          loading={busy === "update"}
          disabled={!!busy}
          title="Pulls each container's image if the registry has a newer one, and restarts the ones not running the newest, one at a time."
          onClick={() => run("update")}
        >
          Update images
        </Button>
      )}
    </>
  );
}
