# Using Homeflare

## Deploying

**With Wrangler**, as you would to Cloudflare, pointed at Homeflare:

```sh
export CLOUDFLARE_API_BASE_URL=https://api.<domain>/client/v4
export CLOUDFLARE_API_TOKEN=<a token from API Tokens>
export CLOUDFLARE_ACCOUNT_ID=<an account ID from Pools>
npx wrangler deploy
```

`homeflare-wrangler` (installed into `~/.local/bin`) does the same without Node on the host, reading the token and account from `~/.config/homeflare/wrangler.env`.

Each pool is an account, and the Pools page lists their IDs. A pool's name also works as its ID: a new name creates a workerd pool (`CLOUDFLARE_ACCOUNT_ID=shop`). New Workers go to the pool `default` unless their account or the Dashboard picks another.

`deploy`, `versions`, `rollback`, `secret`, `secrets-store`, `tail`, `d1`, `kv` and `r2` work. Bindings: Durable Objects, D1, R2, KV, Queues, Workflows, Rate Limiting, Email Sending, Media Transformations, Images, Workers AI, Browser Rendering, Containers, Secrets Store, Worker Loaders, version metadata, vars, secrets and static assets. Others are refused by name.

**From git**: connect a repository in the Dashboard (Create → Import a repository). Pushes build and deploy like Cloudflare's Workers Builds, found by polling or a webhook. A static site needs no Wrangler config.

**By upload**: `POST` a tarball of the project to `/homeflare/v1/apps/<app>/deployments`.

Every deployment keeps its build, so any can be rolled back to. Variables and secrets are set in the Dashboard or with Wrangler.

## What else it does

![A Worker's overview](dashboard-worker.png)

- **Dashboard**: Home with Homeflare-wide usage; pools, each with its Workers, storage and usage; Workers with their metrics, logs, deployments, builds, domains, settings and an editor; D1, R2, Durable Objects, Queues and S3 browsers; account-wide logs and analytics; pods and processes; API tokens. It follows the system's light or dark setting.
- **Logs**: every request, cron run and alarm with its console output and trace, live in the Dashboard or `wrangler tail`. Kept 7 days.
- **Metrics and charts**: any time range, from 15 minutes to what the logs keep, or a custom from/to. Split a chart by path, status, method, Worker, exception or another field, compare it with the period before, a day earlier or a week earlier, and add your own charts: any measure of the logs (requests, errors, error rate, p50 to p99 duration), filtered and split, or the CPU, memory, network or disk of processes side by side. On Logs, the filters are in the address, so a link opens the same view, and you can save them by name.
- **Custom domains**: internal (on your network) or public (through the Cloudflare Tunnel). Homeflare writes Caddy's config, the DNS record and the tunnel route.
- **Services and routes**: Homeflare hostnames for things that aren't Workers (`jellyfin.<domain>` → a port on this machine), and redirects or path routes in front of any hostname.
- **Pods and processes**: CPU, memory, network and output of every container, pod and user service on the machine, grouped by pod or Quadlet app, with a diagram of each. Control your own from the Dashboard:
  - A container's or service's page has **Restart**, **Stop** and **Start**, through its systemd unit when it has one. A container alone in its pod restarts with the pod.
  - **Update image** pulls a newer image if the registry has one, and restarts the container to run it. A **new image** badge marks a container running an older image than its tag names.
  - A pod's page has **Restart all** (`systemctl --user restart <pod>-pod.service` for a Quadlet pod) and **Update images**, and **Start** when nothing in it runs.
  - Homeflare's own containers and pools keep their own controls.
- **Workers AI**: an `ai` binding runs on Homeflare's model gateway. Add providers on the Workers AI page: Ollama (on this machine or your network), any OpenAI-compatible API, Anthropic or Cloudflare Workers AI. Map the names Workers use (`@cf/meta/llama-3.1-8b-instruct`) to a provider's model, or name one directly (`ollama/qwen3:4b`). Text (with streaming and tools), embeddings, images and speech to text; results keep Workers AI's shapes.
- **Images**: an `images` binding resizes, crops, rotates, adjusts, watermarks (`draw`) and converts images (JPEG, PNG, WebP, AVIF, GIF) with ffmpeg in homeflare-media (`HOMEFLARE_MEDIA=on`), through workerd's own binding. `info()` reads an image's format and size.
- **Browser Rendering**: a `browser` binding opens headless Chromium in homeflare-browser (`HOMEFLARE_BROWSER=on`), through `@cloudflare/puppeteer` or `@cloudflare/playwright` as on Cloudflare. Each session is a browser of its own; it closes after its `keep_alive` without traffic.
- **R2's S3 API**: `https://<pool or account id>.r2.<domain>`, as `<account id>.r2.cloudflarestorage.com` is on Cloudflare, for `aws s3`, rclone, boto3 and other S3 clients (region `auto`, path-style). The access key ID is an API token's ID and the secret is the SHA-256 of its value; API Tokens shows both when you create one, and the token's R2 permissions apply. Objects, listings, ranges, copies, multipart uploads (a pool bucket's parts go straight into its store, at most 64 MiB each; a celld bucket's wait on the platform's disk), presigned URLs, and creating and deleting empty buckets. Bucket settings (CORS, lifecycle, ACLs) and versioning aren't available.
- **API tokens**: permission groups follow Cloudflare's names, with finer ones split from the broad groups (Workers Tail Read, Account Analytics Read, Workers Builds, Workers Routes, Workers AI, DNS, Homeflare Pools and Homeflare System); Workers Scripts and Homeflare Admin still grant everything they did. A token can be limited to chosen pools and Workers, as Cloudflare's token resources do (`com.cloudflare.api.account.<pool or Worker account id>`, and `com.homeflare.worker.<name>` for one Worker): it then reaches only their routes, lists only them, and can't reach Homeflare-wide pages (DNS, AI, pools, settings) or make a token reaching more. API Tokens can also turn on a public hostname for the API (through the Cloudflare Tunnel, such as `homeflare-api.<zone>`), for CI and scripts outside your network: it passes only `/client/v4` and `/homeflare/v1`, needs an API token for every call, and refuses password sign-in.
- **Webhooks** (account menu): the Workers built from git, each one's webhook URL and whether Homeflare set it up on the git host, and the public webhook hostname's switch.
- **MCP server**: `https://mcp.<domain>/mcp` lets MCP clients such as Claude read and run Homeflare through its API: Workers, logs, metrics, builds, storage and the rest. Clients sign in with your Homeflare password (OAuth, with a choice of everything, read only, or chosen permissions on chosen pools and Workers) and get an API token of their own, named `MCP: <client>`; an API token also works as a bearer token. Claude Code: `claude mcp add --transport http homeflare https://mcp.<domain>/mcp`. For Claude on claude.ai, turn on a public hostname on the MCP server page (account menu → MCP server): it passes only the MCP endpoint and its sign-in through the tunnel. Ten wrong passwords in 15 minutes pause sign-ins there for 15 minutes. Clients either register themselves (DCR) or use a published identity (client ID metadata documents, Claude's "Use Claude's published identity"): Homeflare fetches the client's metadata from its URL, from public addresses only, and the sign-in page names the domain that vouches for it.
- **Usage**: the month measured against Cloudflare's Workers plans, as a guide for moving there: all of Homeflare on Home, and each pool on its page.

![A Worker's metrics](dashboard-metrics.png)

## Differences from Cloudflare

- D1, KV and R2 belong to a pool, and only its Workers can bind them. Service bindings, queue consumers and Workflow bindings reach only Workers in the same pool.
- Vectorize, Hyperdrive, Analytics Engine, Stream and dispatch namespaces aren't available.
- Path and wildcard routes aren't served; routes map whole hostnames. Routes from a config become custom domains and stay when they leave it.
- D1 results list columns alphabetically. `vars` are strings (others become JSON text).
- A queue has one consumer, and no pull consumers. A pool queue's backlog can't be read, paused or purged yet.
- Workers AI runs the models your providers have, not Cloudflare's catalogue; `env.AI.gateway()` isn't available. Browser Rendering has no REST API (screenshot, PDF, markdown), only the binding. Images has no hosted images (upload, list), text, background removal, automatic border trim or repeated draws.

celld Workers differ in a few more ways: see [celld.md](celld.md).

## Not done yet

- **One machine**: no multi-node fleets or pools.
- **Sign-in**: no OIDC, and no `wrangler login` (use an API token).
- **Git**: Git accounts (GitHub, Forgejo, Gitea, GitLab) pick repositories and build from pushes, but there are no preview builds for branches and pull requests, and nothing reports back (PR comments, checks, commit statuses).
- **Routes**: path and wildcard routes aren't served; they could become rules.
- **Queues and Workflows**: no message history or Workflow run views; no backlog, pause or purge in pools.
- **Containers**: each Worker container has a size cap, but nothing caps them all together.
