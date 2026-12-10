package workerd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
)

// D1 from outside the Worker: a one-shot Worker, run with `workerd test`
// inside the app's runtime container, binds the same database on the same
// data directory and runs the SQL. Its storage is the running Worker's
// (SQLite shares the file), so the app keeps serving meanwhile.

// adminJS runs env.SQL as one statement list in one transaction and prints
// the last statement's rows on a line of its own.
const adminJS = `export default {
  async test(ctrl, env) {
    try {
      const r = await env.DB.prepare(env.SQL).all();
      console.log("HFADMIN " + JSON.stringify(r.results ?? []));
    } catch (e) {
      const msg = String(e?.cause?.message ?? e?.message ?? e);
      if (msg.includes("No SQL statements detected")) {
        console.log("HFADMIN []");
        return;
      }
      console.log("HFADMIN-ERROR " + JSON.stringify(msg));
      throw e;
    }
  },
};
`

// Container is the app's runtime container.
func Container(app string) string { return "homeflare-runtime-" + app }

func (r *Runtime) D1Execute(ctx context.Context, req runtime.DeployRequest, database, sql string) ([]map[string]any, error) {
	return r.d1(ctx, req.App, database, sql)
}

// D1ExecuteFile runs a .sql file (`wrangler d1 execute --file --remote`).
func (r *Runtime) D1ExecuteFile(ctx context.Context, req runtime.DeployRequest, database, path string) ([]map[string]any, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return r.d1(ctx, req.App, database, string(b))
}

// d1Binding finds the deployed config's entry for database (its name, id or
// binding) and the config's compatibility settings.
func (r *Runtime) d1Binding(app, database string) (map[string]any, map[string]any, error) {
	b, err := os.ReadFile(filepath.Join(r.Dir(app), "wrangler.json"))
	if err != nil {
		return nil, nil, fmt.Errorf("the app has no workerd deployment yet")
	}
	var cfg map[string]any
	if err := json.Unmarshal(b, &cfg); err != nil {
		return nil, nil, err
	}
	list, _ := cfg["d1_databases"].([]any)
	for _, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if m["database_name"] == database || m["database_id"] == database || m["binding"] == database {
			db := map[string]any{"binding": "DB"}
			for _, k := range []string{"database_id", "database_name", "preview_database_id"} {
				if v, ok := m[k]; ok {
					db[k] = v
				}
			}
			return db, cfg, nil
		}
	}
	return nil, nil, fmt.Errorf("D1 database %q isn't bound by %s's current deployment", database, app)
}

func (r *Runtime) d1(ctx context.Context, app, database, sql string) ([]map[string]any, error) {
	if r.Exec == nil {
		return nil, fmt.Errorf("D1 queries from outside the Worker: %w", ErrUnsupported)
	}
	db, appCfg, err := r.d1Binding(app, database)
	if err != nil {
		return nil, err
	}
	cfg := map[string]any{
		"name": "homeflare-admin", "main": "admin.js", "no_bundle": true,
		"compatibility_date": appCfg["compatibility_date"],
		"d1_databases":       []any{db},
		"vars":               map[string]any{"SQL": sql},
	}
	if flags, ok := appCfg["compatibility_flags"]; ok {
		cfg["compatibility_flags"] = flags
	}
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	name := "admin-" + hex.EncodeToString(id)
	dir := filepath.Join(r.Dir(app), ".homeflare", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "wrangler.json"), b, 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "admin.js"), []byte(adminJS), 0o600); err != nil {
		return nil, err
	}
	cmd := []string{"workerd", "test", "--experimental", "/app/.homeflare/" + name + "/wrangler.json", "--data-dir", "/var/lib/workerd"}

	// Right after a deploy the runtime may still be starting.
	deadline := time.Now().Add(90 * time.Second)
	for {
		stdout, stderr, code, err := r.Exec(ctx, Container(app), cmd)
		if err != nil {
			if time.Now().After(deadline) || !notRunning(err) {
				return nil, fmt.Errorf("run the query in %s: %w", Container(app), err)
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(2 * time.Second):
			}
			continue
		}
		return adminResult(stdout, stderr, code)
	}
}

func notRunning(err error) bool {
	s := err.Error()
	return strings.Contains(s, "running") || strings.Contains(s, "no such container") || strings.Contains(s, "improper")
}

// adminResult reads the admin Worker's HFADMIN line.
func adminResult(stdout, stderr []byte, code int) ([]map[string]any, error) {
	for _, out := range [][]byte{stdout, stderr} {
		for _, line := range bytes.Split(out, []byte("\n")) {
			line = bytes.TrimSpace(line)
			if rest, ok := bytes.CutPrefix(line, []byte("HFADMIN-ERROR ")); ok {
				var msg string
				if json.Unmarshal(rest, &msg) != nil {
					msg = string(rest)
				}
				return nil, fmt.Errorf("%s", msg)
			}
			if rest, ok := bytes.CutPrefix(line, []byte("HFADMIN ")); ok {
				dec := json.NewDecoder(bytes.NewReader(rest))
				dec.UseNumber()
				rows := []map[string]any{}
				if err := dec.Decode(&rows); err != nil {
					return nil, fmt.Errorf("D1 query: unexpected output: %w", err)
				}
				return rows, nil
			}
		}
	}
	tail := strings.TrimSpace(string(stderr))
	if len(tail) > 2000 {
		tail = tail[len(tail)-2000:]
	}
	return nil, fmt.Errorf("D1 query failed (exit %d): %s", code, tail)
}
