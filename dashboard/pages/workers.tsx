import { Link, useLocation } from "wouter";
import { Badge, Banner, Button, CodeBlock, Empty, LayerCard, Loader, Table } from "@cloudflare/kumo";
import { CodeIcon, PlusIcon } from "@phosphor-icons/react";
import { api, appUrls, type App } from "../api";
import { ago, fullDate, short, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { RuntimeBadge } from "../components/runtime-badge";
import { PoolTag } from "../components/pool-tag";

const deployCommand = (domain: string, accountId: string) => `export CLOUDFLARE_API_BASE_URL=https://api.${domain}/client/v4
export CLOUDFLARE_API_TOKEN=<an API token>
export CLOUDFLARE_ACCOUNT_ID=${accountId}
npx wrangler deploy`;

export function WorkersPage({ domain }: { domain: string }) {
  const { data, error, loading } = useLoad(api.apps);
  const account = useLoad(api.account);
  const all = (data ?? []).filter((a) => a.current || a.git);
  const apps = all.filter((a) => !a.archived);
  const archived = all.filter((a) => a.archived);
  const [, navigate] = useLocation();

  return (
    <>
      <PageHeader title="Workers" description="Apps running on this Homeflare: each on celld, on workerd, or in a workerd pool with others."
        actions={
          <Button variant="primary" icon={PlusIcon} onClick={() => navigate("/workers/new")}>
            Create
          </Button>
        }
      />
      {error && <Banner variant="error">{error.message}</Banner>}
      {loading && !data && <Loader />}
      {data && all.length === 0 && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty
              icon={<CodeIcon size={40} className="text-kumo-inactive" />}
              title="No Workers yet"
              description="Create one here from a template or upload, or deploy a Wrangler project with Wrangler pointed at this Homeflare (make a token under API Tokens)."
              contents={
                <div className="mt-2 w-full max-w-3xl text-left">
                  <CodeBlock lang="bash" code={deployCommand(domain, account.data?.id ?? "<account id>")} />
                </div>
              }
            />
          </LayerCard.Primary>
        </LayerCard>
      )}
      {apps.length > 0 && (
        <LayerCard className="p-0">
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Name</Table.Head>
                <Table.Head>Status</Table.Head>
                <Table.Head>Current version</Table.Head>
                <Table.Head>Last deployed</Table.Head>
                <Table.Head>URL</Table.Head>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {apps.map((a) => (
                <WorkerRow key={a.name} app={a} />
              ))}
            </Table.Body>
          </Table>
        </LayerCard>
      )}
      {archived.length > 0 && (
        <details className="mt-6">
          <summary className="cursor-pointer text-sm font-medium text-kumo-subtle">Archived ({archived.length})</summary>
          <LayerCard className="mt-2 p-0">
            <Table>
              <Table.Body>
                {archived.map((a) => (
                  <WorkerRow key={a.name} app={a} />
                ))}
              </Table.Body>
            </Table>
          </LayerCard>
        </details>
      )}
    </>
  );
}

function WorkerRow({ app }: { app: App }) {
  return (
    <Table.Row>
      <Table.Cell>
        <Link href={`/workers/${app.name}`} className="font-medium text-kumo-link hover:underline">
          {app.name}
        </Link>
        <PoolTag pool={app.pool} />
        {app.current?.env && (
          <Badge variant="outline" className="ml-2">
            {app.current.env}
          </Badge>
        )}
      </Table.Cell>
      <Table.Cell>
        {app.current ? <RuntimeBadge runtime={app.runtime} app={app} /> : <Badge variant="info">First build</Badge>}
      </Table.Cell>
      <Table.Cell>
        <code className="font-mono text-sm text-kumo-subtle">{short(app.current?.id)}</code>
      </Table.Cell>
      <Table.Cell>
        <span title={fullDate(app.current?.created_on)}>{ago(app.current?.created_on)}</span>
      </Table.Cell>
      <Table.Cell>
        {(() => {
          // With the default domain off, link the first custom domain instead.
          const url = appUrls(app)[0] ?? "";
          return url ? (
            <a href={url} target="_blank" rel="noreferrer" className="text-kumo-link hover:underline">
              {url.replace(/^https:\/\//, "")}
            </a>
          ) : (
            <span className="text-kumo-subtle">No domain</span>
          );
        })()}
      </Table.Cell>
    </Table.Row>
  );
}
