package cloudflare

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/jason-s13r/homeflare/platform/internal/store"
)

// On celld a D1 database's data lives in the fleet of the Worker that binds
// it. Cloudflare lets you create a database and run migrations before any
// Worker binds it, so for a database no Worker binds yet Homeflare deploys a
// holding Worker that binds it. When a Worker binds the database for real,
// adoptHeldD1 copies the data into that Worker's fleet and removes the
// holding Worker.

var holdMu sync.Mutex

const holdSource = "d1-holding"

// holderName is the holding Worker for a database.
func holderName(uuid string) string {
	id := strings.ReplaceAll(uuid, "-", "")
	if len(id) > 12 {
		id = id[:12]
	}
	return "d1-hold-" + id
}

// d1Owner is the Worker whose fleet holds the database: the Worker that
// binds it, or else its holding Worker, deployed now if need be.
func (h *handlers) d1Owner(ctx context.Context, db store.D1Database) (string, error) {
	if db.App != "" {
		return db.App, nil
	}
	holdMu.Lock()
	defer holdMu.Unlock()
	var cur store.D1Database
	exists := false
	h.d.Store.View(func(st store.State) {
		if p := st.FindD1(db.UUID); p != nil {
			cur = *p
		}
		if cur.Holder != "" {
			exists = st.FindApp(cur.Holder) != nil
		}
	})
	if cur.App != "" {
		return cur.App, nil
	}
	if cur.Holder != "" && exists {
		return cur.Holder, nil
	}

	name := holderName(db.UUID)
	dir, err := os.MkdirTemp("", "homeflare-d1hold-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	js := fmt.Sprintf("export default { fetch() { return new Response(%q, { status: 404 }); } };\n",
		"This Worker holds the D1 database "+db.Name+" until a Worker binds it.")
	cfg := fmt.Sprintf(`{
  "name": %q,
  "main": "index.js",
  "compatibility_date": "2025-01-01",
  "d1_databases": [{ "binding": "DB", "database_name": %q, "database_id": %q }]
}
`, name, db.Name, db.UUID)
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(js), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "wrangler.json"), []byte(cfg), 0o644); err != nil {
		return "", err
	}
	_, err = h.d.Deploy.UploadDir(ctx, name, dir, holdSource, func(st *store.State, _ *store.App) {
		if p := st.FindD1(db.UUID); p != nil {
			p.Holder = name
		}
	})
	if err != nil {
		return "", fmt.Errorf("deploy the holding Worker %s for %s: %w", name, db.Name, err)
	}
	return name, nil
}

// adoptHeldD1 moves the data of each database that app now binds out of its
// holding Worker, then removes that Worker. It returns warnings for the
// deploy's response.
func (h *handlers) adoptHeldD1(ctx context.Context, app string) []string {
	var held []store.D1Database
	h.d.Store.View(func(st store.State) {
		for _, db := range st.D1 {
			if db.App == app && db.Holder != "" && db.Holder != app {
				held = append(held, db)
			}
		}
	})
	var warnings []string
	for _, db := range held {
		if err := h.adoptOne(ctx, app, db); err != nil {
			h.d.Log.Error("adopt D1 data", "app", app, "database", db.Name, "holder", db.Holder, "err", err)
			warnings = append(warnings, fmt.Sprintf("D1 %s: copying its data from the holding Worker %s failed (%v); the data stays there, deploy again to retry.", db.Name, db.Holder, err))
		}
	}
	return warnings
}

func (h *handlers) adoptOne(ctx context.Context, app string, db store.D1Database) error {
	holdMu.Lock()
	defer holdMu.Unlock()
	exists := false
	h.d.Store.View(func(st store.State) { exists = st.FindApp(db.Holder) != nil })
	if exists {
		f, err := os.CreateTemp("", "homeflare-d1adopt-*.sql")
		if err != nil {
			return err
		}
		path := f.Name()
		defer os.Remove(path)
		query := func(sql string) ([]map[string]any, error) {
			return h.d.Deploy.D1Execute(ctx, db.Holder, db.Name, sql)
		}
		err = writeDump(f, query, nil, true, true)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("export: %w", err)
		}
		if _, err := h.d.Deploy.D1ExecuteFile(ctx, app, db.Name, path); err != nil {
			return fmt.Errorf("import: %w", err)
		}
		if _, err := h.d.Deploy.Delete(ctx, db.Holder, true); err != nil {
			return fmt.Errorf("remove the holding Worker: %w", err)
		}
	}
	return h.d.Store.Update(func(st *store.State) error {
		if p := st.FindD1(db.UUID); p != nil {
			p.Holder = ""
		}
		return nil
	})
}
