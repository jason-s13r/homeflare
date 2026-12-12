import { TierUsage } from "../components/tier-usage";
import { useRef, useState, type ChangeEvent } from "react";
import { Link, useLocation, useSearch } from "wouter";
import { Banner, Breadcrumbs, Button, Dialog, Empty, LayerCard, Loader, Table } from "@cloudflare/kumo";
import { DownloadSimpleIcon, FileIcon, FolderIcon, PackageIcon, TrashIcon, UploadSimpleIcon } from "@phosphor-icons/react";
import { api, type R2Listing, type R2Object } from "../api";
import { ago, fullDate, notifyError, toasts, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { CreateStore } from "../components/create-store";
import { useAccountId, WorkerLink } from "./d1";
import { PoolTag } from "../components/pool-tag";
import { S3Access, s3Endpoint } from "../components/s3-access";

export function R2Page({ domain }: { domain: string }) {
  const acct = useAccountId();
  const { data, error, loading, reload } = useLoad(async () => (acct ? api.r2Buckets(acct) : undefined), [acct]);
  return (
    <>
      <PageHeader
        title="R2 object storage"
        description={
          <>
            Created here, by wrangler r2 bucket create, or on first deploy. In a workerd pool a bucket is shared by the pool's Workers; otherwise its objects
            live with the celld Worker that binds it. S3 clients reach a pool's buckets at <code>{s3Endpoint(domain)}</code>.
          </>
        }
        actions={
          <>
            <S3Access domain={domain} />
            <CreateStore kind="r2" onDone={reload} />
          </>
        }
      />
      <div className="mb-6">
        <TierUsage all metrics={["r2_class_a", "r2_class_b"]} title="Workers Free usage, all of Homeflare" />
      </div>
      {error && <Banner variant="error">{error.message}</Banner>}
      {(loading || !acct) && !data && <Loader />}
      {data && data.length === 0 && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty icon={<PackageIcon size={40} className="text-kumo-inactive" />} title="No buckets yet" description="Bind an R2 bucket in a Worker's Wrangler config and deploy it." />
          </LayerCard.Primary>
        </LayerCard>
      )}
      {data && data.length > 0 && (
        <LayerCard className="p-0">
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Name</Table.Head>
                <Table.Head>Worker</Table.Head>
                <Table.Head>Created</Table.Head>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {data.map((b) => (
                <Table.Row key={b.name}>
                  <Table.Cell>
                    <Link href={`/r2/${b.name}`} className="font-medium text-kumo-link hover:underline">
                      {b.name}
                    </Link>
                  </Table.Cell>
                  <Table.Cell>
                    {b.homeflare_pool ? <PoolTag pool={b.homeflare_pool} /> : <WorkerLink name={b.homeflare_worker} />}
                  </Table.Cell>
                  <Table.Cell title={fullDate(b.creation_date)} className="text-sm text-kumo-subtle">
                    {ago(b.creation_date)}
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

export function bytes(n: number) {
  if (n < 1024) return `${n} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let v = n / 1024;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(v < 10 ? 1 : 0)} ${units[i]}`;
}

export function R2BucketPage({ bucket, domain }: { bucket: string; domain: string }) {
  const acct = useAccountId();
  const search = useSearch();
  const [, navigate] = useLocation();
  const prefix = new URLSearchParams(search).get("prefix") ?? "";
  const buckets = useLoad(async () => (acct ? api.r2Buckets(acct) : undefined), [acct]);
  const info = buckets.data?.find((b) => b.name === bucket);
  const [extra, setExtra] = useState<R2Listing>();
  const listing = useLoad(async () => {
    setExtra(undefined);
    return acct ? api.r2List(acct, bucket, prefix) : undefined;
  }, [acct, bucket, prefix]);
  const [uploading, setUploading] = useState(0);
  const fileInput = useRef<HTMLInputElement>(null);

  const go = (p: string) => navigate(p ? `/r2/${bucket}?prefix=${encodeURIComponent(p)}` : `/r2/${bucket}`);
  const parts = prefix.split("/").filter(Boolean);

  const upload = async (e: ChangeEvent<HTMLInputElement>) => {
    const files = Array.from(e.target.files ?? []);
    e.target.value = "";
    if (!acct || files.length === 0) return;
    setUploading(files.length);
    let done = 0;
    for (const f of files) {
      try {
        await api.r2Put(acct, bucket, prefix + f.name, f);
        done++;
      } catch (err) {
        notifyError(err, `Couldn't upload ${f.name}`);
      }
      setUploading((n) => n - 1);
    }
    if (done) toasts.add({ title: "Uploaded", description: `${done} file${done === 1 ? "" : "s"} to ${bucket}/${prefix}`, variant: "success" });
    listing.reload();
  };

  const more = async () => {
    const last = extra ?? listing.data;
    if (!acct || !last?.cursor) return;
    const next = await api.r2List(acct, bucket, prefix, last.cursor);
    setExtra({
      objects: [...(extra?.objects ?? []), ...next.objects],
      prefixes: [...(extra?.prefixes ?? []), ...next.prefixes],
      cursor: next.cursor,
      truncated: next.truncated,
    });
  };

  const objects = [...(listing.data?.objects ?? []), ...(extra?.objects ?? [])];
  const prefixes = Array.from(new Set([...(listing.data?.prefixes ?? []), ...(extra?.prefixes ?? [])]));
  const truncated = (extra ?? listing.data)?.truncated;

  return (
    <>
      <PageHeader
        above={
          <Breadcrumbs>
            <Breadcrumbs.Link href="/r2">R2</Breadcrumbs.Link>
            <Breadcrumbs.Separator />
            {parts.length === 0 ? (
              <Breadcrumbs.Current>{bucket}</Breadcrumbs.Current>
            ) : (
              <>
                <Breadcrumbs.Link href={`/r2/${bucket}`}>{bucket}</Breadcrumbs.Link>
                {parts.map((p, i) => (
                  <span key={i} className="contents">
                    <Breadcrumbs.Separator />
                    {i === parts.length - 1 ? (
                      <Breadcrumbs.Current>{p}</Breadcrumbs.Current>
                    ) : (
                      <Breadcrumbs.Link href={`/r2/${bucket}?prefix=${encodeURIComponent(parts.slice(0, i + 1).join("/") + "/")}`}>{p}</Breadcrumbs.Link>
                    )}
                  </span>
                ))}
              </>
            )}
          </Breadcrumbs>
        }
        title={bucket}
        description={
          info && (
            <span>
              {info.homeflare_pool ? <PoolTag pool={info.homeflare_pool} /> : <>Worker: <WorkerLink name={info.homeflare_worker} /></>}
            </span>
          )
        }
        actions={
          (info?.homeflare_worker || info?.homeflare_pool) && (
            <>
              <S3Access domain={domain} owner={info.homeflare_pool || info.homeflare_worker} bucket={bucket} />
              <input ref={fileInput} type="file" multiple hidden onChange={upload} />
              <Button variant="primary" icon={UploadSimpleIcon} loading={uploading > 0} onClick={() => fileInput.current?.click()}>
                Upload{prefix && ` to ${parts[parts.length - 1]}/`}
              </Button>
            </>
          )
        }
      />
      {(listing.error || buckets.error) && <Banner variant="error">{(listing.error ?? buckets.error)!.message}</Banner>}
      {info && !info.homeflare_worker && !info.homeflare_pool && (
        <Banner variant="default">No Worker binds this bucket yet, so it has nowhere to keep objects. Bind it in a Wrangler config and deploy.</Banner>
      )}
      {listing.loading && !listing.data && <Loader />}
      {listing.data && objects.length === 0 && prefixes.length === 0 && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty icon={<PackageIcon size={32} className="text-kumo-inactive" />} title={prefix ? "This folder is empty" : "No objects yet"} />
          </LayerCard.Primary>
        </LayerCard>
      )}
      {(objects.length > 0 || prefixes.length > 0) && acct && (
        <LayerCard className="p-0">
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Name</Table.Head>
                <Table.Head>Type</Table.Head>
                <Table.Head>Size</Table.Head>
                <Table.Head>Modified</Table.Head>
                <Table.Head />
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {prefixes.map((p) => (
                <Table.Row key={p}>
                  <Table.Cell>
                    <button type="button" onClick={() => go(p)} className="flex items-center gap-2 font-medium text-kumo-link hover:underline">
                      <FolderIcon className="text-kumo-subtle" />
                      {p.slice(prefix.length)}
                    </button>
                  </Table.Cell>
                  <Table.Cell className="text-sm text-kumo-subtle">Folder</Table.Cell>
                  <Table.Cell />
                  <Table.Cell />
                  <Table.Cell />
                </Table.Row>
              ))}
              {objects.map((o) => (
                <ObjectRow key={o.key} acct={acct} bucket={bucket} prefix={prefix} obj={o} onDeleted={listing.reload} />
              ))}
            </Table.Body>
          </Table>
          {truncated && (
            <div className="flex justify-center border-t border-kumo-line p-3">
              <Button size="sm" onClick={more}>
                Load more
              </Button>
            </div>
          )}
        </LayerCard>
      )}
      {info && (info.homeflare_pool || info.homeflare_worker) && (
        <div className="mt-6">
          <TierUsage
            title={info.homeflare_pool ? `R2 in the pool ${info.homeflare_pool}: Workers Free usage` : `R2 for ${info.homeflare_worker}: Workers Free usage`}
            pool={info.homeflare_pool}
            app={info.homeflare_pool ? undefined : info.homeflare_worker}
            metrics={["r2_class_a", "r2_class_b"]}
          />
        </div>
      )}
    </>
  );
}

function ObjectRow({ acct, bucket, prefix, obj, onDeleted }: { acct: string; bucket: string; prefix: string; obj: R2Object; onDeleted: () => void }) {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const remove = async () => {
    setBusy(true);
    try {
      await api.r2Delete(acct, bucket, obj.key);
      toasts.add({ title: "Deleted", description: obj.key, variant: "success" });
      setOpen(false);
      onDeleted();
    } catch (e) {
      notifyError(e, "Couldn't delete the object");
    } finally {
      setBusy(false);
    }
  };
  return (
    <Table.Row>
      <Table.Cell>
        <a href={api.r2ObjectURL(acct, bucket, obj.key)} target="_blank" rel="noreferrer" className="flex items-center gap-2 text-kumo-link hover:underline">
          <FileIcon className="text-kumo-subtle" />
          <span className="break-all">{obj.key.slice(prefix.length)}</span>
        </a>
      </Table.Cell>
      <Table.Cell className="text-sm text-kumo-subtle">{obj.http_metadata?.contentType || "—"}</Table.Cell>
      <Table.Cell className="text-sm tabular-nums">{bytes(obj.size)}</Table.Cell>
      <Table.Cell title={fullDate(obj.last_modified)} className="text-sm text-kumo-subtle">
        {ago(obj.last_modified)}
      </Table.Cell>
      <Table.Cell>
        <div className="flex items-center justify-end gap-1">
          <a href={api.r2ObjectURL(acct, bucket, obj.key, true)} aria-label={`Download ${obj.key}`} className="inline-flex size-8 items-center justify-center rounded-md text-kumo-default hover:bg-kumo-tint">
            <DownloadSimpleIcon />
          </a>
          <Dialog.Root open={open} onOpenChange={setOpen}>
            <Dialog.Trigger render={(p) => <Button {...p} size="sm" variant="ghost" shape="square" icon={TrashIcon} aria-label={`Delete ${obj.key}`} />} />
            <Dialog size="sm" className="p-6">
              <Dialog.Title className="text-lg font-semibold">Delete {obj.key.slice(prefix.length)}?</Dialog.Title>
              <Dialog.Description className="mt-2 break-all text-kumo-subtle">
                {bucket}/{obj.key} is removed for good.
              </Dialog.Description>
              <div className="mt-6 flex justify-end gap-2">
                <Dialog.Close render={(p) => <Button {...p}>Cancel</Button>} />
                <Button variant="destructive" loading={busy} onClick={remove}>
                  Delete
                </Button>
              </div>
            </Dialog>
          </Dialog.Root>
        </div>
      </Table.Cell>
    </Table.Row>
  );
}
