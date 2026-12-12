# celld Workers

Besides workerd pools, a Worker can run on [celld](https://celld.dev): one Worker in a celld fleet of its own, `homeflare-runtime-<app>`, started from the Quadlet template `homeflare-runtime@.container`. Its state lives in its fleet bucket. Each celld Worker costs a process of its own, which is why workerd pools are the default.

## Deploying to celld

A celld Worker is a pool of one, named after it. Deploy with `CLOUDFLARE_ACCOUNT_ID=celld_<worker>` (for example `celld_blog`), or pick celld for a Worker in Settings → Runtime. A celld pool takes only its own Worker. Moving a Worker between runtimes in Settings doesn't move its data; converting does (below).

```sh
systemctl --user status 'homeflare-runtime@*'
journalctl --user -u homeflare-runtime@hello -f
```

## Differences

- A D1 database, R2 bucket, KV namespace or queue belongs to the one Worker that binds it, and reaching its data (`d1 execute --remote`, `kv key get`, …) needs that Worker running.
- A D1 database created before any Worker binds it is held by a holding Worker, `d1-hold-<id>`, until one does.
- Secrets Store, Workers AI, Browser Rendering, Images, Worker Loaders and Workflow schedules are workerd only.
- WebCrypto can't import raw EC public keys; use JWK or SPKI.
- Worker containers share the user's Podman with their own containers.

## Converting to workerd

Settings → Convert to workerd moves a celld Worker, with its data, into a workerd pool of its own, named after it (same account ID). It stops the Worker, exports its fleet, deploys it into the pool, copies its R2 buckets and imports its D1 databases, KV namespaces and Durable Objects, showing each step as it goes. The Worker is offline until the pool serves.

- Durable Objects keep their IDs, including `newUniqueId()` ones an app has stored: the converted Worker's classes keep celld's namespace keys in workerd.
- Its queues go with it, dead-letter queues included, but pending messages and Workflow instances still running don't.
- If a step fails, or Homeflare restarts mid-way, the Worker goes back to celld with its fleet bucket unchanged. A failed run's export stays under `/builds/convert` for a look; the next successful one removes it.
- The celld fleet bucket is left as it was: delete it once you're happy with the pool.

`deploy/scripts/migrate-celld.sh` does the data part alone, for a Worker already moved into a pool.

## Homeflare's celld

celld is [jason-s13r/celld](https://github.com/jason-s13r/celld): upstream's v0.6.3 plus the patches Homeflare needs (its `HOMEFLARE.md` lists them). Upstream stopped at v0.6.3 with the workerd merge.

`deploy/runtime/Containerfile` pins a commit as `CELLD_IMAGE=ghcr.io/jason-s13r/homeflare-celld:<first 12 of the commit>`. A release publishes that image the first time it's pinned, built from the fork at that commit, and `install.sh` pulls it, or builds it when it isn't published. `HOMEFLARE_CELLD_IMAGE` picks another image; `HOMEFLARE_CELLD_SOURCE` (with `_REF` and `_PROFILE`), which wins, builds a celld locally into `localhost/homeflare-celld:<commit>-<profile>`.
