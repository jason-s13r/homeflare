# Releases

Homeflare is versioned as one project: the platform and the Dashboard ship together and have no versions of their own. Each release is:

- a `vX.Y.Z` tag with an entry in [CHANGELOG.md](../CHANGELOG.md);
- its images on GHCR (`ghcr.io/jason-s13r/homeflare-*:X.Y.Z`);
- a [GitHub release](https://github.com/jason-s13r/homeflare/releases) with the same images attached as OCI archives (`podman load -i homeflare-platform-X.Y.Z.tar.gz`).

Releases run from Actions → Release with [dispat](https://github.com/yohimik/dispat), which reads the commits since the last tag, works out the next version and writes the changelog. `dispat status` and `dispat preview` show what the next release would be.

## Commits

Conventional commits, one line, a description of at most 100 characters:

- `feat: …` and `fix: …` go in the changelog. Unscoped, they release Homeflare unless they only touch `docs/`, `examples/`, Markdown or `LICENSE`.
- `feat(homeflare): …` releases Homeflare whatever the files.
- `chore: …` stays out of the changelog: refactors, and fixes to work not released yet.
- `chore(repo): …` releases nothing: repository chores, docs, CI.

`platform` and `dashboard` aren't scopes: dispat refuses them and the release stops. [dispat.yaml](../dispat.yaml) has the full configuration.
