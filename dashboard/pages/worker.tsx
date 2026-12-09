import { Badge, Banner, Breadcrumbs, Button, LayerCard, Loader, Tabs } from "@cloudflare/kumo";
import { ArrowSquareOutIcon } from "@phosphor-icons/react";
import { api, appUrls, type App } from "../api";
import { Redirect, useLocation } from "wouter";
import { legacyWorkerTab, useLoad, workerPath, workerTabs, type WorkerTab } from "../lib";
import { PageHeader } from "../components/page-header";
import { RuntimeBadge } from "../components/runtime-badge";
import { DeploymentsTab } from "./worker-deployments";
import { SecretsTab } from "./worker-secrets";
import { DomainsTab } from "./worker-domains";
import { LogsTab } from "./worker-logs";
import { OverviewTab } from "./worker-overview";
import { MetricsTab } from "./worker-metrics";
import { RuntimeTab } from "./worker-runtime";
import { EditorTab } from "./worker-editor";
import { BuildsTab } from "./worker-builds";
import { SettingsTab } from "./worker-settings";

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
    const t = legacyWorkerTab[old] ?? old;
    return <Redirect replace to={workerPath(name, workerTabs.includes(t as WorkerTab) ? (t as WorkerTab) : "overview", query.toString())} />;
  }
  if (!workerTabs.includes(tab)) return <Redirect replace to={workerPath(name)} />;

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
            appUrls(app)[0] && (
              <Button icon={ArrowSquareOutIcon} onClick={() => window.open(appUrls(app)[0], "_blank", "noreferrer")}>
                Visit
              </Button>
            )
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
              { value: "builds", label: "Builds" },
              { value: "editor", label: "Editor" },
              { value: "logs", label: "Logs" },
              { value: "domains", label: "Domains" },
              { value: "variables", label: "Variables and Secrets" },
              { value: "runtime", label: "Runtime" },
              { value: "settings", label: "Settings" },
            ]}
          />
          </div>
          <div className="mt-6">
            {tab === "overview" && <OverviewTab app={app} />}
            {tab === "metrics" && <MetricsTab app={app} />}
            {tab === "deployments" && <DeploymentsTab app={app} onChange={reload} />}
            {tab === "logs" && <LogsTab app={app} />}
            {tab === "domains" && <DomainsTab app={app} onChange={reload} />}
            {tab === "runtime" && <RuntimeTab app={app} />}
            {tab === "settings" && <SettingsTab app={app} onChange={reload} />}
            {tab === "builds" && <BuildsTab app={app} onDeployed={reload} />}
            {tab === "editor" && <EditorTab app={app} onDeployed={reload} />}
            {tab === "variables" && <SecretsTab app={app} onChange={reload} />}
          </div>
        </>
      )}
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
      <span className="text-sm text-kumo-subtle">
        {app.deployments.length} deployment{app.deployments.length === 1 ? "" : "s"}
      </span>
    </span>
  );
}

export function Section(props: { title: string; description?: string; actions?: React.ReactNode; children: React.ReactNode }) {
  return (
    <LayerCard className="mb-6">
      <LayerCard.Secondary className="flex items-center justify-between gap-4">
        <div>
          <div className="font-medium">{props.title}</div>
          {props.description && <div className="text-sm text-kumo-subtle">{props.description}</div>}
        </div>
        {props.actions}
      </LayerCard.Secondary>
      <LayerCard.Primary className="p-0">{props.children}</LayerCard.Primary>
    </LayerCard>
  );
}
