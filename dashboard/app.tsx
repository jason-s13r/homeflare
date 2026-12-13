import { DiskPage } from "./pages/disk";
import { BindingsPage } from "./pages/bindings";
import { PodPage, PodsPage } from "./pages/pods";
import { KVNamespacePage, KVPage, WorkflowsPage } from "./pages/kv";
import { useEffect, useState } from "react";
import { Redirect, Route, Switch } from "wouter";
import { Loader } from "@cloudflare/kumo";
import { api, ApiError, type User } from "./api";
import { Shell } from "./components/shell";
import { SetupPage } from "./pages/setup";
import { LoginPage } from "./pages/login";
import { WorkersPage } from "./pages/workers";
import { NewWorkerPage } from "./pages/worker-new";
import { WorkerPage } from "./pages/worker";
import { TokensPage } from "./pages/tokens";
import { AboutPage } from "./pages/about";
import { GitAccountsPage } from "./pages/git-accounts";
import { S3BucketPage, S3Page } from "./pages/s3";
import { ServicePage, ServicesPage } from "./pages/services";
import { HomePage } from "./pages/home";
import {
  AllBuildsPage,
  AllLogsPage,
  AnalyticsPage,
} from "./pages/observability";
import { RoutesPage } from "./pages/routes";
import { ProcessesPage, ProcessPage } from "./pages/processes";
import { DNSPage, DomainPage, DomainsPage } from "./pages/dns";
import type { ProcessKind } from "./api";
import { D1DatabasePage, D1Page } from "./pages/d1";
import { R2BucketPage, R2Page } from "./pages/r2";
import { DurableObjectsPage } from "./pages/durable-objects";
import { DurableObjectPage } from "./pages/durable-object";
import { QueueDetailPage, QueuesPage } from "./pages/queues";
import { MediaPage } from "./pages/media";
import { AIPage } from "./pages/ai";
import { MCPPage } from "./pages/mcp";
import { WebhooksPage } from "./pages/webhooks";
import { BrowserPage } from "./pages/browser";
import { ContainersPage } from "./pages/containers";
import { StoragePage } from "./pages/storage";
import { PoolsPage, PoolPage } from "./pages/pools";
import { UsagePage } from "./pages/usage";

type Gate =
  | { kind: "loading" }
  | { kind: "setup" }
  | { kind: "login" }
  | { kind: "in"; user: User; domain: string; version: string };

export function App() {
  const [gate, setGate] = useState<Gate>({ kind: "loading" });

  const check = async () => {
    try {
      const status = await api.status();
      if (!status.set_up) return setGate({ kind: "setup" });
      const s = await api.session();
      setGate({
        kind: "in",
        user: s.user,
        domain: status.domain,
        version: status.version,
      });
    } catch (e) {
      if (e instanceof ApiError && e.status === 403)
        return setGate({ kind: "login" });
      setGate({ kind: "login" });
    }
  };
  useEffect(() => {
    check();
  }, []);

  switch (gate.kind) {
    case "loading":
      return (
        <div className="flex h-full items-center justify-center bg-kumo-canvas">
          <Loader size={24} />
        </div>
      );
    case "setup":
      return <SetupPage onDone={check} />;
    case "login":
      return <LoginPage onDone={check} />;
    case "in":
      return (
        <Shell
          user={gate.user}
          domain={gate.domain}
          version={gate.version}
          onLogout={() => setGate({ kind: "login" })}
        >
          <Switch>
            <Route path="/" component={HomePage} />
            <Route path="/logs" component={AllLogsPage} />
            <Route path="/analytics" component={AnalyticsPage} />
            <Route path="/builds" component={AllBuildsPage} />
            <Route path="/bindings" component={BindingsPage} />
            <Route path="/disk" component={DiskPage} />
            <Route path="/pods" component={PodsPage} />
            <Route path="/system/:tab?">{(p) => <PodPage key="system" name="homeflare" tab={p.tab} system />}</Route>
            <Route path="/pods/:name/:tab?">
              {(p) => <PodPage key={p.name} name={decodeURIComponent(p.name)} tab={p.tab} />}
            </Route>
            <Route path="/processes" component={ProcessesPage} />
            <Route path="/processes/:kind/:name">
              {(p) => (
                <ProcessPage
                  kind={p.kind as ProcessKind}
                  name={decodeURIComponent(p.name)}
                />
              )}
            </Route>
            <Route path="/workers">
              <WorkersPage domain={gate.domain} />
            </Route>
            <Route path="/workers/new" component={NewWorkerPage} />
            <Route path="/workers/:name/:tab?">
              {(p) => <WorkerPage key={p.name} name={decodeURIComponent(p.name)} tab={p.tab} />}
            </Route>
            <Route path="/pools">
              <PoolsPage domain={gate.domain} />
            </Route>
            <Route path="/pools/:name">{(p) => <PoolPage key={p.name} name={decodeURIComponent(p.name)} />}</Route>
            <Route path="/usage" component={UsagePage} />
            <Route path="/kv" component={KVPage} />
            <Route path="/kv/:id">{(p) => <KVNamespacePage id={p.id} />}</Route>
            <Route path="/workflows" component={WorkflowsPage} />
            <Route path="/d1" component={D1Page} />
            <Route path="/d1/:id">{(p) => <D1DatabasePage id={p.id} />}</Route>
            <Route path="/r2">
              <R2Page domain={gate.domain} />
            </Route>
            <Route path="/r2/:bucket">
              {(p) => <R2BucketPage bucket={p.bucket} domain={gate.domain} />}
            </Route>
            <Route path="/durable-objects" component={DurableObjectsPage} />
            <Route path="/durable-objects/:id">{(p) => <DurableObjectPage id={p.id} />}</Route>
            <Route path="/queues" component={QueuesPage} />
            <Route path="/queues/:name">{(p) => <QueueDetailPage name={decodeURIComponent(p.name)} />}</Route>
            <Route path="/media" component={MediaPage} />
            <Route path="/ai" component={AIPage} />
            <Route path="/browser" component={BrowserPage} />
            <Route path="/mcp" component={MCPPage} />
            <Route path="/webhooks" component={WebhooksPage} />
            <Route path="/containers" component={ContainersPage} />
            <Route path="/storage" component={StoragePage} />
            <Route path="/domains" component={DomainsPage} />
            <Route path="/domains/:zone">
              {(p) => <DomainPage zone={decodeURIComponent(p.zone)} />}
            </Route>
            <Route path="/dns" component={DNSPage} />
            <Route path="/services" component={ServicesPage} />
            <Route path="/services/:name/:tab?">
              {(p) => <ServicePage key={p.name} name={decodeURIComponent(p.name)} tab={p.tab} />}
            </Route>
            <Route path="/routes" component={RoutesPage} />
            <Route path="/s3" component={S3Page} />
            <Route path="/s3/:bucket">
              {(p) => <S3BucketPage bucket={p.bucket} />}
            </Route>
            <Route path="/git-accounts" component={GitAccountsPage} />
            <Route path="/tokens">
              <TokensPage domain={gate.domain} />
            </Route>
            <Route path="/about" component={AboutPage} />
            <Route>
              <Redirect to="/" />
            </Route>
          </Switch>
        </Shell>
      );
  }
}
