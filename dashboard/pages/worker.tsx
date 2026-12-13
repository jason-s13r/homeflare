import { IssuesTab } from "./worker-issues";
import { Badge, Banner, Breadcrumbs, Button, LayerCard, Loader, Tabs } from "@cloudflare/kumo";
import { ArrowSquareOutIcon, CodeIcon } from "@phosphor-icons/react";
import { api, appUrls, type App } from "../api";
import { Link, Redirect, useLocation } from "wouter";
import { legacyWorkerTab, useLoad, workerPath, workerTabs, type WorkerTab } from "../lib";
import { PageHeader } from "../components/page-header";
import { RuntimeBadge } from "../components/runtime-badge";
import { DeploymentsTab } from "./worker-deployments";
import { SecretsTab } from "./worker-secrets";
import { DomainsTab } from "./worker-domains";
import { LogsTab } from "./worker-logs";
import { BindingsList, OverviewTab } from "./worker-overview";
import { MetricsTab } from "./worker-metrics";
import { RuntimeTab } from "./worker-runtime";
import { EditorTab } from "./worker-editor";
import { BuildsTab } from "./worker-builds";
import { PowerSection, SettingsTab } from "./worker-settings";

export function WorkerPage({ name, tab: path }: { name: string; tab?: string }) {
  const { data: app, error, loading, reload } = useLoad(() => api.app(name), [name]);
  const [, navigate] = useLocation();
  const tab = (path ?? "overview") as WorkerTab;
  const setTab = (t: string) => navigate(workerPath(name, t as WorkerTab));

  // An old ?tab= link, or a tab that doesn't exist: go to its path.
  const query = new URLSearchParams(window.location.search);
  const old = query.get("tab");
  if (old !== null) {
    query.delete("tab");
    // ?tab=settings was Variables and Secrets, now part of Settings.
    const t = legacyWorkerTab[old] ?? old;
    return <Redirect replace to={workerPath(name, workerTabs.includes(t as WorkerTab) ? (t as WorkerTab) : "overview", query.toString())} />;
  }
  if (legacyWorkerTab[tab]) return <Redirect replace to={workerPath(name, legacyWorkerTab[tab])} />;
  if (!workerTabs.includes(tab)) return <Redirect replace to={workerPath(name)} />;
  // A pool's Worker has no runtime of its own: the pool's page has it.
  const inPool = app?.runtime_name === "pool";
  if (tab === "runtime" && inPool) return <Redirect replace to={workerPath(name, "settings")} />;
  if (tab === "edit") return <EditPage name={name} app={app} error={error} reload={reload} />;

  return (
    <>
      <PageHeader
        above={
          <Breadcrumbs>
            <Breadcrumbs.Link href="/workers">Workers</Breadcrumbs.Link>
            <Breadcrumbs.Separator />
            <Breadcrumbs.Current>{name}</Breadcrumbs.Current>
          </Breadcrumbs>
        }
        title={
          <span className="flex items-center gap-3">
            {name}
            {app && <RuntimeBadge runtime={app.runtime} app={app} />}
          </span>
        }
        description={app && <Overview app={app} />}
        actions={
          app?.current && (
            <>
              <Button icon={CodeIcon} onClick={() => navigate(workerPath(name, "edit"))}>
                Edit code
              </Button>
              {appUrls(app)[0] && (
                <Button icon={ArrowSquareOutIcon} onClick={() => window.open(appUrls(app)[0], "_blank", "noreferrer")}>
                  Visit
                </Button>
              )}
            </>
          )
        }
      />
      {error && <Banner variant="error">{error.message}</Banner>}
      {loading && !app && <Loader />}
      {app && (
        <>
          <div className="-mx-4 overflow-x-auto px-4 md:mx-0 md:px-0">
          <Tabs
            variant="underline"
            value={tab}
            onValueChange={(v) => setTab(String(v))}
            tabs={[
              { value: "overview", label: "Overview" },
              { value: "metrics", label: "Metrics" },
              { value: "deployments", label: "Deployments" },
              { value: "logs", label: "Logs" },
              { value: "issues", label: "Issues" },
              { value: "domains", label: "Domains" },
              ...(inPool ? [] : [{ value: "runtime", label: "Runtime" }]),
              { value: "settings", label: "Settings" },
            ]}
          />
          </div>
          <div className="mt-4">
            {tab === "overview" && <OverviewTab app={app} />}
            {tab === "metrics" && (
              <MetricsTab app={app} resources={{ kind: "container", name: `homeflare-runtime-${app.name}`, note: "Its runtime container, sampled every 10 seconds" }} />
            )}
            {tab === "deployments" && (
              <>
                <DeploymentsTab app={app} onChange={reload} />
                <BuildsTab app={app} onDeployed={reload} />
              </>
            )}
            {tab === "logs" && <LogsTab app={app} />}
            {tab === "issues" && <IssuesTab app={app} />}
            {tab === "domains" && <DomainsTab app={app} onChange={reload} />}
            {tab === "runtime" && <RuntimeTab app={app} onChange={reload} />}
            {tab === "settings" && (
              <>
                {inPool && <PowerSection app={app} onChange={reload} />}
                <SecretsTab app={app} onChange={reload} />
                <Section title="Bindings" description="Storage and services the Worker reaches through env. They come from its Wrangler config.">
                  <BindingsList app={app} />
                </Section>
                <SettingsTab app={app} onChange={reload} />
              </>
            )}
          </div>
        </>
      )}
    </>
  );
}

// The code editor, a page of its own: the Worker's tabs would only crowd it.
function EditPage({ name, app, error, reload }: { name: string; app?: App; error?: Error; reload: () => void }) {
  return (
    <>
      <PageHeader
        above={
          <Breadcrumbs>
            <Breadcrumbs.Link href="/workers">Workers</Breadcrumbs.Link>
            <Breadcrumbs.Separator />
            <Breadcrumbs.Link href={workerPath(name)}>{name}</Breadcrumbs.Link>
            <Breadcrumbs.Separator />
            <Breadcrumbs.Current>Edit code</Breadcrumbs.Current>
          </Breadcrumbs>
        }
        title="Edit code"
        description="The current deployment's files. Deploying makes a new deployment from them."
      />
      {error && <Banner variant="error">{error.message}</Banner>}
      {!app && !error && <Loader />}
      {app && <EditorTab app={app} onDeployed={reload} />}
    </>
  );
}

function Overview({ app }: { app: App }) {
  return (
    <span className="flex flex-wrap items-center gap-x-4 gap-y-1">
      {appUrls(app).length > 0 ? (
        appUrls(app).map((url) => (
          <a key={url} href={url} target="_blank" rel="noreferrer" className="text-kumo-link hover:underline">
            {url.replace(/^https:\/\//, "")}
          </a>
        ))
      ) : (
        <span className="text-sm text-kumo-subtle">No domain</span>
      )}
      {app.current?.env && <Badge variant="outline">env: {app.current.env}</Badge>}
      {app.runtime_name === "pool" && app.pool && (
        <span className="text-sm text-kumo-subtle">
          in pool{" "}
          <Link href={`/pools/${encodeURIComponent(app.pool)}`} className="text-kumo-link hover:underline">
            {app.pool}
          </Link>
        </span>
      )}
      <span className="text-sm text-kumo-subtle">
        {app.deployments.length} deployment{app.deployments.length === 1 ? "" : "s"}
      </span>
    </span>
  );
}

export function Section(props: { title: string; description?: string; actions?: React.ReactNode; children?: React.ReactNode }) {
  return (
    <LayerCard className="mb-6">
      <LayerCard.Secondary className="flex flex-wrap items-center justify-between gap-x-4 gap-y-3">
        <div className="min-w-0 flex-1 basis-64">
          <div className="font-medium">{props.title}</div>
          {props.description && <div className="text-sm text-kumo-subtle">{props.description}</div>}
        </div>
        {props.actions}
      </LayerCard.Secondary>
      {props.children && <LayerCard.Primary className="p-0">{props.children}</LayerCard.Primary>}
    </LayerCard>
  );
}
