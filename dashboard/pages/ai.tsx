import { useEffect, useState, type FormEvent } from "react";
import { Badge, Banner, Button, Dialog, Empty, Input, LayerCard, Loader, Select, Table, Textarea } from "@cloudflare/kumo";
import { ArrowClockwiseIcon, PencilSimpleIcon, PlayIcon, PlusIcon, SparkleIcon, TrashIcon } from "@phosphor-icons/react";
import { api, type AIInfo, type AIModel, type AIProvider, type AITryResult } from "../api";
import { ago, fullDate, notifyError, toasts, useLoad } from "../lib";
import { PageHeader } from "../components/page-header";
import { WorkerLink } from "./d1";
import { cfModels, cfTask } from "../components/ai-catalogue";
import { StatTile } from "./worker-metrics";

function Card(props: { title: string; action?: React.ReactNode; children: React.ReactNode }) {
  return (
    <LayerCard className="p-0">
      <LayerCard.Secondary className="flex items-center justify-between gap-3">
        <div className="font-medium">{props.title}</div>
        {props.action}
      </LayerCard.Secondary>
      <LayerCard.Primary className="p-0">{props.children}</LayerCard.Primary>
    </LayerCard>
  );
}

const kindLabel: Record<string, string> = {
  openai: "OpenAI-compatible",
  ollama: "Ollama",
  anthropic: "Anthropic",
  cloudflare: "Cloudflare Workers AI",
};

const taskLabel: Record<string, string> = {
  "text-generation": "Text",
  "text-embeddings": "Embeddings",
  "text-to-image": "Image",
  "speech-recognition": "Speech to text",
};

/** Presets fill the provider dialog for the usual providers. */
const presets: Record<string, { label: string; id: string; kind: string; base: string; key: boolean }> = {
  openai: { label: "OpenAI", id: "openai", kind: "openai", base: "", key: true },
  anthropic: { label: "Anthropic", id: "anthropic", kind: "anthropic", base: "", key: true },
  ollama: { label: "Ollama", id: "ollama", kind: "ollama", base: "", key: false },
  openrouter: { label: "OpenRouter", id: "openrouter", kind: "openai", base: "https://openrouter.ai/api/v1", key: true },
  cloudflare: { label: "Cloudflare Workers AI", id: "cloudflare", kind: "cloudflare", base: "", key: true },
  custom: { label: "Another OpenAI-compatible API", id: "", kind: "openai", base: "", key: true },
};

const duration = (ms: number) => (ms >= 1000 ? `${(ms / 1000).toFixed(ms >= 10000 ? 0 : 1)}s` : `${Math.round(ms)}ms`);

export function AIPage() {
  const { data, error, loading, reload, setData } = useLoad(api.ai);
  return (
    <>
      <PageHeader
        title="Workers AI"
        description="Homeflare's model gateway. Workers' ai bindings run here on the providers you add: any OpenAI-compatible API, Ollama on this machine or your network, Anthropic or Cloudflare Workers AI."
        actions={data && <Button icon={ArrowClockwiseIcon} shape="square" aria-label="Refresh" loading={loading} onClick={() => reload()} />}
      />
      {error && <Banner variant="error">{error.message}</Banner>}
      {loading && !data && <Loader />}
      {data && <AIBody ai={data} setAI={setData} />}
    </>
  );
}

type Lists = Record<string, string[] | "loading" | "failed">;

/** Each provider's models, listed once the page opens. */
function useModelLists(ai: AIInfo) {
  const [lists, setLists] = useState<Lists>({});
  const ids = ai.providers.map((p) => p.id + p.base_url).join(",");
  useEffect(() => {
    setLists({});
    for (const p of ai.providers) {
      setLists((l) => ({ ...l, [p.id]: "loading" }));
      api
        .aiProviderModels(p.id)
        .then((names) => setLists((l) => ({ ...l, [p.id]: names })))
        .catch(() => setLists((l) => ({ ...l, [p.id]: "failed" })));
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ids]);
  return lists;
}

function CfNames() {
  return (
    <datalist id="ai-cf-names">
      {cfModels.map((m) => (
        <option key={m.name} value={m.name}>
          {taskLabel[m.task]}
        </option>
      ))}
    </datalist>
  );
}

function AIBody({ ai, setAI }: { ai: AIInfo; setAI: (a: AIInfo) => void }) {
  const [editing, setEditing] = useState<AIProvider | "new">();
  const lists = useModelLists(ai);
  const totals = ai.stats.models.reduce(
    (t, m) => ({ requests: t.requests + m.requests, errors: t.errors + m.errors, tokens: t.tokens + m.input_tokens + m.output_tokens }),
    { requests: 0, errors: 0, tokens: 0 },
  );
  const remove = async (p: AIProvider) => {
    if (!confirm(`Remove the provider ${p.id}? Workers naming it can't run until another provider takes its models.`)) return;
    try {
      setAI(await api.deleteAIProvider(p.id));
      toasts.add({ title: `${p.id} removed`, variant: "success" });
    } catch (err) {
      notifyError(err, "Couldn't remove the provider");
    }
  };
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap gap-3">
        <StatTile label="Providers" value={ai.providers.length.toLocaleString()} />
        <StatTile label="Requests" value={totals.requests.toLocaleString()} />
        <StatTile label="Failed" value={totals.errors.toLocaleString()} />
        <StatTile label="Tokens" value={totals.tokens.toLocaleString()} />
      </div>

      <Card
        title="Providers"
        action={
          <Button size="sm" icon={PlusIcon} onClick={() => setEditing("new")}>
            Add provider
          </Button>
        }
      >
        {ai.providers.length === 0 ? (
          <Empty
            icon={<SparkleIcon size={40} className="text-kumo-inactive" />}
            title="No providers yet"
            description="Add one, such as Ollama or an API you have a key for. Workers with an ai binding run their models on it."
          />
        ) : (
          <Table>
            <Table.Header>
              <Table.Row>
                <Table.Head>Name</Table.Head>
                <Table.Head>Kind</Table.Head>
                <Table.Head className="hidden md:table-cell">Address</Table.Head>
                <Table.Head>Key</Table.Head>
                <Table.Head />
              </Table.Row>
            </Table.Header>
            <Table.Body>
              {ai.providers.map((p) => (
                <Table.Row key={p.id}>
                  <Table.Cell className="font-mono text-sm">
                    {p.id}
                    {ai.default === p.id && (
                      <Badge variant="primary" className="ml-2">
                        Default
                      </Badge>
                    )}
                  </Table.Cell>
                  <Table.Cell className="text-sm">{kindLabel[p.kind] ?? p.kind}</Table.Cell>
                  <Table.Cell className="hidden max-w-xs truncate font-mono text-xs text-kumo-subtle md:table-cell" title={p.base_url || p.default_base_url}>
                    {p.base_url || p.default_base_url}
                  </Table.Cell>
                  <Table.Cell>{p.has_key ? <Badge variant="neutral">Set</Badge> : <span className="text-sm text-kumo-subtle">None</span>}</Table.Cell>
                  <Table.Cell>
                    <div className="flex justify-end gap-1">
                      <Button size="sm" variant="ghost" shape="square" icon={PencilSimpleIcon} aria-label={`Edit ${p.id}`} onClick={() => setEditing(p)} />
                      <Button size="sm" variant="ghost" shape="square" icon={TrashIcon} aria-label={`Remove ${p.id}`} onClick={() => remove(p)} />
                    </div>
                  </Table.Cell>
                </Table.Row>
              ))}
            </Table.Body>
          </Table>
        )}
      </Card>

      <CfNames />
      {ai.providers.length > 0 && <Routing ai={ai} setAI={setAI} lists={lists} />}
      {ai.providers.length > 0 && <Compare ai={ai} setAI={setAI} lists={lists} />}
      {ai.providers.length > 0 && <TryIt ai={ai} />}

      <div className="grid gap-4 md:grid-cols-[1fr_2fr]">
        <Card title="Workers">
          {ai.workers.length === 0 ? (
            <Empty size="sm" title="No Workers bind it" description='A Worker gets one with "ai": { "binding": "AI" } in its config.' />
          ) : (
            <ul className="divide-y divide-kumo-line text-sm">
              {ai.workers.map((w) => (
                <li key={w.app + w.binding} className="flex items-center justify-between gap-2 px-4 py-2.5">
                  <WorkerLink name={w.app} />
                  <span className="font-mono text-xs text-kumo-subtle">env.{w.binding}</span>
                </li>
              ))}
            </ul>
          )}
        </Card>
        <Recent ai={ai} />
      </div>

      {editing && (
        <ProviderDialog
          provider={editing === "new" ? undefined : editing}
          onClose={() => setEditing(undefined)}
          onSaved={(a) => {
            setAI(a);
            setEditing(undefined);
          }}
        />
      )}
    </div>
  );
}

function ProviderDialog({ provider, onClose, onSaved }: { provider?: AIProvider; onClose: () => void; onSaved: (a: AIInfo) => void }) {
  const [preset, setPreset] = useState("ollama");
  const [id, setID] = useState(provider?.id ?? presets.ollama.id);
  const [kind, setKind] = useState(provider?.kind ?? presets.ollama.kind);
  const [base, setBase] = useState(provider?.base_url ?? presets.ollama.base);
  const [account, setAccount] = useState(provider?.account_id ?? "");
  const [key, setKey] = useState("");
  const [busy, setBusy] = useState(false);
  const pick = (name: string) => {
    const p = presets[name];
    setPreset(name);
    setID(p.id);
    setKind(p.kind);
    setBase(p.base);
  };
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      const name = id.trim().toLowerCase();
      const a = await api.putAIProvider(name, { kind, base_url: base.trim(), account_id: account.trim(), ...(key.trim() ? { key: key.trim() } : {}) });
      toasts.add({ title: provider ? `${name} saved` : `${name} added`, variant: "success" });
      onSaved(a);
    } catch (err) {
      notifyError(err, "Couldn't save the provider");
    } finally {
      setBusy(false);
    }
  };
  const clearKey = async () => {
    if (!provider) return;
    setBusy(true);
    try {
      onSaved(await api.putAIProvider(provider.id, { kind, base_url: base.trim(), account_id: account.trim(), clear_key: true }));
      toasts.add({ title: `${provider.id}'s key removed`, variant: "success" });
    } catch (err) {
      notifyError(err, "Couldn't remove the key");
    } finally {
      setBusy(false);
    }
  };
  const needsKey = provider ? kind !== "ollama" : presets[preset].key;
  return (
    <Dialog.Root open onOpenChange={(o) => !o && onClose()}>
      <Dialog size="lg" className="p-6">
        <Dialog.Title className="text-lg font-semibold">{provider ? `${provider.id} settings` : "Add a provider"}</Dialog.Title>
        <Dialog.Description className="mt-1 text-sm text-kumo-subtle">
          Its name prefixes model names, so a Worker can run any of its models as <span className="font-mono">{id || "name"}/model</span>.
        </Dialog.Description>
        <form className="mt-4 space-y-4" onSubmit={submit}>
          {!provider && (
            <Select
              label="Provider"
              items={Object.fromEntries(Object.entries(presets).map(([k, p]) => [k, p.label]))}
              value={preset}
              onValueChange={(v) => pick(String(v))}
            />
          )}
          <div className="grid gap-3 sm:grid-cols-2">
            <Input
              className="w-full font-mono"
              label="Name"
              placeholder="ollama"
              value={id}
              onChange={(e) => setID(e.target.value)}
              disabled={!!provider}
              required
            />
            <Select label="API" items={kindLabel} value={kind} onValueChange={(v) => setKind(String(v))} />
          </div>
          {kind === "cloudflare" && (
            <Input className="w-full font-mono" label="Cloudflare account ID" value={account} onChange={(e) => setAccount(e.target.value)} required />
          )}
          <div>
            <Input
              className="w-full font-mono"
              label="Address (optional)"
              placeholder={kind === "ollama" ? "http://nas.lan:11434/v1" : "the provider's own API"}
              value={base}
              onChange={(e) => setBase(e.target.value)}
            />
            <p className="mt-1 text-xs text-kumo-subtle">
              {kind === "ollama"
                ? "Empty means Ollama on this machine (host.containers.internal:11434). For another machine, give its address ending in /v1."
                : kind === "openai"
                  ? "Empty means OpenAI. For another compatible API (OpenRouter, Groq, LM Studio, vLLM), give its base URL ending in /v1."
                  : "Empty means the provider's own API."}
            </p>
          </div>
          <div>
            <Input
              className="w-full font-mono"
              label={provider?.has_key ? "New API key (empty keeps the current one)" : needsKey ? "API key" : "API key (optional)"}
              type="password"
              autoComplete="off"
              value={key}
              onChange={(e) => setKey(e.target.value)}
              required={!provider && needsKey}
            />
            <p className="mt-1 text-xs text-kumo-subtle">Stored encrypted. It's never shown again.</p>
          </div>
          <div className="flex items-center gap-2">
            {provider?.has_key && (
              <Button type="button" variant="secondary" onClick={clearKey} disabled={busy}>
                Remove key
              </Button>
            )}
            <span className="flex-1" />
            <Button type="button" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" variant="primary" loading={busy}>
              {provider ? "Save" : "Add provider"}
            </Button>
          </div>
        </form>
      </Dialog>
    </Dialog.Root>
  );
}

const NONE = "__none__";

/** Model names Workers use, and where names nothing matches go. */
function Routing({ ai, setAI, lists }: { ai: AIInfo; setAI: (a: AIInfo) => void; lists: Lists }) {
  const [rows, setRows] = useState<AIModel[]>(ai.models);
  const [def, setDef] = useState(ai.default || NONE);
  const [defModel, setDefModel] = useState(ai.default_model);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    setRows(ai.models);
    setDef(ai.default || NONE);
    setDefModel(ai.default_model);
  }, [ai]);
  const dirty =
    JSON.stringify(rows) !== JSON.stringify(ai.models) || (def === NONE ? "" : def) !== ai.default || defModel !== ai.default_model;
  const set = (i: number, patch: Partial<AIModel>) => setRows((r) => r.map((m, j) => (i === j ? { ...m, ...patch } : m)));
  const save = async () => {
    setBusy(true);
    try {
      setAI(await api.putAIRouting(rows, def === NONE ? "" : def, def === NONE ? "" : defModel));
      toasts.add({ title: "Models saved", variant: "success" });
    } catch (err) {
      notifyError(err, "Couldn't save the models");
    } finally {
      setBusy(false);
    }
  };
  const providers = Object.fromEntries(ai.providers.map((p) => [p.id, p.id]));
  const datalist = (provider: string) => {
    const l = lists[provider];
    return Array.isArray(l) ? (
      <datalist id={`ai-models-${provider}`}>
        {l.map((n) => (
          <option key={n} value={n} />
        ))}
      </datalist>
    ) : null;
  };
  return (
    <Card
      title="Models"
      action={
        <div className="flex gap-2">
          <Button
            size="sm"
            icon={PlusIcon}
            onClick={() => setRows((r) => [...r, { name: "", provider: ai.default || ai.providers[0].id, model: "" }])}
          >
            Add model
          </Button>
          <Button size="sm" variant="primary" disabled={!dirty} loading={busy} onClick={save}>
            Save
          </Button>
        </div>
      }
    >
      <p className="px-4 pt-3 text-sm text-kumo-subtle">
        A Worker's <span className="font-mono">env.AI.run(name, inputs)</span> runs the model set for that name, such as{" "}
        <span className="font-mono">@cf/meta/llama-3.1-8b-instruct</span> on Ollama's <span className="font-mono">llama3.1:8b</span>. Names like{" "}
        <span className="font-mono">ollama/qwen3:4b</span> go straight to that provider; any other name goes to the default.
      </p>
      <div className="flex flex-col gap-2 p-4">
        {rows.length === 0 && <p className="text-sm text-kumo-subtle">No model names yet.</p>}
        {rows.map((m, i) => (
          <div key={i} className="grid items-end gap-2 md:grid-cols-[2fr_1fr_2fr_1fr_auto]">
            <Input
              className="w-full font-mono"
              label={i === 0 ? "Name Workers use" : undefined}
              aria-label="Name Workers use"
              placeholder="@cf/meta/llama-3.1-8b-instruct"
              list="ai-cf-names"
              value={m.name}
              onChange={(e) => {
                const task = cfTask(e.target.value);
                set(i, task ? { name: e.target.value, task: task === "text-generation" ? undefined : task } : { name: e.target.value });
              }}
            />
            <Select
              label={i === 0 ? "Provider" : undefined}
              aria-label="Provider"
              items={providers}
              value={m.provider}
              onValueChange={(v) => set(i, { provider: String(v) })}
            />
            <div>
              <Input
                className="w-full font-mono"
                label={i === 0 ? "Provider's model" : undefined}
                aria-label="Provider's model"
                placeholder={lists[m.provider] === "loading" ? "Loading its models…" : "llama3.1:8b"}
                list={`ai-models-${m.provider}`}
                value={m.model}
                onChange={(e) => set(i, { model: e.target.value })}
              />
              {datalist(m.provider)}
            </div>
            <Select
              label={i === 0 ? "Task" : undefined}
              aria-label="Task"
              items={taskLabel}
              value={m.task || "text-generation"}
              onValueChange={(v) => set(i, { task: v === "text-generation" ? undefined : String(v) })}
            />
            <Button variant="ghost" shape="square" icon={TrashIcon} aria-label="Remove" onClick={() => setRows((r) => r.filter((_, j) => j !== i))} />
          </div>
        ))}
        <div className="mt-2 grid items-end gap-2 border-t border-kumo-line pt-4 md:grid-cols-[1fr_2fr]">
          <Select
            label="Any other name goes to"
            items={{ [NONE]: "Nowhere (an error)", ...providers }}
            value={def}
            onValueChange={(v) => setDef(String(v))}
          />
          {def !== NONE && (
            <div>
              <Input
                className="w-full font-mono"
                label="As the model (optional)"
                placeholder="the name the Worker gave"
                list={`ai-models-${def}`}
                value={defModel}
                onChange={(e) => setDefModel(e.target.value)}
              />
              {datalist(def)}
            </div>
          )}
        </div>
        {Object.entries(lists).map(
          ([p, l]) =>
            l === "failed" && (
              <p key={p} className="text-xs text-kumo-danger">
                {p}'s models couldn't be listed; type the model's name.
              </p>
            ),
        )}
      </div>
    </Card>
  );
}

type Run = { target: string; ms?: number; text?: string; tokens?: number; error?: string; busy?: boolean };

/** Side by side: one prompt to several models, then map a name to the best. */
function Compare({ ai, setAI, lists }: { ai: AIInfo; setAI: (a: AIInfo) => void; lists: Lists }) {
  const [picked, setPicked] = useState<string[]>([]);
  const [filter, setFilter] = useState("");
  const [prompt, setPrompt] = useState("Explain what a Durable Object is in two sentences.");
  const [runs, setRuns] = useState<Run[]>([]);
  const targets = ai.providers.flatMap((p) => {
    const l = lists[p.id];
    return Array.isArray(l) ? l.map((m) => `${p.id}/${m}`) : [];
  });
  const shown = targets.filter((t) => t.toLowerCase().includes(filter.toLowerCase())).slice(0, 60);
  const toggle = (t: string) => setPicked((p) => (p.includes(t) ? p.filter((x) => x !== t) : p.length < 4 ? [...p, t] : p));
  const run = (e: FormEvent) => {
    e.preventDefault();
    setRuns(picked.map((target) => ({ target, busy: true })));
    for (const target of picked) {
      const start = performance.now();
      api
        .tryAI(target, { prompt })
        .then((out) => {
          const r = out.result as { response?: string; usage?: { completion_tokens?: number } } | undefined;
          const text = typeof r?.response === "string" ? r.response : JSON.stringify(out.result ?? out.text, null, 2);
          return { target, ms: performance.now() - start, text, tokens: r?.usage?.completion_tokens };
        })
        .catch((x) => ({ target, ms: performance.now() - start, error: x instanceof Error ? x.message : String(x) }))
        .then((done: Run) => setRuns((rs) => rs.map((x) => (x.target === target ? done : x))));
    }
  };
  const loading = ai.providers.some((p) => lists[p.id] === "loading");
  return (
    <Card title="Compare models">
      <form className="flex flex-col gap-3 p-4" onSubmit={run}>
        <p className="text-sm text-kumo-subtle">
          Pick up to four of your providers' models, run one prompt on each, and give the one you like a name Workers use.
        </p>
        {targets.length === 0 ? (
          <p className="text-sm text-kumo-subtle">{loading ? "Listing your providers' models…" : "No provider could list its models."}</p>
        ) : (
          <>
            {targets.length > 12 && <Input className="w-full md:w-72" aria-label="Filter models" placeholder="Filter models" value={filter} onChange={(e) => setFilter(e.target.value)} />}
            <div className="flex flex-wrap gap-2">
              {shown.map((t) => (
                <Button key={t} type="button" size="sm" variant={picked.includes(t) ? "primary" : "secondary"} className="font-mono" onClick={() => toggle(t)}>
                  {t}
                </Button>
              ))}
            </div>
          </>
        )}
        <Textarea aria-label="Prompt" rows={3} value={prompt} onChange={(e) => setPrompt(e.target.value)} className="w-full resize-y" />
        <div>
          <Button type="submit" variant="primary" icon={PlayIcon} disabled={picked.length === 0} loading={runs.some((r) => r.busy)}>
            Run on {picked.length || "the"} model{picked.length === 1 ? "" : "s"}
          </Button>
        </div>
        {runs.length > 0 && (
          <div className="grid gap-3 md:grid-cols-2">
            {runs.map((r) => (
              <CompareResult key={r.target} run={r} ai={ai} setAI={setAI} />
            ))}
          </div>
        )}
      </form>
    </Card>
  );
}

function CompareResult({ run, ai, setAI }: { run: Run; ai: AIInfo; setAI: (a: AIInfo) => void }) {
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const slash = run.target.indexOf("/");
  const provider = run.target.slice(0, slash), model = run.target.slice(slash + 1);
  const mapped = ai.models.filter((m) => m.provider === provider && m.model === model).map((m) => m.name);
  const map = async () => {
    const n = name.trim();
    if (!n) return;
    setBusy(true);
    try {
      const task = cfTask(n);
      const rows = [...ai.models.filter((m) => m.name !== n), { name: n, provider, model, task: task && task !== "text-generation" ? task : undefined }];
      setAI(await api.putAIRouting(rows, ai.default, ai.default_model));
      toasts.add({ title: `${n} now runs ${run.target}`, variant: "success" });
      setName("");
    } catch (x) {
      notifyError(x, "Couldn't save the model name");
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="flex min-w-0 flex-col gap-2 rounded-lg border border-kumo-line p-3">
      <div className="flex items-baseline justify-between gap-2">
        <span className="truncate font-mono text-sm font-medium">{run.target}</span>
        {run.ms !== undefined && (
          <span className="shrink-0 text-xs text-kumo-subtle">
            {(run.ms / 1000).toFixed(1)} s{run.tokens ? ` · ${run.tokens} tokens` : ""}
          </span>
        )}
      </div>
      {run.busy && <Loader />}
      {run.error && <Banner variant="error">{run.error}</Banner>}
      {run.text !== undefined && <div className="max-h-72 overflow-auto whitespace-pre-wrap rounded bg-kumo-recessed p-2 text-sm">{run.text}</div>}
      {mapped.length > 0 && <div className="text-xs text-kumo-subtle">Answers to {mapped.join(", ")}</div>}
      {!run.busy && !run.error && (
        <div className="flex items-end gap-2">
          <Input className="w-full font-mono" aria-label="Name Workers use" placeholder="@cf/meta/llama-3.1-8b-instruct" list="ai-cf-names" value={name} onChange={(e) => setName(e.target.value)} />
          <Button type="button" size="sm" loading={busy} disabled={!name.trim()} onClick={map}>
            Map
          </Button>
        </div>
      )}
    </div>
  );
}

function TryIt({ ai }: { ai: AIInfo }) {
  const [model, setModel] = useState(ai.models[0]?.name ?? (ai.default ? "@cf/meta/llama-3.1-8b-instruct" : `${ai.providers[0].id}/`));
  const [prompt, setPrompt] = useState("Say hello in one short sentence.");
  const [busy, setBusy] = useState(false);
  const [out, setOut] = useState<AITryResult>();
  const [err, setErr] = useState<string>();
  const run = async (e?: FormEvent) => {
    e?.preventDefault();
    setBusy(true);
    setErr(undefined);
    setOut(undefined);
    try {
      setOut(await api.tryAI(model.trim(), { prompt }));
    } catch (x) {
      setErr(x instanceof Error ? x.message : String(x));
    } finally {
      setBusy(false);
    }
  };
  const result = out?.result as { response?: string } | undefined;
  return (
    <Card title="Try a model">
      <form className="flex flex-col gap-3 p-4" onSubmit={run}>
        <div className="grid items-end gap-2 md:grid-cols-[2fr_auto]">
          <Input className="w-full font-mono" label="Model name" list="ai-try-models" value={model} onChange={(e) => setModel(e.target.value)} required />
          <datalist id="ai-try-models">
            {ai.models.map((m) => (
              <option key={m.name} value={m.name} />
            ))}
          </datalist>
          <Button type="submit" variant="primary" icon={PlayIcon} loading={busy}>
            Run
          </Button>
        </div>
        <Textarea aria-label="Prompt" rows={3} value={prompt} onChange={(e) => setPrompt(e.target.value)} className="w-full resize-y" />
        {err && <Banner variant="error">{err}</Banner>}
        {out?.bytes && out.content_type.startsWith("image/") && (
          <img className="max-h-96 self-start rounded" alt="Generated" src={`data:${out.content_type};base64,${out.bytes}`} />
        )}
        {out?.result !== undefined &&
          (typeof result?.response === "string" ? (
            <div className="whitespace-pre-wrap rounded bg-kumo-recessed p-3 text-sm">{result.response}</div>
          ) : (
            <pre className="max-h-80 overflow-auto rounded bg-kumo-recessed p-3 text-xs">{JSON.stringify(out.result, null, 2)}</pre>
          ))}
        {out?.text && <pre className="max-h-80 overflow-auto rounded bg-kumo-recessed p-3 text-xs">{out.text}</pre>}
      </form>
    </Card>
  );
}

function Recent({ ai }: { ai: AIInfo }) {
  return (
    <Card title="Recent requests">
      {ai.stats.recent.length === 0 ? (
        <Empty size="sm" title="No requests yet" description={`Since Homeflare started ${ago(ai.stats.since)}.`} />
      ) : (
        <Table>
          <Table.Header>
            <Table.Row>
              <Table.Head>When</Table.Head>
              <Table.Head>Worker</Table.Head>
              <Table.Head>Model</Table.Head>
              <Table.Head className="hidden text-right md:table-cell">Tokens</Table.Head>
              <Table.Head className="text-right">Time</Table.Head>
              <Table.Head>Result</Table.Head>
            </Table.Row>
          </Table.Header>
          <Table.Body>
            {ai.stats.recent.map((c, i) => (
              <Table.Row key={c.at + i}>
                <Table.Cell className="whitespace-nowrap text-sm" title={fullDate(c.at)}>
                  {ago(c.at)}
                </Table.Cell>
                <Table.Cell className="text-sm">{c.app.startsWith("(") ? <span className="text-kumo-subtle">{c.app}</span> : <WorkerLink name={c.app} />}</Table.Cell>
                <Table.Cell className="max-w-xs text-sm">
                  <div className="truncate font-mono text-xs" title={c.model}>
                    {c.model}
                  </div>
                  {c.provider && (
                    <div className="truncate text-xs text-kumo-subtle">
                      {c.provider} · {c.upstream}
                    </div>
                  )}
                </Table.Cell>
                <Table.Cell className="hidden text-right tabular-nums md:table-cell">
                  {c.input_tokens || c.output_tokens ? `${c.input_tokens ?? 0} → ${c.output_tokens ?? 0}` : "—"}
                </Table.Cell>
                <Table.Cell className="whitespace-nowrap text-right tabular-nums">{duration(c.ms)}</Table.Cell>
                <Table.Cell className="max-w-xs text-sm">
                  {c.error ? (
                    <span className="line-clamp-2 text-kumo-danger" title={c.error}>
                      {c.error}
                    </span>
                  ) : (
                    <Badge variant="primary">Done</Badge>
                  )}
                </Table.Cell>
              </Table.Row>
            ))}
          </Table.Body>
        </Table>
      )}
    </Card>
  );
}
