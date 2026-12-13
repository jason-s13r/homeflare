import { api } from "../api";
import { useLoad } from "../lib";
import { PublicHostname } from "./public-hostname";

// The public webhook hostname: on, git hosts on the internet can reach the
// webhook endpoint (and nothing else) through the Cloudflare Tunnel. It's
// one setting for every Worker.
export function WebhookEndpoint({ onChange }: { onChange?: () => void }) {
  const cur = useLoad(api.webhookSettings);
  const d = cur.data;
  if (!d) return null;
  return (
    <div className="rounded-lg border border-kumo-line p-3">
      <PublicHostname
        d={d}
        what="Webhooks"
        sub="homeflare-hooks"
        save={api.putWebhookSettings}
        onChange={() => {
          cur.reload();
          onChange?.();
        }}
      >
        A public hostname, through the Cloudflare Tunnel, that passes only webhook POSTs to Homeflare; anything else there gets a 404. One hostname serves
        every Worker. While it's off, webhooks go to <code>{d.api_url.replace(/^https?:\/\//, "")}</code>, which only reaches git hosts on your network.
      </PublicHostname>
    </div>
  );
}
