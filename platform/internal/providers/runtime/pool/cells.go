package pool

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jason-s13r/homeflare/platform/internal/providers/runtime"
)

// NamespaceHash is the folder a namespace's objects are kept under in the
// cluster's bucket (v1/do/<hash>/<object id>/), as workerd's cluster storage
// names it: the first 16 bytes of a labelled SHA-256 of the tenant (empty)
// and the uniqueKey, in base64url.
func NamespaceHash(uniqueKey string) string {
	var data []byte
	for _, part := range []string{"workerd cluster namespace v1", "", uniqueKey} {
		data = binary.BigEndian.AppendUint64(data, uint64(len(part)))
		data = append(data, part...)
	}
	sum := sha256.Sum256(data)
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// classesFile records a deployment's Durable Object classes beside its
// app.capnp, for listing the objects.
const classesFile = "classes.json"

// cronsFile holds a deployment's cron expressions, which the base config
// runs.
const cronsFile = "crons.json"

// schedulesFile holds a deployment's Workflow schedules: name to crons.
const schedulesFile = "schedules.json"

// queuesFile holds the queues a deployment consumes, which the base config
// delivers.
const queuesFile = "queues.json"

// consumers are the queues the app's current deployment consumes.
func (r *Runtime) consumers(pool, app string) []QueueConsumer {
	var out []QueueConsumer
	dir, err := r.appDir(pool, app)
	if err != nil {
		return nil
	}
	if b, err := os.ReadFile(filepath.Join(dir, "current", queuesFile)); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

var capnpClass = regexp.MustCompile(`\(className = "([^"]+)", uniqueKey = "([^"]+)"`)

// classes are the app's current classes, each with its uniqueKey.
func (r *Runtime) classes(pool, app string) (map[string]string, error) {
	dir, err := r.appDir(pool, app)
	if err != nil {
		return nil, err
	}
	cur := filepath.Join(dir, "current")
	out := map[string]string{}
	if b, err := os.ReadFile(filepath.Join(cur, classesFile)); err == nil {
		return out, json.Unmarshal(b, &out)
	}
	// A deployment from before classes.json: its config names them.
	b, err := os.ReadFile(filepath.Join(cur, "app.capnp"))
	if os.IsNotExist(err) {
		return out, nil
	} else if err != nil {
		return nil, err
	}
	for _, m := range capnpClass.FindAllStringSubmatch(string(b), -1) {
		out[m[1]] = m[2]
	}
	return out, nil
}

// Cells lists the app's Durable Objects that have stored data in the pool's
// bucket (limit 0: all).
func (r *Runtime) Cells(ctx context.Context, app string, limit int) ([]runtime.Cell, error) {
	info, err := r.pool(app)
	if err != nil {
		return nil, err
	}
	if r.S3 == nil {
		return nil, nil
	}
	classes, err := r.classes(info.Pool.Name, app)
	if err != nil {
		return nil, err
	}
	var out []runtime.Cell
	for class, key := range classes {
		prefix := "v1/do/" + NamespaceHash(key) + "/"
		token := ""
		for {
			page, err := r.S3.List(ctx, Bucket(info.Pool.Name), prefix, "/", token, 1000)
			if err != nil {
				return nil, err
			}
			for _, p := range page.Prefixes {
				out = append(out, runtime.Cell{Class: class, ID: strings.TrimSuffix(strings.TrimPrefix(p, prefix), "/")})
				if limit > 0 && len(out) >= limit {
					return out, nil
				}
			}
			if token = page.Next; token == "" {
				break
			}
		}
	}
	return out, nil
}
