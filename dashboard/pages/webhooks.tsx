import { Badge, Banner, Empty, LayerCard, Loader } from "@cloudflare/kumo";
import { WebhooksLogoIcon } from "@phosphor-icons/react";
import { Link } from "wouter";
import { api, type GitHook } from "../api";
import { useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { Copyable, PublicHostname } from "../components/public-hostname";

function Card(props: { title: string; children: React.ReactNode; flush?: boolean }) {
  return (
    <LayerCard className="p-0">
      <LayerCard.Secondary className="font-medium">{props.title}</LayerCard.Secondary>
      <LayerCard.Primary className={props.flush ? "p-0" : "space-y-3"}>{props.children}</LayerCard.Primary>
    </LayerCard>
  );
}

/** Git push webhooks: the Workers that build from git, and their public hostname. */
export function WebhooksPage() {
  const { data, error, reload } = useLoad(api.webhookSettings);
  return (
    <>
      <PageHeader
        title="Webhooks"
        description="Git hosts tell Homeflare about pushes with a webhook, and the Worker builds. Each Worker connected to git has its own webhook URL and secret, on its Builds tab."
      />
      {error && <Banner variant="error">{error.message}</Banner>}
      {!data ? (
        !error && <Loader />
      ) : (
        <div className="space-y-4">
          <Card title="Public hostname">
            <PublicHostname d={data} what="Webhooks" sub="homeflare-hooks" save={api.putWebhookSettings} onChange={reload}>
              A public hostname, through the Cloudflare Tunnel, that passes only webhook POSTs to Homeflare; anything else there gets a 404. Turn it on for
              git hosts on the internet, such as GitHub. While it's off, webhooks go to{" "}
              <code>{data.api_url.replace(/^https?:\/\//, "")}</code>, which only git hosts on your network reach.
            </PublicHostname>
          </Card>
          <Card title="Workers built from git" flush>
            {data.hooks.length === 0 ? (
              <Empty icon={<WebhooksLogoIcon size={40} className="text-kumo-inactive" />} title="No Workers are connected to git" />
            ) : (
              <div className="divide-y divide-kumo-line">
                {data.hooks.map((h) => (
                  <HookRow key={h.app} hook={h} />
                ))}
              </div>
            )}
          </Card>
        </div>
      )}
    </>
  );
}

function HookRow({ hook: h }: { hook: GitHook }) {
  const repo = h.repo.replace(/^https?:\/\//, "").replace(/\.git$/, "");
  return (
    <div className="space-y-2 p-4">
      <div className="flex flex-wrap items-center gap-2">
        <Link href={`/workers/${h.app}/builds`} className="font-medium">
          {h.app}
        </Link>
        {h.hook_stale ? (
          <Badge variant="error">Git host sends to the old URL: update it on the Builds tab</Badge>
        ) : h.hook_created ? (
          <Badge variant="success">Set up on the git host</Badge>
        ) : (
          <Badge variant="neutral">{h.poll ? "No webhook: polling instead" : "Set up by hand, or none"}</Badge>
        )}
      </div>
      <div className="text-sm text-kumo-subtle">
        <span className="break-all font-mono">{repo}</span> · {h.branch}
        {h.poll && " · checked every few minutes too"}
      </div>
      <Copyable label="Payload URL" text={h.webhook_url} />
    </div>
  );
}
