import { useEffect, useMemo, useState } from "react";
import {
  Badge,
  Button,
  Checkbox,
  Input,
  Loader,
  Select,
} from "@cloudflare/kumo";
import {
  CaretDownIcon,
  CaretRightIcon,
  LockSimpleIcon,
  MagnifyingGlassIcon,
  PlusIcon,
  TrashIcon,
} from "@phosphor-icons/react";
import {
  api,
  type GitAccount,
  type GitConfig,
  type GitInput,
  type Repo,
} from "../api";
import { ago, useLoad } from "../lib";
import { AddAccount, providerName } from "../pages/git-accounts";

const URL_SOURCE = "url";

// The repository settings, as Cloudflare's "Build configuration": where the
// repository comes from (a connected account's repositories, or any URL),
// the branch, root directory, build and deploy commands, build variables.
export function GitForm({
  app,
  initial,
  submitLabel,
  busy,
  onSubmit,
  onCancel,
  onRepoPicked,
  children,
}: {
  onRepoPicked?: (r: Repo) => void;
  app?: string;
  initial?: GitConfig | null;
  submitLabel: string;
  busy?: boolean;
  onSubmit: (input: GitInput) => void;
  onCancel?: () => void;
  children?: React.ReactNode;
}) {
  const accounts = useLoad(api.gitAccounts);
  const [source, setSource] = useState<string>(
    initial ? initial.account_id || URL_SOURCE : "",
  );
  const [repo, setRepo] = useState(initial?.repo ?? "");
  const [branch, setBranch] = useState(initial?.branch ?? "");
  const [root, setRoot] = useState(initial?.root_dir ?? "");
  const [build, setBuild] = useState(initial?.build_command ?? "");
  const [deploy, setDeploy] = useState(initial?.deploy_command ?? "");
  const [output, setOutput] = useState(initial?.output_dir ?? "");
  const [token, setToken] = useState("");
  const [clearToken, setClearToken] = useState(false);
  const [poll, setPoll] = useState(initial?.poll ?? true);
  const [vars, setVars] = useState<[string, string][]>(
    Object.entries(initial?.vars ?? {}),
  );
  const [advanced, setAdvanced] = useState(
    !!(
      initial?.root_dir ||
      initial?.build_command ||
      initial?.deploy_command ||
      initial?.output_dir ||
      vars.length
    ),
  );

  // A new form starts on the first connected account, if there is one.
  useEffect(() => {
    if (source || !accounts.data) return;
    setSource(accounts.data[0]?.id ?? URL_SOURCE);
  }, [accounts.data, source]);

  const fromAccount = source !== "" && source !== URL_SOURCE;
  const repoOK = /^https?:\/\/[^\s/@]+\/\S+$/.test(repo.trim());
  const submit = () =>
    onSubmit({
      repo: repo.trim(),
      branch: branch.trim() || "main",
      root_dir: root.trim(),
      build_command: build.trim(),
      deploy_command: deploy.trim(),
      output_dir: output.trim(),
      vars: Object.fromEntries(
        vars.filter(([k]) => k.trim()).map(([k, v]) => [k.trim(), v]),
      ),
      poll,
      account_id: fromAccount ? source : "",
      token: fromAccount
        ? undefined
        : clearToken
          ? ""
          : token
            ? token
            : undefined,
    });

  const sourceItems: Record<string, string> = {
    ...Object.fromEntries(
      (accounts.data ?? []).map((a) => [
        a.id,
        `${a.login} on ${providerName[a.provider]}${a.provider === "forgejo" ? ` (${a.base_url.replace(/^https?:\/\//, "")})` : ""}`,
      ]),
    ),
    [URL_SOURCE]: "Any repository URL",
  };

  return (
    <form
      className="space-y-4"
      onSubmit={(e) => {
        e.preventDefault();
        if (repoOK) submit();
      }}
    >
      {children}
      <div className="flex flex-wrap items-end gap-2">
        <Select
          label="Repository from"
          className="w-80 max-w-full"
          items={sourceItems}
          value={source || URL_SOURCE}
          onValueChange={(v) => {
            setSource(String(v));
            if (String(v) !== source) setRepo("");
          }}
        />
        <AddAccount
          label="Connect account"
          variant="secondary"
          onAdded={(a: GitAccount) => {
            accounts.reload();
            setSource(a.id);
            setRepo("");
          }}
        />
      </div>

      {fromAccount ? (
        <RepoPicker
          accountId={source}
          selected={repo}
          onPick={(r) => {
            setRepo(r.clone_url);
            setBranch(r.default_branch);
            onRepoPicked?.(r);
          }}
        />
      ) : (
        <>
          <Input
            className="w-full max-w-2xl font-mono"
            label="Repository"
            description="Its https clone URL, from GitHub, Forgejo, Gitea, GitLab or any git server."
            placeholder="https://github.com/you/my-worker.git"
            value={repo}
            onChange={(e) => setRepo(e.target.value)}
            error={repo && !repoOK ? "Use the https:// clone URL." : undefined}
          />
          <Input
            className="w-full max-w-xl font-mono"
            type="password"
            autoComplete="off"
            label="Access token"
            description={
              initial?.has_token
                ? "A token is saved. Enter a new one to replace it."
                : "For a private repository not in a connected account: a token with read access, or user:token."
            }
            placeholder={initial?.has_token ? "••••••••" : "Optional"}
            value={token}
            onChange={(e) => setToken(e.target.value)}
            disabled={clearToken}
          />
          {initial?.has_token && (
            <Checkbox
              label="Remove the saved token"
              checked={clearToken}
              onCheckedChange={(v) => setClearToken(Boolean(v))}
            />
          )}
        </>
      )}

      <BranchSelect
        repo={repoOK ? repo.trim() : ""}
        accountId={fromAccount ? source : undefined}
        token={!fromAccount && token ? token : undefined}
        app={app}
        value={branch}
        onChange={setBranch}
      />

      <Checkbox
        label="Check the branch for new commits every few minutes (no webhook needed)"
        checked={poll}
        onCheckedChange={(v) => setPoll(Boolean(v))}
      />

      <button
        type="button"
        className="flex items-center gap-1 text-sm font-medium text-kumo-link"
        onClick={() => setAdvanced(!advanced)}
      >
        {advanced ? <CaretDownIcon /> : <CaretRightIcon />} Build settings
      </button>
      {advanced && (
        <div className="space-y-4 border-l-2 border-kumo-line pl-4">
          <Input
            className="w-full max-w-xl font-mono"
            label="Root directory"
            description="Where the Wrangler config is, if not at the top of the repository."
            placeholder="/"
            value={root}
            onChange={(e) => setRoot(e.target.value)}
          />
          <Input
            className="w-full max-w-xl font-mono"
            label="Build command"
            description="Runs after dependencies are installed (npm, pnpm, yarn or bun, from the lockfile)."
            placeholder="npm run build"
            value={build}
            onChange={(e) => setBuild(e.target.value)}
          />
          <Input
            className="w-full max-w-xl font-mono"
            label="Build output directory"
            description="For a static site with no Wrangler config: this folder (from the root directory) is deployed as static assets. Paths with no file get 404.html if there is one, otherwise index.html."
            placeholder="dist"
            value={output}
            onChange={(e) => setOutput(e.target.value)}
          />
          <Input
            className="w-full max-w-xl font-mono"
            label="Deploy command"
            description={
              output.trim()
                ? "Leave empty to deploy the output directory. A deploy command replaces that."
                : "It deploys to this Homeflare with a token that lasts as long as the build."
            }
            placeholder={
              output.trim()
                ? "deploy the output directory"
                : (initial?.default_deploy_command ?? "npx wrangler deploy")
            }
            value={deploy}
            onChange={(e) => setDeploy(e.target.value)}
          />
          <div>
            <div className="text-sm font-medium">Build variables</div>
            <div className="text-sm text-kumo-subtle">
              Environment variables for the build and deploy commands. The
              Worker's own variables are under Variables and Secrets.
            </div>
            <div className="mt-2 space-y-2">
              {vars.map(([k, v], i) => (
                <div key={i} className="flex items-center gap-2">
                  <Input
                    aria-label="Name"
                    className="w-48 font-mono"
                    placeholder="NAME"
                    value={k}
                    onChange={(e) =>
                      setVars(
                        vars.map((x, j) =>
                          j === i ? [e.target.value, x[1]] : x,
                        ),
                      )
                    }
                  />
                  <Input
                    aria-label="Value"
                    className="w-64 font-mono"
                    value={v}
                    onChange={(e) =>
                      setVars(
                        vars.map((x, j) =>
                          j === i ? [x[0], e.target.value] : x,
                        ),
                      )
                    }
                  />
                  <Button
                    type="button"
                    variant="ghost"
                    shape="square"
                    aria-label="Remove"
                    icon={TrashIcon}
                    onClick={() => setVars(vars.filter((_, j) => j !== i))}
                  />
                </div>
              ))}
              <Button
                type="button"
                size="sm"
                icon={PlusIcon}
                onClick={() => setVars([...vars, ["", ""]])}
              >
                Add variable
              </Button>
            </div>
          </div>
        </div>
      )}
      <div className="flex gap-2">
        <Button
          type="submit"
          variant="primary"
          disabled={!repoOK}
          loading={busy}
        >
          {submitLabel}
        </Button>
        {onCancel && (
          <Button type="button" onClick={onCancel}>
            Cancel
          </Button>
        )}
      </div>
    </form>
  );
}

// RepoPicker lists an account's repositories with a filter, newest first.
function RepoPicker({
  accountId,
  selected,
  onPick,
}: {
  accountId: string;
  selected: string;
  onPick: (r: Repo) => void;
}) {
  const repos = useLoad(() => api.accountRepos(accountId), [accountId]);
  const [q, setQ] = useState("");
  const shown = useMemo(() => {
    const needle = q.trim().toLowerCase();
    return (repos.data ?? []).filter(
      (r) => !needle || r.full_name.toLowerCase().includes(needle),
    );
  }, [repos.data, q]);

  return (
    <div>
      <div className="text-sm font-medium">Repository</div>
      <div className="mt-1 max-w-2xl overflow-hidden rounded-lg border border-kumo-line">
        <div className="flex items-center gap-2 border-b border-kumo-line px-3">
          <MagnifyingGlassIcon className="text-kumo-subtle" />
          <input
            aria-label="Search repositories"
            className="w-full bg-transparent py-2 text-sm outline-none"
            placeholder="Search repositories"
            value={q}
            onChange={(e) => setQ(e.target.value)}
          />
        </div>
        <ul className="max-h-72 overflow-y-auto">
          {repos.loading && !repos.data && (
            <li className="p-4">
              <Loader />
            </li>
          )}
          {repos.error && (
            <li className="p-3 text-sm text-kumo-danger">
              {repos.error.message}
            </li>
          )}
          {repos.data && shown.length === 0 && (
            <li className="p-3 text-sm text-kumo-subtle">
              No repositories match.
            </li>
          )}
          {shown.map((r) => {
            const on = r.clone_url === selected;
            return (
              <li key={r.clone_url}>
                <button
                  type="button"
                  onClick={() => onPick(r)}
                  aria-pressed={on}
                  className={`flex w-full items-center justify-between gap-3 border-b border-kumo-line px-3 py-2 text-left last:border-b-0 ${on ? "bg-kumo-tint" : "hover:bg-kumo-tint"}`}
                >
                  <span className="flex min-w-0 items-center gap-2">
                    <span
                      className={`truncate font-mono text-sm ${on ? "font-semibold" : ""}`}
                    >
                      {r.full_name}
                    </span>
                    {r.private && (
                      <Badge variant="outline">
                        <span className="inline-flex items-center gap-1">
                          <LockSimpleIcon /> private
                        </span>
                      </Badge>
                    )}
                  </span>
                  <span className="shrink-0 text-xs text-kumo-subtle">
                    {on ? "Selected" : ago(r.updated_at)}
                  </span>
                </button>
              </li>
            );
          })}
        </ul>
      </div>
    </div>
  );
}

// BranchSelect offers the repository's branches, read from git itself, and
// falls back to typing one if they can't be listed.
function BranchSelect({
  repo,
  accountId,
  token,
  app,
  value,
  onChange,
}: {
  repo: string;
  accountId?: string;
  token?: string;
  app?: string;
  value: string;
  onChange: (b: string) => void;
}) {
  const [list, setList] = useState<{ branches: string[]; default: string }>();
  const [error, setError] = useState<string>();
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    setList(undefined);
    setError(undefined);
    if (!repo) return;
    let stale = false;
    setLoading(true);
    const t = setTimeout(() => {
      api
        .branches({ repo, account_id: accountId, token, app })
        .then((res) => {
          if (stale) return;
          setList(res);
          if (!value || !res.branches.includes(value))
            onChange(res.default || res.branches[0] || "");
        })
        .catch((e: Error) => !stale && setError(e.message))
        .finally(() => !stale && setLoading(false));
    }, 400);
    return () => {
      stale = true;
      clearTimeout(t);
    };
    // Branches depend on where the repository is and how it's reached.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [repo, accountId, token, app]);

  if (list && list.branches.length > 0) {
    return (
      <Select
        label="Production branch"
        description="Pushes to this branch build and deploy the Worker."
        className="w-72 max-w-full font-mono"
        items={Object.fromEntries(
          list.branches.map((b) => [
            b,
            b === list.default ? `${b} (default)` : b,
          ]),
        )}
        value={value}
        onValueChange={(v) => onChange(String(v))}
      />
    );
  }
  return (
    <Input
      className="w-72 max-w-full font-mono"
      label="Production branch"
      description={
        loading
          ? "Looking up branches…"
          : error
            ? `Couldn't list branches (${error}); type the name.`
            : repo
              ? undefined
              : "Pick a repository to list its branches."
      }
      placeholder="main"
      value={value}
      onChange={(e) => onChange(e.target.value)}
    />
  );
}
