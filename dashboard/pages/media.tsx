import { Link } from "wouter";
import { Badge, Banner, Button, Empty, LayerCard, Loader, Table } from "@cloudflare/kumo";
import { ArrowClockwiseIcon, FilmStripIcon } from "@phosphor-icons/react";
import { api, type MediaInfo } from "../api";
import { ago, fullDate, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { WorkerLink } from "./d1";
import { bytes } from "./r2";
import { StatTile } from "./worker-metrics";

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

const duration = (ms: number) => (ms >= 1000 ? `${(ms / 1000).toFixed(ms >= 10000 ? 0 : 1)}s` : `${Math.round(ms)}ms`);

const modeLabel: Record<string, string> = {
  frame: "Frame",
  video: "Clip",
  spritesheet: "Spritesheet",
  audio: "Audio",
  image: "Image",
  "image-info": "Image info",
  invalid: "Invalid request",
};

export function MediaPage() {
  const { data, error, loading, reload } = useLoad(api.media);
  return (
    <>
      <PageHeader
        title="Media and Images"
        description="Frames, clips, spritesheets and audio cut from videos for Workers with a media binding, and resized, converted and watermarked images for Workers with an images binding, made by ffmpeg in homeflare-media."
        actions={data && <Button icon={ArrowClockwiseIcon} shape="square" aria-label="Refresh" loading={loading} onClick={() => reload()} />}
      />
      {error && <Banner variant="error">{error.message}</Banner>}
      {loading && !data && <Loader />}
      {data && <MediaBody m={data} />}
    </>
  );
}

function MediaBody({ m }: { m: MediaInfo }) {
  const s = m.stats;
  const totals = Object.values(s?.modes ?? {}).reduce(
    (t, x) => ({ jobs: t.jobs + x.jobs, failures: t.failures + x.failures, ms: t.ms + x.total_ms }),
    { jobs: 0, failures: 0, ms: 0 },
  );
  return (
    <div className="flex flex-col gap-4">
      {!m.enabled && (
        <LayerCard>
          <LayerCard.Primary>
            <Empty
              icon={<FilmStripIcon size={40} className="text-kumo-inactive" />}
              title="Media Transformations is off"
              description="Set HOMEFLARE_MEDIA=on in homeflare.env, with HOMEFLARE_CELLD_SOURCE pointing at a celld that has the media binding, then run install.sh and restart the runtimes."
            />
          </LayerCard.Primary>
        </LayerCard>
      )}
      {m.enabled && !m.celld_binding && (
        <Banner variant="error">
          This installation's celld has no media binding, so Workers with one can't deploy. Build celld from a source that has it
          (HOMEFLARE_CELLD_SOURCE).
        </Banner>
      )}
      {m.enabled && m.error && <Banner variant="error">{m.error}</Banner>}

      {m.enabled && (
        <div className="flex flex-wrap gap-3">
          <StatTile label="Service" value={m.reachable ? (s && s.running > 0 ? `${s.running} running` : "Ready") : "Not answering"} />
          <StatTile label="Jobs" value={totals.jobs.toLocaleString()} />
          <StatTile label="Failed" value={totals.failures.toLocaleString()} />
          <StatTile label="Average time" value={totals.jobs ? duration(totals.ms / totals.jobs) : "—"} />
        </div>
      )}

      <div className="grid gap-4 md:grid-cols-2">
        <Card title="Workers">
          {m.workers.length === 0 ? (
            <Empty
              size="sm"
              title="No Workers bind it"
              description='A Worker gets one with "media": { "binding": "MEDIA" } or "images": { "binding": "IMAGES" } in its config.'
            />
          ) : (
            <ul className="divide-y divide-kumo-line text-sm">
              {m.workers.map((w) => (
                <li key={w.app + w.binding} className="flex items-center justify-between gap-2 px-4 py-2.5">
                  <WorkerLink name={w.app} />
                  <span className="font-mono text-xs text-kumo-subtle">env.{w.binding}</span>
                </li>
              ))}
            </ul>
          )}
        </Card>
        <Card
          title="Service"
          action={
            m.enabled && (
              <Link href={`/processes/${m.service_process}`} className="text-sm text-kumo-link hover:underline">
                Output and resources
              </Link>
            )
          }
        >
          <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 p-4 text-sm">
            <dt className="text-kumo-subtle">Address</dt>
            <dd className="font-mono text-xs">{m.url || "—"}</dd>
            <dt className="text-kumo-subtle">celld binding</dt>
            <dd>{m.celld_binding ? <Badge variant="primary">Available</Badge> : <Badge variant="neutral">Missing</Badge>}</dd>
            {s && (
              <>
                <dt className="text-kumo-subtle">Largest input</dt>
                <dd>{s.settings.max_input_mb.toLocaleString()} MB</dd>
                <dt className="text-kumo-subtle">Longest output</dt>
                <dd>{s.settings.max_output_s}s</dd>
                <dt className="text-kumo-subtle">Jobs at once</dt>
                <dd>{s.settings.concurrency}</dd>
                <dt className="text-kumo-subtle">Time limit</dt>
                <dd>{s.settings.timeout_s}s per job</dd>
                <dt className="text-kumo-subtle">Started</dt>
                <dd title={fullDate(s.started)}>{ago(s.started)}</dd>
              </>
            )}
          </dl>
        </Card>
      </div>

      {s && Object.keys(s.modes).length > 0 && (
        <Card title="By output">
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Output</Table.Head>
                <Table.Head className="text-right">Jobs</Table.Head>
                <Table.Head className="text-right">Failed</Table.Head>
                <Table.Head className="whitespace-nowrap text-right">Average time</Table.Head>
                <Table.Head className="hidden text-right md:table-cell">In</Table.Head>
                <Table.Head className="hidden text-right md:table-cell">Out</Table.Head>
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {Object.entries(s.modes)
                .sort((a, b) => b[1].jobs - a[1].jobs)
                .map(([mode, x]) => (
                  <Table.Row key={mode}>
                    <Table.Cell className="whitespace-nowrap">{modeLabel[mode] ?? mode}</Table.Cell>
                    <Table.Cell className="text-right tabular-nums">{x.jobs.toLocaleString()}</Table.Cell>
                    <Table.Cell className="text-right tabular-nums">{x.failures.toLocaleString()}</Table.Cell>
                    <Table.Cell className="text-right tabular-nums">{x.jobs ? duration(x.total_ms / x.jobs) : "—"}</Table.Cell>
                    <Table.Cell className="hidden whitespace-nowrap text-right tabular-nums md:table-cell">{bytes(x.bytes_in)}</Table.Cell>
                    <Table.Cell className="hidden whitespace-nowrap text-right tabular-nums md:table-cell">{bytes(x.bytes_out)}</Table.Cell>
                  </Table.Row>
                ))}
            </Table.Body>
          </Table>
          <p className="border-t border-kumo-line px-4 py-2 text-xs text-kumo-subtle">Since the service started.</p>
        </Card>
      )}

      {s && (
        <Card title="Recent jobs">
          {s.recent.length === 0 ? (
            <Empty size="sm" title="No jobs yet" />
          ) : (
            <Table>
              <Table.Header>
                <Table.Row>
                  <Table.Head>When</Table.Head>
                  <Table.Head>Output</Table.Head>
                  <Table.Head className="hidden text-right md:table-cell">In</Table.Head>
                  <Table.Head className="hidden text-right md:table-cell">Out</Table.Head>
                  <Table.Head className="text-right">Time</Table.Head>
                  <Table.Head>Result</Table.Head>
                </Table.Row>
              </Table.Header>
              <Table.Body>
                {s.recent.map((j, i) => (
                  <Table.Row key={j.at + i}>
                    <Table.Cell className="whitespace-nowrap text-sm" title={fullDate(j.at)}>
                      {ago(j.at)}
                    </Table.Cell>
                    <Table.Cell className="text-sm">
                      {modeLabel[j.mode] ?? (j.mode || "—")}
                      {j.format && <span className="text-kumo-subtle"> · {j.format}</span>}
                      {(j.width || j.height) && (
                        <span className="text-kumo-subtle">
                          {" "}
                          · {j.width || "auto"}×{j.height || "auto"}
                        </span>
                      )}
                    </Table.Cell>
                    <Table.Cell className="hidden whitespace-nowrap text-right tabular-nums md:table-cell">{bytes(j.bytes_in)}</Table.Cell>
                    <Table.Cell className="hidden whitespace-nowrap text-right tabular-nums md:table-cell">{j.error ? "—" : bytes(j.bytes_out)}</Table.Cell>
                    <Table.Cell className="whitespace-nowrap text-right tabular-nums">{duration(j.ms)}</Table.Cell>
                    <Table.Cell className="max-w-xs text-sm">
                      {j.error ? (
                        <span className="text-kumo-danger" title={j.error}>
                          {j.code} · {j.error}
                        </span>
                      ) : (
                        <Badge variant="primary">Done</Badge>
                      )}
                    </Table.Cell>
                  </Table.Row>
                ))}
              </Table.Body>
            </Table>
          )}
        </Card>
      )}
    </div>
  );
}
