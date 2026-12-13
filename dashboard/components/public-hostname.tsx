import { useEffect, useState, type ReactNode } from "react";
import { Banner, Button, ClipboardText, Input, Select, Switch } from "@cloudflare/kumo";
import { api } from "../api";
import { notifyError, toasts, useLoad } from "../lib";

/** A public hostname setting: the MCP server's, the API's or the webhooks'. */
export type PublicHostnameSettings = {
  enabled: boolean;
  hostname: string;
  status?: string;
  error?: string;
  note?: string;
  warning?: string;
  tunnel: boolean;
};

/** A labelled value with a copy button, wrapping rather than cut off on a phone. */
export function Copyable({ label, text, empty }: { label: string; text?: string; empty?: string }) {
  return (
    <div className="space-y-1">
      <div className="text-sm text-kumo-subtle">{label}</div>
      {text ? (
        <ClipboardText text={text} className="w-full max-w-full [&_span]:break-all [&_span]:whitespace-normal" />
      ) : (
        <div className="text-sm text-kumo-subtle">{empty}</div>
      )}
    </div>
  );
}

const OTHER = "__other__";

/** The zone hostname h is in, of zones; "" when none. */
function zoneOf(h: string, zones: string[]) {
  return zones.filter((z) => h === z || h.endsWith("." + z)).sort((a, b) => b.length - a.length)[0] ?? "";
}

/**
 * Turns a public hostname through the Cloudflare Tunnel on and off, and
 * picks it as a subdomain of a Cloudflare zone (or any hostname).
 */
export function PublicHostname(props: {
  d: PublicHostnameSettings;
  /** What it's for, in toasts: "MCP", "The API", "Webhooks". */
  what: string;
  /** The subdomain suggested when there's none yet. */
  sub: string;
  save: (body: { enabled: boolean; hostname: string }) => Promise<PublicHostnameSettings>;
  onChange: () => void;
  children?: ReactNode;
}) {
  const { d } = props;
  const zoneList = useLoad(() => api.zones(), []);
  const zones = (zoneList.data?.domains ?? []).filter((z) => z.cloudflare).map((z) => z.name);
  const [zone, setZone] = useState<string>();
  const [sub, setSub] = useState("");
  const [other, setOther] = useState(d.hostname);
  const [busy, setBusy] = useState(false);
  // Split the saved hostname into a Cloudflare zone and its subdomain.
  useEffect(() => {
    if (!zoneList.data) return;
    const h = d.hostname;
    const z = h ? zoneOf(h, zones) : (zones[0] ?? "");
    setZone(z || OTHER);
    setSub(!h ? props.sub : h === z ? "" : h.slice(0, -(z.length + 1)));
    setOther(h);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [d.hostname, zoneList.data]);
  const picking = zone !== undefined && zone !== OTHER;
  const host = (picking ? (sub.trim() ? `${sub.trim()}.${zone}` : zone) : other.trim()).toLowerCase().replace(/\.$/, "");
  const save = async (enabled: boolean) => {
    setBusy(true);
    try {
      const res = await props.save({ enabled, hostname: host });
      toasts.add({ title: enabled ? `${props.what} is public at ${res.hostname}` : `${props.what}'s public hostname is off`, variant: "success" });
      props.onChange();
    } catch (e) {
      notifyError(e, `Couldn't change ${props.what}'s hostname`);
    } finally {
      setBusy(false);
    }
  };
  const renamed = d.enabled && host !== d.hostname;
  return (
    <div className="space-y-3">
      <Switch
        label="Reachable from the internet"
        checked={d.enabled}
        disabled={busy || (!d.tunnel && !d.enabled) || (!d.enabled && !host)}
        onCheckedChange={(on) => save(on)}
      />
      {props.children && <p className="text-xs text-kumo-subtle">{props.children}</p>}
      <div className="flex flex-wrap items-end gap-2">
        {picking && (
          <>
            <Input className="w-full font-mono md:w-56" label="Subdomain" placeholder={props.sub} value={sub} onChange={(e) => setSub(e.target.value)} />
            <span className="hidden pb-2 font-mono md:block">.</span>
          </>
        )}
        {zones.length > 0 && (
          <Select
            label="Domain"
            className="w-full md:w-56"
            items={{ ...Object.fromEntries(zones.map((z) => [z, z])), [OTHER]: "Another hostname…" }}
            value={zone ?? OTHER}
            onValueChange={(v) => setZone(String(v))}
          />
        )}
        {!picking && (
          <Input
            className="w-full font-mono md:w-72"
            label="Hostname"
            placeholder={`${props.sub}.example.com`}
            value={other}
            onChange={(e) => setOther(e.target.value)}
          />
        )}
        {renamed && (
          <Button size="sm" loading={busy} onClick={() => save(true)}>
            Rename
          </Button>
        )}
      </div>
      {picking && host && (
        <p className="text-xs text-kumo-subtle">
          The hostname will be <span className="font-mono">{host}</span>.
        </p>
      )}
      {!d.tunnel && <Banner variant="default">This needs a Cloudflare Tunnel: set TUNNEL_TOKEN and CF_API_TOKEN and re-run install.sh.</Banner>}
      {d.enabled && d.error && <Banner variant="error">{d.error}</Banner>}
      {d.enabled && d.warning && <Banner variant="alert">{d.warning}</Banner>}
      {d.enabled && d.note && <Banner variant="default">{d.note}</Banner>}
    </div>
  );
}
