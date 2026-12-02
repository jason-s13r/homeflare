import { useState } from "react";
import { Button, Checkbox, Input } from "@cloudflare/kumo";
import { CaretDownIcon, CaretRightIcon, PlusIcon, TrashIcon } from "@phosphor-icons/react";
import type { GitConfig, GitInput } from "../api";

// The repository settings, as Cloudflare's "Build configuration": repository,
// branch, root directory, build and deploy commands, build variables, and a
// token for private repositories.
export function GitForm({
  initial,
  submitLabel,
  busy,
  onSubmit,
  onCancel,
  children,
}: {
  initial?: GitConfig | null;
  submitLabel: string;
  busy?: boolean;
  onSubmit: (input: GitInput) => void;
  onCancel?: () => void;
  children?: React.ReactNode;
}) {
  const [repo, setRepo] = useState(initial?.repo ?? "");
  const [branch, setBranch] = useState(initial?.branch ?? "main");
  const [root, setRoot] = useState(initial?.root_dir ?? "");
  const [build, setBuild] = useState(initial?.build_command ?? "");
  const [deploy, setDeploy] = useState(initial?.deploy_command ?? "");
  const [token, setToken] = useState("");
  const [clearToken, setClearToken] = useState(false);
  const [poll, setPoll] = useState(initial?.poll ?? true);
  const [vars, setVars] = useState<[string, string][]>(Object.entries(initial?.vars ?? {}));
  const [advanced, setAdvanced] = useState(!!(initial?.root_dir || initial?.build_command || initial?.deploy_command || vars.length));

  const repoOK = /^https?:\/\/[^\s/@]+\/\S+$/.test(repo.trim());
  const submit = () =>
    onSubmit({
      repo: repo.trim(),
      branch: branch.trim() || "main",
      root_dir: root.trim(),
      build_command: build.trim(),
      deploy_command: deploy.trim(),
      vars: Object.fromEntries(vars.filter(([k]) => k.trim()).map(([k, v]) => [k.trim(), v])),
      poll,
      token: clearToken ? "" : token ? token : initial ? undefined : null,
    });

  return (
    <form
      className="space-y-4"
      onSubmit={(e) => {
        e.preventDefault();
        if (repoOK) submit();
      }}
    >
      {children}
      <div className="grid gap-4 md:grid-cols-[1fr_12rem]">
        <Input
          className="w-full font-mono"
          label="Repository"
          description="Its https clone URL: GitHub, Forgejo, Gitea, GitLab or any git server."
          placeholder="https://github.com/you/my-worker.git"
          value={repo}
          onChange={(e) => setRepo(e.target.value)}
          error={repo && !repoOK ? "Use the https:// clone URL." : undefined}
        />
        <Input className="w-full font-mono" label="Branch" value={branch} onChange={(e) => setBranch(e.target.value)} />
      </div>
      <Input
        className="w-full max-w-xl font-mono"
        type="password"
        autoComplete="off"
        label="Access token"
        description={
          initial?.has_token
            ? "A token is saved. Enter a new one to replace it."
            : "For private repositories: a token with read access, or user:token. Public repositories need none."
        }
        placeholder={initial?.has_token ? "••••••••" : "Optional"}
        value={token}
        onChange={(e) => setToken(e.target.value)}
        disabled={clearToken}
      />
      {initial?.has_token && <Checkbox label="Remove the saved token" checked={clearToken} onCheckedChange={(v) => setClearToken(Boolean(v))} />}
      <Checkbox
        label="Check the branch for new commits every few minutes (no webhook needed)"
        checked={poll}
        onCheckedChange={(v) => setPoll(Boolean(v))}
      />

      <button type="button" className="flex items-center gap-1 text-sm font-medium text-kumo-link" onClick={() => setAdvanced(!advanced)}>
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
            label="Deploy command"
            description="It deploys to this Homeflare with a token that lasts as long as the build."
            placeholder={initial?.default_deploy_command ?? "npx wrangler deploy"}
            value={deploy}
            onChange={(e) => setDeploy(e.target.value)}
          />
          <div>
            <div className="text-sm font-medium">Build variables</div>
            <div className="text-sm text-kumo-subtle">Environment variables for the build and deploy commands. The Worker's own variables are under Variables and Secrets.</div>
            <div className="mt-2 space-y-2">
              {vars.map(([k, v], i) => (
                <div key={i} className="flex items-center gap-2">
                  <Input
                    aria-label="Name"
                    className="w-48 font-mono"
                    placeholder="NAME"
                    value={k}
                    onChange={(e) => setVars(vars.map((x, j) => (j === i ? [e.target.value, x[1]] : x)))}
                  />
                  <Input
                    aria-label="Value"
                    className="w-64 font-mono"
                    value={v}
                    onChange={(e) => setVars(vars.map((x, j) => (j === i ? [x[0], e.target.value] : x)))}
                  />
                  <Button variant="ghost" shape="square" aria-label="Remove" icon={TrashIcon} onClick={() => setVars(vars.filter((_, j) => j !== i))} />
                </div>
              ))}
              <Button size="sm" icon={PlusIcon} onClick={() => setVars([...vars, ["", ""]])}>
                Add variable
              </Button>
            </div>
          </div>
        </div>
      )}
      <div className="flex gap-2">
        <Button type="submit" variant="primary" disabled={!repoOK} loading={busy}>
          {submitLabel}
        </Button>
        {onCancel && <Button onClick={onCancel}>Cancel</Button>}
      </div>
    </form>
  );
}
