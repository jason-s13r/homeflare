#!/usr/bin/env bash
# One Homeflare git build: clone, install dependencies, build, deploy.
#
# The platform writes $HF_BUILD_DIR/env (shell assignments, read once and
# deleted). This script appends its output to $HF_BUILD_DIR/log, writes the
# commit it built to $HF_BUILD_DIR/commit (sha, author, subject) and its exit
# code to $HF_BUILD_DIR/status.
set -uo pipefail

dir=${1:-${HF_BUILD_DIR:?HF_BUILD_DIR is not set}}
set -a
# shellcheck disable=SC1091
. "$dir/env"
set +a
rm -f "$dir/env"
exec >>"$dir/log" 2>&1

work=$(mktemp -d)
# shellcheck disable=SC2154
trap 'code=$?; rm -rf "$work"; echo "$code" >"$dir/status"' EXIT
set -e

step() { printf '\n\033[1m> %s\033[0m\n' "$*"; }
run() { printf '$ %s\n' "$*"; bash -c "$*"; }

[ -d /cache ] && export npm_config_cache=/cache/npm COREPACK_HOME=/cache/corepack YARN_CACHE_FOLDER=/cache/yarn PNPM_HOME=/cache/pnpm
export CI=true WRANGLER_SEND_METRICS=false

step "Cloning $HF_REPO ($HF_BRANCH)"
auth=()
if [ -n "${HF_GIT_TOKEN:-}" ]; then
	case $HF_GIT_TOKEN in
	*:*) cred=$HF_GIT_TOKEN ;;
	*) cred="x-access-token:$HF_GIT_TOKEN" ;;
	esac
	auth=(-c "http.extraHeader=Authorization: Basic $(printf %s "$cred" | base64 | tr -d '\n')")
	unset HF_GIT_TOKEN cred
fi
git init -q "$work/src"
cd "$work/src"
git remote add origin "$HF_REPO"
fetched=
if [ -n "${HF_COMMIT:-}" ]; then
	git "${auth[@]}" fetch -q --depth 1 --no-tags origin "$HF_COMMIT" && fetched=1 ||
		echo "Couldn't fetch $HF_COMMIT directly; fetching $HF_BRANCH"
fi
[ -n "$fetched" ] || git "${auth[@]}" fetch -q --depth 1 --no-tags origin "refs/heads/$HF_BRANCH"
git checkout -q FETCH_HEAD
git log -1 --format='%H%n%an%n%s' >"$dir/commit"
git log -1 --format='%h %s (%an)'
export WORKERS_CI=1 WORKERS_CI_BUILD_UUID=$HF_BUILD_ID WORKERS_CI_BRANCH=$HF_BRANCH
WORKERS_CI_COMMIT_SHA=$(git rev-parse HEAD)
export WORKERS_CI_COMMIT_SHA

top=$PWD
root=${HF_ROOT_DIR:-.}
cd "$root"

# In a monorepo the lockfile may sit at the top while the Worker is in a subfolder.
has_lock() {
	for f in pnpm-lock.yaml yarn.lock bun.lock bun.lockb package-lock.json; do
		[ -e "$1/$f" ] && return 0
	done
	return 1
}
lockdir=.
if ! has_lock . && has_lock "$top"; then lockdir=$top; fi
if [ -f "$lockdir/package.json" ] || [ -f package.json ]; then
	step "Installing dependencies"
	(
		cd "$lockdir"
		if [ -f pnpm-lock.yaml ]; then run corepack pnpm install --frozen-lockfile
		elif [ -f yarn.lock ]; then run "corepack yarn install --immutable || corepack yarn install --frozen-lockfile"
		elif [ -f bun.lock ] || [ -f bun.lockb ]; then run npx -y bun install --frozen-lockfile
		elif [ -f package-lock.json ]; then run npm ci
		else run npm install
		fi
	)
fi

if [ -n "${HF_BUILD_COMMAND:-}" ]; then
	step "Build"
	run "$HF_BUILD_COMMAND"
fi

step "Deploy"
if [ -n "${HF_DEPLOY_COMMAND:-}" ]; then
	run "$HF_DEPLOY_COMMAND"
elif [ -n "${HF_OUTPUT_DIR:-}" ]; then
	# A static site: deploy the output directory as an assets-only Worker
	# from a generated config, so the project needs no Wrangler config.
	# Like Cloudflare Pages, a 404.html makes missing paths a 404 page and
	# otherwise they get index.html (a single-page app).
	if [ ! -d "$HF_OUTPUT_DIR" ]; then
		echo "The output directory $root/$HF_OUTPUT_DIR doesn't exist; check the build command and output directory."
		exit 1
	fi
	export HF_STATIC_CONFIG=$work/static.wrangler.json HF_STATIC_DIR
	HF_STATIC_DIR=$(cd "$HF_OUTPUT_DIR" && pwd)
	node -e '
		const fs = require("fs"), dir = process.env.HF_STATIC_DIR;
		const notFound = fs.existsSync(dir + "/404.html") ? "404-page" : "single-page-application";
		const cfg = {
			name: process.env.HF_APP,
			compatibility_date: new Date().toISOString().slice(0, 10),
			assets: { directory: dir, not_found_handling: notFound },
		};
		// The repository itself as the site: leave out git and dependencies.
		const ignore = dir + "/.assetsignore";
		if (!fs.existsSync(ignore) && ["/.git", "/node_modules"].some((p) => fs.existsSync(dir + p)))
			fs.writeFileSync(ignore, ".git\nnode_modules\n");
		fs.writeFileSync(process.env.HF_STATIC_CONFIG, JSON.stringify(cfg, null, 2));
		console.log(`Deploying ${process.env.HF_OUTPUT_DIR} as static assets (missing paths: ${notFound})`);
	'
	run 'npx -y wrangler deploy --config "$HF_STATIC_CONFIG"'
else
	if [ ! -e wrangler.json ] && [ ! -e wrangler.jsonc ] && [ ! -e wrangler.toml ]; then
		echo "No Wrangler config in ${root}. For a static site, set the Worker's build output directory (e.g. dist) instead."
	fi
	run "npx wrangler deploy"
fi
