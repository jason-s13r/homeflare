import { useRef, useState } from "react";
import { Link, useLocation, useSearch } from "wouter";
import {
  Badge,
  Banner,
  Breadcrumbs,
  Button,
  Checkbox,
  Dialog,
  Empty,
  Input,
  LayerCard,
  Loader,
  Select,
  Table,
  Tabs,
} from "@cloudflare/kumo";
import {
  CopyIcon,
  DownloadSimpleIcon,
  FileIcon,
  FolderIcon,
  KeyIcon,
  PackageIcon,
  PlusIcon,
  TrashIcon,
  UploadSimpleIcon,
} from "@phosphor-icons/react";
import { api, type S3Bucket } from "../api";
import { ago, fullDate, notifyError, toasts, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { bytes } from "./r2";

const kindBadge: Record<
  S3Bucket["kind"],
  { label: string; variant: "secondary" | "info" | "outline" }
> = {
  fleet: { label: "Worker fleet", variant: "secondary" },
  standalone: { label: "Standalone", variant: "info" },
  other: { label: "Other", variant: "outline" },
};

function copy(label: string, value: string) {
  navigator.clipboard
    .writeText(value)
    .then(() => toasts.add({ title: `${label} copied`, variant: "success" }));
}

export function S3Page() {
  const search = useSearch();
  const [, navigate] = useLocation();
  const tab = new URLSearchParams(search).get("tab") ?? "buckets";
  const data = useLoad(api.s3Buckets);
  return (
    <>
      <PageHeader
        title="S3 storage"
        description="Every bucket on the S3 server behind Homeflare. Standalone buckets are for anything that isn't a Worker (backups, other apps), like an R2 bucket without a binding."
        actions={
          tab === "buckets" ? (
            <CreateBucket
              prefix={data.data?.prefix ?? "r2-"}
              onDone={data.reload}
            />
          ) : undefined
        }
      />
      <Tabs
        variant="underline"
        value={tab}
        onValueChange={(v) => navigate(`/s3?tab=${v}`)}
        tabs={[
          { value: "buckets", label: "Buckets" },
          { value: "keys", label: "Access keys" },
        ]}
      />
      <div className="mt-4">
        {tab === "buckets" ? (
          <Buckets data={data} />
        ) : (
          <AccessKeys
            buckets={data.data?.buckets ?? []}
            endpoint={data.data?.endpoint ?? ""}
          />
        )}
      </div>
    </>
  );
}

function Buckets({
  data,
}: {
  data: ReturnType<typeof useLoad<Awaited<ReturnType<typeof api.s3Buckets>>>>;
}) {
  if (data.error) return <Banner variant="error">{data.error.message}</Banner>;
  if (!data.data) return <Loader />;
  const { buckets, endpoint } = data.data;
  return (
    <>
      <LayerCard className="p-0">
        <Table>
          <Table.Header>
            <Table.Row>
              <Table.Head>Bucket</Table.Head>
              <Table.Head>Kind</Table.Head>
              <Table.Head className="hidden md:table-cell">Created</Table.Head>
              <Table.Head />
            </Table.Row>
          </Table.Header>
          <Table.Body>
            {buckets.map((b) => (
              <Table.Row key={b.name}>
                <Table.Cell>
                  <Link
                    href={`/s3/${b.name}`}
                    className="font-mono font-medium text-kumo-link hover:underline"
                  >
                    {b.name}
                  </Link>
                </Table.Cell>
                <Table.Cell>
                  <Badge variant={kindBadge[b.kind].variant}>
                    {kindBadge[b.kind].label}
                  </Badge>
                  {b.app && (
                    <Link
                      href={`/workers/${b.app}`}
                      className="ml-2 text-sm text-kumo-link hover:underline"
                    >
                      {b.app}
                    </Link>
                  )}
                </Table.Cell>
                <Table.Cell
                  className="hidden text-sm text-kumo-subtle md:table-cell"
                  title={fullDate(b.created_on)}
                >
                  {ago(b.created_on)}
                </Table.Cell>
                <Table.Cell className="text-right">
                  {b.kind !== "fleet" && (
                    <DeleteBucket bucket={b.name} onDone={data.reload} />
                  )}
                </Table.Cell>
              </Table.Row>
            ))}
          </Table.Body>
        </Table>
      </LayerCard>
      <p className="mt-3 text-sm text-kumo-subtle">
        Containers on the <code>homeflare</code> network reach S3 at{" "}
        <code className="font-mono">{endpoint || "AWS"}</code> (region
        us-east-1, path-style addressing). Make an access key for them under
        Access keys.
      </p>
    </>
  );
}

function CreateBucket({
  prefix,
  onDone,
}: {
  prefix: string;
  onDone: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const full = prefix + name.toLowerCase();
  const ok =
    /^[a-z0-9][a-z0-9-]*[a-z0-9]$/.test(full) &&
    full.length <= 63 &&
    !full.includes("--");
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        render={(p) => (
          <Button {...p} variant="primary" icon={PlusIcon}>
            Create bucket
          </Button>
        )}
      />
      <Dialog size="sm" className="p-6">
        <Dialog.Title className="text-lg font-semibold">
          Create a standalone bucket
        </Dialog.Title>
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            if (!ok) return;
            setBusy(true);
            try {
              await api.s3CreateBucket(name);
              setOpen(false);
              setName("");
              onDone();
            } catch (err) {
              notifyError(err, "Couldn't create the bucket");
            } finally {
              setBusy(false);
            }
          }}
        >
          <Input
            className="mt-4 w-full font-mono"
            label="Name"
            description={`The bucket is ${full || prefix + "…"}`}
            placeholder="backups"
            value={name}
            onChange={(e) => setName(e.target.value.toLowerCase())}
            autoFocus
          />
          <div className="mt-6 flex justify-end gap-2">
            <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
            <Button
              type="submit"
              variant="primary"
              disabled={!ok}
              loading={busy}
            >
              Create
            </Button>
          </div>
        </form>
      </Dialog>
    </Dialog.Root>
  );
}

function DeleteBucket({
  bucket,
  onDone,
}: {
  bucket: string;
  onDone: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [confirm, setConfirm] = useState("");
  const [busy, setBusy] = useState(false);
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        render={(p) => (
          <Button
            {...p}
            variant="ghost"
            shape="square"
            aria-label={`Delete ${bucket}`}
            icon={TrashIcon}
          />
        )}
      />
      <Dialog size="sm" className="p-6">
        <Dialog.Title className="text-lg font-semibold">
          Delete {bucket}?
        </Dialog.Title>
        <Dialog.Description className="mt-2 text-sm text-kumo-subtle">
          Every object in it is deleted too. This can't be undone.
        </Dialog.Description>
        <Input
          className="mt-4 w-full font-mono"
          label={`Type ${bucket} to confirm`}
          value={confirm}
          onChange={(e) => setConfirm(e.target.value)}
        />
        <div className="mt-6 flex justify-end gap-2">
          <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
          <Button
            variant="destructive"
            disabled={confirm !== bucket}
            loading={busy}
            onClick={async () => {
              setBusy(true);
              try {
                await api.s3DeleteBucket(bucket, true);
                setOpen(false);
                onDone();
              } catch (e) {
                notifyError(e, "Couldn't delete the bucket");
              } finally {
                setBusy(false);
              }
            }}
          >
            Delete
          </Button>
        </div>
      </Dialog>
    </Dialog.Root>
  );
}

// S3BucketPage browses one bucket by folder.
export function S3BucketPage({ bucket }: { bucket: string }) {
  const search = useSearch();
  const [, navigate] = useLocation();
  const prefix = new URLSearchParams(search).get("prefix") ?? "";
  const list = useLoad(() => api.s3List(bucket, prefix), [bucket, prefix]);
  const input = useRef<HTMLInputElement>(null);
  const [uploading, setUploading] = useState<string>();
  const [over, setOver] = useState(false);
  const readOnly = list.data?.kind === "fleet";
  const go = (p: string) =>
    navigate(`/s3/${bucket}${p ? `?prefix=${encodeURIComponent(p)}` : ""}`);

  const upload = async (files: File[]) => {
    for (const [i, f] of files.entries()) {
      setUploading(`${i + 1} of ${files.length}: ${f.name}`);
      try {
        await api.s3Put(
          bucket,
          prefix +
            ((f as File & { webkitRelativePath?: string }).webkitRelativePath ||
              f.name),
          f,
        );
      } catch (e) {
        notifyError(e, `Couldn't upload ${f.name}`);
        break;
      }
    }
    setUploading(undefined);
    list.reload();
  };

  const parts = prefix.split("/").filter(Boolean);
  return (
    <>
      <PageHeader
        above={
          <Breadcrumbs>
            <Breadcrumbs.Link href="/s3">S3 storage</Breadcrumbs.Link>
            <Breadcrumbs.Separator />
            <Breadcrumbs.Current>{bucket}</Breadcrumbs.Current>
          </Breadcrumbs>
        }
        title={<span className="font-mono">{bucket}</span>}
        description={
          readOnly ? (
            <>
              A Worker's fleet bucket{list.data?.app && <> ({list.data.app})</>}
              : celld manages it, so it's read-only here.
            </>
          ) : undefined
        }
        actions={
          !readOnly && (
            <>
              <input
                ref={input}
                type="file"
                multiple
                hidden
                onChange={(e) => upload([...(e.target.files ?? [])])}
              />
              <Button
                variant="primary"
                icon={UploadSimpleIcon}
                loading={!!uploading}
                onClick={() => input.current?.click()}
              >
                Upload
              </Button>
            </>
          )
        }
      />
      <div className="mb-3 flex flex-wrap items-center gap-1 font-mono text-sm">
        <button
          type="button"
          className="text-kumo-link hover:underline"
          onClick={() => go("")}
        >
          {bucket}
        </button>
        {parts.map((p, i) => (
          <span key={i} className="flex items-center gap-1">
            <span className="text-kumo-subtle">/</span>
            <button
              type="button"
              className="text-kumo-link hover:underline"
              onClick={() => go(parts.slice(0, i + 1).join("/") + "/")}
            >
              {p}
            </button>
          </span>
        ))}
      </div>
      {uploading && <Banner variant="default">Uploading {uploading}…</Banner>}
      {list.error && <Banner variant="error">{list.error.message}</Banner>}
      {!list.data && !list.error && <Loader />}
      {list.data && (
        <div
          onDragOver={(e) => {
            if (readOnly) return;
            e.preventDefault();
            setOver(true);
          }}
          onDragLeave={() => setOver(false)}
          onDrop={(e) => {
            if (readOnly) return;
            e.preventDefault();
            setOver(false);
            upload([...e.dataTransfer.files]);
          }}
          className={over ? "rounded-lg ring-2 ring-kumo-brand" : ""}
        >
          {list.data.listing.objects.length === 0 &&
          list.data.listing.prefixes.length === 0 ? (
            <LayerCard>
              <LayerCard.Primary>
                <Empty
                  icon={
                    <PackageIcon size={40} className="text-kumo-inactive" />
                  }
                  title="Empty"
                  description={
                    readOnly
                      ? "Nothing here."
                      : "Upload files, or drop them here."
                  }
                />
              </LayerCard.Primary>
            </LayerCard>
          ) : (
            <LayerCard className="p-0">
              <Table>
                <Table.Header>
                  <Table.Row>
                    <Table.Head>Name</Table.Head>
                    <Table.Head className="hidden md:table-cell">
                      Size
                    </Table.Head>
                    <Table.Head className="hidden md:table-cell">
                      Modified
                    </Table.Head>
                    <Table.Head />
                  </Table.Row>
                </Table.Header>
                <Table.Body>
                  {list.data.listing.prefixes.map((p) => (
                    <Table.Row key={p}>
                      <Table.Cell colSpan={3}>
                        <button
                          type="button"
                          className="flex items-center gap-2 font-mono text-sm text-kumo-link hover:underline"
                          onClick={() => go(p)}
                        >
                          <FolderIcon /> {p.slice(prefix.length)}
                        </button>
                      </Table.Cell>
                      <Table.Cell className="text-right">
                        {!readOnly && (
                          <DeleteObjects
                            bucket={bucket}
                            prefix={p}
                            onDone={list.reload}
                          />
                        )}
                      </Table.Cell>
                    </Table.Row>
                  ))}
                  {list.data.listing.objects.map((o) => (
                    <Table.Row key={o.key}>
                      <Table.Cell className="max-w-0 md:max-w-md">
                        <span className="flex min-w-0 items-center gap-2 font-mono text-sm">
                          <FileIcon className="shrink-0 text-kumo-subtle" />
                          <span className="truncate">
                            {o.key.slice(prefix.length)}
                          </span>
                        </span>
                      </Table.Cell>
                      <Table.Cell className="hidden text-sm md:table-cell">
                        {bytes(o.size)}
                      </Table.Cell>
                      <Table.Cell
                        className="hidden text-sm text-kumo-subtle md:table-cell"
                        title={fullDate(o.last_modified)}
                      >
                        {ago(o.last_modified)}
                      </Table.Cell>
                      <Table.Cell>
                        <div className="flex justify-end gap-1">
                          <Button
                            variant="ghost"
                            shape="square"
                            icon={DownloadSimpleIcon}
                            aria-label={`Download ${o.key}`}
                            onClick={() =>
                              (window.location.href = api.s3ObjectURL(
                                bucket,
                                o.key,
                              ))
                            }
                          />
                          {!readOnly && (
                            <DeleteObjects
                              bucket={bucket}
                              objectKey={o.key}
                              onDone={list.reload}
                            />
                          )}
                        </div>
                      </Table.Cell>
                    </Table.Row>
                  ))}
                </Table.Body>
              </Table>
            </LayerCard>
          )}
          {list.data.listing.next && (
            <p className="mt-2 text-sm text-kumo-subtle">
              Showing the first 500 entries.
            </p>
          )}
        </div>
      )}
    </>
  );
}

function DeleteObjects({
  bucket,
  objectKey,
  prefix,
  onDone,
}: {
  bucket: string;
  objectKey?: string;
  prefix?: string;
  onDone: () => void;
}) {
  const [open, setOpen] = useState(false);
  const what = prefix ? `the folder ${prefix} and everything in it` : objectKey;
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        render={(p) => (
          <Button
            {...p}
            variant="ghost"
            shape="square"
            aria-label="Delete"
            icon={TrashIcon}
          />
        )}
      />
      <Dialog size="sm" className="p-6">
        <Dialog.Title className="text-lg font-semibold">Delete?</Dialog.Title>
        <Dialog.Description className="mt-2 break-all text-sm text-kumo-subtle">
          Delete {what}? This can't be undone.
        </Dialog.Description>
        <div className="mt-6 flex justify-end gap-2">
          <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
          <Button
            variant="destructive"
            onClick={async () => {
              try {
                const res = await api.s3Delete(
                  bucket,
                  prefix ? { prefix } : { key: objectKey },
                );
                if (prefix)
                  toasts.add({
                    title: `Deleted ${res.deleted} objects`,
                    variant: "success",
                  });
                setOpen(false);
                onDone();
              } catch (e) {
                notifyError(e);
              }
            }}
          >
            Delete
          </Button>
        </div>
      </Dialog>
    </Dialog.Root>
  );
}

function AccessKeys({
  buckets,
  endpoint,
}: {
  buckets: S3Bucket[];
  endpoint: string;
}) {
  const keys = useLoad(api.s3Keys);
  if (keys.error)
    return <Banner variant="default">{keys.error.message}</Banner>;
  if (!keys.data) return <Loader />;
  return (
    <>
      <div className="mb-3 flex items-center justify-between gap-4">
        <p className="text-sm text-kumo-subtle">
          Keys limited to the buckets you pick, for rclone, backups or other
          apps. Worker fleets use the root key.
        </p>
        <CreateKey buckets={buckets} endpoint={endpoint} onDone={keys.reload} />
      </div>
      {keys.data.length === 0 ? (
        <LayerCard>
          <LayerCard.Primary>
            <Empty
              icon={<KeyIcon size={40} className="text-kumo-inactive" />}
              title="No access keys"
            />
          </LayerCard.Primary>
        </LayerCard>
      ) : (
        <LayerCard className="p-0">
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Access key</Table.Head>
                <Table.Head>Name</Table.Head>
                <Table.Head className="hidden md:table-cell">
                  Expires
                </Table.Head>
                <Table.Head />
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {keys.data.map((k) => (
                <Table.Row key={k.access_key}>
                  <Table.Cell className="font-mono text-sm">
                    {k.access_key}
                  </Table.Cell>
                  <Table.Cell>
                    {k.name}
                    {k.description && (
                      <div className="text-xs text-kumo-subtle">
                        {k.description}
                      </div>
                    )}
                  </Table.Cell>
                  <Table.Cell className="hidden text-sm md:table-cell">
                    {k.expiration ? fullDate(k.expiration) : "Never"}
                  </Table.Cell>
                  <Table.Cell className="text-right">
                    <Button
                      variant="ghost"
                      shape="square"
                      aria-label={`Delete ${k.access_key}`}
                      icon={TrashIcon}
                      onClick={async () => {
                        if (
                          !confirm(
                            `Delete access key ${k.access_key}? Anything using it stops working.`,
                          )
                        )
                          return;
                        try {
                          await api.s3DeleteKey(k.access_key);
                          keys.reload();
                        } catch (e) {
                          notifyError(e);
                        }
                      }}
                    />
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

function CreateKey({
  buckets,
  endpoint,
  onDone,
}: {
  buckets: S3Bucket[];
  endpoint: string;
  onDone: () => void;
}) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [picked, setPicked] = useState<string[]>([]);
  const [readOnly, setReadOnly] = useState(false);
  const [expires, setExpires] = useState("0");
  const [busy, setBusy] = useState(false);
  const [made, setMade] = useState<{ access: string; secret: string }>();
  const fleetPicked = picked.some(
    (b) => buckets.find((x) => x.name === b)?.kind === "fleet",
  );

  const reset = () => {
    setName("");
    setPicked([]);
    setReadOnly(false);
    setExpires("0");
    setMade(undefined);
  };

  return (
    <Dialog.Root
      open={open}
      onOpenChange={(o) => {
        setOpen(o);
        if (!o) reset();
      }}
    >
      <Dialog.Trigger
        render={(p) => (
          <Button {...p} variant="primary" icon={PlusIcon}>
            Create access key
          </Button>
        )}
      />
      <Dialog size="base" className="p-6">
        {made ? (
          <>
            <Dialog.Title className="text-lg font-semibold">
              Access key created
            </Dialog.Title>
            <Banner variant="alert" className="mt-3">
              Copy the secret now: it isn't shown again.
            </Banner>
            <div className="mt-4 space-y-3 text-sm">
              {[
                ["Access key ID", made.access],
                ["Secret access key", made.secret],
                ["Endpoint", endpoint],
              ].map(([label, value]) => (
                <div key={label}>
                  <div className="text-xs font-medium text-kumo-subtle">
                    {label}
                  </div>
                  <div className="flex items-center gap-2">
                    <code className="min-w-0 flex-1 break-all rounded bg-kumo-tint px-2 py-1 font-mono text-xs">
                      {value}
                    </code>
                    <Button
                      size="xs"
                      variant="ghost"
                      shape="square"
                      aria-label={`Copy ${label}`}
                      icon={CopyIcon}
                      onClick={() => copy(label, value)}
                    />
                  </div>
                </div>
              ))}
              <p className="text-xs text-kumo-subtle">
                Region us-east-1, path-style addressing (rclone: provider Other,
                force_path_style true).
              </p>
            </div>
            <div className="mt-6 flex justify-end">
              <Dialog.Close
                render={(p) => (
                  <Button {...p} variant="primary">
                    Done
                  </Button>
                )}
              />
            </div>
          </>
        ) : (
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              setBusy(true);
              try {
                const res = await api.s3CreateKey({
                  name: name.trim(),
                  buckets: picked,
                  read_only: readOnly || fleetPicked,
                  expires_in_days: Number(expires) || undefined,
                });
                setMade({ access: res.key.access_key, secret: res.secret_key });
                onDone();
              } catch (err) {
                notifyError(err, "Couldn't create the key");
              } finally {
                setBusy(false);
              }
            }}
          >
            <Dialog.Title className="text-lg font-semibold">
              Create an access key
            </Dialog.Title>
            <div className="mt-4 space-y-4">
              <Input
                className="w-full"
                label="Name"
                placeholder="photo backups"
                value={name}
                onChange={(e) => setName(e.target.value)}
                autoFocus
              />
              <div>
                <div className="text-sm font-medium">Buckets</div>
                <div className="mt-1 flex max-h-48 flex-col gap-1.5 overflow-y-auto rounded-lg border border-kumo-line p-2">
                  {buckets.map((b) => (
                    <div key={b.name}>
                      <Checkbox
                        key={b.name}
                        label={
                          <span className="font-mono text-sm">
                            {b.name}{" "}
                            {b.kind === "fleet" && (
                              <span className="font-sans text-xs text-kumo-subtle">
                                (fleet, read only)
                              </span>
                            )}
                          </span>
                        }
                        checked={picked.includes(b.name)}
                        onCheckedChange={(v) =>
                          setPicked(
                            v
                              ? [...picked, b.name]
                              : picked.filter((x) => x !== b.name),
                          )
                        }
                      />
                    </div>
                  ))}
                </div>
              </div>
              <Checkbox
                label="Read only"
                checked={readOnly || fleetPicked}
                disabled={fleetPicked}
                onCheckedChange={(v) => setReadOnly(Boolean(v))}
              />
              <Select
                label="Expires"
                className="w-48"
                items={{
                  "0": "Never",
                  "30": "In 30 days",
                  "90": "In 90 days",
                  "365": "In a year",
                }}
                value={expires}
                onValueChange={(v) => setExpires(String(v))}
              />
            </div>
            <div className="mt-6 flex justify-end gap-2">
              <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
              <Button
                type="submit"
                variant="primary"
                disabled={!picked.length}
                loading={busy}
              >
                Create
              </Button>
            </div>
          </form>
        )}
      </Dialog>
    </Dialog.Root>
  );
}
