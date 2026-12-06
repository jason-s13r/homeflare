import { Fragment, type ReactNode } from "react";
import { Badge, Banner, Empty, LayerCard, Loader } from "@cloudflare/kumo";
import { NotebookIcon } from "@phosphor-icons/react";
import { api } from "../api";
import { useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { version as dashboardVersion } from "../package.json";

const repo = "https://github.com/jason-s13r/homeflare";

function Card(props: { title: string; children: ReactNode }) {
  return (
    <LayerCard className="p-0">
      <LayerCard.Secondary className="font-medium">{props.title}</LayerCard.Secondary>
      <LayerCard.Primary>{props.children}</LayerCard.Primary>
    </LayerCard>
  );
}

function Row(props: { label: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[7rem_1fr] gap-3 py-1 text-sm">
      <div className="text-kumo-subtle">{props.label}</div>
      <div className="min-w-0 break-all">{props.children}</div>
    </div>
  );
}

function External(props: { href: string; children: ReactNode }) {
  return (
    <a className="text-kumo-link hover:underline" href={props.href} target="_blank" rel="noreferrer">
      {props.children}
    </a>
  );
}

const isRelease = (v: string) => /^\d+\.\d+\.\d+$/.test(v);

/** A version, linked to its GitHub release when it is one (0.4.0, not 0.4.0-3-gabc1234). */
function ReleaseLink({ pkg, version }: { pkg: string; version: string }) {
  if (!isRelease(version)) return <>{version}</>;
  return <External href={`${repo}/releases/tag/${pkg}%40${version}`}>{version}</External>;
}

/** A git remote as a web address: git@host:owner/repo.git → https://host/owner/repo. */
export function webURL(source: string): string | undefined {
  let m = source.match(/^git@([^:]+):(.+?)(?:\.git)?\/?$/);
  if (m) return `https://${m[1]}/${m[2]}`;
  m = source.match(/^(?:ssh|git\+ssh):\/\/(?:[^@/]+@)?([^/:]+)(?::\d+)?\/(.+?)(?:\.git)?\/?$/);
  if (m) return `https://${m[1]}/${m[2]}`;
  m = source.match(/^(https?:\/\/.+?)(?:\.git)?\/?$/);
  return m?.[1];
}

export function AboutPage() {
  const { data, error, loading } = useLoad(api.about);
  return (
    <>
      <PageHeader title="About" description="The versions running here and what changed in them." />
      {error && <Banner variant="error">{error.message}</Banner>}
      {loading && !data && <Loader />}
      {data && (
        <div className="flex flex-col gap-4">
          <div className="grid gap-4 lg:grid-cols-2">
            <Card title="Homeflare">
              {/* Homeflare's version is the platform's; the Dashboard, bundled
                  in the platform image, has a version of its own. */}
              <Row label="Platform">
                <ReleaseLink pkg="platform" version={data.version} />
              </Row>
              <Row label="Dashboard">
                <ReleaseLink pkg="dashboard" version={dashboardVersion} />
              </Row>
              <Row label="Source">
                <External href={repo}>jason-s13r/homeflare</External>
              </Row>
            </Card>
            <CelldCard celld={data.celld} />
          </div>
          <div className="grid gap-4 lg:grid-cols-2">
            <Card title="Platform changelog">
              <Changelog markdown={data.changelogs.platform} />
            </Card>
            <Card title="Dashboard changelog">
              <Changelog markdown={data.changelogs.dashboard} />
            </Card>
          </div>
        </div>
      )}
    </>
  );
}

function CelldCard({ celld }: { celld: Awaited<ReturnType<typeof api.about>>["celld"] }) {
  const web = celld.source ? webURL(celld.source) : undefined;
  return (
    <Card title="celld">
      {celld.error && (
        <Banner variant="error" className="mb-2">
          Couldn't read {celld.image}: {celld.error}
        </Banner>
      )}
      <Row label="Version">{celld.version || "unknown"}</Row>
      <Row label="Source">
        {!celld.source ? "unknown" : web ? <External href={web}>{celld.source}</External> : celld.source}
      </Row>
      <Row label="Commit">
        {!celld.revision ? (
          "unknown"
        ) : web ? (
          <External href={`${web}/commit/${celld.revision}`}>
            <code>{celld.revision.slice(0, 12)}</code>
          </External>
        ) : (
          <code>{celld.revision.slice(0, 12)}</code>
        )}
      </Row>
      <Row label="Image">
        <code>{celld.image}</code>
      </Row>
      <Row label="Adds">
        {celld.features.length === 0 ? (
          <span className="text-kumo-subtle">nothing: upstream celld</span>
        ) : (
          <span className="flex flex-wrap gap-1">
            {celld.features.map((f) => (
              <Badge key={f} variant="outline">
                {f}
              </Badge>
            ))}
          </span>
        )}
      </Row>
    </Card>
  );
}

/** dispat's CHANGELOG.md: ## release headings, ### sections, - items. */
function Changelog({ markdown }: { markdown: string }) {
  if (!markdown.trim())
    return (
      <Empty
        icon={<NotebookIcon size={40} className="text-kumo-inactive" />}
        title="No releases yet"
        description="The changelog starts with the first release."
      />
    );
  const out: ReactNode[] = [];
  let items: string[] = [];
  const flush = () => {
    if (items.length)
      out.push(
        <ul key={out.length} className="mb-2 list-disc space-y-1 pl-5 text-sm">
          {items.map((t, i) => (
            <li key={i}>{inline(t)}</li>
          ))}
        </ul>,
      );
    items = [];
  };
  for (const raw of markdown.split("\n")) {
    const line = raw.trimEnd();
    const item = line.match(/^\s*[-*] (.*)$/);
    if (item) {
      items.push(item[1]);
      continue;
    }
    flush();
    if (!line.trim() || /^# /.test(line)) continue;
    const h = line.match(/^(#{2,6}) (.*)$/);
    if (h)
      out.push(
        h[1] === "##" ? (
          <h3 key={out.length} className="mt-4 mb-2 font-semibold first:mt-0">
            {inline(h[2])}
          </h3>
        ) : (
          <h4 key={out.length} className="mt-2 mb-1 text-sm font-medium text-kumo-subtle">
            {inline(h[2])}
          </h4>
        ),
      );
    else
      out.push(
        <p key={out.length} className="mb-2 text-sm">
          {inline(line)}
        </p>,
      );
  }
  flush();
  return <div className="max-h-[32rem] overflow-y-auto">{out}</div>;
}

/** `code`, **bold** and [links](https://…) in a line of text. */
function inline(text: string): ReactNode {
  const parts: ReactNode[] = [];
  const re = /`([^`]+)`|\*\*([^*]+)\*\*|\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)/g;
  let last = 0;
  for (let m = re.exec(text); m; m = re.exec(text)) {
    if (m.index > last) parts.push(text.slice(last, m.index));
    if (m[1] !== undefined) parts.push(<code key={m.index}>{m[1]}</code>);
    else if (m[2] !== undefined) parts.push(<strong key={m.index}>{m[2]}</strong>);
    else parts.push(<External key={m.index} href={m[4]}>{m[3]}</External>);
    last = re.lastIndex;
  }
  if (last < text.length) parts.push(text.slice(last));
  return <Fragment>{parts}</Fragment>;
}
