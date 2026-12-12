import { Fragment, useState } from "react";
import { Link } from "wouter";
import { Badge, Banner, Breadcrumbs, Button, Dialog, Empty, LayerCard, Loader, Table } from "@cloudflare/kumo";
import {
  ArrowClockwiseIcon,
  ArrowUUpLeftIcon,
  CaretDownIcon,
  CaretRightIcon,
  PauseIcon,
  PlayIcon,
  StackIcon,
  TrashIcon,
} from "@phosphor-icons/react";
import { api, type Queue, type QueueAction, type QueueMessage } from "../api";
import { ago, fullDate, notifyError, toasts, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { WorkerLink } from "./d1";
import { bytes } from "./r2";
import { StatTile } from "./worker-metrics";

export function QueueLink({ name }: { name: string }) {
  return (
    <Link href={`/queues/${encodeURIComponent(name)}`} className="text-kumo-link hover:underline">
      {name}
    </Link>
  );
}

function StatusBadge({ q }: { q: Queue }) {
  if (!q.info) return <span className="text-sm text-kumo-subtle">—</span>;
  return q.info.paused ? <Badge variant="neutral">Paused</Badge> : <Badge variant="primary">Active</Badge>;
}

export function QueuesPage() {
  const { data, error, loading } = useLoad(() => api.queues(true));
  return (
    <>
      <PageHeader
        title="Queues"
        description="Queues your Workers send to and consume. A dead-letter queue's producer is the queue whose failed messages land in it."
      />
      {error && <Banner variant="error">{error.message}</Banner>}
      {loading && !data && <Loader />}
      {data && data.length === 0 && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty
              icon={<StackIcon size={40} className="text-kumo-inactive" />}
              title="No queues"
              description="A Worker with a queue producer binding creates its queue when it deploys."
            />
          </LayerCard.Primary>
        </LayerCard>
      )}
      {data && data.length > 0 && (
        <LayerCard className="p-0">
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Queue</Table.Head>
                <Table.Head>Producers</Table.Head>
                <Table.Head>Consumer</Table.Head>
                <Table.Head className="text-right">Backlog</Table.Head>
                <Table.Head>Status</Table.Head>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {data.map((q) => (
                <Table.Row key={q.id}>
                  <Table.Cell className="font-medium">
                    <QueueLink name={q.name} />
                    {q.dead_letter_queue_for.length > 0 && <span className="ml-2 text-xs text-kumo-subtle">dead letters</span>}
                  </Table.Cell>
                  <Table.Cell className="text-sm">
                    {q.producers.length === 0 && q.dead_letter_queue_for.length === 0 ? (
                      <span className="text-kumo-subtle">None</span>
                    ) : (
                      <>
                        {q.producers.map((p, i) => (
                          <span key={p.app + p.binding}>
                            {i > 0 && ", "}
                            <WorkerLink name={p.app} />
                          </span>
                        ))}
                        {q.dead_letter_queue_for.map((source, i) => (
                          <span key={source}>
                            {(i > 0 || q.producers.length > 0) && ", "}
                            <QueueLink name={source} />
                          </span>
                        ))}
                      </>
                    )}
                  </Table.Cell>
                  <Table.Cell>
                    {q.consumer ? <WorkerLink name={q.consumer.script} /> : <span className="text-sm text-kumo-subtle">None</span>}
                  </Table.Cell>
                  <Table.Cell className="text-right tabular-nums">
                    {q.info ? q.info.backlogCount.toLocaleString() : <span className="text-kumo-subtle" title={q.info_error}>—</span>}
                  </Table.Cell>
                  <Table.Cell>
                    <StatusBadge q={q} />
                  </Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table>
        </LayerCard>
      )}
    </>
  );
}

function Card(props: { title: string; action?: React.ReactNode; children: React.ReactNode }) {
  return (
    <LayerCard className="p-0">
      <LayerCard.Secondary className="flex items-center justify-between gap-3">
        <div className="font-medium">{props.title}</div>
        {props.action}
      </LayerCard.Secondary>
      <LayerCard.Primary className="p-0">{props.children}</LayerCard.Primary>
    </LayerCard>
  );
}

const ms = (v?: number) => (v === undefined ? undefined : v >= 1000 ? `${v / 1000}s` : `${v}ms`);
const seconds = (v?: number) => (v === undefined ? undefined : `${v}s`);

export function QueueDetailPage({ name }: { name: string }) {
  const { data: q, error, loading, reload } = useLoad(() => api.queue(name), [name]);
  const [busy, setBusy] = useState<QueueAction>();

  const act = async (action: QueueAction) => {
    setBusy(action);
    try {
      const res = await api.queueAction(name, action);
      const done: Record<QueueAction, string> = {
        pause: "Delivery paused; producers can still send",
        resume: "Delivery resumed",
        purge: `Purged ${Number(res.deleted ?? 0).toLocaleString()} messages`,
        redrive: `Returned ${Number(res.redriven ?? 0).toLocaleString()} dead letters to their queues`,
      };
      toasts.add({ title: done[action] });
      reload();
    } catch (e) {
      notifyError(e, `Couldn't ${action} the queue`);
    } finally {
      setBusy(undefined);
    }
  };

  const c = q?.consumer;
  const info = q?.info;
  return (
    <>
      <PageHeader
        above={
          <Breadcrumbs>
            <Breadcrumbs.Link href="/queues">Queues</Breadcrumbs.Link>
            <Breadcrumbs.Separator />
            <Breadcrumbs.Current>{name}</Breadcrumbs.Current>
          </Breadcrumbs>
        }
        title={name}
        description={q?.dead_letter_queue_for.length ? "A dead-letter queue: messages that ran out of retries elsewhere land here." : undefined}
        actions={
          q && (
            <>
              <Button icon={ArrowClockwiseIcon} onClick={() => reload()} loading={loading && !!q} aria-label="Refresh" shape="square" />
              {info?.paused ? (
                <Button icon={PlayIcon} loading={busy === "resume"} onClick={() => act("resume")}>
                  Resume delivery
                </Button>
              ) : (
                <Button icon={PauseIcon} disabled={!info} loading={busy === "pause"} onClick={() => act("pause")}>
                  Pause delivery
                </Button>
              )}
              {q.dead_letter_queue_for.length > 0 && (
                <Button icon={ArrowUUpLeftIcon} disabled={!info} loading={busy === "redrive"} onClick={() => act("redrive")}>
                  Redrive
                </Button>
              )}
              <PurgeButton name={name} disabled={!info} busy={busy === "purge"} onPurge={() => act("purge")} />
            </>
          )
        }
      />
      {error && <Banner variant="error">{error.message}</Banner>}
      {loading && !q && <Loader />}
      {q && (
        <div className="flex flex-col gap-4">
          {q.info_error && (
            <Banner variant="default">
              This queue's state isn't available: {q.info_error}.
            </Banner>
          )}
          <div className="flex flex-wrap gap-3">
            <StatTile label="Backlog" value={info ? info.backlogCount.toLocaleString() : "—"} />
            <StatTile label="Backlog size" value={info ? bytes(info.backlogBytes) : "—"} />
            <StatTile
              label="Oldest message"
              value={info?.oldestMessageTimestamp ? ago(new Date(info.oldestMessageTimestamp).toISOString()) : info ? "None" : "—"}
            />
            <StatTile label="Delivery" value={info ? (info.paused ? "Paused" : "Active") : "—"} />
          </div>

          <div className="grid gap-4 md:grid-cols-2">
            <Card title="Consumer">
              {c ? (
                <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 p-4 text-sm">
                  <dt className="text-kumo-subtle">Worker</dt>
                  <dd>
                    <WorkerLink name={c.script} />
                  </dd>
                  <Setting label="Batch size" value={c.batch_size} />
                  <Setting label="Batch wait" value={ms(c.max_wait_time_ms)} />
                  <Setting label="Max retries" value={c.max_retries} />
                  <Setting label="Retry delay" value={seconds(c.retry_delay)} />
                  <Setting label="Max concurrency" value={c.max_concurrency} />
                  <dt className="text-kumo-subtle">Dead-letter queue</dt>
                  <dd>{c.dead_letter_queue ? <QueueLink name={c.dead_letter_queue} /> : <span className="text-kumo-subtle">None</span>}</dd>
                </dl>
              ) : (
                <Empty size="sm" title="No consumer" description="Messages stay in the backlog until a Worker consumes this queue." />
              )}
            </Card>
            <Card title="Producers">
              {q.producers.length === 0 && q.dead_letter_queue_for.length === 0 ? (
                <Empty size="sm" title="No producers" description="No deployed Worker has a binding to this queue." />
              ) : (
                <ul className="divide-y divide-kumo-line text-sm">
                  {q.producers.map((p) => (
                    <li key={p.app + p.binding} className="flex items-center justify-between gap-2 px-4 py-2.5">
                      <WorkerLink name={p.app} />
                      <span className="font-mono text-xs text-kumo-subtle">env.{p.binding}</span>
                    </li>
                  ))}
                  {q.dead_letter_queue_for.map((source) => (
                    <li key={source} className="flex items-center justify-between gap-2 px-4 py-2.5">
                      <QueueLink name={source} />
                      <span className="text-xs text-kumo-subtle">dead letters</span>
                    </li>
                  ))}
                </ul>
              )}
            </Card>
          </div>

          <Messages name={name} available={!!info} key={q.modified_on + String(info?.backlogCount)} />

          <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-1 text-xs text-kumo-subtle">
            <dt>Queue ID</dt>
            <dd className="font-mono">{q.id}</dd>
            <dt>Stored in</dt>
            <dd>{q.fleet ? <>the fleet of {q.fleet}</> : "no fleet yet"}</dd>
            <dt>Created</dt>
            <dd title={fullDate(q.created_on)}>{ago(q.created_on)}</dd>
          </dl>
        </div>
      )}
    </>
  );
}

function Setting({ label, value }: { label: string; value?: number | string }) {
  return (
    <>
      <dt className="text-kumo-subtle">{label}</dt>
      <dd className="tabular-nums">{value ?? <span className="text-kumo-subtle">default</span>}</dd>
    </>
  );
}

function PurgeButton(props: { name: string; disabled: boolean; busy: boolean; onPurge: () => void }) {
  const [open, setOpen] = useState(false);
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        render={(p) => (
          <Button {...p} variant="destructive" icon={TrashIcon} disabled={props.disabled} loading={props.busy}>
            Purge
          </Button>
        )}
      />
      <Dialog size="base" className="p-6">
        <Dialog.Title className="text-lg font-semibold">Purge {props.name}?</Dialog.Title>
        <p className="mt-3 text-sm">
          Deletes every message waiting or delayed in the queue. Messages a consumer is working on now are deleted when it finishes. This can't be undone.
        </p>
        <div className="mt-6 flex justify-end gap-2">
          <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
          <Button
            variant="destructive"
            onClick={() => {
              setOpen(false);
              props.onPurge();
            }}
          >
            Purge messages
          </Button>
        </div>
      </Dialog>
    </Dialog.Root>
  );
}

const stateBadge: Record<QueueMessage["state"], { label: string; variant: "primary" | "neutral" }> = {
  visible: { label: "Waiting", variant: "primary" },
  delayed: { label: "Delayed", variant: "neutral" },
  leased: { label: "Delivering", variant: "neutral" },
  moving: { label: "Moving", variant: "neutral" },
  purging: { label: "Purging", variant: "neutral" },
};

function decodeBody(m: QueueMessage): { text: string; binary: boolean } {
  try {
    const raw = Uint8Array.from(atob(m.bodyBase64), (ch) => ch.charCodeAt(0));
    const text = new TextDecoder("utf-8", { fatal: true }).decode(raw);
    if (m.contentType === "json") {
      try {
        return { text: JSON.stringify(JSON.parse(text), null, 2), binary: false };
      } catch {
        /* not JSON after all */
      }
    }
    return { text, binary: false };
  } catch {
    return { text: `${m.size.toLocaleString()} bytes of ${m.contentType} data`, binary: true };
  }
}

function Messages({ name, available }: { name: string; available: boolean }) {
  const [limit, setLimit] = useState(20);
  const { data, error, loading } = useLoad(async () => (available ? api.queueMessages(name, limit) : undefined), [name, limit, available]);
  const [open, setOpen] = useState<string>();
  const messages = data?.messages ?? [];
  return (
    <Card
      title="Messages"
      action={
        messages.length >= limit && limit < 100 ? (
          <Button size="sm" variant="ghost" onClick={() => setLimit(100)}>
            Show 100
          </Button>
        ) : undefined
      }
    >
      {!available && <p className="p-4 text-sm text-kumo-subtle">Messages show here while the queue's Worker is running.</p>}
      {error && <Banner variant="error">{error.message}</Banner>}
      {available && loading && !data && <Loader />}
      {data && messages.length === 0 && <Empty size="sm" title="The queue is empty" />}
      {messages.length > 0 && (
        <Table>
          <Table.Header>
            <Table.Row>
              <Table.Head>Message</Table.Head>
              <Table.Head>State</Table.Head>
              <Table.Head className="hidden text-right md:table-cell">Attempts</Table.Head>
              <Table.Head className="text-right">Size</Table.Head>
              <Table.Head className="hidden md:table-cell">Sent</Table.Head>
            </Table.Row>
          </Table.Header>
          <Table.Body>
            {messages.map((m) => {
              const body = decodeBody(m);
              const badge = stateBadge[m.state] ?? { label: m.state, variant: "neutral" as const };
              return (
                <Fragment key={m.id}>
                  <Table.Row>
                    <Table.Cell className="max-w-0 w-1/2">
                      <button
                        type="button"
                        onClick={() => setOpen(open === m.id ? undefined : m.id)}
                        aria-expanded={open === m.id}
                        className="flex w-full min-w-0 items-center gap-2 text-left"
                      >
                        {open === m.id ? <CaretDownIcon className="shrink-0" /> : <CaretRightIcon className="shrink-0" />}
                        <span className={`truncate font-mono text-xs ${body.binary ? "text-kumo-subtle" : ""}`}>
                          {body.text.replace(/\s+/g, " ")}
                        </span>
                      </button>
                    </Table.Cell>
                    <Table.Cell>
                      <Badge variant={badge.variant}>{badge.label}</Badge>
                    </Table.Cell>
                    <Table.Cell className="hidden text-right tabular-nums md:table-cell">{m.attempts}</Table.Cell>
                    <Table.Cell className="whitespace-nowrap text-right tabular-nums">{bytes(m.size)}</Table.Cell>
                    <Table.Cell className="hidden whitespace-nowrap text-sm md:table-cell" title={new Date(m.enqueuedAt).toLocaleString()}>
                      {ago(new Date(m.enqueuedAt).toISOString())}
                    </Table.Cell>
                  </Table.Row>
                  {open === m.id && (
                    <Table.Row>
                      <Table.Cell colSpan={5} className="bg-kumo-tint">
                        <dl className="mb-2 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-xs text-kumo-subtle">
                          <dt>ID</dt>
                          <dd className="font-mono">{m.id}</dd>
                          <dt>Content type</dt>
                          <dd>{m.contentType}</dd>
                          <dt>Sent</dt>
                          <dd title={new Date(m.enqueuedAt).toLocaleString()}>{ago(new Date(m.enqueuedAt).toISOString())}</dd>
                          <dt>Attempts</dt>
                          <dd>{m.attempts}</dd>
                          {m.visibleAt > Date.now() && (
                            <>
                              <dt>Delivers</dt>
                              <dd>{ago(new Date(m.visibleAt).toISOString())}</dd>
                            </>
                          )}
                          {m.deadLetterSource && (
                            <>
                              <dt>Dead letter from</dt>
                              <dd>
                                <QueueLink name={m.deadLetterSource} />
                              </dd>
                            </>
                          )}
                          {m.transferTarget && (
                            <>
                              <dt>Moving to</dt>
                              <dd>
                                <QueueLink name={m.transferTarget} />
                              </dd>
                            </>
                          )}
                        </dl>
                        <pre className="max-h-80 overflow-auto whitespace-pre-wrap break-all rounded bg-kumo-base p-3 font-mono text-xs">{body.text}</pre>
                      </Table.Cell>
                    </Table.Row>
                  )}
                </Fragment>
              );
            })}
          </Table.Body>
        </Table>
      )}
      {messages.length > 0 && (
        <p className="border-t border-kumo-line px-4 py-2 text-xs text-kumo-subtle">
          The first {messages.length} at the head of the queue, read without consuming them.
        </p>
      )}
    </Card>
  );
}
