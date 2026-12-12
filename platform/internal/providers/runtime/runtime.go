// Package runtime defines what the platform needs from a Workers runtime.
// celld is the first implementation (runtime/celld).
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/jason-s13r/homeflare/platform/internal/wrangler"
)

// DeployRequest is one deployment of an app.
type DeployRequest struct {
	App        string            // app name; also the fleet prefix and hostname label
	ProjectDir string            // checked-out/uploaded Wrangler project
	Env        string            // optional Wrangler environment
	Secrets    map[string]string // merged into the Worker's environment
	VersionID  string            // Homeflare's deployment ID, exposed to version_metadata
	VersionTag string            // the version's tag (wrangler --tag), for version_metadata
	// VersionTime is when the deployment was made, for version_metadata.
	VersionTime time.Time
	Crons       *[]string      // replaces the config's cron triggers when set
	Vars        map[string]any // set on the app (Dashboard/API); override the config's vars
	// QueueConsumers are queues.consumers entries registered through the
	// Queues API (wrangler deploy); they replace the config's for the same queue.
	QueueConsumers []map[string]any
	// Containers are `containers` entries from Wrangler's container
	// applications; they replace the config's for the same class.
	Containers []map[string]any
}

// DeployResult describes a successful deployment.
type DeployResult struct {
	RuntimeVersion string           // the runtime's own version ID
	Routes         []wrangler.Route // routes/custom domains the edge should apply
	Warnings       []string         // config keys ignored, etc.
}

// AppStatus is the runtime state of one app on this node.
type AppStatus struct {
	App    string `json:"app"`
	Active bool   `json:"active"`
	State  string `json:"state"` // e.g. "active", "inactive", "failed"
}

// Runtime deploys apps and keeps their runtime processes running.
type Runtime interface {
	Deploy(ctx context.Context, req DeployRequest) (DeployResult, error)
	// Ensure makes sure the app's runtime is installed and running on this node.
	Ensure(ctx context.Context, app string) error
	Status(ctx context.Context, app string) (AppStatus, error)
	// D1Execute runs SQL against a D1 database the deployed project (req)
	// declares, and returns the result rows of every statement in order.
	D1Execute(ctx context.Context, req DeployRequest, database, sql string) ([]map[string]any, error)
}

// Lifecycle is optional: runtimes that can be stopped, restarted and
// removed. Ensure starts a stopped runtime again.
type Lifecycle interface {
	Stop(ctx context.Context, app string) error
	Restart(ctx context.Context, app string) error
	// Remove stops the runtime and removes what runs it. DeleteData then
	// removes the app's fleet data (deployments, Durable Objects, D1, KV, R2).
	Remove(ctx context.Context, app string) error
	DeleteData(ctx context.Context, app string) (int, error)
}

// R2Object describes one stored object.
type R2Object struct {
	Key          string            `json:"key"`
	Size         int64             `json:"size"`
	ETag         string            `json:"etag"`
	Uploaded     int64             `json:"uploaded"` // unix milliseconds
	HTTPMetadata map[string]string `json:"http_metadata,omitempty"`
	Custom       map[string]string `json:"custom_metadata,omitempty"`
}

// R2Put carries an object's metadata on upload.
type R2Put struct {
	ContentType, ContentLanguage, ContentDisposition, ContentEncoding, CacheControl string
	Custom                                                                          map[string]string
	// Size is the body's length in bytes, when known (0: unknown).
	Size int64
}

// Cell is one Durable Object instance.
type Cell struct {
	Class string `json:"class"`
	ID    string `json:"id"`
}

// ErrNotFound is returned for a missing object.
var ErrNotFound = errors.New("not found")

// Storage reads and writes an app's R2 objects and lists its Durable Objects.
// Runtimes that keep data elsewhere can leave it out.
type Storage interface {
	R2List(ctx context.Context, app, bucket, prefix, after string, limit int) (objs []R2Object, cursor string, err error)
	R2Head(ctx context.Context, app, bucket, key string) (R2Object, error)
	R2Get(ctx context.Context, app, bucket, key string, w io.Writer) error
	R2Put(ctx context.Context, app, bucket, key string, body io.Reader, opts R2Put) error
	R2Delete(ctx context.Context, app, bucket string, keys ...string) error
	Cells(ctx context.Context, app string, limit int) ([]Cell, error)
}

// R2Ranger reads part of an object. Optional: without it, a range is cut
// from the whole object.
type R2Ranger interface {
	R2GetRange(ctx context.Context, app, bucket, key string, offset, length int64, w io.Writer) error
}

// R2Multipart uploads an object in parts that the store keeps until the
// upload completes. Optional: without it, S3 multipart uploads keep their
// parts on the platform's disk and send the object in one put.
type R2Multipart interface {
	R2CreateUpload(ctx context.Context, app, bucket, key string, opts R2Put) (string, error)
	R2UploadPart(ctx context.Context, app, bucket, key, upload string, part int, body io.Reader, size int64) (string, error)
	R2CompleteUpload(ctx context.Context, app, bucket, key, upload string, parts []R2Part) (R2Object, error)
	R2AbortUpload(ctx context.Context, app, bucket, key, upload string) error
}

// R2Part names an uploaded part.
type R2Part struct {
	Part int    `json:"part"`
	ETag string `json:"etag"`
}

// R2Error is an error R2 answered with its code, such as 10024 (no such
// multipart upload).
type R2Error struct {
	Code    int
	Message string
}

func (e *R2Error) Error() string { return e.Message }

// D1Files runs a .sql file against a D1 database (imports). Optional.
type D1Files interface {
	D1ExecuteFile(ctx context.Context, req DeployRequest, database, path string) ([]map[string]any, error)
}

// KVKey is one key in a KV listing.
type KVKey struct {
	Name       string          `json:"name"`
	Expiration int64           `json:"expiration,omitempty"`
	Metadata   json.RawMessage `json:"metadata,omitempty"`
}

// KVPut is one value to write.
type KVPut struct {
	Key           string          `json:"key"`
	Value         string          `json:"value"`
	Base64        bool            `json:"base64,omitempty"`
	Expiration    int64           `json:"expiration,omitempty"`
	ExpirationTTL int64           `json:"expiration_ttl,omitempty"`
	Metadata      json.RawMessage `json:"metadata,omitempty"`
}

// KV reads and writes an app's KV namespaces. Optional.
type KV interface {
	KVList(ctx context.Context, app, namespace, prefix, after string, limit int) (keys []KVKey, cursor string, err error)
	KVGet(ctx context.Context, app, namespace, key string, w io.Writer) error
	KVPut(ctx context.Context, app, namespace string, puts []KVPut) error
	KVDelete(ctx context.Context, app, namespace string, keys ...string) error
}

// Queues inspects and operates an app's queues: op is info, peek, pause,
// resume, purge or redrive; limit applies to peek and redrive. The answer is
// the runtime's own JSON. Optional.
type Queues interface {
	QueueOp(ctx context.Context, app, queue, op string, limit int) (json.RawMessage, error)
}

// FeatureReporter says what the runtime adds to its upstream (jason-s13r/celld's
// patches: media, version-metadata, ...). Optional.
type FeatureReporter interface {
	RuntimeFeatures() []string
}

// VersionReporter says the runtime's own version ("0.6.3"). Optional.
type VersionReporter interface {
	RuntimeVersion() string
}

// Check is one line of a runtime health check.
type Check struct {
	Check   string `json:"check"`
	Verdict string `json:"verdict"` // ok | warn | fail | skip
	Detail  string `json:"detail,omitempty"`
}

// Node is one runtime node in an app's fleet.
type Node struct {
	ID      string            `json:"id"`
	Address string            `json:"address,omitempty"`
	Live    bool              `json:"live"`
	Verdict string            `json:"verdict"`
	Detail  string            `json:"detail,omitempty"`
	Stats   map[string]string `json:"stats,omitempty"` // owned_cells, rss_bytes, cpu_percent, ...
}

// Diagnoser checks an app's fleet: storage, leases and each node. Optional.
type Diagnoser interface {
	Diagnose(ctx context.Context, app string) ([]Check, []Node, error)
}

// Store is one kind of data a runtime keeps for an app on this machine.
type Store struct {
	Name    string `json:"name"`            // its directory, e.g. d1, r2, tessera-GameRoom
	Kind    string `json:"kind"`            // durable_object, d1, r2, kv, cache, other
	Class   string `json:"class,omitempty"` // a Durable Object class
	Bytes   int64  `json:"bytes"`
	Objects int    `json:"objects"` // Durable Objects, databases, or R2 objects
}

// LocalState describes a runtime that keeps an app's data on this machine
// (workerd): its version, the volume, and what's in it.
type LocalState struct {
	Version string  `json:"version,omitempty"`
	Volume  string  `json:"volume"`
	Stores  []Store `json:"stores"`
}

// StateInspector reads an app's LocalState. Optional.
type StateInspector interface {
	InspectState(ctx context.Context, app string) (LocalState, error)
}
