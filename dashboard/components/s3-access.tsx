import { useState } from "react";
import { Banner, Button, ClipboardText, CodeBlock, Dialog, Input, Select, Tabs } from "@cloudflare/kumo";
import { KeyIcon } from "@phosphor-icons/react";
import { api } from "../api";
import { notifyError } from "../lib";

// R2's permission groups (Workers R2 Storage Read / Write).
const R2_READ = "a1b6f3c0e1d24f7f9a2b3c4d5e6f700a";
const R2_WRITE = "a1b6f3c0e1d24f7f9a2b3c4d5e6f700b";

async function sha256Hex(s: string) {
  const d = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(s));
  return Array.from(new Uint8Array(d), (b) => b.toString(16).padStart(2, "0")).join("");
}

/** The S3 endpoint for a bucket's pool (or celld Worker): <name>.r2.<domain>. */
export function s3Endpoint(domain: string, owner?: string) {
  return `https://${owner || "<pool>"}.r2.${domain}`;
}

type Creds = { id: string; secret: string };

/**
 * S3 access: the endpoint, a way to make credentials (an API token limited to
 * R2, shown as an access key ID and secret), and client setups filled in.
 */
export function S3Access(props: { domain: string; owner?: string; bucket?: string }) {
  const [open, setOpen] = useState(false);
  const [creds, setCreds] = useState<Creds>();
  const [access, setAccess] = useState("write");
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [tab, setTab] = useState("rclone");
  const endpoint = s3Endpoint(props.domain, props.owner);
  const bucket = props.bucket ?? "<bucket>";

  const create = async () => {
    setBusy(true);
    try {
      const label = name.trim() || `S3: ${props.bucket ?? props.owner ?? "R2"}`;
      const t = await api.createToken(label, access === "write" ? [R2_WRITE] : [R2_READ]);
      setCreds({ id: t.id, secret: await sha256Hex(t.value ?? "") });
    } catch (e) {
      notifyError(e, "Couldn't create the credentials");
    } finally {
      setBusy(false);
    }
  };

  const id = creds?.id ?? "<access key id>";
  const secret = creds?.secret ?? "<secret access key>";
  const snippets: Record<string, { lang: "bash" | "ts"; code: string }> = {
    rclone: {
      lang: "bash",
      code: `# ~/.config/rclone/rclone.conf
[homeflare]
type = s3
provider = Cloudflare
access_key_id = ${id}
secret_access_key = ${secret}
endpoint = ${endpoint}
region = auto

# rclone ls homeflare:${bucket}`,
    },
    aws: {
      lang: "bash",
      code: `export AWS_ACCESS_KEY_ID=${id}
export AWS_SECRET_ACCESS_KEY=${secret}
export AWS_DEFAULT_REGION=auto
aws s3 ls s3://${bucket}/ --endpoint-url ${endpoint}`,
    },
    boto3: {
      lang: "bash",
      code: `import boto3
s3 = boto3.client("s3", endpoint_url="${endpoint}",
    aws_access_key_id="${id}", aws_secret_access_key="${secret}", region_name="auto")
print(s3.list_objects_v2(Bucket="${bucket}").get("Contents", []))`,
    },
    js: {
      lang: "ts",
      code: `// @aws-sdk/client-s3
const s3 = new S3Client({
  endpoint: "${endpoint}", region: "auto", forcePathStyle: true,
  credentials: { accessKeyId: "${id}", secretAccessKey: "${secret}" },
});
await s3.send(new ListObjectsV2Command({ Bucket: "${bucket}" }));`,
    },
  };

  return (
    <Dialog.Root
      open={open}
      onOpenChange={(o) => {
        setOpen(o);
        if (!o) setCreds(undefined);
      }}
    >
      <Dialog.Trigger render={(p) => <Button {...p} icon={KeyIcon}>S3 access</Button>} />
      <Dialog size="lg" className="max-h-[90vh] overflow-y-auto p-6">
        <Dialog.Title className="text-lg font-semibold">S3 access{props.bucket && ` to ${props.bucket}`}</Dialog.Title>
        <Dialog.Description className="mt-1 text-sm text-kumo-subtle">
          Any S3 client works: rclone, the AWS CLI, boto3, the AWS SDKs. Use path-style addressing and region <code>auto</code>.
        </Dialog.Description>
        <div className="mt-4 space-y-4">
          <div>
            <div className="mb-1 text-xs text-kumo-subtle">Endpoint</div>
            <ClipboardText text={endpoint} />
            <p className="mt-1 text-xs text-kumo-subtle">
              {props.owner
                ? `The pool's buckets are all at this endpoint; its account id works in place of ${props.owner} too.`
                : "One endpoint per pool: its name or its account id."}
            </p>
          </div>

          <div className="space-y-2 rounded-lg border border-kumo-line p-3">
            <div className="text-sm font-medium">Credentials</div>
            {creds ? (
              <>
                <Banner variant="alert">Copy the secret now: it won't be shown again.</Banner>
                <div className="text-xs text-kumo-subtle">Access key ID</div>
                <ClipboardText text={creds.id} />
                <div className="text-xs text-kumo-subtle">Secret access key</div>
                <ClipboardText text={creds.secret} />
                <p className="text-xs text-kumo-subtle">
                  It's an API token limited to R2: delete it on API tokens to revoke these. It reaches every bucket the token's permissions cover, not
                  only this one.
                </p>
              </>
            ) : (
              <>
                <p className="text-xs text-kumo-subtle">
                  Credentials are an API token's: the access key ID is its ID, the secret the SHA-256 of its value. Make a token limited to R2 here, or
                  use one you have (API tokens shows its S3 credentials when you create it).
                </p>
                <div className="flex flex-wrap items-end gap-2">
                  <Input className="w-56" label="Name" placeholder={`S3: ${props.bucket ?? props.owner ?? "R2"}`} value={name} onChange={(e) => setName(e.target.value)} />
                  <Select
                    label="Access"
                    className="w-40"
                    value={access}
                    onValueChange={(v) => setAccess(String(v))}
                    items={[
                      { value: "write", label: "Read and write" },
                      { value: "read", label: "Read only" },
                    ]}
                  />
                  <Button variant="primary" loading={busy} onClick={create}>
                    Create credentials
                  </Button>
                </div>
              </>
            )}
          </div>

          <div>
            <Tabs
              variant="underline"
              value={tab}
              onValueChange={(v) => setTab(String(v))}
              tabs={[
                { value: "rclone", label: "rclone" },
                { value: "aws", label: "AWS CLI" },
                { value: "boto3", label: "Python" },
                { value: "js", label: "JavaScript" },
              ]}
            />
            <div className="mt-3 min-w-0 overflow-x-auto [&_pre]:overflow-x-auto">
              <CodeBlock lang={snippets[tab].lang} code={snippets[tab].code} />
            </div>
          </div>
        </div>
        <div className="mt-6 flex justify-end">
          <Dialog.Close render={(p) => <Button {...p}>Done</Button>} />
        </div>
      </Dialog>
    </Dialog.Root>
  );
}
