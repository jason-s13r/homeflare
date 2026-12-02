import { useState } from "react";
import {
  Badge,
  Banner,
  Button,
  Checkbox,
  Dialog,
  Empty,
  Input,
  LayerCard,
  Loader,
  Select,
  Switch,
  Table,
} from "@cloudflare/kumo";
import {
  ArrowDownIcon,
  ArrowUpIcon,
  ArrowsSplitIcon,
  PencilSimpleIcon,
  PlusIcon,
  TrashIcon,
} from "@phosphor-icons/react";
import { api, type Rule, type RuleAction, type RuleInput } from "../api";
import { notifyError, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";

const actionLabel: Record<RuleAction, string> = {
  redirect: "Redirect",
  worker: "Send to a Worker",
  upstream: "Send to an address",
};

function summary(r: Rule) {
  switch (r.action) {
    case "redirect":
      return `${r.status} → ${r.target}${r.keep_uri ? " + path" : ""}`;
    case "worker":
      return `Worker ${r.target}`;
    default:
      return `${r.upstream_tls ? "https://" : ""}${r.target}`;
  }
}

// Routes: redirects and path routes in front of hostnames Homeflare serves,
// like Cloudflare's Redirect Rules and Worker routes.
export function RoutesPage() {
  const data = useLoad(api.rules);
  const [editing, setEditing] = useState<Rule | "new">();
  const act = async (fn: () => Promise<unknown>) => {
    try {
      await fn();
      data.reload();
    } catch (e) {
      notifyError(e);
    }
  };

  return (
    <>
      <PageHeader
        title="Routes"
        description="Rules for any hostname Homeflare serves, checked in order before the hostname's own Worker or service: redirect a path, or send it to another Worker or address."
        actions={
          <Button
            variant="primary"
            icon={PlusIcon}
            disabled={!data.data?.hosts.length}
            onClick={() => setEditing("new")}
          >
            Add rule
          </Button>
        }
      />
      {data.error && <Banner variant="error">{data.error.message}</Banner>}
      {!data.data && !data.error && <Loader />}
      {data.data && data.data.rules.length === 0 && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty
              icon={
                <ArrowsSplitIcon size={40} className="text-kumo-inactive" />
              }
              title="No rules"
              description="For example: www.example.com/old/* redirects to example.com, or example.com/api/* goes to the api Worker."
            />
          </LayerCard.Primary>
        </LayerCard>
      )}
      {data.data && data.data.rules.length > 0 && (
        <LayerCard className="p-0">
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head className="hidden md:table-cell">#</Table.Head>
                <Table.Head>When</Table.Head>
                <Table.Head className="hidden md:table-cell">Then</Table.Head>
                <Table.Head className="hidden md:table-cell">On</Table.Head>
                <Table.Head />
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {data.data.rules.map((r, i, all) => (
                <Table.Row key={r.id} className={r.enabled ? "" : "opacity-60"}>
                  <Table.Cell className="hidden text-sm text-kumo-subtle md:table-cell">
                    {i + 1}
                  </Table.Cell>
                  <Table.Cell className="w-full max-w-0 md:w-auto md:max-w-xs">
                    <div className="truncate font-mono text-sm">
                      {r.host}
                      <span className="text-kumo-subtle">{r.path}</span>
                    </div>
                    {r.description && (
                      <div className="truncate text-xs text-kumo-subtle">
                        {r.description}
                      </div>
                    )}
                    <div className="mt-1 truncate text-xs md:hidden">
                      {actionLabel[r.action]}: <span className="font-mono">{summary(r)}</span>
                    </div>
                  </Table.Cell>
                  <Table.Cell className="hidden max-w-sm md:table-cell">
                    <Badge
                      variant={r.action === "redirect" ? "info" : "secondary"}
                    >
                      {actionLabel[r.action]}
                    </Badge>
                    <div className="mt-1 truncate font-mono text-xs">
                      {summary(r)}
                    </div>
                  </Table.Cell>
                  <Table.Cell className="hidden md:table-cell">
                    <Switch
                      aria-label={r.enabled ? "Turn off" : "Turn on"}
                      checked={r.enabled}
                      onCheckedChange={(on) =>
                        act(() => api.putRule(r.id, { ...r, enabled: on }))
                      }
                    />
                  </Table.Cell>
                  <Table.Cell>
                    <div className="flex justify-end gap-0.5">
                      <Button
                        variant="ghost"
                        shape="square"
                        aria-label="Move up"
                        className="hidden md:inline-flex"
                        icon={ArrowUpIcon}
                        disabled={i === 0}
                        onClick={() => act(() => api.moveRule(r.id, true))}
                      />
                      <Button
                        variant="ghost"
                        shape="square"
                        aria-label="Move down"
                        className="hidden md:inline-flex"
                        icon={ArrowDownIcon}
                        disabled={i === all.length - 1}
                        onClick={() => act(() => api.moveRule(r.id, false))}
                      />
                      <Button
                        variant="ghost"
                        shape="square"
                        aria-label="Edit"
                        icon={PencilSimpleIcon}
                        onClick={() => setEditing(r)}
                      />
                      <Button
                        variant="ghost"
                        shape="square"
                        aria-label="Delete"
                        icon={TrashIcon}
                        onClick={() =>
                          confirm("Delete this rule?") &&
                          act(() => api.deleteRule(r.id))
                        }
                      />
                    </div>
                  </Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table>
        </LayerCard>
      )}
      {data.data && !data.data.hosts.length && (
        <p className="mt-3 text-sm text-kumo-subtle">
          Rules apply to hostnames Homeflare serves: deploy a Worker or add a
          service first.
        </p>
      )}
      {editing && data.data && (
        <RuleDialog
          rule={editing === "new" ? undefined : editing}
          hosts={data.data.hosts}
          workers={data.data.workers}
          onClose={() => setEditing(undefined)}
          onSaved={() => {
            setEditing(undefined);
            data.reload();
          }}
        />
      )}
    </>
  );
}

function RuleDialog({
  rule,
  hosts,
  workers,
  onClose,
  onSaved,
}: {
  rule?: Rule;
  hosts: string[];
  workers: string[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const [host, setHost] = useState(rule?.host ?? hosts[0] ?? "");
  const [path, setPath] = useState(rule?.path ?? "/*");
  const [action, setAction] = useState<RuleAction>(rule?.action ?? "redirect");
  const [url, setUrl] = useState(
    rule?.action === "redirect" ? rule.target : "",
  );
  const [status, setStatus] = useState(String(rule?.status ?? 301));
  const [keep, setKeep] = useState(rule?.keep_uri ?? true);
  const [worker, setWorker] = useState(
    rule?.action === "worker" ? rule.target : (workers[0] ?? ""),
  );
  const [upstream, setUpstream] = useState(
    rule?.action === "upstream"
      ? (rule.upstream_tls ? "https://" : "") + rule.target
      : "",
  );
  const [insecure, setInsecure] = useState(rule?.tls_insecure ?? false);
  const [description, setDescription] = useState(rule?.description ?? "");
  const [busy, setBusy] = useState(false);

  const target =
    action === "redirect" ? url : action === "worker" ? worker : upstream;
  const body: RuleInput = {
    host,
    path,
    action,
    target,
    status: Number(status),
    keep_uri: keep,
    tls_insecure: insecure,
    enabled: rule?.enabled ?? true,
    description,
  };

  return (
    <Dialog.Root open onOpenChange={(o) => !o && onClose()}>
      <Dialog size="base" className="p-6">
        <Dialog.Title className="text-lg font-semibold">
          {rule ? "Edit rule" : "Add a rule"}
        </Dialog.Title>
        <form
          className="mt-4 space-y-4"
          onSubmit={async (e) => {
            e.preventDefault();
            setBusy(true);
            try {
              await api.putRule(rule?.id, body);
              onSaved();
            } catch (err) {
              notifyError(err, "Couldn't save the rule");
            } finally {
              setBusy(false);
            }
          }}
        >
          <div className="space-y-4">
            <Select
              label="Hostname"
              className="w-full font-mono"
              items={Object.fromEntries(hosts.map((h) => [h, h]))}
              value={host}
              onValueChange={(v) => setHost(String(v))}
            />
            <Input
              className="w-full font-mono"
              label="Path"
              placeholder="/*"
              value={path}
              onChange={(e) => setPath(e.target.value)}
            />
          </div>
          <p className="-mt-2 text-xs text-kumo-subtle">
            <code>*</code> matches anything: <code>/blog/*</code>,{" "}
            <code>/*.pdf</code>, or <code>/*</code> for the whole hostname.
          </p>
          <Select
            label="Then"
            className="w-64"
            items={actionLabel}
            value={action}
            onValueChange={(v) => setAction(v as RuleAction)}
          />
          {action === "redirect" && (
            <>
              <Input
                className="w-full font-mono"
                label="Redirect to"
                placeholder="https://example.com/new"
                value={url}
                onChange={(e) => setUrl(e.target.value)}
              />
              <div className="flex flex-wrap items-end gap-4">
                <Select
                  label="Status"
                  className="w-56"
                  items={{
                    "301": "301 Moved permanently",
                    "302": "302 Found",
                    "307": "307 Temporary",
                    "308": "308 Permanent",
                  }}
                  value={status}
                  onValueChange={(v) => setStatus(String(v))}
                />
                <Checkbox
                  label="Add the request's path and query"
                  checked={keep}
                  onCheckedChange={(v) => setKeep(Boolean(v))}
                />
              </div>
            </>
          )}
          {action === "worker" && (
            <Select
              label="Worker"
              className="w-64"
              items={Object.fromEntries(workers.map((w) => [w, w]))}
              value={worker}
              onValueChange={(v) => setWorker(String(v))}
            />
          )}
          {action === "upstream" && (
            <>
              <Input
                className="w-full font-mono"
                label="Address"
                description="host:port, or https://host:port"
                placeholder="host.containers.internal:8024"
                value={upstream}
                onChange={(e) => setUpstream(e.target.value)}
              />
              {upstream.trim().toLowerCase().startsWith("https://") && (
                <Checkbox
                  label="Don't check its certificate (self-signed)"
                  checked={insecure}
                  onCheckedChange={(v) => setInsecure(Boolean(v))}
                />
              )}
            </>
          )}
          <Input
            className="w-full"
            label="Description"
            placeholder="Optional"
            value={description}
            onChange={(e) => setDescription(e.target.value)}
          />
          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" onClick={onClose}>
              Cancel
            </Button>
            <Button
              type="submit"
              variant="primary"
              disabled={!host || !target.trim()}
              loading={busy}
            >
              Save
            </Button>
          </div>
        </form>
      </Dialog>
    </Dialog.Root>
  );
}
