package pool

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Bundling, as workerd's own wrangler mode does it (cli/wrangler.rs): main
// with esbuild into one ES module, plus the .wasm files its copy loader
// emits. With no_bundle the project's modules are used as they are.

var nodeBuiltins = []string{
	"assert", "async_hooks", "buffer", "child_process", "cluster", "console", "constants",
	"crypto", "dgram", "diagnostics_channel", "dns", "domain", "events", "fs", "http", "http2",
	"https", "inspector", "module", "net", "os", "path", "perf_hooks", "process", "punycode",
	"querystring", "readline", "repl", "stream", "string_decoder", "sys", "timers", "tls",
	"trace_events", "tty", "url", "util", "v8", "vm", "wasi", "worker_threads", "zlib",
}

// requireBridge gives a CJS dependency's require() of a builtin a module to
// load, as workerd's wrangler mode does.
const requireBridge = `var require = (id) => {
  const builtin = process.getBuiltinModule(String(id));
  if (builtin === undefined) {
    const error = new Error(` + "`Cannot find module '${id}'`" + `);
    error.code = "MODULE_NOT_FOUND";
    throw error;
  }
  return builtin;
};`

// Bundle writes the app's modules to out and lists them, main first.
// BundleOptions are Wrangler's build settings: define (an identifier and
// the JS expression it becomes) and module rules.
type BundleOptions struct {
	Define map[string]string
	Rules  []Rule
}

// Rule is a module rule for files ending in Ext ("**/*.md" in Wrangler):
// Type is Text, Data, CompiledWasm, ESModule or CommonJS.
type Rule struct{ Type, Ext string }

// ruleLoaders are esbuild's loaders and workerd's module kinds for each rule
// type.
var ruleLoaders = map[string][2]string{
	"Text": {"text", "text"}, "Data": {"binary", "data"}, "CompiledWasm": {"copy", "wasm"},
	"ESModule": {"js", "esModule"}, "CommonJS": {"js", "commonJsModule"},
}

// ParseRules reads Wrangler's rules: each glob must name an extension
// ("**/*.md" or "*.md"), the form esbuild's loaders take.
func ParseRules(v any) ([]Rule, error) {
	var out []Rule
	for _, x := range list(v) {
		m, _ := x.(map[string]any)
		typ := str0(m["type"])
		if _, ok := ruleLoaders[typ]; !ok {
			return nil, fmt.Errorf("rules: unknown type %q", typ)
		}
		for _, g := range list(m["globs"]) {
			glob := str0(g)
			ext := strings.TrimPrefix(strings.TrimPrefix(glob, "**/"), "*")
			if !strings.HasPrefix(ext, ".") || strings.ContainsAny(ext, "*?[{/") {
				return nil, fmt.Errorf("rules: %q: in a pool a glob names an extension, as **/*.md", glob)
			}
			out = append(out, Rule{Type: typ, Ext: ext})
		}
	}
	return out, nil
}

func Bundle(esbuild, project, main string, noBundle bool, out string, opts BundleOptions) ([]Module, error) {
	if err := os.MkdirAll(out, 0o755); err != nil {
		return nil, err
	}
	if noBundle {
		return copyModules(project, main, out, opts.Rules)
	}
	args := []string{main,
		"--bundle", "--format=esm", "--platform=browser", "--target=es2024",
		"--conditions=workerd,worker,browser", "--entry-names=index", "--log-level=warning",
		"--external:node:*", "--external:cloudflare:*", "--external:workerd:*",
		"--loader:.wasm=copy", "--loader:.txt=text", "--loader:.html=text",
		"--loader:.sql=text", "--loader:.bin=binary",
	}
	for _, m := range nodeBuiltins {
		args = append(args, "--external:"+m, "--external:"+m+"/*")
	}
	for _, r := range opts.Rules {
		args = append(args, "--loader:"+r.Ext+"="+ruleLoaders[r.Type][0])
	}
	for _, k := range sortedKeys(opts.Define) {
		args = append(args, "--define:"+k+"="+opts.Define[k])
	}
	args = append(args, "--banner:js="+requireBridge, "--outdir="+out)
	cmd := exec.Command(esbuild, args...)
	cmd.Dir = project
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("esbuild: %w\n%s", err, strings.TrimSpace(stderr.String()))
	}
	mods := []Module{{Name: "index.js", File: "index.js", Kind: "esModule"}}
	entries, err := os.ReadDir(out)
	if err != nil {
		return nil, err
	}
	var wasm []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".wasm") {
			wasm = append(wasm, e.Name())
		}
	}
	sort.Strings(wasm)
	for _, n := range wasm {
		mods = append(mods, Module{Name: n, File: n, Kind: "wasm"})
	}
	return mods, nil
}

// kinds are the module types by extension, as wrangler's default rules.
var kinds = map[string]string{
	".js": "esModule", ".mjs": "esModule", ".cjs": "commonJsModule",
	".wasm": "wasm", ".txt": "text", ".html": "text", ".sql": "text", ".bin": "data",
}

// copyModules copies main and the modules beside it (by extension) to out.
func copyModules(project, main, out string, rules []Rule) ([]Module, error) {
	byExt := map[string]string{}
	for k, v := range kinds {
		byExt[k] = v
	}
	for _, r := range rules {
		byExt[r.Ext] = ruleLoaders[r.Type][1]
	}
	main = filepath.Clean(main)
	root := filepath.Dir(filepath.Join(project, main))
	var mods []Module
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		kind, ok := byExt[filepath.Ext(p)]
		if !ok {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		// Walked from root, rel stays inside it; refuse it otherwise.
		if err != nil || strings.Contains(rel, "..") {
			return fmt.Errorf("%s is outside %s", p, root)
		}
		rel = filepath.ToSlash(rel)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		dst := filepath.Join(out, "m", filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			return err
		}
		mods = append(mods, Module{Name: rel, File: "m/" + rel, Kind: kind})
		return nil
	})
	if err != nil {
		return nil, err
	}
	mainRel := filepath.ToSlash(filepath.Base(main))
	sort.SliceStable(mods, func(i, j int) bool {
		if (mods[i].Name == mainRel) != (mods[j].Name == mainRel) {
			return mods[i].Name == mainRel
		}
		return mods[i].Name < mods[j].Name
	})
	if len(mods) == 0 || mods[0].Name != mainRel {
		return nil, fmt.Errorf("main %q isn't a module the pool can load", main)
	}
	return mods, nil
}
