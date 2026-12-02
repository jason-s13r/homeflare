import { useEffect, useState } from "react";
import { Banner, Button, Input, Switch } from "@cloudflare/kumo";
import { api, type WebhookSettings } from "../api";
import { notifyError, toasts, useLoad } from "../lib";

// The public webhook hostname: on, git hosts on the internet can reach the
// webhook endpoint (and nothing else) through the Cloudflare Tunnel. It's
// one setting for every Worker.
export function WebhookEndpoint({ onChange }: { onChange?: () => void }) {
  const cur = useLoad(api.webhookSettings);
  const [host, setHost] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (cur.data) setHost(cur.data.hostname);
  }, [cur.data]);

  const save = async (enabled: boolean) => {
    setBusy(true);
    try {
      const res: WebhookSettings = await api.putWebhookSettings({ enabled, hostname: host.trim() });
      toasts.add({ title: enabled ? `Webhooks are public at ${res.hostname}` : "Public webhooks are off", variant: "success" });
      cur.reload();
      onChange?.();
    } catch (e) {
      notifyError(e, "Couldn't change the webhook hostname");
    } finally {
      setBusy(false);
    }
  };

  const d = cur.data;
  if (!d) return null;
  const renamed = d.enabled && host.trim() !== d.hostname;
  return (
    <div className="space-y-3 rounded-lg border border-kumo-line p-3">
      <Switch
        label="Receive webhooks from the internet"
        checked={d.enabled}
        disabled={busy || (!d.tunnel && !d.enabled) || (!d.enabled && !host.trim())}
        onCheckedChange={(on) => save(on)}
      />
      <p className="text-xs text-kumo-subtle">
        A public hostname, through the Cloudflare Tunnel, that passes only webhook POSTs to Homeflare; anything else there gets a 404. One hostname
        serves every Worker. While it's off, webhooks go to <code>{d.api_url.replace(/^https?:\/\//, "")}</code>, which only reaches git hosts on
        your network.
      </p>
      <div className="flex flex-wrap items-end gap-2">
        <Input
          className="w-72 font-mono"
          label="Hostname"
          placeholder="homeflare-hooks.example.com"
          value={host}
          onChange={(e) => setHost(e.target.value)}
        />
        {renamed && (
          <Button size="sm" loading={busy} onClick={() => save(true)}>
            Rename
          </Button>
        )}
      </div>
      {!d.tunnel && <Banner variant="default">This needs a Cloudflare Tunnel: set TUNNEL_TOKEN and CF_API_TOKEN and re-run install.sh.</Banner>}
      {d.enabled && d.error && <Banner variant="error">{d.error}</Banner>}
      {d.enabled && d.warning && <Banner variant="alert">{d.warning}</Banner>}
      {d.enabled && d.note && <Banner variant="default">{d.note}</Banner>}
    </div>
  );
}
